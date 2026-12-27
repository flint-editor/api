package main

import (
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const sample = `### get user
# kept as written
# @auth bearer {{token}}
# @timeout 5
GET {{base}}/v2/users/{{id}}?expand=team&fields=id,name
Accept: application/json
# X-Off: 1
X-Trace: {{$uuid}}
`

func TestParseAndFormatRoundTrip(t *testing.T) {
	r, err := ParseRequest(sample)
	if err != nil {
		t.Fatal(err)
	}
	if r.Name != "get user" || r.Method != "GET" || r.URL != "{{base}}/v2/users/{{id}}?expand=team&fields=id,name" {
		t.Fatalf("request line: %+v", r)
	}
	if r.Auth != (Auth{Type: AuthBearer, Token: "{{token}}"}) || r.Timeout != 5 || r.Line != 5 {
		t.Fatalf("settings: %+v", r)
	}
	if h := r.HeaderList(); len(h) != 2 || h[0] != (KV{"Accept", "application/json"}) || h[1].Name != "X-Trace" {
		t.Fatalf("headers: %v", h)
	}
	if r.BodyType != BodyNone || r.Body != "" {
		t.Fatalf("body: %q %q", r.BodyType, r.Body)
	}
	if got := r.Format(); got != sample {
		t.Fatalf("format:\n%s\nwant:\n%s", got, sample)
	}
}

func TestBodyTypes(t *testing.T) {
	r, _ := ParseRequest("POST http://x/\nA: b\n\n{\"a\": 1}\n")
	if r.BodyType != BodyJSON || r.Body != `{"a": 1}` {
		t.Fatalf("json: %q %q", r.BodyType, r.Body)
	}
	r, _ = ParseRequest("# @body form\nPOST http://x/\n\na=1\nb=two words\n")
	if r.BodyType != BodyForm {
		t.Fatalf("form: %q", r.BodyType)
	}
	p, miss, err := Prepare(r, func(string) (string, bool) { return "", false })
	if err != nil || len(miss) != 0 || string(p.Body) != "a=1&b=two+words" {
		t.Fatalf("form body: %q %v %v", p.Body, miss, err)
	}
	// the body type is written only when the body does not say it itself
	if got := r.Format(); !strings.HasPrefix(got, "# @body form\nPOST http://x/\n\na=1") {
		t.Fatalf("format: %q", got)
	}
	r, _ = ParseRequest("POST http://x/\n\n{\"a\": 1}\n")
	if strings.Contains(r.Format(), "@body") {
		t.Fatalf("an inferred body type was written: %q", r.Format())
	}
	if _, err := ParseRequest("### only a name\n# a note\n"); err == nil {
		t.Fatal("a file without a request line parsed")
	}
	r, _ = ParseRequest("http://x/y\n")
	if r.Method != "GET" || r.URL != "http://x/y" {
		t.Fatalf("a bare URL: %+v", r)
	}
}

func TestQueryLines(t *testing.T) {
	u := "{{base}}/users?expand=team&fields=id,name"
	if got := QueryLines(u); got != "expand=team\nfields=id,name" {
		t.Fatalf("lines: %q", got)
	}
	if got := WithQueryLines(u, "a=1\n\n# off=1\nb={{x}}\n"); got != "{{base}}/users?a=1&b={{x}}" {
		t.Fatalf("with: %q", got)
	}
	if got := WithQueryLines(u, ""); got != "{{base}}/users" {
		t.Fatalf("emptied: %q", got)
	}
}

func TestEnvAndSubstitute(t *testing.T) {
	e := ParseEnv("local", "# note\nbase = http://localhost:8080\nid=42\n# @secret token other\nbad name = 1\n")
	if len(e.Vars) != 4 || e.Vars[0] != (Var{Name: "base", Value: "http://localhost:8080"}) || !e.Vars[2].Secret || e.Vars[2].Name != "token" {
		t.Fatalf("vars: %+v", e.Vars)
	}
	look := func(n string) (string, bool) {
		v, ok := e.Var(n)
		return v.Value, ok && !v.Secret
	}
	out, miss := Substitute("{{base}}/u/{{ id }}?t={{token}}&z={{zip}}&t2={{token}}", look)
	if out != "http://localhost:8080/u/42?t={{token}}&z={{zip}}&t2={{token}}" || strings.Join(miss, ",") != "token,zip" {
		t.Fatalf("substitute: %q %v", out, miss)
	}
	if got := strings.Join(Refs("{{a}} {{b}} {{a}} {{$uuid}} {not} {{}}"), ","); got != "a,b,$uuid" {
		t.Fatalf("refs: %q", got)
	}
	if v, ok := dynamic("$uuid"); !ok || len(v) != 36 {
		t.Fatalf("uuid: %q", v)
	}
	k := secretKey("/p", "local", "token")
	if len(k) > 64 || k != secretKey("/p", "local", "token") || k == secretKey("/p", "staging", "token") {
		t.Fatalf("secret key: %q", k)
	}
	var none *Env
	if _, ok := none.Var("x"); ok {
		t.Fatal("a variable without an environment")
	}
}

func TestPrepareFlagsMissingAndBadURLs(t *testing.T) {
	r, _ := ParseRequest(sample)
	_, miss, err := Prepare(r, func(n string) (string, bool) {
		if n == "base" {
			return "http://h", true
		}
		return dynamic(n)
	})
	if err != nil || strings.Join(miss, ",") != "id,token" {
		t.Fatalf("missing: %v %v", miss, err)
	}
	r, _ = ParseRequest("GET ftp://x/\n")
	if _, _, err := Prepare(r, dynamic); err == nil {
		t.Fatal("an ftp URL was prepared")
	}
	r, _ = ParseRequest("# @auth basic ada {{pw}}\nGET http://x/a b\n")
	p, _, err := Prepare(r, func(string) (string, bool) { return "s3", true })
	if err != nil || p.URL != "http://x/a%20b" {
		t.Fatalf("url: %v %v", p, err)
	}
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte("ada:s3"))
	if len(p.Headers) != 1 || p.Headers[0] != (KV{"Authorization", want}) {
		t.Fatalf("basic: %v", p.Headers)
	}
	if c := p.Curl(); !strings.Contains(c, "curl -L 'http://x/a%20b'") || !strings.Contains(c, "-H 'Authorization: Basic ") {
		t.Fatalf("curl: %s", c)
	}
}

