package main

// The request file: one request per plain text file under .flint/api/ (docs/format.md). The kind
// of request is the file's extension: .http today; .graphql and .grpc are reserved for the
// GraphQL and gRPC clients, which will share the environments, the sidebar and the response view.

import (
	"errors"
	"path/filepath"
	"strconv"
	"strings"
)

// Request kinds, by file extension.
const (
	KindHTTP    = "http"
	KindGraphQL = "graphql"
	KindGRPC    = "grpc"
)

// kindOf is the kind of request a file name holds, "" for a file that is not a request.
func kindOf(name string) string {
	base := strings.ToLower(filepath.Base(name))
	switch filepath.Ext(base) {
	case ".http":
		return KindHTTP
	case ".grpc":
		return KindGRPC
	case ".graphql", ".gql":
		if base == "schema.graphql" || strings.HasSuffix(base, ".schema.graphql") {
			return "" // a schema beside the requests, not a request
		}
		return KindGraphQL
	}
	return ""
}

// Body types.
const (
	BodyNone = "none"
	BodyJSON = "json"
	BodyText = "text"
	BodyForm = "form"
)

// Auth types.
const (
	AuthNone   = "none"
	AuthBearer = "bearer"
	AuthBasic  = "basic"
)

var methods = []string{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS"}

// Auth is the request's "# @auth" setting.
type Auth struct {
	Type     string // AuthBearer, AuthBasic; AuthNone says "none" and "" says nothing (a collection may)
	Token    string // bearer
	User     string // basic
	Password string // basic
}

// Request is a request file's content.
type Request struct {
	Kind        string
	Name        string   // the "### name" line; "" takes the file's name
	Notes       []string // the other comment lines before the request line, as written
	Method      string
	URL         string
	Headers     string // the header block as written: "Name: value" lines, "#" lines are off
	BodyType    string // BodyNone, BodyJSON, BodyText, BodyForm
	Body        string
	Auth        Auth
	Timeout     int  // seconds; 0: the default
	NoRedirects bool // "# @redirects off": the first response is shown, not followed
	Line        int  // the request line's line in the file it was read from, from 1

	// a GraphQL request (.graphql): the body is the query, then "# @variables" and a JSON object
	Query      string
	Variables  string
	SchemaFile string // "# @schema PATH": a schema file in the project, instead of introspection

	// a gRPC request (.grpc): "GRPC host:port/package.Service/Method", URL is the address, the
	// headers are the call's metadata and the body its message as JSON (several for a stream)
	RPC       string // "package.Service/Method"
	TLS       string // "# @tls off|insecure": "" is TLSOn
	ProtoFile string // "# @proto PATH": the service's .proto file, instead of server reflection

	// what Inherit added from the request's collection and folders (not in the file)
	inherit []origin
	vars    map[string]string // their variables: the environment's win over them
	varFrom map[string]string // each one's level
}

// KV is a name and a value (a header, a query parameter, a form field).
type KV struct{ Name, Value string }

func isMethod(s string) bool {
	for _, m := range methods {
		if m == s {
			return true
		}
	}
	return false
}

// inferBody is the body type of a body without a "# @body" line.
func inferBody(body string) string {
	t := strings.TrimSpace(body)
	switch {
	case t == "":
		return BodyNone
	case t[0] == '{' || t[0] == '[':
		return BodyJSON
	}
	return BodyText
}

// ParseFile reads a request file of the kind its name says.
func ParseFile(name, text string) (*Request, error) {
	r, err := ParseRequest(text)
	if kindOf(name) == KindGRPC {
		r.Kind, r.BodyType, r.Method = KindGRPC, BodyNone, "GRPC"
		// "GRPC address/package.Service/Method": the address has no "/" (a {{variable}} may be it)
		line := strings.TrimSpace(r.URL)
		if f := strings.Fields(line); len(f) > 1 && strings.EqualFold(f[0], "GRPC") {
			line = strings.TrimSpace(line[len(f[0]):])
		} else if strings.EqualFold(line, "GRPC") {
			line = ""
		}
		for _, scheme := range []string{"grpc://", "grpcs://"} {
			line = strings.TrimPrefix(line, scheme)
		}
		r.URL, r.RPC, _ = strings.Cut(line, "/")
		if err == nil && r.URL == "" {
			err = errors.New("no address (GRPC host:port/package.Service/Method)")
		}
		return r, err
	}
	if kindOf(name) != KindGraphQL {
		return r, err
	}
	r.Kind, r.BodyType = KindGraphQL, BodyNone
	if r.Method == "" || r.Method == "GET" {
		r.Method = "POST" // a URL alone: a GraphQL request is a POST
	}
	query, vars := r.Body, ""
	lines := strings.Split(r.Body, "\n")
	for i, l := range lines {
		if t := strings.TrimSpace(l); t == "# @variables" || t == "#@variables" {
			query, vars = strings.Join(lines[:i], "\n"), strings.Join(lines[i+1:], "\n")
			break
		}
	}
	r.Query, r.Variables, r.Body = strings.TrimSpace(query), strings.TrimSpace(vars), ""
	return r, err
}

// ParseRequest reads an HTTP request file.
func ParseRequest(text string) (*Request, error) {
	r := &Request{Kind: KindHTTP}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	i, bodyType := 0, ""
	for ; i < len(lines); i++ {
		l := strings.TrimSpace(lines[i])
		switch {
		case l == "":
			continue
		case strings.HasPrefix(l, "###"):
			r.Name = strings.TrimSpace(l[3:])
			continue
		case strings.HasPrefix(l, "# @") || strings.HasPrefix(l, "#@"):
			key, val, _ := strings.Cut(strings.TrimSpace(l[strings.IndexByte(l, '@')+1:]), " ")
			val = strings.TrimSpace(val)
			switch key {
			case "auth":
				r.Auth = parseAuth(val)
			case "body":
				bodyType = val
			case "timeout":
				r.Timeout, _ = strconv.Atoi(val)
			case "redirects":
				r.NoRedirects = val == "off"
			case "schema":
				r.SchemaFile = val
			case "tls":
				r.TLS = val
			case "proto":
				r.ProtoFile = val
			default:
				r.Notes = append(r.Notes, l) // a setting this version does not know stays in the file
			}
			continue
		case strings.HasPrefix(l, "#"):
			r.Notes = append(r.Notes, l)
			continue
		}
		break
	}
	if i == len(lines) {
		return r, errors.New("no request line (METHOD URL)")
	}
	r.Line = i + 1
	first := strings.TrimSpace(lines[i])
	if m, rest, ok := strings.Cut(first, " "); ok && isMethod(strings.ToUpper(m)) {
		r.Method, r.URL = strings.ToUpper(m), strings.TrimSpace(rest)
	} else if isMethod(strings.ToUpper(first)) {
		r.Method = strings.ToUpper(first)
	} else {
		r.Method, r.URL = "GET", first
	}
	i++
	var head []string
	for ; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "" {
			i++
			break
		}
		head = append(head, strings.TrimRight(lines[i], " \t"))
	}
	r.Headers = strings.Join(head, "\n")
	if i < len(lines) {
		r.Body = strings.TrimRight(strings.Join(lines[i:], "\n"), "\n")
	}
	switch bodyType {
	case BodyNone, BodyJSON, BodyText, BodyForm:
		r.BodyType = bodyType
	default:
		r.BodyType = inferBody(r.Body)
	}
	return r, nil
}

