#!/usr/bin/env python3
"""Collections: a folder with a collection.api file, what its requests inherit (a request's own
value over its folder's, the folder's over the collection's), and what the sidebar does with the
files: new, rename, duplicate, move, delete. Run as editor.py is."""
import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
from editor import Harness, Server  # noqa: E402

VIEW = 'flint-editor/api.requests'


class Collections(Harness):
    def menu(self, row, kind, item):
        """The actions that open a sidebar row's menu and take an item of it."""
        return ['move 300 300', f'view-item-menu {VIEW} {row} {kind}', f'menu-pick {item}', 'wait 400']

    @staticmethod
    def answer(text):
        return ['key ctrl+a', f'type {text}', 'wait 200', 'key Return', 'wait 600']

    @staticmethod
    def rows(out):
        return {l.split(' id=')[1].split(' ')[0]: l for l in out if l.startswith('row ') and ' d=' in l}

    # ---- what is inherited

    def test_a_request_is_sent_with_what_its_folder_and_collection_give_it(self):
        (self.api / 'users/collection.api').write_text(
            '### Users\n# @auth bearer {{token}}\n\n[headers]\nAccept: text/plain\n\n[variables]\nid = 99\npage = 5\n')
        self.get_user.write_text('### get user\nGET {{base}}/v2/users/{{id}}/{{page}}\n')
        (self.api / 'users/admin').mkdir()
        (self.api / 'users/admin/folder.api').write_text('# @auth basic ada pw\n\n[headers]\nAccept: application/xml\n\n[variables]\npage = 6\n')
        (self.api / 'users/admin/list.http').write_text('GET {{base}}/v2/admin/{{page}}\n')
        (self.api / 'users/admin/own.http').write_text('# @auth none\nGET {{base}}/v2/own/{{page}}\nAccept: application/json\n')
        out = self.run_editor([*self.menu('r:users/get-user.http', 'request', 'Send'), 'wait 600',
                               *self.menu('r:users/admin/list.http', 'request', 'Send'), 'wait 600',
                               *self.menu('r:users/admin/own.http', 'request', 'Send'), 'wait 600',
                               *self.menu('r:health.http', 'request', 'Send'), 'wait 600', 'print-view requests'])
        got = [(s['path'], s['auth'], s['accept']) for s in Server.seen]
        self.assertEqual(got, [
            # the collection's auth and header; the environment's id over the collection's, the collection's page
            ('/v2/users/42/5', 'Bearer abc', 'text/plain'),
            # the folder's auth, header and variable over the collection's
            ('/v2/admin/6', 'Basic YWRhOnB3', 'application/xml'),
            # the request's own header, and its "none", over both
            ('/v2/own/6', None, 'application/json'),
            # a request in no collection is sent as it is
            ('/health', None, got[3][2]),
        ])
        self.assertNotIn(got[3][2], ('text/plain', 'application/xml'))
        rows = self.rows(out)
        self.assertIn(' label=Users desc=auth, 1 header, 2 variables ', rows['d:users'] + ' ')

    def test_a_graphql_request_inherits_as_an_http_one_does(self):
        (self.api / 'gql').mkdir()
        (self.api / 'gql/collection.api').write_text('# @auth bearer {{token}}\n\n[headers]\nAccept: application/graphql-response+json\n\n'
                                                     '[variables]\nendpoint = {{base}}/graphql\n')
        (self.api / 'gql/ok.graphql').write_text('POST {{endpoint}}\n\nquery { __typename }\n')
        self.run_editor([*self.menu('r:gql/ok.graphql', 'request', 'Send'), 'wait 800'])
        self.assertEqual([(s['method'], s['path'], s['auth'], s['accept']) for s in Server.seen],
                         [('POST', '/graphql', 'Bearer abc', 'application/graphql-response+json')])

    def test_the_tab_says_what_is_inherited_and_a_request_can_say_none(self):
        (self.api / 'users/collection.api').write_text('### Users\n# @auth bearer {{token}}\n\n[headers]\nX-Team: core\nAccept: text/plain\n')
        self.get_user.write_text('### get user\nGET {{base}}/v2/users/{{id}}\nAccept: application/json\n')
        view, f = self.form()
        heads = [self.click(f['sec.headers']), 'wait 300']
        out = self.run_editor([*self.open_tab(), *heads, *self.shot('collection-inherited.ppm'), f'print-form {view}'])
        keys = [l.split(' ')[1] for l in out if l.startswith('field ')]
        # one line for the header that comes from the collection (Accept is the request's own), and what to do about it
        self.assertEqual([k for k in keys if k.startswith('inherited')], ['inherited6', 'inheritedhint'])
        auth = [self.click(f['sec.auth']), 'wait 300']
        out = self.run_editor([*self.open_tab(), *auth, f'print-form {view}'])
        g = {l.split(' ')[1]: l for l in out if l.startswith('field ')}
        self.assertIn(' value=inherit', g['authtype'])
        self.assertNotIn('token', g)
        # "none", the second option, is written to the file: the collection's auth is not sent
        self.run_editor([*self.open_tab(), *auth, *self.choose(g['authtype'], 1), self.click(f['send']), 'wait 800'])
        self.assertIn('# @auth none\n', self.get_user.read_text())
        self.assertEqual([(s['auth'], s['accept']) for s in Server.seen], [(None, 'application/json')])
        # and "inherit", the first, takes the line out again
        self.run_editor([*self.open_tab(), *auth, *self.choose(g['authtype'], 0)])
        self.assertNotIn('@auth', self.get_user.read_text())

    # ---- the sidebar

    def test_a_collection_a_folder_and_a_request_of_each_kind_are_made_from_the_sidebar(self):
        out = self.run_editor(['cmd api.new_collection', 'wait 300', *self.answer('Billing'),
                               *self.menu('d:billing', 'folder', 'New Folder…'), *self.answer('invoices'),
                               *self.menu('d:billing/invoices', 'folder', 'New Request…'), 'print-quick', 'key Down', 'key Return', 'wait 400',
                               *self.answer('list invoices'),
                               *self.menu('d:billing', 'folder', 'New Request…'), 'key Down', 'key Down', 'key Return', 'wait 400',
                               *self.answer('charge'),
                               *self.menu('d:billing', 'folder', 'New Request…'), 'key Return', 'wait 400', *self.answer('get bill'),
                               'print-view requests', *self.shot('collection-sidebar.ppm')])
        self.assertEqual((self.api / 'billing/collection.api').read_text(), '### Billing\n')
        self.assertIn('title=New Request in folder billing/invoices ', [l for l in out if l.startswith('quick ')][0])
        files = sorted(p.relative_to(self.api).as_posix() for p in (self.api / 'billing').rglob('*') if p.is_file())
        self.assertEqual(files, ['billing/charge.grpc', 'billing/collection.api', 'billing/get-bill.http', 'billing/invoices/list-invoices.graphql'])
        self.assertTrue((self.api / 'billing/invoices/list-invoices.graphql').read_text().startswith('### list invoices\nPOST '))
        rows = self.rows(out)
        self.assertIn(' label=Billing ', rows['d:billing'])
        self.assertIn(' d=1 ', rows['d:billing/invoices'])
        self.assertIn(' label=list invoices desc=GQL ', rows['r:billing/invoices/list-invoices.graphql'])
        self.assertIn(' label=charge desc=gRPC ', rows['r:billing/charge.grpc'])
        self.assertIn(' label=get bill desc=GET ', rows['r:billing/get-bill.http'])

    def test_rename_duplicate_and_move(self):
        (self.api / 'users/collection.api').write_text('### Users\n')
        out = self.run_editor([*self.menu('r:users/get-user.http', 'request', 'Rename…'), 'print-quick', *self.answer('fetch user'),
                               *self.menu('r:users/fetch-user.http', 'request', 'Duplicate'), 'wait 400',
                               *self.menu('r:users/create-user.http', 'request', 'Move to…'), 'print-palette', 'key Return', 'wait 600',
                               *self.menu('d:users', 'folder', 'Rename…'), *self.answer('People'),
                               'print-view requests'])
        self.assertIn(' field=get user', [l for l in out if l.startswith('quick ')][0] + ' ')
        files = sorted(p.relative_to(self.api).as_posix() for p in self.api.rglob('*') if p.is_file() and 'environments' not in p.parts)
        self.assertEqual(files, ['create-user.http', 'health.http', 'people/collection.api', 'people/fetch-user-copy.http', 'people/fetch-user.http'])
        self.assertTrue((self.api / 'people/fetch-user.http').read_text().startswith('### fetch user\n# @auth bearer {{token}}\nGET '))
        self.assertTrue((self.api / 'people/fetch-user-copy.http').read_text().startswith('### fetch user copy\n# @auth bearer {{token}}\nGET '))
        self.assertEqual((self.api / 'people/collection.api').read_text(), '### People\n')
        rows = self.rows(out)
        self.assertIn(' label=People ', rows['d:people'])
        self.assertIn(' d=0 ', rows['r:create-user.http'])
        self.assertNotIn('d:users', rows)

    def test_delete_asks_first_and_stays_inside_the_folder(self):
        outside = self.proj / 'keep.http'
        outside.write_text('GET http://example.invalid/\n')
        ask = self.menu('r:users/get-user.http', 'request', 'Delete…')
        out = self.run_editor([*ask, 'print-quick', 'print-palette', 'key Return', 'wait 500'])
        self.assertIn('title=Delete get user (users/get-user.http)? ', [l for l in out if l.startswith('quick ')][0])
        self.assertTrue(self.get_user.exists(), 'the first answer keeps it')
        out = self.run_editor([*ask, 'key Down', 'key Return', 'wait 500', 'print-view requests'])
        self.assertFalse(self.get_user.exists())
        self.assertNotIn('r:users/get-user.http', self.rows(out))
        # a folder goes with what is in it
        out = self.run_editor([*self.menu('d:users', 'folder', 'Delete…'), 'print-quick', 'key Down', 'key Return', 'wait 500', 'print-view requests'])
        self.assertIn('title=Delete collection users and its 1 request? ', [l for l in out if l.startswith('quick ')][0])
        self.assertFalse((self.api / 'users').exists())
        self.assertEqual(sorted(self.rows(out)), ['e-none', 'e:local', 'e:staging', 'envs', 'r:health.http'])
        # a row that names something outside .flint/api/, or the environments, deletes nothing
        for row in ('r:../../keep.http', 'd:..', 'd:environments', 'r:environments/local.env', 'd:.'):
            self.run_editor([*self.menu(row, 'request', 'Delete…'), 'key Down', 'key Return', 'wait 400'])
        self.assertTrue(outside.exists())
        self.assertTrue((self.api / 'environments/local.env').exists())
        self.assertTrue((self.api / 'health.http').exists())

    def test_a_collections_settings_open_in_a_tab_and_are_saved_to_its_file(self):
        (self.api / 'users/collection.api').write_text('### Users\n')
        acts = self.menu('d:users', 'folder', 'Settings')
        out = self.run_editor([*acts, 'print-views'])
        tab = [l for l in out if ' kind=form ' in l][-1]
        self.assertIn(' title=Users settings ', tab)
        view = tab.split(' ')[0].split('=')[1]
        out = self.run_editor([*acts, f'print-form {view}'])
        f = {l.split(' ')[1]: l for l in out if l.startswith('field ')}
        self.assertEqual(list(f), ['name', 'text', 'info', 'description', 'authtype', 'authhint', 'headers', 'variables', 'order'])
        self.assertIn(' value=Users', f['name'])
        out = self.run_editor([*acts, self.click(f['headers']), 'type X-Team: core', 'wait 300',
                               self.click(f['variables']), 'type page = 5', 'wait 300',
                               *self.choose(f['authtype'], 2), f'print-form {view}', *self.shot('collection-settings.ppm'),
                               'print-view requests'])
        self.assertEqual((self.api / 'users/collection.api').read_text(),
                         '### Users\n# @auth bearer \n\n[headers]\nX-Team: core\n\n[variables]\npage = 5\n')
        g = {l.split(' ')[1]: l for l in out if l.startswith('field ')}
        self.assertIn('token', g, 'a bearer auth has a token to fill')
        self.assertIn(' desc=auth, 1 header, 1 variable ', self.rows(out)['d:users'] + ' ')
        # a folder below has a file of its own, written with its first change
        (self.api / 'users/admin').mkdir()
        acts = self.menu('d:users/admin', 'folder', 'Settings')
        out = self.run_editor([*acts, 'print-views'])
        view = [l for l in out if ' kind=form ' in l][-1].split(' ')[0].split('=')[1]
        out = self.run_editor([*acts, f'print-form {view}'])
        f = {l.split(' ')[1]: l for l in out if l.startswith('field ')}
        self.assertFalse((self.api / 'users/admin/folder.api').exists())
        self.run_editor([*acts, self.click(f['headers']), 'type X-Folder: yes', 'wait 300'])
        self.assertEqual((self.api / 'users/admin/folder.api').read_text(), '[headers]\nX-Folder: yes\n')


if __name__ == '__main__':
    unittest.main()