func server() *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/echo", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Auth", r.Header.Get("Authorization"))
		w.Header().Set("X-Type", r.Header.Get("Content-Type"))
		w.WriteHeader(201)
		io.WriteString(w, `{"method":"`+r.Method+`","q":"`+r.URL.RawQuery+`","body":`+strconvQuote(string(body))+`}`)
	})
	mux.HandleFunc("/hop", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/echo?from=hop", http.StatusFound) })
	mux.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	})
	return httptest.NewServer(mux)
}

func strconvQuote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(s) + `"`
}

func prepared(t *testing.T, text string, vars map[string]string) *Prepared {
	t.Helper()
	r, err := ParseRequest(text)
	if err != nil {
		t.Fatal(err)
	}
	p, miss, err := Prepare(r, func(n string) (string, bool) { v, ok := vars[n]; return v, ok })
	if err != nil || len(miss) > 0 {
		t.Fatalf("prepare: %v %v", miss, err)
	}
	return p
}

func TestSendSubstitutesAndReadsTheResponse(t *testing.T) {
	s := server()
	defer s.Close()
	p := prepared(t, "# @auth bearer {{token}}\nPOST {{base}}/echo?id={{id}}\nX-One: 1\n\n{\"name\": \"{{name}}\"}\n",
		map[string]string{"base": s.URL, "id": "42", "token": "t0p", "name": "Ada"})
	resp, err := Do(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Code != 201 || resp.Status != "201 Created" || resp.Header.Get("X-Auth") != "Bearer t0p" || resp.Header.Get("X-Type") != "application/json" {
		t.Fatalf("response: %+v", resp)
	}
	if got := string(resp.Body); got != `{"method":"POST","q":"id=42","body":"{\"name\": \"Ada\"}"}` {
		t.Fatalf("body: %s", got)
	}
	x := &exchange{name: "echo", shown: p, resp: resp}
	doc := render(x, "body", []*exchange{x})
	for _, want := range []string{"## echo", "**201 Created** · ", "```json\n{\n  \"method\": \"POST\",", "[Headers (", "**Body**"} {
		if !strings.Contains(doc, want) {
			t.Fatalf("the document lacks %q:\n%s", want, doc)
		}
	}
	if h := render(x, "headers", nil); !strings.Contains(h, "| X-Auth | Bearer t0p |") || !strings.Contains(h, "[Body](api:body)") {
		t.Fatalf("headers part:\n%s", h)
	}
	if raw := render(x, "raw", nil); !strings.Contains(raw, "HTTP/1.1 201 Created\n") || !strings.Contains(raw, `{"method":"POST"`) {
		t.Fatalf("raw part:\n%s", raw)
	}
}

func TestRedirectsAreRecordedOrLeft(t *testing.T) {
	s := server()
	defer s.Close()
	resp, err := Do(context.Background(), prepared(t, "GET {{base}}/hop\n", map[string]string{"base": s.URL}))
	if err != nil {
		t.Fatal(err)
	}
	if resp.Code != 201 || len(resp.Hops) != 1 || resp.Hops[0].Code != 302 || resp.Hops[0].Location != s.URL+"/echo?from=hop" || resp.URL != s.URL+"/echo?from=hop" {
		t.Fatalf("followed: %+v", resp)
	}
	if doc := render(&exchange{name: "hop", resp: resp}, "body", nil); !strings.Contains(doc, "Redirects followed: 1") || !strings.Contains(doc, "`302` `"+s.URL+"/hop` → `") {
		t.Fatalf("the redirect is not shown:\n%s", doc)
	}
	resp, err = Do(context.Background(), prepared(t, "# @redirects off\nGET {{base}}/hop\n", map[string]string{"base": s.URL}))
	if err != nil || resp.Code != 302 || len(resp.Hops) != 0 {
		t.Fatalf("not followed: %+v %v", resp, err)
	}
}

func TestTimeoutAndCancel(t *testing.T) {
	s := server()
	defer s.Close()
	p := prepared(t, "GET {{base}}/slow\n", map[string]string{"base": s.URL})
	p.Timeout = 150 * time.Millisecond
	if _, err := Do(context.Background(), p); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("timeout: %v", err)
	}
	p.Timeout = 10 * time.Second
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	if _, err := Do(ctx, p); err == nil || err.Error() != "cancelled" || time.Since(start) > 3*time.Second {
		t.Fatalf("cancel: %v after %s", err, time.Since(start))
	}
}

func TestSlugAndFence(t *testing.T) {
	if got := slug("  Get User / v2! "); got != "get-user-v2" {
		t.Fatalf("slug: %q", got)
	}
	if got := fence("text", "a\n```\nb"); !strings.HasPrefix(got, "````text\n") || !strings.HasSuffix(got, "\n````\n") {
		t.Fatalf("fence: %q", got)
	}
}