func parseAuth(val string) Auth {
	typ, rest, _ := strings.Cut(val, " ")
	rest = strings.TrimSpace(rest)
	switch typ {
	case AuthBearer:
		return Auth{Type: AuthBearer, Token: rest}
	case AuthBasic:
		user, pass, _ := strings.Cut(rest, " ")
		return Auth{Type: AuthBasic, User: user, Password: strings.TrimSpace(pass)}
	case AuthNone:
		return Auth{Type: AuthNone} // said so: nothing is inherited
	}
	return Auth{}
}

// Format is the request as its file's text.
func (r *Request) Format() string {
	var b strings.Builder
	if r.Name != "" {
		b.WriteString("### " + oneLine(r.Name) + "\n")
	}
	for _, n := range r.Notes {
		b.WriteString(n + "\n")
	}
	switch r.Auth.Type {
	case AuthNone:
		b.WriteString("# @auth none\n")
	case AuthBearer:
		b.WriteString("# @auth bearer " + oneLine(r.Auth.Token) + "\n")
	case AuthBasic:
		b.WriteString(strings.TrimRight("# @auth basic "+firstField(r.Auth.User)+" "+oneLine(r.Auth.Password), " ") + "\n")
	}
	body := strings.TrimRight(r.Body, "\n")
	if r.Kind == KindGraphQL {
		body = strings.TrimSpace(r.Query)
		if v := strings.TrimSpace(r.Variables); v != "" {
			body = strings.TrimLeft(body+"\n\n# @variables\n"+v, "\n")
		}
		if r.SchemaFile != "" {
			b.WriteString("# @schema " + oneLine(r.SchemaFile) + "\n")
		}
	} else if r.Kind == KindGRPC {
		if r.TLS != "" && r.TLS != TLSOn {
			b.WriteString("# @tls " + firstField(r.TLS) + "\n")
		}
		if r.ProtoFile != "" {
			b.WriteString("# @proto " + oneLine(r.ProtoFile) + "\n")
		}
	} else if r.BodyType != "" && r.BodyType != inferBody(body) {
		b.WriteString("# @body " + r.BodyType + "\n")
	}
	if r.Timeout > 0 {
		b.WriteString("# @timeout " + strconv.Itoa(r.Timeout) + "\n")
	}
	if r.NoRedirects {
		b.WriteString("# @redirects off\n")
	}
	method := r.Method
	if method == "" {
		method = "GET"
		if r.Kind == KindGraphQL {
			method = "POST"
		}
	}
	if r.Kind == KindGRPC {
		method = "GRPC"
		b.WriteString(strings.TrimRight("GRPC "+strings.TrimRight(oneLine(r.URL)+"/"+strings.TrimPrefix(oneLine(r.RPC), "/"), "/"), " ") + "\n")
	} else {
		b.WriteString(strings.TrimRight(method+" "+oneLine(r.URL), " ") + "\n")
	}
	for _, l := range strings.Split(r.Headers, "\n") {
		if strings.TrimSpace(l) != "" { // an empty line would end the header block
			b.WriteString(strings.TrimRight(l, " \t\r") + "\n")
		}
	}
	if body != "" {
		b.WriteString("\n" + body + "\n")
	}
	return b.String()
}

