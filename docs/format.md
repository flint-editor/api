# The files

Everything the API client knows is plain text in your project, under `.flint/api/`:

```
.flint/api/
  health.http                 a request
  users/                      a folder is a collection
    get-user.http
    create-user.http
    team.graphql              a GraphQL request
    hello.grpc                a gRPC request
  environments/
    local.env                 an environment
    staging.env
```

Commit them with the code they call. The kind of a request is its file's extension: `.http` is an
HTTP request, `.graphql` (or `.gql`) a GraphQL request, `.grpc` a gRPC request.

## A request: `NAME.http`

One request a file.

```http
### get user
# Any other comment line is kept as it is.
# @auth bearer {{token}}
# @timeout 10
GET {{base}}/v2/users/{{id}}?expand=team
Accept: application/json
# X-Debug: 1
```

| Part | Meaning |
| --- | --- |
| `### NAME` | the request's name in the sidebar and on its tab; without it, the file's name |
| `# @auth none` \| `bearer TOKEN` \| `basic USER PASSWORD` | adds an `Authorization` header, unless the request has one |
| `# @body none` \| `json` \| `text` \| `form` | the body's type; left out, a body that starts with `{` or `[` is `json` and any other is `text` |
| `# @timeout SECONDS` | how long the whole exchange may take; 30 without it |
| `# @redirects off` | a redirect is shown as the response, not followed (up to 10 are followed otherwise) |
| `METHOD URL` | the request line: `GET`, `POST`, `PUT`, `PATCH`, `DELETE`, `HEAD` or `OPTIONS`; a URL alone is a `GET` |
| `Name: value` | a header, one a line, right under the request line; a line that starts with `#` is off |
| an empty line, then the rest | the body |

A `json` body is sent as `application/json` and a `text` body as `text/plain`, unless a
`Content-Type` header says otherwise. A `form` body is `name=value` lines, sent as
`application/x-www-form-urlencoded`:

```http
# @body form
POST {{base}}/login

user = ada
remember = yes
```

## A GraphQL request: `NAME.graphql`

The same file with a query for its body. The method is POST; the name, comments, settings
(`# @auth`, `# @timeout`, …) and headers are those of any request.

```graphql
### team
# @auth bearer {{token}}
POST {{base}}/graphql

query Team($id: ID!, $first: Int) {
  team(id: $id) {
    name
    invoices(first: $first) {
      number
    }
  }
}

# @variables
{
  "id": "{{team}}",
  "first": 2
}
```

After the blank line comes the query, as GraphQL writes it (its own `#` comments included). A
line `# @variables` ends it: what follows is the JSON object of the operation's variables. A
request without variables has neither.

It is sent as `{"query": …, "variables": …, "operationName": …}` with `Content-Type:
application/json`; `operationName` is the operation's name when it has one. `{{name}}` is filled
in the URL, headers, auth and variables, not in the query's text. A variable's value that came
from `{{name}}` is sent as the variable's type has it: `"first": "{{count}}"` with `count = 5` is
sent as `5` for an `Int`.

`# @schema PATH` names a schema file for the Query Builder and completion, relative to the
project or to the request's folder: GraphQL SDL (`.graphql`) or the JSON of an introspection
answer. Without it the schema is the one **Load Schema** got from the endpoint, kept in flint's
state folder (not in the project) per endpoint. A file named `schema.graphql` or
`NAME.schema.graphql` is a schema, not a request.

## A gRPC request: `NAME.grpc`

```
### say hello
# @auth bearer {{token}}
# @tls off
# @proto protos/greeter.proto
GRPC {{grpc}}/demo.v1.Greeter/SayHello
x-trace: {{$uuid}}

{
  "name": "{{name}}",
  "mood": "CHEERFUL"
}
```

The request line is `GRPC ADDRESS/PACKAGE.SERVICE/METHOD`: the address is `host:port` (or a
`{{variable}}` that is one), then the method as gRPC names it. The lines after it are the call's
metadata (`name: value`; a bearer or basic `# @auth` is its `authorization`), and after a blank
line comes the message as JSON, in protobuf's JSON form (`countryCode` or `country_code`, enum
values by name, 64-bit numbers as strings or numbers). For a method that takes a stream, write
the messages one after another; they are sent in order. No message is an empty one.

| Setting | Meaning |
|---|---|
| `# @tls off` | plaintext. Without the line the connection is TLS with the certificate checked; `# @tls insecure` is TLS with any certificate |
| `# @proto PATH` | the `.proto` file that has the service, relative to the project or to the request's folder. Its imports are looked for beside it and in the folders above it, up to the project. Without the line the server is asked (server reflection) |
| `# @timeout N` | seconds. Without it a call has 30 seconds, and a call whose answer is a stream has no limit |

`{{name}}` is filled in the address, the method, the metadata, the auth and the message.

## An environment: `environments/NAME.env`

```ini
# the local server
base = http://localhost:8080
id = 42

# a secret has its name here and its value in your keychain
# @secret token
```

`name = value` lines; `#` starts a comment. One environment is in use at a time (the sidebar, or
**API: Switch Environment**); which one is your own choice and is not written to the project.

## Variables

`{{name}}` in a request's URL, headers, body or auth is replaced by the value the environment in
use gives `name`. A request that uses a name without a value is not sent, and its tab says which.

Two names are built in: `{{$timestamp}}` (the time in Unix seconds) and `{{$uuid}}` (a random
UUID), new for every send.

## Secrets

A token or a password does not belong in a file you commit. Declare its name in the environment
(`# @secret token`), set its value with **API: Set Secret** (it is typed masked), and use it as
`{{token}}`. flint keeps the value in the system keychain (the macOS login keychain, the Windows
Credential Manager, the Linux Secret Service), per project and environment, and the extension
reads it only to send a request. What the Response view shows of the request (**Request**, and
**API: Show Request as curl**) has the secret's `{{name}}` in place of its value.
