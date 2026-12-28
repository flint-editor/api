#!/usr/bin/env python3
"""The extension in flint, headless: the sidebar lists a project's request files and environments,
a request opens in its tab, Send performs it against a local HTTP server with the environment's
variables filled in and shows the response, a variable without a value stops it, a change in the
tab is written to the file, a request open as text is sent from its tab, and a secret's value
comes from flint's secrets, not from a file.

usage: python3 tests/editor.py [-v] [TEST...]   with FLINT=/path/to/flint (default: flint on PATH)
SHOTS=DIR keeps screenshots (PPM) of the request tab and the response there."""
import http.server
import json
import os
from pathlib import Path
import shutil
import signal
import subprocess
import sys
import tempfile
import threading
import unittest

REPO = Path(__file__).resolve().parents[1]
FLINT = os.environ.get('FLINT') or shutil.which('flint') or str(Path.home() / '.local/bin/flint')
SHOTS = os.environ.get('SHOTS')
TARGET = {('Linux', 'x86_64'): 'linux-x86_64', ('Darwin', 'arm64'): 'macos-arm64'}.get((os.uname().sysname, os.uname().machine))

CONFIG = ('[ui]\nagents_panel = false\n[editor]\ncursor_blink = false\n'
          '[files]\nrestore_session = false\nrestore_project = false\n'
          '[updates]\ncheck = false\n[git]\nenabled = false\n'
          # a secret is kept in flint's memory for the run: no keychain is touched
          '[extensions]\nsecrets = memory\n')


class Server(http.server.BaseHTTPRequestHandler):
    """A dummy API: every request is recorded and answered with JSON that says what it saw."""
    seen = []

    def answer(self):
        body = self.rfile.read(int(self.headers.get('Content-Length') or 0)).decode()
        Server.seen.append({'method': self.command, 'path': self.path, 'auth': self.headers.get('Authorization'),
                            'accept': self.headers.get('Accept'), 'type': self.headers.get('Content-Type'), 'body': body})
        if self.path == '/graphql':
            return self.graphql(body)
        if self.path.startswith('/old'):
            self.send_response(302)
            self.send_header('Location', '/v2/users/7')
            self.send_header('Content-Length', '0')
            self.end_headers()
            return
        out = json.dumps({'id': 42, 'name': 'Mira Okafor', 'path': self.path, 'team': {'id': 7, 'name': 'Platform'}}).encode()
        self.send_response(200)
        self.send_header('Content-Type', 'application/json')
        self.send_header('Content-Length', str(len(out)))
        self.send_header('X-Request-Id', 'req-1')
        self.end_headers()
        self.wfile.write(out)

    def graphql(self, body):
        """A dummy GraphQL endpoint with the schema of tests/schema.graphql: it answers the introspection
        query with tests/schema.json, a query of team with a team, and anything that asks for boom with
        an error."""
        req = json.loads(body)
        Server.seen[-1].update(query=req.get('query'), variables=req.get('variables'), operation=req.get('operationName'))
        if 'IntrospectionQuery' in req['query']:
            out = (REPO / 'tests/schema.json').read_bytes()
        elif 'boom' in json.dumps(req.get('variables') or {}):
            out = json.dumps({'errors': [{'message': 'no team boom', 'path': ['team'], 'locations': [{'line': 2, 'column': 3}]}],
                              'data': {'team': None}}).encode()
        else:
            out = json.dumps({'data': {'team': {'name': 'Platform', 'invoices': [{'number': '2026-0412'}, {'number': '2026-0398'}]}}}).encode()
        self.send_response(200)
        self.send_header('Content-Type', 'application/json')
        self.send_header('Content-Length', str(len(out)))
        self.end_headers()
        self.wfile.write(out)

    do_GET = do_POST = do_PUT = do_DELETE = answer

    def log_message(self, *args):
        pass


