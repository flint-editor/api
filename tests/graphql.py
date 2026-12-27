#!/usr/bin/env python3
"""GraphQL requests and the Query Builder in flint itself, headless, against the dummy server of
editor.py (its /graphql answers the introspection query with tests/schema.json and a query of
team with a team).

    FLINT=/path/to/flint python3 tests/graphql.py [-v] [Builder.test_name]
    SHOTS=dir            also writes screenshots there (PPM)
"""
import json
import shutil
import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
from editor import REPO, Harness, Server  # noqa: E402

QUERY = '''query Team($id: ID!, $first: Int, $status: InvoiceStatus) {
  team(id: $id) {
    name
    invoices(first: $first, filter: { status: $status }) {
      number
    }
  }
}
'''
ONE_LINE = ('query Team($id: ID!, $first: Int, $status: InvoiceStatus) { team(id: $id) { name '
            'invoices(first: $first, filter: { status: $status }) { number } } }')
HEAD = '### team\n# @auth bearer {{token}}\nPOST {{base}}/graphql\n'


class Builder(Harness):
    def setUp(self):
        super().setUp()
        self.team = self.api / 'team.graphql'
        self.team.write_text(HEAD)

    def run_editor(self, actions, size='1400x860', keep=False):
        """Every run starts from the same place, so that the clicks of one run can be repeated in the
        next: the request files as they were at the first run, and no state (flint remembers which
        rows of a tree were open, the extension the schemas it loaded). keep leaves both as they are."""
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

    def fields(self, before=()):
        """The request tab's view and its fields by key after the actions."""
        out = self.run_editor([*before, 'print-views'])
        view = [l for l in out if ' kind=form ' in l][-1].split(' ')[0].split('=')[1]
        out = self.run_editor([*before, f'print-form {view}'])
        return view, {l.split(' ')[1]: l for l in out if l.startswith('field ')}

    def loaded(self):
        """The actions that open the request's tab and load the schema from the server."""
        acts = self.open_tab(self.team)
        _, f = self.fields(acts)
        return [*acts, self.click(f['load']), 'wait 1200']

    @staticmethod
    def rows(out):
        """The builder's rows by tick path ('query/team/@id'), as print-view lists them."""
        return {l.split(' id=')[1].split(' ')[0].split(':', 1)[1]: l
                for l in out if l.startswith('row ') and ' id=b' in l and ':' in l.split(' id=')[1].split(' ')[0]}

    def builder(self, acts):
        return self.rows(self.run_editor([*acts, 'print-view requests']))

    def steps(self, acts, *steps):
        """The actions with the clicks of the steps after them: ('open', path) opens a row, ('tick', path)
        clicks its box, ('value', path, text) clicks the row and types its value. A run before each
        finds where the row is."""
        acts = list(acts)
        for what, path, *text in steps:
            row = self.builder(acts).get(path)
            self.assertIsNotNone(row, f'no row {path}')
            depth = int(row.split(' d=')[1].split(' ')[0])
            y = int(row.split(' y=')[1].split(' ')[0]) + 14
            chevron = 56 + 12 * depth
            if what == 'open':
                self.assertIn(' closed ', row)
                acts += [f'click {chevron} {y}', 'wait 400']
            elif what == 'tick':
                acts += [f'click {chevron + 17} {y}', 'wait 400']
            else:
                acts += [f'click {chevron + 44} {y}', 'wait 400', f'type {text[0]}', 'key Return', 'wait 400']
        return acts

    def ticked(self, acts):
        return sorted(p for p, row in self.builder(acts).items() if ' check=1 ' in row)

    # ---- the tests

    def test_the_schema_comes_from_the_endpoint_with_the_requests_auth(self):
        acts = self.open_tab(self.team)
        self.assertEqual(list(self.builder(acts)), ['load'], 'no schema yet: nothing to tick')
        self.assertEqual(Server.seen, [], 'nothing is asked of the endpoint until Load Schema')
        rows = self.builder(self.loaded())
        ask = Server.seen[-1]
        self.assertEqual((ask['path'], ask['auth'], ask['operation']), ('/graphql', 'Bearer abc', 'IntrospectionQuery'))
        self.assertIn(' label=team desc=Team', rows['query/team'])
        self.assertIn(' check=0 ', rows['query/team'])
        self.assertIn(' closed ', rows['mutation'])
        self.assertIn(' leaf ', rows['subscription'])
        self.assertIn('needs a websocket', rows['subscription'])
        cache = list((self.state / 'schemas').glob('*.json'))
        self.assertEqual(len(cache), 1, 'the schema is kept in the state folder')
        Server.seen.clear()
        rows = self.rows(self.run_editor([*self.open_tab(self.team), 'print-view requests'], keep=True))
        self.assertIn('query/team', rows, 'the schema kept is used the next time')
        self.assertEqual(Server.seen, [])

    def test_ticks_write_the_query_and_the_server_gets_exactly_that(self):
        acts = self.steps(self.loaded(),
                          ('open', 'query/team'), ('tick', 'query/team/name'),
                          ('open', 'query/team/invoices'), ('tick', 'query/team/invoices/@first'),
                          ('open', 'query/team/invoices/@filter'), ('tick', 'query/team/invoices/@filter/status'),
                          ('tick', 'query/team/invoices/number'),
                          ('value', 'query/team/@id', '7'), ('value', 'query/team/invoices/@first', '2'))
        rows = self.builder(acts)
        self.assertEqual(self.team.read_text(), HEAD + '\n' + QUERY + '\n# @variables\n{\n  "id": "7",\n  "first": 2\n}\n')
        self.assertEqual(sorted(p for p, r in rows.items() if ' check=1 ' in r),
                         ['query/team', 'query/team/@id', 'query/team/invoices', 'query/team/invoices/@filter',
                          'query/team/invoices/@filter/status', 'query/team/invoices/@first',
                          'query/team/invoices/number', 'query/team/name'])
        self.assertTrue(rows['query/team/@id'].endswith('desc=ID! = 7'))
        self.assertIn('= 2', rows['query/team/invoices/@first'])
        self.assertIn('$status has no value', rows['query/team/invoices/@filter/status'])
        self.assertIn('one operation', rows['mutation'])
        self.assertIn(' leaf ', rows['mutation'])

        _, f = self.fields(acts)
        Server.seen.clear()
        out = self.run_editor([*acts, self.click(f['send']), 'wait 1200', *self.shot('graphql.ppm'), 'print-docview response'])
        self.assertEqual(len(Server.seen), 2, 'the schema, then the query')
        got = Server.seen[-1]
        self.assertEqual(got['query'], QUERY.rstrip('\n'))
        self.assertEqual(' '.join(got['query'].split()), ONE_LINE)
        self.assertEqual(got['variables'], {'id': '7', 'first': 2})
        self.assertEqual(got['operation'], 'Team')
        self.assertEqual(got['auth'], 'Bearer abc')
        text = self.doc_text(out)
        self.assertIn('200', text)
        self.assertIn('Platform', text)
        self.assertIn('2026-0412', text)
        self.assertNotIn('Errors', text)

    def test_a_value_typed_in_the_tab_is_a_variable_of_its_type(self):
        shutil.copy(REPO / 'tests/schema.graphql', self.api / 'schema.graphql')
        self.team.write_text(HEAD.replace('# @auth', '# @schema schema.graphql\n# @auth') + '\n' + QUERY)
        acts = self.open_tab(self.team)
        _, send = self.fields(acts)
        acts += [self.click(send['sec.variables']), 'wait 300']
        _, f = self.fields(acts)
        self.assertIn(' type=select ', f['var.status'], 'an enum is picked from its values')
        self.run_editor([*acts, self.click(f['var.id']), 'type {{id}}', self.click(f['var.first']), 'type 5', 'key Tab', 'wait 500'])
        self.assertEqual(self.team.read_text().split('# @variables\n')[1], '{\n  "id": "{{id}}",\n  "first": 5\n}\n')
        # {{id}} is the environment's when it is sent
        self.run_editor([*self.open_tab(self.team), self.click(send['send']), 'wait 1000'], keep=True)
        self.assertEqual(Server.seen[-1]['variables'], {'id': '42', 'first': 5})

    def test_a_required_argument_is_ticked_with_its_field(self):
        acts = self.steps(self.loaded(), ('tick', 'query/team'))
        self.assertEqual(self.ticked(acts), ['query/team'])
        acts = self.steps(acts, ('open', 'query/team'))
        self.assertEqual(self.ticked(acts), ['query/team', 'query/team/@id'])
        self.assertIn('query Team($id: ID!) {\n  team(id: $id)\n}', self.team.read_text())

    def test_an_object_without_fields_is_not_sent(self):
        acts = self.steps(self.loaded(), ('tick', 'query/team'))
        view, f = self.fields(acts)
        Server.seen.clear()
        out = self.run_editor([*acts, self.click(f['send']), 'wait 800', 'print-toast', f'print-form {view}'])
        self.assertEqual([s for s in Server.seen if s['operation'] != 'IntrospectionQuery'], [])
        self.assertTrue(any('team' in l and 'field' in l for l in out), out)

    def test_text_written_by_hand_gives_the_ticks(self):
        shutil.copy(REPO / 'tests/schema.graphql', self.api / 'schema.graphql')
        self.team.write_text('### team\n# @schema schema.graphql\nPOST {{base}}/graphql\n\n'
                             'mutation Rename($id: ID!) {\n  renameTeam(id: $id, name: "Core") {\n    name\n  }\n}\n')
        acts = self.open_tab(self.team)
        rows = self.builder(acts)
        self.assertEqual(Server.seen, [], 'a schema file is read, not asked for')
        self.assertIn(' leaf ', rows['query'])
        self.assertIn('one operation', rows['query'])
        self.assertIn(' open ', rows['mutation/renameTeam'], 'a field of the query is shown open')
        self.assertEqual(self.ticked(acts), ['mutation/renameTeam', 'mutation/renameTeam/@id', 'mutation/renameTeam/@name',
                                             'mutation/renameTeam/name'])
        # text that does not parse leaves the builder as it was
        _, f = self.fields(acts)
        x, y = self.xy(f['query'])
        broken = [*acts, f'click {x} {y}', 'key ctrl+End', 'type  oops(', 'wait 600']
        self.assertEqual(self.ticked(broken), ['mutation/renameTeam', 'mutation/renameTeam/@id', 'mutation/renameTeam/@name',
                                               'mutation/renameTeam/name'])

        self.assertIn('oops(', self.team.read_text(), 'the text typed is in the file')

    def test_typing_in_the_query_updates_the_ticks(self):
        shutil.copy(REPO / 'tests/schema.graphql', self.api / 'schema.graphql')
        self.team.write_text('### team\n# @schema schema.graphql\nPOST {{base}}/graphql\n\nquery {\n  teams {\n    id name ')
        acts = self.open_tab(self.team)
        self.assertEqual(self.ticked(acts), [], 'the text does not parse yet')
        _, f = self.fields(acts)
        x, y = self.xy(f['query'])
        acts += [f'click {x} {y}', 'key ctrl+End', 'type } }', 'wait 600']
        self.assertEqual(self.ticked(acts), ['query/teams'])
        acts = self.steps(acts, ('open', 'query/teams'))
        self.assertEqual(self.ticked(acts), ['query/teams', 'query/teams/id', 'query/teams/name'])

    def test_the_environment_switcher_fills_a_graphql_request(self):
        (self.api / 'environments/staging.env').write_text(f'base = {self.base}\nid = 7\ntoken = xyz\n')
        self.team.write_text(HEAD + '\nquery Team($id: ID!) {\n  team(id: $id) {\n    name\n  }\n}\n\n# @variables\n{"id": "{{id}}"}\n')
        acts = self.open_tab(self.team)
        _, f = self.fields(acts)
        self.assertIn(' type=select ', f['env'])
        self.assertIn(' value=local', f['env'])
        out = self.run_editor([*acts, *self.choose(f['env'], 1), self.click(f['send']), 'wait 1000', 'print-status'])
        self.assertEqual(self.status(out), ('staging', True))
        self.assertEqual((Server.seen[-1]['auth'], Server.seen[-1]['variables']), ('Bearer xyz', {'id': '7'}))
        # without an environment its variables have no value, and it is not sent
        Server.seen.clear()
        self.run_editor([*acts, *self.choose(f['env'], 2), self.click(f['send']), 'wait 800'])
        self.assertEqual(Server.seen, [])

    def test_errors_are_shown_before_the_data(self):
        self.team.write_text(HEAD + '\nquery Team($id: ID!) {\n  team(id: $id) {\n    name\n  }\n}\n\n# @variables\n{"id": "boom"}\n')
        acts = self.open_tab(self.team)
        _, f = self.fields(acts)
        out = self.run_editor([*acts, self.click(f['send']), 'wait 1000', *self.shot('graphql-errors.ppm'), 'print-docview response'])
        text = self.doc_text(out)
        self.assertIn('noteamboom', text)
        self.assertLess(text.index('Errors'), text.index('Data'))

    def test_the_query_is_completed_from_the_schema_in_the_text_file(self):
        shutil.copy(REPO / 'tests/schema.graphql', self.api / 'schema.graphql')
        self.team.write_text('### team\n# @schema schema.graphql\nPOST {{base}}/graphql\n\nquery {\n  team(id: "7") {\n    \n  }\n}\n')
        out = self.run_editor([f'open {self.team.as_posix()}', 'wait 500', 'key ctrl+Home', *['key Down'] * 6, 'key End',
                               'type inv', 'wait-complete', 'print-complete'])
        self.assertTrue(any('invoices' in l for l in out), out)


if __name__ == '__main__':
    unittest.main()
