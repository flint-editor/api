package main

import (
	"path/filepath"
	"strings"
	"testing"
)

const billingFile = `### Billing
# The billing service.
# Ask the platform team for a token.
# @auth bearer {{token}}

[headers]
Accept: application/json
X-Team: core
# X-Debug: 1

[variables]
base = https://billing.example.com
page = 20
`

func testLevels() map[string]*level {
	return map[string]*level{
		"billing": {dir: "billing", d: ParseDefaults(billingFile)},
		"billing/invoices": {dir: "billing/invoices", d: ParseDefaults("### Invoices\n# @auth basic ada {{password}}\n\n" +
			"[headers]\nX-Team: invoices\nX-Folder: yes\n\n[variables]\npage = 50\n")},
		"billing/open": {dir: "billing/open", d: ParseDefaults("# @auth none\n")},
	}
}

func TestCollectionFileRoundTrip(t *testing.T) {
	d := ParseDefaults(billingFile)
	if d.Name != "Billing" || d.Description != "The billing service.\nAsk the platform team for a token." ||
		d.Auth != (Auth{Type: AuthBearer, Token: "{{token}}"}) ||
		d.Headers != "Accept: application/json\nX-Team: core\n# X-Debug: 1" || d.Variables != "base = https://billing.example.com\npage = 20" {
		t.Errorf("parsed %+v", d)
	}
	if got := d.Format(); got != billingFile {
		t.Errorf("written:\n%s", got)
	}
	if vars := d.Vars(); len(vars) != 2 || vars[1] != (Var{Name: "page", Value: "20"}) {
		t.Errorf("variables %+v", vars)
	}
	if got := (&Defaults{}).Format(); got != "" {
		t.Errorf("an empty file: %q", got)
	}
	if got := ParseDefaults("# @auth none\n# @later x\n").Format(); got != "# @later x\n# @auth none\n" {
		t.Errorf("none and an unknown setting: %q", got)
	}
}