class Harness(unittest.TestCase):
    """A project with request files, the extension built and laid out, the dummy server, and flint headless."""

    @classmethod
    def setUpClass(cls):
        if not TARGET:
            raise unittest.SkipTest('no build target for this system')
        if not Path(FLINT).exists():
            raise unittest.SkipTest(f'no flint at {FLINT}: set FLINT')
        cls.build = tempfile.TemporaryDirectory(prefix='flint-api-ext-')
        ext = Path(cls.build.name) / 'flint-editor/api'
        (ext / 'bin').mkdir(parents=True)
        subprocess.run(['sh', str(REPO / 'tests/layout.sh'), str(ext)], check=True)
        subprocess.run(['go', 'build', '-o', str(ext / f'bin/api-{TARGET}'), '.'], check=True, cwd=REPO,
                       env=dict(os.environ, CGO_ENABLED='0'))
        cls.server = http.server.ThreadingHTTPServer(('127.0.0.1', 0), Server)
        threading.Thread(target=cls.server.serve_forever, daemon=True).start()
        cls.base = f'http://127.0.0.1:{cls.server.server_port}'

    @classmethod
    def tearDownClass(cls):
        cls.server.shutdown()
        cls.build.cleanup()

    def setUp(self):
        Server.seen.clear()
        self.tmp = tempfile.TemporaryDirectory(prefix='flint-api-', ignore_cleanup_errors=True)
        self.work = Path(self.tmp.name).resolve()
        self.proj = self.work / 'proj'
        self.api = self.proj / '.flint/api'
        (self.api / 'users').mkdir(parents=True)
        (self.api / 'environments').mkdir()
        self.get_user = self.api / 'users/get-user.http'
        self.get_user.write_text('### get user\n# @auth bearer {{token}}\nGET {{base}}/v2/users/{{id}}?expand=team\n'
                                 'Accept: application/json\n')
        (self.api / 'users/create-user.http').write_text('### create user\nPOST {{base}}/v2/users\n\n{"name": "{{name}}"}\n')
        (self.api / 'health.http').write_text('GET {{base}}/health\n')
        (self.api / 'environments/local.env').write_text(f'# the dummy server\nbase = {self.base}\nid = 42\ntoken = abc\nname = Ada\n')
        (self.api / 'environments/staging.env').write_text(f'base = {self.base}\nid = 7\n# @secret token\n')
        config = self.work / 'config/flint/config'
        config.parent.mkdir(parents=True)
        config.write_text(CONFIG)
        self.state = self.work / 'state/flint/extensions/flint-editor--api'
        self.state.mkdir(parents=True)
        self.use('local')

    def tearDown(self):
        self.tmp.cleanup()

    def use(self, env):
        """The environment in use when the editor starts (the extension keeps it in its state folder)."""
        (self.state / 'environments').write_text(f'{self.proj.as_posix()}\t{env}\n' if env else '')

    def run_editor(self, actions, size='1400x860'):
        script = self.work / 'actions.rsc'
        script.write_text('\n'.join(['wait 100', 'view-show requests', 'wait-ext api running', 'wait 400', *actions, 'quit']) + '\n')
        env = dict(os.environ, HOME=self.work.as_posix(), XDG_CONFIG_HOME=(self.work / 'config').as_posix(),
                   XDG_STATE_HOME=(self.work / 'state').as_posix())
        args = [FLINT, self.proj.as_posix(), '--headless', size, '--scale', '1',
                '--extensions', self.build.name, '--script', script.as_posix()]
        if shutil.which('perl'):  # the editor never outlives its test
            args = ['perl', '-e', 'alarm shift; exec @ARGV', '90'] + args
        proc = subprocess.Popen(args, env=env, stdout=subprocess.PIPE, stderr=subprocess.PIPE, start_new_session=True)
        try:
            out, err = proc.communicate(timeout=80)
        finally:
            if proc.poll() is None:
                try:
                    os.killpg(proc.pid, signal.SIGKILL)
                except ProcessLookupError:
                    pass
                proc.wait()
        self.assertEqual(proc.returncode, 0, err.decode(errors='replace'))
        return out.decode('utf-8', errors='replace').splitlines()

    def open_tab(self, path=None):
        return [f'cmd-args api.open_request {(path or self.get_user).as_posix()}', 'wait 500']

    def form(self, *before):
        """The request tab's fields by key, after the actions: a first run finds where they are."""
        out = self.run_editor([*self.open_tab(), *before, 'print-views'])
        view = [l for l in out if ' kind=form ' in l][-1].split(' ')[0].split('=')[1]
        out = self.run_editor([*self.open_tab(), *before, f'print-form {view}'])
        return view, {l.split(' ')[1]: l for l in out if l.startswith('field ')}

    @staticmethod
    def xy(line):
        x, y = map(int, line.split(' at=')[1].split(' ')[0].split(','))
        w, h = map(int, line.split(' size=')[1].split(' ')[0].split('x'))
        return x + w // 2, y + h // 2

    def click(self, line):
        return 'click %d %d' % self.xy(line)

    @staticmethod
    def tab(line, n):
        """A click on tab n (from 0) of a tabs field, by the x and width print-form gives each."""
        x, w = map(int, line.split(' tabs=')[1].split(' ')[0].split(',')[n].split(':'))
        y = int(line.split(' at=')[1].split(' ')[0].split(',')[1])
        h = int(line.split(' size=')[1].split(' ')[0].split('x')[1])
        return 'click %d %d' % (x + min(w, 16) // 2, y + h // 2)  # its start: a title may have grown since

    def choose(self, line, n):
        """Clicks that open a select and take its option n (from 0)."""
        x, y = map(int, line.split(' at=')[1].split(' ')[0].split(','))
        h = int(line.split(' size=')[1].split(' ')[0].split('x')[1])
        return ['click %d %d' % self.xy(line), 'wait 200', f'click {x + 40} {y + h + 23 + 32 * n}', 'wait 500']

    @staticmethod
    def status(out):
        """The status bar's environment item as print-status has it: its text, and whether it shows."""
        l = [l for l in out if ' item=environment ' in l][-1]
        return l.split(' text=$(sliders) ')[1].split(' tooltip=')[0], ' shown=1 ' in l

    def shot(self, name):
        if not SHOTS:
            return []
        Path(SHOTS).mkdir(parents=True, exist_ok=True)
        return [f'shot {Path(SHOTS).resolve() / name}']

    def doc_text(self, out):
        """The Response view's text and links as print-docview lists them: the pieces of text joined,
        without spaces (the words of a paragraph are pieces of their own)."""
        return ''.join(l.split(' text=', 1)[1] for l in out if l.startswith('item text ') and ' text=' in l).replace(' ', '') + \
            '\n' + '\n'.join(l for l in out if l.startswith('link '))


class Editor(Harness):

    def test_the_sidebar_lists_collections_requests_and_environments(self):
        out = self.run_editor(['print-views', 'print-view requests'])
        self.assertTrue(any(l.startswith('view=') and 'kind=tree place=rail name=requests' in l
                            and 'message=Environment: local' in l for l in out), out)
        rows = [l for l in out if l.startswith('row ')]
        want = [('d=0', 'id=d:users label=users'), ('d=1', 'id=r:users/create-user.http label=create user desc=POST'),
                ('d=1', 'id=r:users/get-user.http label=get user desc=GET'), ('d=0', 'id=r:health.http label=health desc=GET'),
                ('d=0', 'id=envs label=Environments'), ('d=1', 'id=e:local label=local desc=in use'),
                ('d=1', 'id=e:staging label=staging desc=3 variables'), ('d=1', 'id=e-none label=No environment')]
        self.assertEqual(len(rows), len(want), rows)
        for row, (depth, text) in zip(rows, want):
            self.assertIn(f' {depth} ', row)
            self.assertIn(text, row)

    def test_a_request_opens_in_a_tab_of_fields(self):
        view, f = self.form()
        self.assertEqual(list(f)[:6], ['method', 'url', 'env', 'send', 'sec', 'more'])
        self.assertTrue(f['method'].endswith(' value=GET'), f['method'])
        self.assertTrue(f['url'].endswith(' value={{base}}/v2/users/{{id}}?expand=team'), f['url'])
        self.assertNotIn('msg=', f['url'])
        self.assertTrue(f['params'].endswith(' value=expand=team'), f['params'])
        # the Headers part
        _, f = self.form(self.tab(f['sec'], 1), 'wait 200')
        self.assertTrue(f['headers'].endswith(' value=Accept: application/json'), f['headers'])
        self.assertNotIn('params', f)

    def test_a_send_is_listed_in_the_history_and_opens_in_a_tab(self):
        view, f = self.form()
        out = self.run_editor([*self.open_tab(), self.click(f['send']), 'wait 1500', 'print-view requests', 'echo --',
                               'cmd-args api.open_history 1', 'wait 600', 'print-views'])
        rows, views = out[:out.index('--')], out[out.index('--') + 1:]
        self.assertTrue(any('id=hist label=History desc=1 send' in l for l in rows), rows)
        sent = [l for l in rows if 'id=h:1 ' in l]
        self.assertEqual(len(sent), 1, rows)
        self.assertIn('label=GET get user desc=200 ', sent[0])
        # the send opens in a tab of its own, a doc view beside the request's
        docs = [l for l in views if ' kind=doc ' in l and 'name=response' not in l]
        self.assertEqual(len(docs), 1, views)
        self.assertIn('title=get user ', docs[0])

    def test_a_curl_command_pasted_into_the_url_fills_the_request(self):
        curl = self.work / 'curl.txt'
        curl.write_text("curl -X POST '%s/v2/users?team=core' -H 'Accept: text/plain' "
                        "-H 'Authorization: Bearer tok' -d '{\"name\":\"Ada\"}'" % self.base, encoding='utf-8')
        view, f = self.form()
        x, y = self.xy(f['url'])
        out = self.run_editor([f'open {curl}', 'key ctrl+a', 'key ctrl+c', *self.open_tab(), f'click {x} {y}', 'key ctrl+a',
                               'key ctrl+v', 'wait 600', *self.shot('curl.ppm'), f'print-form {view}', self.click(f['send']), 'wait 1200'])
        g = {l.split(' ')[1]: l for l in out if l.startswith('field ')}
        self.assertTrue(g['method'].endswith(' value=POST'), g['method'])
        self.assertTrue(g['url'].endswith(f' value={self.base}/v2/users?team=core'), g['url'])
        self.assertIn(' value=Body · json', g['sec'])
        text = self.get_user.read_text()
        self.assertIn(f'POST {self.base}/v2/users?team=core\n', text)
        self.assertIn('# @auth bearer tok\n', text)
        self.assertIn('Accept: text/plain\n', text)
        self.assertEqual([(s['method'], s['path'], s['auth'], s['accept'], json.loads(s['body'])) for s in Server.seen],
                         [('POST', '/v2/users?team=core', 'Bearer tok', 'text/plain', {'name': 'Ada'})])

    def test_send_fills_the_variables_and_shows_the_response(self):
        view, f = self.form()
        out = self.run_editor([*self.open_tab(), *self.shot('request.ppm'), self.click(f['send']), 'wait 1500',
                               *self.shot('response.ppm'), 'print-views', 'print-docview response', f'print-form {view}'])
        self.assertEqual(len(Server.seen), 1, Server.seen)
        seen = Server.seen[0]
        self.assertEqual((seen['method'], seen['path'], seen['auth'], seen['accept']),
                         ('GET', '/v2/users/42?expand=team', 'Bearer abc', 'application/json'))
        # the Response view came on screen with the response
        self.assertTrue(any('kind=doc place=panel name=response' in l and 'visible=1' in l for l in out), out)
        text = self.doc_text(out)
        for want in ('get user', '200 OK', ' ms', ' B', f'GET {self.base}/v2/users/42?expand=team', '"name": "Mira Okafor"',
                     '"team": {', 'link 0 api:headers', 'link 1 api:raw'):
            self.assertIn(want.replace(' ', '') if not want.startswith('link ') else want, text)
        # the tab says what came back too
        status = [l for l in out if l.startswith('field status ')][-1]
        self.assertNotIn('msg=', status)

    def test_the_response_view_shows_headers_and_the_raw_response(self):
        view, f = self.form()
        sent = [*self.open_tab(), self.click(f['send']), 'wait 1500', 'view-focus response', 'wait 100']
        # the first link is Headers: a table of the response's headers
        text = self.doc_text(self.run_editor([*sent, 'key Tab', 'key Return', 'wait 400', 'print-docview response']))
        for want in ('Content-Type', 'application/json', 'X-Request-Id', 'req-1', 'link 0 api:body'):
            self.assertIn(want.replace(' ', '') if not want.startswith('link ') else want, text)
        self.assertNotIn('MiraOkafor', text)
        # the second is Raw: the status line, the headers and the body as it came
        text = self.doc_text(self.run_editor([*sent, 'key Tab', 'key Tab', 'key Return', 'wait 400', 'print-docview response']))
        for want in ('200 OK', 'X-Request-Id: req-1', '{"id": 42, "name": "Mira Okafor"'):
            self.assertIn(want.replace(' ', '') if not want.startswith('link ') else want, text)

    def test_a_redirect_that_was_followed_is_shown(self):
        path = self.api / 'old.http'
        path.write_text('GET {{base}}/old/7\n')
        out = self.run_editor([f'open {path.as_posix()}', 'wait 400', 'cmd api.send', 'wait 1500', 'print-docview response'])
        self.assertEqual([s['path'] for s in Server.seen], ['/old/7', '/v2/users/7'])
        text = self.doc_text(out)
        self.assertIn('Redirectsfollowed:1', text)
        self.assertIn(f'302{self.base}/old/7→{self.base}/v2/users/7', text)
        self.assertIn('link 0 api:headers', text)

    def test_a_variable_without_a_value_stops_the_request(self):
        self.use('')
        view, f = self.form()
        self.assertIn('msg=warning:No value for {{base}}, {{id}}, {{token}}', f['url'])
        out = self.run_editor([*self.open_tab(), self.click(f['send']), 'wait 800', f'print-form {view}'])
        self.assertEqual(Server.seen, [])
        status = [l for l in out if l.startswith('field status ')][-1]
        self.assertIn('msg=error:not sent: no value for {{base}}, {{id}}, {{token}}', status)

    def test_a_change_in_the_tab_is_written_to_the_file(self):
        view, f = self.form()
        self.run_editor([*self.open_tab(), self.click(f['url']), 'wait 100', 'key End', 'type &fields=id', 'wait 400'])
        self.assertEqual(self.get_user.read_text(), '### get user\n# @auth bearer {{token}}\n'
                         'GET {{base}}/v2/users/{{id}}?expand=team&fields=id\nAccept: application/json\n')

    def test_a_request_open_as_text_is_sent_as_its_tab_has_it(self):
        path = self.api / 'health.http'
        # what is sent is the tab's text, typed and not saved
        self.run_editor([f'open {path.as_posix()}', 'wait 400', 'key End', 'type ?deep=1', 'wait 200',
                         'cmd api.send', 'wait 1500'])
        self.assertEqual([(s['method'], s['path']) for s in Server.seen], [('GET', '/health?deep=1')])
        self.assertEqual(path.read_text(), 'GET {{base}}/health\n')

    def test_a_secret_comes_from_the_keychain_not_from_a_file(self):
        self.use('staging')
        view, f = self.form()
        send = self.click(f['send'])
        # without a value the request is not sent
        out = self.run_editor([*self.open_tab(), send, 'wait 800', f'print-form {view}'])
        self.assertEqual(Server.seen, [])
        self.assertIn('msg=error:not sent: the secret {{token}} has no value yet', [l for l in out if l.startswith('field status ')][-1])
        # API: Set Secret asks for it (the environment has one secret), then Send uses it
        out = self.run_editor([*self.open_tab(), 'cmd api.set_secret', 'wait 300', 'print-quick', 'type s3cret', 'key Return',
                               'wait 300', send, 'wait 1500'])
        self.assertTrue(any(l.startswith('quick ') and 'Value of {{token}} in staging' in l and 'flags=64 ' in l and l.endswith('field=')
                            for l in out), out)  # 64: the field is masked
        self.assertEqual([(s['path'], s['auth']) for s in Server.seen], [('/v2/users/7?expand=team', 'Bearer s3cret')])
        for p in self.proj.rglob('*'):
            if p.is_file():
                self.assertNotIn('s3cret', p.read_text(errors='replace'), p)

    def test_opening_a_request_again_opens_no_second_tab(self):
        out = self.run_editor([*self.open_tab(), *self.open_tab(), 'print-views', 'print-toast'])
        self.assertEqual(len([l for l in out if ' kind=form ' in l]), 1, out)
        self.assertIn('toast=users/get-user.http is already open in a tab', out)

    def test_a_new_request_is_a_file_in_its_folder(self):
        # the kind is asked first (HTTP is the first of the list), then the name
        out = self.run_editor(['cmd api.new_request', 'wait 300', 'key Return', 'wait 400', 'type billing/List Invoices', 'key Return', 'wait 600',
                               'print-views', 'print-view requests'])
        path = self.api / 'billing/list-invoices.http'
        self.assertEqual(path.read_text(), '### List Invoices\nGET {{base}}/\n')
        self.assertTrue(any('kind=form place=tab' in l and 'title=GET List Invoices' in l for l in out), out)
        self.assertTrue(any('id=r:billing/list-invoices.http label=List Invoices desc=GET' in l for l in out), out)

    def test_the_tab_has_the_environment_switcher(self):
        view, f = self.form()
        self.assertIn(' type=select ', f['env'])
        self.assertIn(' value=local', f['env'])
        acts = [*self.open_tab(), *self.choose(f['env'], 1)]
        out = self.run_editor([*acts, f'print-form {view}', 'print-view requests', 'print-status', *self.shot('environment.ppm')])
        f = {l.split(' ')[1]: l for l in out if l.startswith('field ')}
        self.assertIn(' value=staging', f['env'])
        self.assertTrue(any('label=staging desc=in use' in l for l in out), 'the sidebar follows')
        self.assertEqual(self.status(out), ('staging', True))
        self.assertEqual((self.state / 'environments').read_text(), f'{self.proj.as_posix()}\tstaging\n')
        # it is the project's choice the next time flint starts, and what Send uses: staging has no
        # value for its secret token, so nothing is sent
        out = self.run_editor([*self.open_tab(), self.click(f['send']), 'wait 600', f'print-form {view}', 'print-status'])
        self.assertEqual(self.status(out), ('staging', True))
        self.assertEqual(Server.seen, [])
        # "No environment" is the last option
        self.run_editor([*self.open_tab(), *self.choose(f['env'], 2)])
        self.assertEqual((self.state / 'environments').read_text().strip(), '')

    def test_the_status_bar_shows_the_environment_of_a_request_in_front(self):
        other = self.proj / 'notes.txt'
        other.write_text('notes\n')
        out = self.run_editor([f'open {other.as_posix()}', 'wait 300', 'print-status'])
        self.assertEqual(self.status(out), ('local', False), 'not while another file is in front')
        out = self.run_editor([f'open {self.get_user.as_posix()}', 'wait 300', 'print-status'])
        self.assertEqual(self.status(out), ('local', True), 'a request open as text')
        out = self.run_editor([*self.open_tab(), 'print-status'])
        self.assertEqual(self.status(out), ('local', True), "a request's tab")
        x, y, w, h = map(int, [l for l in out if ' item=environment ' in l][-1].split(' at=')[1].split(',')[:4])
        out = self.run_editor([*self.open_tab(), f'click {x + w // 2} {y + h // 2}', 'wait 300', 'print-quick'])
        self.assertTrue(any('staging' in l for l in out), 'a click asks which environment')


if __name__ == '__main__':
    args = [a for a in sys.argv[1:]]
    unittest.main(argv=[sys.argv[0], *args])
