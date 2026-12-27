#!/usr/bin/env python3
"""gRPC requests in flint itself, headless, against the test server of tests/grpcserver (Go,
started here on 127.0.0.1; it has server reflection unless a test starts one without).

    FLINT=/path/to/flint python3 tests/grpc.py [-v] [Calls.test_name]
    SHOTS=dir            also writes screenshots there (PPM)
"""
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
from editor import REPO, Harness  # noqa: E402

HELLO = ('### say hello\n# @auth bearer {{token}}\n# @tls off\nGRPC {{grpc}}/demo.v1.Greeter/SayHello\n'
         'x-trace: t-{{id}}\n\n{"name": "{{name}}", "mood": "CHEERFUL"}\n')


class Calls(Harness):
    @classmethod
    def setUpClass(cls):
        super().setUpClass()
        cls.bin = tempfile.TemporaryDirectory(prefix='flint-api-grpc-')
        cls.program = str(Path(cls.bin.name) / 'grpcserver')
        subprocess.run(['go', 'build', '-o', cls.program, './tests/grpcserver/cmd'], check=True, cwd=REPO)

    @classmethod
    def tearDownClass(cls):
        cls.bin.cleanup()
        super().tearDownClass()

    def setUp(self):
        super().setUp()
        self.servers = []
        self.addr = self.serve()
        with open(self.api / 'environments/local.env', 'a') as f:
            f.write(f'grpc = {self.addr}\n')
        (self.api / 'environments/staging.env').write_text(f'grpc = {self.addr}\nid = 7\ntoken = xyz\nname = Grace\n')
        self.hello = self.api / 'hello.grpc'
        self.hello.write_text(HELLO)

    def tearDown(self):
        for p in self.servers:
            if p.poll() is None:
                p.kill()
                p.wait()
            p.stdout.close()
            p.stdin.close()
        super().tearDown()

    def serve(self, *args):
        """Starts a test server and gives its address."""
        p = subprocess.Popen([self.program, *args], stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True)
        self.servers.append(p)
        return p.stdout.readline().split()[1]

    def calls(self, n=0):
        """The calls server n got, as its program prints them when its input closes; it stops."""
        p = self.servers[n]
        p.stdin.close()
        out = p.stdout.read()
        p.wait(timeout=10)
        return [l[len('call '):] for l in out.splitlines() if l.startswith('call ')]

    def run_editor(self, actions, size='1400x860', keep=False):
        """Every run starts from the same place, as in graphql.py: the request files as they were at
        the first run, and no state (the services a server gave are kept there)."""
        saved = self.work / 'api-at-first-run'
        if not saved.exists():
            shutil.copytree(self.api, saved)
        elif not keep:
            shutil.rmtree(self.api)
            shutil.copytree(saved, self.api)
        if not keep:
            env = (self.state / 'environments').read_text()
            shutil.rmtree(self.work / 'state/flint')
            self.state.mkdir(parents=True)
            (self.state / 'environments').write_text(env)
        return super().run_editor(actions, size)

    def rewrite(self, path, text):
        """Another text for a request file, for the runs that follow."""
        path.write_text(text)
        shutil.rmtree(self.work / 'api-at-first-run', ignore_errors=True)

    def fields(self, before=()):
        out = self.run_editor([*before, 'print-views'])
        view = [l for l in out if ' kind=form ' in l][-1].split(' ')[0].split('=')[1]
        out = self.run_editor([*before, f'print-form {view}'])
        return view, {l.split(' ')[1]: l for l in out if l.startswith('field ')}

    # ---- the tests

    def test_a_call_has_its_collections_metadata_auth_and_variables(self):
        (self.api / 'greeter').mkdir()
        (self.api / 'greeter/collection.api').write_text(
            '### Greeter\n# @auth bearer {{token}}\n\n[metadata]\nx-team: core\nx-trace: collection\n\n[variables]\nwho = Lin\nname = unused\n')
        hello = self.api / 'greeter/hello.grpc'
        hello.write_text('# @tls off\nGRPC {{grpc}}/demo.v1.Greeter/SayHello\nx-trace: own\n\n{"name": "{{who}} and {{name}}"}\n')
        out = self.run_editor(['move 300 300', 'view-item-menu flint-editor/api.requests r:greeter/hello.grpc request', 'menu-pick Send',
                               'wait 1500', 'print-docview response'])
        # the collection's variable, and the environment's over the collection's of the same name
        self.assertIn('"Hello,LinandAda"', self.doc_text(out))
        call, = self.calls()
        self.assertIn('authorization="Bearer abc"', call)   # the collection's auth
        self.assertIn('x-team="core"', call)                # its metadata
        self.assertIn('x-trace="own"', call)                # the request's own over the collection's
        self.assertNotIn('collection', call)

    def test_a_unary_call_is_made_with_the_environment_and_shown(self):
        acts = self.open_tab(self.hello)
        view, f = self.fields(acts)
        self.assertIn(' type=text ', f['rpc'], 'no services yet: the method is typed')
        self.assertIn(' value=demo.v1.Greeter/SayHello', f['rpc'])
        self.assertIn(' value=Plaintext', f['tls'])
        self.assertIn(' value=local', f['env'])
        out = self.run_editor([*acts, self.click(f['send']), 'wait 1500', *self.shot('grpc.ppm'), f'print-form {view}', 'print-docview response'])
        text = self.doc_text(out)
        for want in ('0OK', '1message', 'gRPC,unary', f'GRPC{self.addr}/demo.v1.Greeter/SayHello', '"Hello,Ada!"', '"Bearerabc"', 'Messages(1)'):
            self.assertIn(want, text)
        self.assertIn('api:trailers', text)
        f = {l.split(' ')[1]: l for l in out if l.startswith('field ')}
        self.assertIn(' type=select ', f['rpc'], 'Send asked the server for its services: the method is chosen from them')
        self.assertEqual(len(list((self.state / 'grpc').glob('*.pb'))), 1, 'and they are kept in the state folder')
        call, = self.calls()
        self.assertTrue(call.startswith('/demo.v1.Greeter/SayHello 1 '))
        self.assertIn('authorization="Bearer abc"', call)
        self.assertIn('x-trace="t-42"', call)

    def test_the_parts_of_the_response(self):
        acts = [*self.open_tab(self.hello)]
        _, f = self.fields(acts)
        acts += [self.click(f['send']), 'wait 1500']
        out = self.run_editor([*acts, 'print-docview response'])
        links = {l.split(' ')[2]: l for l in out if l.startswith('item text ') and ' link=' in l and ' link=-1 ' not in l}

        def part(word):
            l = [l for l in out if l.startswith('item text ') and l.endswith(' text=' + word)][0]
            x, y = int(l.split(' x=')[1].split(' ')[0]), int(l.split(' y=')[1].split(' ')[0])
            at = [l for l in out if l.startswith('doc scroll=')][0].split(' at=')[1].split(' ')[0].split(',')
            return f'click {int(at[0]) + x + 5} {int(at[1]) + y + 12}'
        self.assertTrue(links)
        text = self.doc_text(self.run_editor([*acts, part('Trailers'), 'wait 300', 'print-docview response']))
        self.assertIn('x-cost', text)
        text = self.doc_text(self.run_editor([*acts, part('Headers'), 'wait 300', 'print-docview response']))
        self.assertIn('x-served-by', text)
        text = self.doc_text(self.run_editor([*acts, part('Request'), 'wait 300', 'print-docview response']))
        self.assertIn('authorization:Bearer{{token}}', text.replace('abc', '{{token}}'))
        self.assertIn('grpcurl', text)
        self.assertIn('-plaintext', text)

    def test_load_services_lists_the_methods_and_writes_a_messages_fields(self):
        self.hello.write_text('# @tls off\nGRPC {{grpc}}\n')
        acts = self.open_tab(self.hello)
        view, f = self.fields(acts)
        self.assertIn(' type=text ', f['rpc'])
        acts += [self.click(f['load']), 'wait 1200']
        view, f = self.fields(acts)
        self.assertIn(' type=select ', f['rpc'])
        self.assertIn(' value=(choose a method)', f['rpc'])
        # the methods by name, after "(choose a method)": Chat, Countdown, SayHello, Sum
        acts += [*self.choose(f['rpc'], 3)]
        view, f = self.fields(acts)
        self.assertIn(' value=demo.v1.Greeter/SayHello', f['rpc'])
        self.run_editor([*acts, self.click(f['fill']), 'wait 400', *self.shot('grpc-fields.ppm')])
        self.assertEqual(self.hello.read_text(), '# @tls off\nGRPC {{grpc}}/demo.v1.Greeter/SayHello\n\n{\n  "name": "",\n'
                         '  "mood": "MOOD_UNSPECIFIED",\n  "tags": [""],\n  "labels": {},\n  "times": 0,\n  "address": {\n'
                         '    "city": "",\n    "countryCode": ""\n  },\n  "email": "",\n  "phone": ""\n}\n')
        self.assertEqual(self.calls(), [], 'reflection is not a call of the service')

    def test_a_server_stream_shows_its_messages_as_they_come_and_can_be_cancelled(self):
        self.hello.write_text('### countdown\n# @tls off\nGRPC {{grpc}}/demo.v1.Greeter/Countdown\n\n{"from": 3, "delayMs": 60}\n')
        acts = self.open_tab(self.hello)
        view, f = self.fields(acts)
        out = self.run_editor([*acts, self.click(f['send']), 'wait 1500', *self.shot('grpc-stream.ppm'), 'print-docview response'])
        text = self.doc_text(out)
        for want in ('0OK', '3messages', 'gRPC,serverstreaming', 'Messages(3)', 'Trailers(1)', '"2togo"', '"0togo"'):
            self.assertIn(want, text)
        self.assertLess(text.index('"2togo"'), text.index('"0togo"'), 'in the order they came, once it has ended')

        # a long one: its messages show while it runs, and Send (now Cancel) ends it
        self.rewrite(self.hello, '### countdown\n# @tls off\nGRPC {{grpc}}/demo.v1.Greeter/Countdown\n\n{"from": 500, "delayMs": 250}\n')
        out = self.run_editor([*acts, self.click(f['send']), 'wait 600', f'print-form {view}'])
        cancel = [l for l in out if l.startswith('field send ')][0]  # the Response view beside it made the tab narrower
        out = self.run_editor([*acts, self.click(f['send']), 'wait 1400', 'print-docview response', *self.shot('grpc-receiving.ppm'),
                               self.click(cancel), 'wait 800', 'print-docview response'])
        cut = [i for i, l in enumerate(out) if l.startswith('doc scroll=')]
        during, after = self.doc_text(out[cut[0]:cut[1]]), self.doc_text(out[cut[1]:])
        self.assertIn('Receiving…', during)
        self.assertIn('"499togo"', during)
        self.assertIn('1CANCELLED', after)
        self.assertIn('cancelledhere', after)
        self.assertIn('"499togo"', after)
        self.assertNotIn('"480togo"', after)

    def test_a_proto_file_of_the_project_names_the_service(self):
        bare = self.serve('-no-reflection')
        with open(self.api / 'environments/local.env', 'a') as f:
            f.write(f'bare = {bare}\n')
        self.hello.write_text('# @tls off\nGRPC {{bare}}/demo.v1.Greeter/SayHello\n\n{"name": "Lin"}\n')
        acts = self.open_tab(self.hello)
        view, f = self.fields(acts)
        out = self.run_editor([*acts, self.click(f['send']), 'wait 1200', f'print-form {view}', 'print-docview response'])
        self.assertIn('hasnoreflection', self.doc_text(out), 'without reflection the server cannot say what it has')
        self.assertEqual(self.calls(1), [])

        bare = self.serve('-no-reflection')
        (self.api / 'environments/local.env').write_text((self.api / 'environments/local.env').read_text().rsplit('bare = ', 1)[0] + f'bare = {bare}\n')
        (self.proj / 'protos').mkdir()
        shutil.copy(REPO / 'tests/grpcserver/greeter.proto', self.proj / 'protos/greeter.proto')
        self.rewrite(self.hello, '# @tls off\n# @proto protos/greeter.proto\nGRPC {{bare}}/demo.v1.Greeter/SayHello\n\n{"name": "Lin"}\n')
        view, f = self.fields(acts)
        self.assertIn(' type=select ', f['rpc'])
        self.assertNotIn('load', f, 'a .proto file is read, the server is not asked')
        out = self.run_editor([*acts, self.click(f['send']), 'wait 1200', 'print-docview response'])
        self.assertIn('"Hello,Lin"', self.doc_text(out))
        self.assertEqual(len(self.calls(2)), 1)

    def test_a_status_that_is_not_ok_and_a_message_that_does_not_fit(self):
        self.hello.write_text('# @tls off\nGRPC {{grpc}}/demo.v1.Greeter/SayHello\n\n{"name": "nobody"}\n')
        acts = self.open_tab(self.hello)
        view, f = self.fields(acts)
        text = self.doc_text(self.run_editor([*acts, self.click(f['send']), 'wait 1200', *self.shot('grpc-status.ppm'), 'print-docview response']))
        for want in ('5NOT_FOUND', 'thereisnonobody', 'Messages(0)', 'Trailers(1)'):
            self.assertIn(want, text)
        self.rewrite(self.hello, '# @tls off\nGRPC {{grpc}}/demo.v1.Greeter/SayHello\n\n{"nam": "x"}\n')
        text = self.doc_text(self.run_editor([*acts, self.click(f['send']), 'wait 1200', 'print-docview response']))
        self.assertIn('unknownfield"nam"', text)
        self.assertEqual(len(self.calls()), 1, 'a message that is not the method\'s is not sent')

    def test_client_streaming_sends_every_message_of_the_body(self):
        self.hello.write_text('# @tls off\nGRPC {{grpc}}/demo.v1.Greeter/Sum\n\n{"value": 2}\n{"value": 40}\n')
        acts = self.open_tab(self.hello)
        view, f = self.fields(acts)
        text = self.doc_text(self.run_editor([*acts, self.click(f['send']), 'wait 1200', 'print-docview response']))
        self.assertIn('"sum":"42"', text)
        self.assertIn('gRPC,clientstreaming', text)
        call, = self.calls()
        self.assertTrue(call.startswith('/demo.v1.Greeter/Sum 2 '), call)

    def test_the_environment_switcher_fills_a_grpc_request(self):
        acts = self.open_tab(self.hello)
        view, f = self.fields(acts)
        out = self.run_editor([*acts, *self.choose(f['env'], 1), self.click(f['send']), 'wait 1200', 'print-status', 'print-docview response'])
        self.assertEqual(self.status(out), ('staging', True))
        self.assertIn('"Hello,Grace!"', self.doc_text(out))
        # without an environment its variables have no value, and nothing is called
        self.run_editor([*acts, *self.choose(f['env'], 2), self.click(f['send']), 'wait 800'])
        call, = self.calls()
        self.assertIn('authorization="Bearer xyz"', call)
        self.assertIn('x-trace="t-7"', call)

    def test_a_request_open_as_text_is_called(self):
        out = self.run_editor([f'open {self.hello.as_posix()}', 'wait 500', 'cmd api.send', 'wait 1500', 'print-status', 'print-docview response'])
        self.assertIn('"Hello,Ada!"', self.doc_text(out))
        self.assertEqual(self.status(out), ('local', True))
        self.assertEqual(len(self.calls()), 1)


if __name__ == '__main__':
    unittest.main()
