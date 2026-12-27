# api

An API client for [flint](https://flint-editor.github.io/flint). Requests are plain text files in
your project, as in Bruno: commit them, review them, edit them in a tab of fields or as text.
HTTP and GraphQL today; gRPC is planned in this same extension.

![A request's tab and its response](docs/screenshot.png)

![A GraphQL request: the Query Builder, the query it wrote and the response](docs/graphql.png)

## Features

- **Requests are files.** One request a file under `.flint/api/`; folders are collections;
  environments are files beside them. [docs/format.md](docs/format.md) describes them.
- **Sidebar** (the API entry in the panel bar): collections and their requests with the method,
  then the environments with the one in use checked. A click opens a request's tab or chooses an
  environment; a row's buttons send the request or open its file as text.
- **A request's tab**: the method, the URL and **Send**, then Params, Headers, Body (JSON, text,
  form), Auth (none, bearer, basic) and Settings (name, timeout, redirects). Every change is
  written to the file at once; a file changed elsewhere (as text, by Git) shows in its tab.
- **As text**: a request file open in an editor tab has **Send**, **Open in API Client** and the
  environment above its request line. Send takes the tab's text as it is, saved or not.
- **Sending**: the extension sends the request itself. Progress shows in the status bar with
  Cancel (Send again cancels too); a timeout (30 s, or the request's own); redirects are followed
  and listed.
- **The Response view** (beside the editor): the status, time and size, then **Body** (JSON
  indented and colored), **Headers**, **Raw**, **Request** (what was sent, and the same as a curl
  command) and **History** (the last 10 responses of the request, while flint runs).
- **Environments and variables**: `{{name}}` in the URL, headers, body, auth and a GraphQL
  request's variables is filled from the environment in use. A request with a variable that has
  no value says so and is not sent.
- **The environment switcher** is the same for every kind of request: a dropdown in the request's
  tab, an item in the status bar while a request's tab or file is in front (a click asks which),
  the sidebar's rows, the line above a request open as text, and **API: Switch Environment**. The
  choice is the project's, kept in flint's state folder (not in a project file) across restarts,
  and takes effect at once: the values shown, the warnings and the next Send.
- **GraphQL requests** (`NAME.graphql`): the endpoint, headers, auth and variables of any
  request, with the query and a JSON block of its variables. **Load Schema** asks the endpoint
  for its schema (the introspection query, with the request's headers and auth) and keeps it per
  endpoint; `# @schema FILE` reads one from a `.graphql` or `.json` file of the project instead.
  The response shows `errors` first, then `data`.
- **The Query Builder** is the first group of the sidebar while a GraphQL request's tab is in
  front: Query, Mutation and Subscription, each field opening into its arguments and sub-fields.
  - A tick writes the field into the query, with its parents; unticking takes it out, with the
    variables only it used.
  - A ticked argument is a variable of the operation with the argument's type (`$id: ID!`). A
    click on its row asks for the value (an enum's values and true/false are picked from a
    list); the tab's **Variables** part has a box for every variable too. The value is written
    to the variables as its type has it (`2` for an Int, `"7"` for an ID), `{{name}}` is filled
    from the environment, and a variable without a value is left out.
  - An input object opens into its fields, each ticked one a variable of its own:
    `filter: { status: $status }`.
  - A required argument is ticked with its field; two arguments of one name get `$id` and
    `$id2`; an object field with nothing chosen under it is marked and the request is not sent.
  - The query written by hand ticks the builder as you type; while the text does not parse the
    ticks stay as they were. What the builder does not write (aliases, literals, directives,
    fragments) is left as you wrote it.
  - A request has one operation: with a field of Query ticked, Mutation is not offered.
    Subscriptions are listed but need a websocket, which this version does not have.
- **Completion** of fields, arguments, input fields and enum values from the schema, in a
  `.graphql` request open as text.
- **Secrets** stay out of the files: an environment names them (`# @secret token`) and flint
  keeps their values in your keychain (**API: Set Secret**).

Commands (command palette): API: New Request, New Environment, Send Request, Cancel Request,
Switch Environment, Set Secret, Show Request as curl, Open Request as Text, Load GraphQL Schema,
Refresh.

## Requirements

- flint with extension protocol 1.1: tree, form and doc views, views in the panel bar
  (`place = rail`), quick input, code lens, completion, status items, context keys,
  progress and secrets.
- macOS on Apple silicon, Linux x86-64 or Windows x64 (the targets the manifest names).

What it asks for (`[needs]`): read the documents you have open (a request open as text is sent
as its tab has it), read and write your project's files (the request and environment files),
the network (your requests), and your keychain for its own secrets.

## Not there yet

- gRPC requests (`.grpc` files are reserved for them), and GraphQL subscriptions.
- Completion in the query box of a GraphQL request's tab (it works in the file open as text),
  and a value box on a row of the Query Builder (a click asks for the value instead): flint's forms
  and trees do not have them yet.
- Tests and asserts on a response, and values taken from one response into the next request.
- Importing curl, Postman, Bruno or OpenAPI.
- A parameter or header cannot be switched off with a checkbox: a header line that starts with
  `#` is off, and a parameter is removed from the URL.
- History is kept in memory, not in a file.

## Develop

```sh
go vet ./... && go test ./...          # the file format, variables and sending (a local test server)
FLINT=/path/to/flint python3 tests/editor.py   # the extension in a headless flint
FLINT=/path/to/flint python3 tests/graphql.py  # GraphQL and the Query Builder, the same way
sh tests/check.sh                      # the protocol's conformance checker
```

`tests/editor.py` builds the extension, lays it out as flint installs it (`tests/layout.sh`) and
drives a headless flint against a dummy HTTP server on 127.0.0.1; `SHOTS=DIR` keeps screenshots.
`tests/graphql.py` uses the same server's `/graphql`, which answers the introspection query with
`tests/schema.json` (written from `tests/schema.graphql` by `UPDATE=1 go test`).

The source: `format.go` (the request file), `env.go` (environments and variables), `send.go`
(sending), `response.go` (the Response view's document), `sidebar.go`, `editor.go` and `form.go`
(the request tab), `quick.go` (the questions asked), `main.go` (the rest). GraphQL: `gql_query.go` (the query's
text to a tree and back), `gql_schema.go` (schemas from introspection and SDL), `gql_build.go` (ticks,
variables and their values), `gql_ui.go` (the builder, schema loading, completion).

## License

MIT
