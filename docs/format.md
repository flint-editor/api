# The files

Everything the API client knows is plain text in your project, under `.flint/api/`:

```
.flint/api/
  health.http                 a request
  users/                      a folder is a collection
    get-user.http
    create-user.http
  environments/
    local.env                 an environment
    staging.env
```

Commit them with the code they call. The kind of a request is its file's extension: `.http` is an
HTTP request. `.graphql` and `.grpc` are reserved for GraphQL and gRPC requests.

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