func oneLine(s string) string {
	return strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ").Replace(s))
}

func firstField(s string) string {
	if f := strings.Fields(s); len(f) > 0 {
		return f[0]
	}
	return "-"
}

// HeaderList is the headers that are on: the block's "Name: value" lines that are not comments.
func (r *Request) HeaderList() []KV {
	var out []KV
	for _, l := range strings.Split(r.Headers, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		name, val, ok := strings.Cut(l, ":")
		if !ok || strings.TrimSpace(name) == "" {
			continue
		}
		out = append(out, KV{strings.TrimSpace(name), strings.TrimSpace(val)})
	}
	return out
}

// splitURL cuts a URL as written (variables and all) into what is before "?", the query and the
// "#fragment".
func splitURL(u string) (base, query, frag string) {
	if i := strings.IndexByte(u, '#'); i >= 0 && !strings.Contains(u[i:], "}}") {
		u, frag = u[:i], u[i:]
	}
	base, query, _ = strings.Cut(u, "?")
	return base, query, frag
}

// QueryLines is the URL's query as the Params field shows it: "name=value", one a line.
func QueryLines(u string) string {
	_, query, _ := splitURL(u)
	if query == "" {
		return ""
	}
	return strings.Join(strings.Split(query, "&"), "\n")
}

// WithQueryLines is the URL with its query replaced by the Params field's lines; empty lines and
// "#" lines are left out.
func WithQueryLines(u, lines string) string {
	base, _, frag := splitURL(u)
	var parts []string
	for _, l := range strings.Split(lines, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		parts = append(parts, l)
	}
	if len(parts) == 0 {
		return base + frag
	}
	return base + "?" + strings.Join(parts, "&") + frag
}

// countLines is how many lines of s say something (not empty, not a comment).
func countLines(s string) int {
	n := 0
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			n++
		}
	}
	return n
}

// slug is a file name for a request's name: lowercase letters, digits and dashes.
func slug(name string) string {
	var b strings.Builder
	dash := false
	for _, c := range strings.ToLower(strings.TrimSpace(name)) {
		switch {
		case c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_':
			b.WriteRune(c)
			dash = false
		case b.Len() > 0 && !dash:
			b.WriteByte('-')
			dash = true
		}
	}
	s := strings.TrimRight(b.String(), "-")
	if s == "" {
		s = "request"
	}
	if len(s) > 60 {
		s = strings.TrimRight(s[:60], "-")
	}
	return s
}