func TestARequestInheritsFromItsFolderThenItsCollection(t *testing.T) {
	levels := testLevels()
	parse := func(text string) *Request {
		r, err := ParseFile("x.http", text)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	show := func(r *Request) string {
		var out []string
		for _, h := range r.HeaderList() {
			out = append(out, h.Name+"="+h.Value)
		}
		return strings.Join(out, " ") + " | " + authText(r.Auth)
	}
	from := func(r *Request) string {
		var out []string
		for _, o := range r.inherit {
			out = append(out, o.What+" from "+o.From)
		}
		return strings.Join(out, "; ")
	}

	// in the collection: its headers and auth, the request's own header over the collection's
	r := Inherit(parse("GET {{base}}/v1\nx-team: mine\nX-Own: 1\n"), chain(levels, "billing/list.http"))
	if got := show(r); got != "Accept=application/json x-team=mine X-Own=1 | bearer {{token}}" {
		t.Errorf("in the collection: %s", got)
	}
	if got := from(r); got != "Accept from collection Billing; Authorization from collection Billing" {
		t.Errorf("origins: %s", got)
	}
	if r.vars["base"] != "https://billing.example.com" || r.vars["page"] != "20" || r.varFrom["page"] != "collection Billing" {
		t.Errorf("variables %v %v", r.vars, r.varFrom)
	}

	// in a folder: the folder's value over the collection's, for a header, the auth and a variable
	r = Inherit(parse("GET {{base}}/v1\n"), chain(levels, "billing/invoices/list.http"))
	if got := show(r); got != "X-Team=invoices X-Folder=yes Accept=application/json | basic ada" {
		t.Errorf("in the folder: %s", got)
	}
	if got := from(r); got != "X-Team from folder Invoices; X-Folder from folder Invoices; Authorization from folder Invoices; Accept from collection Billing" {
		t.Errorf("origins: %s", got)
	}
	if r.vars["page"] != "50" || r.varFrom["page"] != "folder Invoices" || r.vars["base"] != "https://billing.example.com" {
		t.Errorf("variables %v %v", r.vars, r.varFrom)
	}

	// the request's own auth, and "none" said by the request or by a folder, stop the inheriting
	if got := show(Inherit(parse("# @auth bearer own\nGET /\n"), chain(levels, "billing/invoices/x.http"))); !strings.HasSuffix(got, "| bearer own") {
		t.Errorf("the request's own auth: %s", got)
	}
	if got := show(Inherit(parse("# @auth none\nGET /\n"), chain(levels, "billing/x.http"))); !strings.HasSuffix(got, "| none") {
		t.Errorf("none in the request: %s", got)
	}
	if got := show(Inherit(parse("GET /\n"), chain(levels, "billing/open/x.http"))); !strings.HasSuffix(got, "| none") {
		t.Errorf("none in the folder: %s", got)
	}

	// a header switched off in the request is not inherited
	if got := show(Inherit(parse("GET /\n# Accept: text/plain\n"), chain(levels, "billing/x.http"))); got != "X-Team=core | bearer {{token}}" {
		t.Errorf("a header switched off: %s", got)
	}

	// outside any collection nothing is inherited, and the request is as it was
	plain := parse("GET {{base}}/v1\nX-Own: 1\n")
	if r := Inherit(plain, chain(levels, "health.http")); show(r) != "X-Own=1 | " || len(r.inherit) != 0 || len(r.vars) != 0 {
		t.Errorf("no collection: %s", show(r))
	}
	if plain.Headers != "X-Own: 1" {
		t.Error("Inherit changed the request it was given")
	}
}

func TestTheEnvironmentWinsOverACollectionsVariables(t *testing.T) {
	a := &app{levels: testLevels(), root: "/p/.flint/api"}
	r := a.effective("/p/.flint/api/billing/invoices/list.http", &Request{Kind: KindHTTP, Method: "GET", URL: "{{base}}/v1?page={{page}}&id={{id}}"})
	env := ParseEnv("local", "base = http://127.0.0.1:8080\n")
	a.envs, a.active = []*Env{env}, "local"
	// the URL's id, and the password of the folder's auth, have no value anywhere
	if miss := a.unresolved(r); strings.Join(miss, ",") != "id,password" {
		t.Errorf("without a value: %v", miss)
	}
	if _, missing, _ := Prepare(r, a.lookup(r, env, nil, false)); strings.Join(missing, ",") != "id,password" {
		t.Errorf("missing %v", missing)
	}
	got, _ := Substitute("{{base}} {{page}}", a.lookup(r, env, nil, false))
	if got != "http://127.0.0.1:8080 50" {
		t.Errorf("the environment's base, the folder's page: %s", got)
	}
	// a collection's variable may be made of the environment's
	r.vars["endpoint"] = "{{base}}/graphql?n={{page}}"
	if got, miss := Substitute("{{endpoint}}", a.lookup(r, env, nil, false)); got != "http://127.0.0.1:8080/graphql?n=50" || len(miss) != 0 {
		t.Errorf("a variable made of others: %s %v", got, miss)
	}
	r.URL = "{{endpoint}}/{{id}}"
	if miss := a.unresolved(r); strings.Join(miss, ",") != "id,password" {
		t.Errorf("without a value: %v", miss)
	}
	r.vars["loop"] = "{{loop}}"
	if _, miss := Substitute("{{loop}}", a.lookup(r, env, nil, false)); len(miss) != 1 {
		t.Errorf("a variable made of itself: %v", miss)
	}
	got, _ = Substitute("{{base}}", a.lookup(r, nil, nil, false))
	if got != "https://billing.example.com" {
		t.Errorf("no environment: the collection's base: %s", got)
	}
}

func TestInheritanceIsTheSameForEveryKind(t *testing.T) {
	levels := testLevels()
	for name, text := range map[string]string{
		"q.graphql": "POST {{base}}/graphql\n\nquery { ok }\n",
		"c.grpc":    "# @tls off\nGRPC {{grpc}}/demo.v1.Greeter/SayHello\n\n{}\n",
	} {
		r, err := ParseFile(name, text)
		if err != nil {
			t.Fatal(err)
		}
		e := Inherit(r, chain(levels, "billing/"+name))
		p, _, _ := Prepare(e, func(n string) (string, bool) {
			if v, ok := e.vars[n]; ok {
				return v, true
			}
			return "x", true
		})
		var heads []string
		for _, h := range p.Headers {
			heads = append(heads, h.Name+": "+h.Value)
		}
		got := strings.Join(heads, ", ")
		if !strings.Contains(got, "X-Team: core") || !strings.Contains(got, "Authorization: Bearer x") {
			t.Errorf("%s is sent with %s", name, got)
		}
	}
}

func TestNothingOutsideTheFolderIsNamed(t *testing.T) {
	a := &app{root: filepath.FromSlash("/p/.flint/api")}
	for rel, want := range map[string]string{
		"billing/x.http": "/p/.flint/api/billing/x.http", "billing": "/p/.flint/api/billing",
		"": "", ".": "", "..": "", "../x": "", "billing/../../x": "", "environments": "", "environments/local.env": "", "/": "",
	} {
		if got := a.abs(rel); got != filepath.FromSlash(want) {
			t.Errorf("abs(%q) = %q, want %q", rel, got, want)
		}
	}
}
