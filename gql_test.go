package main

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func testSchema(t *testing.T) *Schema {
	t.Helper()
	text, err := os.ReadFile("tests/schema.graphql")
	if err != nil {
		t.Fatal(err)
	}
	s, err := ParseSDL(string(text))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// flat is a query on one line, as the examples write it.
func flat(s string) string { return strings.Join(strings.Fields(s), " ") }

func tick(t *testing.T, doc *Document, s *Schema, paths ...string) {
	t.Helper()
	for _, id := range paths {
		p, ok := parseTickPath(id)
		if !ok {
			t.Fatalf("bad path %s", id)
		}
		if err := Tick(doc, s, p); err != nil {
			t.Fatalf("tick %s: %v", id, err)
		}
	}
}

func untick(doc *Document, vars *VarsJSON, paths ...string) {
	for _, id := range paths {
		p, _ := parseTickPath(id)
		Untick(doc, p)
		Prune(doc, vars)
	}
}

func ticked(doc *Document, id string) bool {
	p, _ := parseTickPath(id)
	return Ticked(doc, p)
}

const teamQuery = "query Team($id: ID!, $first: Int, $status: InvoiceStatus) { team(id: $id) { name invoices(first: $first, filter: { status: $status }) { number } } }"

var teamTicks = []string{"query/team/@id", "query/team/name", "query/team/invoices/@first", "query/team/invoices/@filter/status", "query/team/invoices/number"}

func TestTicksWriteTheQueryAndItsVariables(t *testing.T) {
	s := testSchema(t)
	doc := &Document{}
	tick(t, doc, s, teamTicks...)
	if got := flat(doc.String()); got != teamQuery {
		t.Fatalf("query:\n%s\nwant:\n%s", got, teamQuery)
	}
	// the value boxes: a string for an ID, a number for an Int, nothing for an empty box
	vars, _ := ParseVars("")
	for _, v := range [][2]string{{"id", "7"}, {"first", "2"}, {"status", ""}} {
		if raw := TypedValue(v[1], parseTypeRef(varDef(doc, v[0]).Type), s); raw != nil {
			vars.Set(v[0], raw)
		} else {
			vars.Delete(v[0])
		}
	}
	if got := string(vars.compact()); got != `{"id":"7","first":2}` {
		t.Fatalf("variables: %s", got)
	}
	if got := vars.String(); got != "{\n  \"id\": \"7\",\n  \"first\": 2\n}" {
		t.Fatalf("variables as text: %q", got)
	}
	if p := Problems(doc, s); len(p) != 0 {
		t.Fatalf("problems: %v", p)
	}
}

func TestTextGivesTheTicks(t *testing.T) {
	doc, err := ParseQuery(teamQuery)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range append([]string{"query/team", "query/team/invoices", "query/team/invoices/@filter"}, teamTicks...) {
		if !ticked(doc, id) {
			t.Fatalf("%s is not ticked", id)
		}
	}
	for _, id := range []string{"query/teams", "query/team/owner", "query/team/id", "query/team/invoices/@filter/range", "query/team/invoices/@filter/range/from",
		"mutation/renameTeam", "query/team/invoices/total"} {
		if ticked(doc, id) {
			t.Fatalf("%s is ticked", id)
		}
	}
	// what the builder would not write itself is ticked too, and printing keeps it
	hand := `query Q($n: Int = 3) @live { t: team(id: "7") @include(if: true) { ...TeamBits invoices(first: $n, filter: {status: OPEN, tags: ["a", "b"]}) { number } } } fragment TeamBits on Team { name }`
	doc, err = ParseQuery(hand)
	if err != nil {
		t.Fatal(err)
	}
	if !ticked(doc, "query/team/@id") || !ticked(doc, "query/team/invoices/@filter/status") || ticked(doc, "query/team/name") {
		t.Fatal("ticks of a query written by hand")
	}
	want := `query Q($n: Int = 3) @live { t: team(id: "7") @include(if: true) { ...TeamBits invoices(first: $n, filter: { status: OPEN, tags: ["a", "b"] }) { number } } } fragment TeamBits on Team { name }`
	if got := flat(doc.String()); got != want {
		t.Fatalf("printed:\n%s\nwant:\n%s", got, want)
	}
	again, err := ParseQuery(doc.String())
	if err != nil || flat(again.String()) != want {
		t.Fatalf("printed text does not parse to itself: %v", err)
	}
	// a tick on top of it leaves the rest as written
	tick(t, doc, testSchema(t), "query/team/invoices/total")
	if got := flat(doc.String()); !strings.Contains(got, `{ number total }`) || !strings.Contains(got, `t: team(id: "7") @include(if: true)`) {
		t.Fatalf("after a tick: %s", got)
	}
}

func TestInputObjectsNestAndEmptyOnesGo(t *testing.T) {
	s := testSchema(t)
	doc := &Document{}
	vars, _ := ParseVars(`{"id": "7", "from": "2026-01-01", "status": "OPEN", "other": 1}`)
	tick(t, doc, s, "query/team/invoices/@filter/status", "query/team/invoices/@filter/range/from", "query/team/invoices/@filter/tags", "query/team/invoices/id")
	want := "query Team($id: ID!, $status: InvoiceStatus, $from: String, $tags: [String!]) { team(id: $id) { invoices(filter: { status: $status, range: { from: $from }, tags: $tags }) { id } } }"
	if got := flat(doc.String()); got != want {
		t.Fatalf("nested:\n%s\nwant:\n%s", got, want)
	}
	// a list's value is JSON as written; text that is not JSON stays a string
	if got := string(TypedValue(`["a", "b"]`, parseTypeRef("[String!]"), s)); got != `["a", "b"]` {
		t.Fatalf("list value: %s", got)
	}
	if got := string(TypedValue(`{{tags}}`, parseTypeRef("[String!]"), s)); got != `"{{tags}}"` {
		t.Fatalf("list from the environment: %s", got)
	}
	untick(doc, vars, "query/team/invoices/@filter/range/from")
	if got := flat(doc.String()); !strings.Contains(got, "filter: { status: $status, tags: $tags }") || strings.Contains(got, "$from") {
		t.Fatalf("range should be gone with its last field: %s", got)
	}
	if _, ok := vars.Get("from"); ok {
		t.Fatal("the variable's value stayed")
	}
	untick(doc, vars, "query/team/invoices/@filter/status", "query/team/invoices/@filter/tags")
	if got := flat(doc.String()); got != "query Team($id: ID!) { team(id: $id) { invoices { id } } }" {
		t.Fatalf("the empty filter should be gone: %s", got)
	}
	// a key the query never used is not the builder's to remove
	if got := string(vars.compact()); got != `{"id":"7","other":1}` {
		t.Fatalf("variables: %s", got)
	}
	// the whole input object as one variable, then one of its fields instead
	tick(t, doc, s, "query/team/invoices/@filter")
	if got := flat(doc.String()); !strings.Contains(got, "$filter: InvoiceFilter") || !strings.Contains(got, "invoices(filter: $filter)") {
		t.Fatalf("whole object: %s", got)
	}
	tick(t, doc, s, "query/team/invoices/@filter/overdue")
	Prune(doc, vars)
	if got := flat(doc.String()); got != "query Team($id: ID!, $overdue: Boolean) { team(id: $id) { invoices(filter: { overdue: $overdue }) { id } } }" {
		t.Fatalf("object in place of the variable: %s", got)
	}
}

func TestRequiredArgumentsAndNameClashes(t *testing.T) {
	s := testSchema(t)
	doc := &Document{}
	// a field brings the arguments it cannot be asked without; one with a default is left alone
	tick(t, doc, s, "query/team/member/name", "query/teams/name")
	want := "query Team($id: ID!, $id2: ID!) { team(id: $id) { member(id: $id2) { name } } teams { name } }"
	if got := flat(doc.String()); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
	tick(t, doc, s, "query/teams/@first")
	if got := flat(doc.String()); !strings.Contains(got, "$first: Int)") || !strings.Contains(got, "teams(first: $first)") {
		t.Fatalf("optional argument: %s", got)
	}
	vars, _ := ParseVars(`{"id": "7", "id2": "9"}`)
	untick(doc, vars, "query/team/member")
	if got := flat(doc.String()); strings.Contains(got, "id2") || !strings.Contains(got, "team(id: $id)") {
		t.Fatalf("after unticking member: %s", got)
	}
	if got := string(vars.compact()); got != `{"id":"7"}` {
		t.Fatalf("variables: %s", got)
	}
	// unticking the last field leaves no operation, and no variables of it
	untick(doc, vars, "query/team", "query/teams")
	if doc.Op != nil || doc.String() != "" || len(vars.keys) != 0 {
		t.Fatalf("left: %q %s", doc.String(), vars.compact())
	}
	mdoc := &Document{}
	tick(t, mdoc, s, "mutation/renameTeam/name")
	if got := flat(mdoc.String()); got != "mutation RenameTeam($id: ID!, $name: String!) { renameTeam(id: $id, name: $name) { name } }" {
		t.Fatalf("mutation: %s", got)
	}
}

func TestOneOperationAndObjectsWithoutFields(t *testing.T) {
	s := testSchema(t)
	doc := &Document{}
	tick(t, doc, s, "query/team/invoices")
	before := doc.String()
	p, _ := parseTickPath("mutation/renameTeam")
	if err := Tick(doc, s, p); err != errOneOperation || doc.String() != before {
		t.Fatalf("a mutation in a query: %v\n%s", err, doc.String())
	}
	// an object field with nothing under it is written without braces, flagged, and not sent
	if got := flat(before); got != "query Team($id: ID!) { team(id: $id) { invoices } }" {
		t.Fatalf("got: %s", got)
	}
	probs := Problems(doc, s)
	if len(probs) != 1 || !probs[0].Blocks || !strings.HasPrefix(probs[0].Text, "team.invoices is a Invoice: tick at least one of its fields") {
		t.Fatalf("problems: %+v", probs)
	}
	again, err := ParseQuery(before)
	if err != nil || !ticked(again, "query/team/invoices") {
		t.Fatalf("the flagged query does not read back: %v", err)
	}
	sub, _ := ParseQuery("subscription { invoicePaid { id } }")
	if p := Problems(sub, s); len(p) != 1 || !p[0].Blocks {
		t.Fatalf("a subscription: %+v", p)
	}
	unknown, _ := ParseQuery("{ team(id: 1) { nope } }")
	if p := Problems(unknown, s); len(p) != 1 || p[0].Blocks || p[0].Text != "Team has no field nope." {
		t.Fatalf("an unknown field: %+v", p)
	}
}

func TestTextThatDoesNotParseKeepsTheBuildersState(t *testing.T) {
	a := &app{}
	tb := &tab{req: &Request{Kind: KindGraphQL, Query: teamQuery}}
	a.parseQuery(tb)
	if tb.queryErr != "" || !ticked(tb.doc, "query/team/name") {
		t.Fatalf("parse: %q", tb.queryErr)
	}
	for _, bad := range []string{"query Team($id: ID!) { team(id: $id) { name ", "query { team(id: ) }", "query { team(id: \"x) }", "{ a b }}"} {
		tb.req.Query = bad
		a.parseQuery(tb)
		if tb.queryErr == "" {
			t.Fatalf("%q parsed", bad)
		}
		if !ticked(tb.doc, "query/team/invoices/number") || flat(tb.doc.String()) != teamQuery {
			t.Fatalf("the builder lost its state on %q", bad)
		}
	}
	tb.req.Query = "{ teams { id } }"
	a.parseQuery(tb)
	if tb.queryErr != "" || !ticked(tb.doc, "query/teams/id") || ticked(tb.doc, "query/team") {
		t.Fatal("the builder did not follow text that parses again")
	}
}

func TestGraphQLFileAndBody(t *testing.T) {
	text := "### team\n# @auth bearer {{token}}\n# @schema tests/schema.graphql\nPOST {{base}}/graphql\nX-One: 1\n\nquery Team($id: ID!, $first: Int) {\n  team(id: $id) {\n    name\n  }\n}\n\n# @variables\n{\n  \"id\": \"7\",\n  \"first\": \"{{n}}\"\n}\n"
	r, err := ParseFile("team.graphql", text)
	if err != nil {
		t.Fatal(err)
	}
	if r.Kind != KindGraphQL || r.Method != "POST" || r.SchemaFile != "tests/schema.graphql" || !strings.HasPrefix(r.Query, "query Team(") ||
		!strings.HasSuffix(r.Query, "}") || r.Variables != "{\n  \"id\": \"7\",\n  \"first\": \"{{n}}\"\n}" {
		t.Fatalf("parsed: %+v", r)
	}
	if got := r.Format(); got != text {
		t.Fatalf("format:\n%s\nwant:\n%s", got, text)
	}
	if kindOf("a/schema.graphql") != "" || kindOf("a/billing.schema.graphql") != "" || kindOf("a/x.gql") != KindGraphQL {
		t.Fatal("kinds")
	}
	bare, _ := ParseFile("x.graphql", "{{base}}/graphql\n\n{ teams { id } }\n")
	if bare.Method != "POST" || bare.Query != "{ teams { id } }" || bare.Variables != "" {
		t.Fatalf("a bare URL: %+v", bare)
	}
	// {{n}} is filled, then takes the type the query declares for $first
	p, miss, err := Prepare(r, func(n string) (string, bool) {
		v, ok := map[string]string{"base": "http://h", "token": "t", "n": "2"}[n]
		return v, ok
	})
	if err != nil || len(miss) != 0 {
		t.Fatalf("prepare: %v %v", miss, err)
	}
	var body struct {
		Query         string          `json:"query"`
		Variables     json.RawMessage `json:"variables"`
		OperationName string          `json:"operationName"`
	}
	if err := json.Unmarshal(p.Body, &body); err != nil {
		t.Fatal(err)
	}
	if p.Method != "POST" || p.URL != "http://h/graphql" || body.Query != r.Query || string(body.Variables) != `{"id":"7","first":2}` || body.OperationName != "Team" {
		t.Fatalf("body: %s", p.Body)
	}
	var ctype, auth string
	for _, h := range p.Headers {
		switch h.Name {
		case "Content-Type":
			ctype = h.Value
		case "Authorization":
			auth = h.Value
		}
	}
	if ctype != "application/json" || auth != "Bearer t" {
		t.Fatalf("headers: %v", p.Headers)
	}
	r.Variables = "{ nope"
	if _, _, err := Prepare(r, func(string) (string, bool) { return "x", true }); err == nil {
		t.Fatal("variables that are not JSON were sent")
	}
	r.Variables, r.Query = "", "query {"
	if _, _, err := Prepare(r, func(string) (string, bool) { return "x", true }); err == nil || !strings.Contains(err.Error(), "does not parse") {
		t.Fatalf("a query that does not parse: %v", err)
	}
}

func TestSchemaFromSDLAndIntrospection(t *testing.T) {
	s := testSchema(t)
	f := s.Root("query").Field("team")
	if f.Type.String() != "Team" || f.Args[0].Type.String() != "ID!" || !f.Args[0].Required() || f.Description != "A team by its id." {
		t.Fatalf("team: %+v", f)
	}
	if first := s.Root("query").Field("teams").Args[0]; first.Required() || *first.DefaultValue != "10" || s.Root("query").Field("teams").Type.String() != "[Team!]!" {
		t.Fatalf("teams: %+v", first)
	}
	if e := s.Type("InvoiceStatus"); e.Kind != "ENUM" || len(e.EnumValues) != 3 || s.Type("InvoiceFilter").InputField("tags").Type.String() != "[String!]" {
		t.Fatal("enum and input types")
	}
	if !s.Type("Invoice").Field("amount").IsDeprecated || s.Root("mutation") == nil || s.Root("subscription").Name != "Subscription" {
		t.Fatal("deprecation and roots")
	}
	// the same schema as an introspection result: what the dummy server answers with
	out, err := json.MarshalIndent(map[string]any{"data": map[string]any{"__schema": s}}, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	out = append(out, '\n')
	if os.Getenv("UPDATE") != "" {
		os.WriteFile("tests/schema.json", out, 0o644)
	}
	file, err := os.ReadFile("tests/schema.json")
	if err != nil || !bytes.Equal(file, out) {
		t.Fatalf("tests/schema.json is not tests/schema.graphql as introspection: run UPDATE=1 go test (%v)", err)
	}
	j, err := ParseSchema(file)
	if err != nil {
		t.Fatal(err)
	}
	if got := j.Root("query").Field("team").Args[0].Type.String(); got != "ID!" || j.Type("Team").Field("invoices").Arg("filter").Type.Base() != "InvoiceFilter" || typeCount(j) != typeCount(s) {
		t.Fatalf("from JSON: %s", got)
	}
	if _, err := ParseSchema([]byte(`{"errors": [{"message": "introspection is off"}]}`)); err == nil || !strings.Contains(err.Error(), "introspection is off") {
		t.Fatalf("an error answer: %v", err)
	}
	if _, err := ParseQuery(introspectionQuery); err != nil {
		t.Fatalf("the introspection query: %v", err)
	}
}

func TestCompletionInTheQuery(t *testing.T) {
	s := testSchema(t)
	labels := func(prefix string) string {
		var out []string
		for _, c := range completeAt(s, prefix) {
			out = append(out, c.Label)
		}
		return strings.Join(out, ",")
	}
	for prefix, want := range map[string]string{
		"query Q($id: ID!) { ":                                "team,teams",
		"{ team(id: $id) { ":                                  "id,name,invoices,owner,member",
		"{ team(":                                             "id",
		"{ team(id: 1) { invoices(first: 2, ":                 "first,filter",
		"{ team(id: 1) { invoices(filter: { ":                 "status,range,tags,overdue",
		"{ team(id: 1) { invoices(filter: { status: ":         "OPEN,PAID,VOID",
		"{ team(id: 1) { invoices(filter: { range: { ":        "from,to",
		"{ team(id: 1) { invoices(filter: { overdue: ":        "true,false",
		"{ team(id: 1) { invoices(filter: {status: OPEN}) { ": "id,number,total,status,paid,amount",
		"{ team(id: 1) { owner { id } ":                       "id,name,invoices,owner,member",
		"mutation { ":                                         "renameTeam",
		"mutation M { renameTeam(id: 1, name: \"x\") { ":      "id,name,invoices,owner,member",
		"{ t: team(id: 1) { ":                                 "id,name,invoices,owner,member",
		"":                                                    "",
		"{ team(id: 1) { name } } ":                           "",
	} {
		if got := labels(prefix); got != want {
			t.Errorf("after %q: %s, want %s", prefix, got, want)
		}
	}
}

func TestGraphQLResponseShowsErrorsFirst(t *testing.T) {
	r := &Response{Status: "200 OK", Code: 200, Proto: "HTTP/1.1", Method: "POST", URL: "http://h/graphql",
		Body: []byte(`{"errors":[{"message":"no such team","path":["team"],"locations":[{"line":2,"column":3}]}],"data":{"team":null}}`)}
	doc := render(&exchange{name: "team", kind: KindGraphQL, resp: r}, "body", nil)
	e, d := strings.Index(doc, "### Errors (1)"), strings.Index(doc, "### Data")
	if e < 0 || d < e || !strings.Contains(doc, "1. **no such team** at `team` (line 2, column 3 of the query)") || !strings.Contains(doc, "\"team\": null") {
		t.Fatalf("document:\n%s", doc)
	}
	r.Body = []byte(`{"data":{"team":{"name":"Platform"}}}`)
	doc = render(&exchange{name: "team", kind: KindGraphQL, resp: r}, "body", nil)
	if strings.Contains(doc, "Errors") || !strings.Contains(doc, "### Data\n\n```json\n{\n  \"team\": {\n    \"name\": \"Platform\"") {
		t.Fatalf("document:\n%s", doc)
	}
}
