# api

An API client for [flint](https://flint-editor.github.io/flint). Requests are plain text files in
your project, as in Bruno: commit them, review them, edit them in a tab of fields or as text.
HTTP, GraphQL and gRPC.

![A request's tab and its response](docs/screenshot.png)

![A GraphQL request: the Query Builder, the query it wrote and the response](docs/graphql.png)

![A gRPC call that streams: its messages as they come, and Cancel](docs/grpc.png)

![A collection's settings: the auth, headers and variables its requests inherit](docs/collection.png)

## Features

- **Requests are files.** One request a file under `.flint/api/`; environments are files beside
  them. [docs/format.md](docs/format.md) describes them.
- **Collections are stored in the project.** A folder with a `collection.api` file is a
  collection of HTTP, GraphQL and gRPC requests side by side. The file has its name and
  description and what its requests inherit: headers (a gRPC call's metadata), auth and
  variables. A folder inside it may have a `folder.api` with the same. A request's own value
  wins over its folder's, the folder's over the collection's; the environment's variables win
  over both. The request's tab says what is inherited and from where ("X-Team: core · from
  collection Billing"). A collection's settings open in a tab (**Settings** on its row), where
  every change is written to its file.
- **Sidebar** (the API entry in the panel bar): collections, folders and their requests with the
  method, then the environments with the one in use checked. A click opens a request's tab or
  chooses an environment; a row's buttons send the request or open its file as text. The header
  has **New Request** (it asks for the kind: HTTP, GraphQL or gRPC) and **New Collection**; a
  row's menu has **New Request…**, **New Folder…**, **Settings**, **Rename…**, **Duplicate**,
  **Move to…** (a list of the folders) and **Delete…**, which asks first and deletes only files
  under `.flint/api/`.
- **A request's tab**: the method, the URL and **Send**, then Params, Headers, Body (JSON, text,
  form), Auth (none, bearer, basic) and Settings (name, timeout, redirects). Every change is
  written to the file at once; a file changed elsewhere (as text, by Git) shows in its tab.
- **As text**: a request file open in an editor tab has **Send**, **Open in API Client** and the
  environment above its request line. Send takes the tab's text as it is, saved or not.
- **Sending**: the extension sends the request itself. Progress shows in the status bar with
  Cancel (Send again cancels too); a timeout (30 s, or the request's own); redirects are followed
  and listed.
- **The Response view** (in the panel under the editor): the status, time and size, then **Body** (JSON
  indented and colored), **Headers**, **Raw**, **Request** (what was sent, and the same as a curl
  command) and **History** (the last 10 responses of the request, while flint runs).
- **History** in the sidebar, under the environments: every request's sends while flint runs (the
  last 50), newest first. A row opens that response in a tab of its own.
- **The request's tab**: the method, the URL, the environment and Send on one row; a strip of
  tabs chooses the part shown (Params, Headers, Body, Auth, Settings), and **More** has Open as
  Text, Show as curl and Import curl. On a flint without the `form-tabs` feature the parts are
  buttons.
- **A curl command fills the request**: paste one into the URL field of an HTTP request (or give
  it to More > Import curl) and its method, URL, headers, body and auth become the request's. A
  bearer Authorization header becomes the request's auth; options that do not change what is
  sent (`-s`, `-o`, `--compressed`) are left out; a multipart form (`-F`) is named as left out.
- **Environments and variables**: `{{name}}` in the URL or address, headers or metadata, body,
  auth, a GraphQL request's variables and a gRPC message is filled from the environment in use. A request with a variable that has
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
- **gRPC requests** (`NAME.grpc`): the address, TLS or plaintext, the method, metadata, auth and
  the message as JSON.
  - The service comes from the server (**Load Services**: server reflection, with the request's
    metadata and auth, kept per address; Send asks by itself the first time) or from a `.proto`
    file of the project (`# @proto FILE`, its imports found beside it and above). The method is
    then chosen from a list, the tab says what it takes and gives, and **Write Its Fields** writes
    the message's fields for you.
  - Unary and server-streaming calls; a stream's messages show in the Response view as they
    come, each with its time, and **Cancel** ends it with what came kept. Client and
    bidirectional streaming send every JSON message of the body in order and then close: there
    is no sending of one message at a time while the answers come.
  - The Response view has the status (`0 OK`, `5 NOT_FOUND` with its message), the messages, the
    response's metadata, the trailers, and the call as a `grpcurl` command.
- **Completion** of fields, arguments, input fields and enum values from the schema, in a
  `.graphql` request open as text.
- **Secrets** stay out of the files: an environment names them (`# @secret token`) and flint
  keeps their values in your keychain (**API: Set Secret**).

Commands (command palette): API: New Request, New Environment, Send Request, Cancel Request,
Switch Environment, Set Secret, Show Request as curl, Open Request as Text, Load GraphQL Schema,
Load gRPC Services, Refresh.

## Requirements

- flint with extension protocol 1.1: tree, form and doc views, views in the panel bar
  (`place = rail`), quick input, code lens, completion, status items, context keys,
  progress and secrets.
- macOS on Apple silicon, Linux x86-64 or Windows x64 (the targets the manifest names).

What it asks for (`[needs]`): read the documents you have open (a request open as text is sent
as its tab has it), read and write your project's files (the request and environment files),
the network (your requests), and your keychain for its own secrets.

## Not there yet

- GraphQL subscriptions, and gRPC streams where you send a message at a time.
- In a `.proto` file: options are read past; extensions, groups and editions are not supported.
  gRPC with a client certificate, and gRPC-Web.
- Completion in the query box of a GraphQL request's tab (it works in the file open as text),
  and a value box on a row of the Query Builder (a click asks for the value instead): flint's forms
  and trees do not have them yet.
- Tests and asserts on a response, and values taken from one response into the next request.
- Importing curl, Postman, Bruno or OpenAPI.
- A parameter or header cannot be switched off with a checkbox: a header line that starts with
  `#` is off, and a parameter is removed from the URL.
- History is kept in memory, not in a file.
- A request is moved with **Move to…**, not by dragging its row: flint's trees have no drag and
  drop. A folder is not moved or duplicated from the sidebar.

## Develop

```sh
go vet ./... && go test ./...          # the file format, variables and sending (a local test server)
FLINT=/path/to/flint python3 tests/editor.py   # the extension in a headless flint
FLINT=/path/to/flint python3 tests/graphql.py  # GraphQL and the Query Builder, the same way
FLINT=/path/to/flint python3 tests/grpc.py     # gRPC, against tests/grpcserver
FLINT=/path/to/flint python3 tests/stored.py   # collections: what is inherited, the sidebar's file operations
sh tests/check.sh                      # the protocol's conformance checker
```

`tests/editor.py` builds the extension, lays it out as flint installs it (`tests/layout.sh`) and
drives a headless flint against a dummy HTTP server on 127.0.0.1; `SHOTS=DIR` keeps screenshots.
`tests/graphql.py` uses the same server's `/graphql`, which answers the introspection query with
`tests/schema.json` (written from `tests/schema.graphql` by `UPDATE=1 go test`).
`tests/grpcserver` is a gRPC server in Go with every kind of call and reflection, started by the
Go tests in their own process and by `tests/grpc.py` as a program; `greeter.pb` there is
`greeter.proto` as protoc compiles it, which the .proto parser's result is compared with.

The source: `format.go` (the request file), `env.go` (environments and variables), `send.go`
(sending), `response.go` (the Response view's document), `sidebar.go`, `editor.go` and `form.go`
(the request tab), `quick.go` (the questions asked), `main.go` (the rest). GraphQL: `gql_query.go` (the query's
text to a tree and back), `gql_schema.go` (schemas from introspection and SDL), `gql_build.go` (ticks,
variables and their values), `gql_ui.go` (the builder, schema loading, completion). gRPC:
`grpc_proto.go` (a .proto file to descriptors), `grpc_call.go` (reflection and calls),
`grpc_ui.go` (the tab, the services, the response). Collections: `collection.go` (the
collection file and what a request inherits), `collection_ui.go` (new, rename, duplicate, move,
delete, and the settings tab).

## License

MIT
