# The files

Everything the API client knows is plain text in your project, under `.flint/api/`:

```
.flint/api/
  health.http                 a request in no collection
  users/                      a collection: a folder at the top with a collection.api file
    collection.api            its name, and what its requests inherit
    get-user.http
    team.graphql              a GraphQL request
    hello.grpc                a gRPC request
    admin/                    a folder of the collection
      folder.api              what the requests in this folder inherit (optional)
      list-admins.http
  environments/
    local.env                 an environment
    staging.env
```

Commit them with the code they call. The kind of a request is its file's extension: `.http` is an
HTTP request, `.graphql` (or `.gql`) a GraphQL request, `.grpc` a gRPC request. A collection or a
folder holds the three kinds side by side. A request directly under `.flint/api/`, or in a folder
that has no `collection.api`, is sent as its own file says.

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
| `# @auth none` \| `bearer TOKEN` \| `basic USER PASSWORD` | adds an `Authorization` header, unless the request has one. Without the line the request has the auth of its folder or collection, if they say one; `none` says there is none whatever they say |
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

## A collection: `collection.api`, and a folder's `folder.api`

A folder directly under `.flint/api/` with a `collection.api` file is a collection. A folder
inside a collection may have a `folder.api` file of the same form. The file says the name and
what every request below it has without saying so itself:

```
### Billing
# The billing service. Ask the platform team for a token.
# @auth bearer {{token}}

[headers]
Accept: application/json
X-Team: core
# X-Debug: 1

[variables]
base = https://billing.example.com
invoices = {{base}}/v1/invoices
```

| Line | Means |
| --- | --- |
| `### NAME` | the collection's (or folder's) name in the sidebar; without it, the folder's name |
| `# text` | the description |
| `# @auth none` \| `bearer TOKEN` \| `basic USER PASSWORD` | the auth of the requests below. Without the line nothing is said here |
| `[headers]`, then `Name: value` lines | headers of the requests below; for a gRPC request they are its metadata (`[metadata]` is the same block). A line that starts with `#` is off |
| `[variables]`, then `name = value` lines | variables of the requests below, used as `{{name}}`. A value may use other variables |

Every part is optional, and so is the file: without it a folder is only a folder.

**Which value is used.** For a header (by its name, whatever its case) and for the auth:

1. the request's own, then
2. its folder's `folder.api` (the nearest folder first, where folders are nested), then
3. its collection's `collection.api`.

A header that the request has switched off (`# Accept: …`) is not inherited either, and a request
with `# @auth none` has no auth. For a variable the environment in use comes first, then the
folder's, then the collection's: an environment says where a collection's requests go today, the
collection what they share. Secrets belong to environments: name one in a collection's auth or
variables (`{{token}}`), do not write its value there.

The request's tab shows what comes from above and from where: under Headers a line a header
(`X-Team: core · from collection Billing`), under Auth `Authorization · bearer {{token}} · from
collection Billing`, and beside a variable's value `(from folder invoices)`.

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
use gives `name`, or else by the value its folder or its collection gives it (see above). A
request that uses a name without a value is not sent, and its tab says which.

Two names are built in: `{{$timestamp}}` (the time in Unix seconds) and `{{$uuid}}` (a random
UUID), new for every send.

## Secrets

A token or a password does not belong in a file you commit. Declare its name in the environment
(`# @secret token`), set its value with **API: Set Secret** (it is typed masked), and use it as
`{{token}}`. flint keeps the value in the system keychain (the macOS login keychain, the Windows
Credential Manager, the Linux Secret Service), per project and environment, and the extension
reads it only to send a request. What the Response view shows of the request (**Request**, and
**API: Show Request as curl**) has the secret's `{{name}}` in place of its value.
