package main

// GraphQL in the interface: the schema of a request's endpoint (introspected and kept in the state
// folder, or read from a schema file), the Query Builder (a group of the sidebar's tree with a
// checkbox on every field, argument and input field of the schema, for the request tab on
// screen), the Query and Variables parts of a request's tab, the response's data and errors, and
// completion in a request file open as text.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/flint-editor/extension-protocol/go/flintext"
)

const noValue = "(no value)"

// parseQuery reads the tab's query text: the builder's document follows it while it parses, and
// keeps its last state while it does not.
func (a *app) parseQuery(t *tab) {
	if t.req.Kind != KindGraphQL {
		return
	}
	doc, err := ParseQuery(t.req.Query)
	if err != nil {
		t.queryErr = err.Error()
		if t.doc == nil {
			t.doc = &Document{}
		}
		return
	}
	t.doc, t.queryErr = doc, ""
}

// ---- the schema

func typeCount(s *Schema) int {
	n := 0
	for _, t := range s.Types {
		if !strings.HasPrefix(t.Name, "__") {
			n++
		}
	}
	return n
}

// schemaCache is the file an endpoint's introspection result is kept in.
func schemaCache(url string) string {
	dir := os.Getenv("FLINT_STATE")
	if dir == "" {
		return ""
	}
	h := sha256.Sum256([]byte(url))
	return filepath.Join(dir, "schemas", hex.EncodeToString(h[:12])+".json")
}

// knownSchema is a request's schema without asking the network: its schema file, or what was
// introspected from its endpoint before; info says which, or why there is none.
func (a *app) knownSchema(path string, r *Request) (s *Schema, info string) {
	if r.SchemaFile != "" {
		file := r.SchemaFile
		if !filepath.IsAbs(file) {
			file = filepath.Join(a.project, filepath.FromSlash(file))
			if _, err := os.Stat(file); err != nil {
				file = filepath.Join(filepath.Dir(path), filepath.FromSlash(r.SchemaFile))
			}
		}
		text, err := os.ReadFile(file)
		if err != nil {
			return nil, "No schema: " + r.SchemaFile + " cannot be read"
		}
		s, err := ParseSchema(text)
		if err != nil {
			return nil, "No schema: " + r.SchemaFile + ": " + err.Error()
		}
		return s, fmt.Sprintf("Schema: %d types, from %s", typeCount(s), r.SchemaFile)
	}
	url, miss := Substitute(strings.TrimSpace(r.URL), a.lookup(a.effective(path, r), a.env(), nil, false))
	if len(miss) > 0 {
		return nil, "No schema: the URL has no value for " + braces(miss)
	}
	if e := a.schemas[url]; e != nil {
		return e.schema, e.info
	}
	file := schemaCache(url)
	text, err := os.ReadFile(file)
	if err != nil {
		return nil, "No schema yet: Load Schema asks the endpoint for it"
	}
	s, err = ParseSchema(text)
	if err != nil {
		return nil, "No schema yet: Load Schema asks the endpoint for it"
	}
	at := time.Now()
	if st, err := os.Stat(file); err == nil {
		at = st.ModTime()
	}
	e := &schemaEntry{schema: s, info: fmt.Sprintf("Schema: %d types, introspected %s", typeCount(s), at.Format("2 Jan 15:04"))}
	a.schemas[url] = e
	return e.schema, e.info
}

type schemaEntry struct {
	schema *Schema
	info   string
}

// schemaOf is the schema to check a request against: its tab's, else what is known.
func (a *app) schemaOf(path string, r *Request) *Schema {
	var s *Schema
	a.tabsOf(path, func(t *tab) { s = t.schema })
	if s == nil {
		s, _ = a.knownSchema(path, r)
	}
	return s
}

// loadSchema gives a tab its schema: what is known, or with ask the endpoint's answer to the
// introspection query, sent with the request's headers and auth.
func (a *app) loadSchema(t *tab, ask bool) {
	r := t.req
	if !ask || r.SchemaFile != "" {
		t.schema, t.schemaInfo = a.knownSchema(t.path, r)
		if ask {
			a.showForm(t, "")
			a.showBuilder(true)
		}
		return
	}
	if t.loading {
		return
	}
	if miss := a.unresolved(a.effective(t.path, r)); len(miss) > 0 {
		t.schemaInfo = "No schema: no value for " + braces(miss) + " (" + a.envName() + ")"
		a.showForm(t, "")
		a.showBuilder(false)
		return
	}
	t.loading = true
	a.showForm(t, "")
	a.showBuilder(false)
	ask2 := *a.effective(t.path, r)
	ask2.Query, ask2.Variables = introspectionQuery, ""
	env, path := a.env(), t.path
	go func() {
		ctx := context.Background()
		var s *Schema
		var body []byte
		url := ""
		secrets, missing := a.secrets(ctx, env, &ask2)
		err := error(nil)
		if len(missing) > 0 {
			err = &missingError{names: missing, env: a.envName(), secret: true}
		} else {
			var p *Prepared
			p, _, err = Prepare(&ask2, a.lookup(&ask2, env, secrets, false))
			if err == nil {
				url = p.URL
				var resp *Response
				if resp, err = Do(ctx, p); err == nil {
					body = resp.Body
					if s, err = ParseSchema(body); err != nil && resp.Code >= 400 {
						err = errors.New("the endpoint answered " + resp.Status)
					}
				}
			}
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		a.tabsOf(path, func(t *tab) { t.loading = false })
		if err != nil {
			a.tabsOf(path, func(t *tab) {
				t.schemaInfo = "No schema: " + err.Error()
				a.showForm(t, "")
			})
			a.showBuilder(false)
			return
		}
		e := &schemaEntry{schema: s, info: fmt.Sprintf("Schema: %d types, introspected %s", typeCount(s), time.Now().Format("2 Jan 15:04"))}
		a.schemas[url] = e
		if file := schemaCache(url); file != "" {
			writeFile(file, string(body))
		}
		// every open request of that endpoint has it now
		for _, o := range a.tabs {
			if o.req.Kind != KindGraphQL || o.req.SchemaFile != "" {
				continue
			}
			u, miss := Substitute(strings.TrimSpace(o.req.URL), a.lookup(a.effective(o.path, o.req), a.env(), nil, false))
			if o.path == path || len(miss) == 0 && sameURL(u, url) {
				o.schema, o.schemaInfo = e.schema, e.info
				a.showForm(o, "")
			}
		}
		a.showBuilder(true)
	}()
}

func sameURL(a, b string) bool {
	return strings.TrimRight(strings.ReplaceAll(a, " ", "%20"), "/") == strings.TrimRight(b, "/")
}

// ---- the tab's Query and Variables parts

func (a *app) gqlFields(t *tab, val func(*formField, string) *formField) []*formField {
	r := t.req
	var out []*formField
	if t.section == "query" {
		info := t.schemaInfo
		button := "Load Schema"
		switch {
		case t.loading:
			info, button = "Loading the schema…", "Loading…"
		case t.schema != nil:
			button = "Reload Schema"
		}
		out = append(out, newField("schema", "label", 5, 9, info), newField("load", "button", 5, 3, button))
		q := val(newField("query", "area", 6, 12, "Query: tick fields and arguments in the Query Builder (the API sidebar), or write it here"), r.Query).Lines(16)
		switch probs := Problems(t.doc, t.schema); {
		case t.queryErr != "":
			q.Msg("error", "Does not parse: "+t.queryErr+". The builder keeps its last state.")
		case len(probs) > 0:
			sev := "warning"
			if probs[0].Blocks {
				sev = "error"
			}
			q.Msg(sev, probs[0].Text)
		}
		return append(out, q)
	}
	vars, verr := ParseVars(r.Variables)
	var defs []*VarDef
	if t.doc != nil && t.doc.Op != nil {
		defs = t.doc.Op.Vars
	}
	if len(defs) == 0 {
		out = append(out, newField("novars", "label", 5, 12, "The query has no variables: tick an argument in the Query Builder, or declare one in the query."))
	}
	for i, d := range defs {
		typ := parseTypeRef(d.Type)
		cur := ""
		if raw, ok := vars.Get(d.Name); ok {
			cur = BoxText(raw)
		}
		key, label, row := "var."+d.Name, "$"+d.Name+": "+d.Type, 5+i/2
		var f *formField
		st := t.schema.Type(typ.Base())
		switch {
		case !typ.IsList() && st != nil && st.Kind == "ENUM":
			opts := []string{noValue}
			for _, v := range st.EnumValues {
				opts = append(opts, v.Name)
			}
			if cur == "" {
				cur = noValue
			}
			f = val(newField(key, "select", row, 6, label), cur).Options(opts...)
		case !typ.IsList() && typ.Base() == "Boolean" && (cur == "" || cur == "true" || cur == "false"):
			if cur == "" {
				cur = noValue
			}
			f = val(newField(key, "select", row, 6, label), cur).Options(noValue, "true", "false")
		default:
			f = val(newField(key, "text", row, 6, label), cur).Placeholder("no value: left out. {{name}} takes it from the environment")
		}
		out = append(out, f)
	}
	area := val(newField("variables", "area", 150, 12, "Variables (JSON): what the boxes above write"), r.Variables).Lines(6)
	if verr != nil {
		area.Msg("error", verr.Error())
	}
	return append(out, area)
}

// setVariable writes a value box's text to the variables with its variable's type; an empty one
// takes the variable out.
func (a *app) setVariable(t *tab, name, text, editing string) {
	vars, err := ParseVars(t.req.Variables)
	if err != nil {
		a.ext.Toast("The variables are not valid JSON: fix them in the Variables part first")
		return
	}
	typ := parseTypeRef("String")
	if d := varDef(t.doc, name); d != nil {
		typ = parseTypeRef(d.Type)
	}
	if raw := TypedValue(text, typ, t.schema); raw != nil {
		vars.Set(name, raw)
	} else {
		vars.Delete(name)
	}
	t.req.Variables = vars.String()
	a.save(t)
	a.showForm(t, editing)
	a.showBuilder(false)
}

// ---- the Query Builder

// builderTab is the GraphQL request tab on screen, or nil.
func (a *app) builderTab() *tab {
	if t := a.tabs[a.current]; t != nil && t.req.Kind == KindGraphQL {
		return t
	}
	return nil
}

func builderRoot(t *tab) string { return fmt.Sprintf("b%d", int64(t.view)) }

// builderPath is the tab and tick path of a builder node's id ("b12:query/team").
func (a *app) builderPath(id string) (*tab, string, bool) {
	t := a.builderTab()
	if t == nil {
		return nil, "", false
	}
	rest, ok := strings.CutPrefix(id, builderRoot(t)+":")
	return t, rest, ok
}

// showBuilder puts the builder in the sidebar's tree as the tab's query now is; reset forgets
// which nodes the tree has children for (another request, another schema).
func (a *app) showBuilder(reset bool) {
	if t := a.builderTab(); t != nil && reset {
		t.loaded = map[string]bool{}
	}
	a.listed = ""
	a.showSidebar()
}

// builderNode is the builder's group in the sidebar, or nil without a GraphQL tab on screen.
func (a *app) builderNode() *flintext.Node {
	t := a.builderTab()
	if t == nil {
		return nil
	}
	name := t.req.Name
	if name == "" {
		name = strings.TrimSuffix(filepath.Base(t.path), filepath.Ext(t.path))
	}
	return flintext.NewNode(builderRoot(t), "Query Builder").Desc(name).WithKids(flintext.KidsOpen).
		Icon("search", flintext.ViewAccent).Inline("reload").Menu("reload").
		Tip("Tick the fields and arguments of " + name + ": the query and its variables are written for you.")
}

// builderOps adds the builder's nodes to a patch: its groups, and again the children of every
// node the tree has them for, so their ticks and values are the query's.
func (a *app) builderOps(p *flintext.Patch) {
	t := a.builderTab()
	if t == nil {
		return
	}
	root := builderRoot(t)
	p.Kids([]byte(root), a.builderKids(t, ""), false)
	ids := make([]string, 0, len(t.loaded))
	for id := range t.loaded {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return len(ids[i]) < len(ids[j]) || len(ids[i]) == len(ids[j]) && ids[i] < ids[j] })
	shown := map[string]bool{}
	for _, n := range a.builderKids(t, "") {
		if n.Kids != flintext.KidsLeaf {
			shown[strings.TrimPrefix(string(n.ID), root+":")] = true
		}
	}
	for _, id := range ids {
		parent := id
		if i := strings.LastIndexByte(id, '/'); i >= 0 {
			parent = id[:i]
		} else {
			parent = ""
		}
		// a node is still there when its parent's children were given and list it
		if !shown[id] && (parent == "" || !shown[parent]) {
			delete(t.loaded, id)
			continue
		}
		kids := a.builderKids(t, id)
		if kids == nil {
			delete(t.loaded, id)
			continue
		}
		shown[id] = true
		for _, n := range kids {
			if n.Kids != flintext.KidsLeaf {
				shown[strings.TrimPrefix(string(n.ID), root+":")] = true
			}
		}
		p.Kids([]byte(root+":"+id), kids, false)
	}
}

// activeOp is the kind of the operation the query has, "" for none.
func activeOp(doc *Document) string {
	if doc != nil && doc.Op != nil && len(doc.Op.Sel) > 0 {
		return doc.Op.Type
	}
	return ""
}

// builderKids is the children of a builder node: the operation kinds under the root (""), a root
// type's fields, a field's arguments and fields, an input object argument's fields. nil: no such node.
func (a *app) builderKids(t *tab, path string) []*flintext.Node {
	root := builderRoot(t) + ":"
	s := t.schema
	if path == "" {
		switch {
		case t.loading:
			return []*flintext.Node{flintext.NewNode(root+"load", "Loading the schema…").Icon("refresh", flintext.ViewMuted)}
		case s == nil:
			return []*flintext.Node{flintext.NewNode(root+"load", "Load schema…").Icon("arrow-down", flintext.ViewAccent).
				Desc(strings.TrimPrefix(t.schemaInfo, "No schema: ")).Tip(t.schemaInfo).Command("load_schema", nil)}
		}
		active := activeOp(t.doc)
		var out []*flintext.Node
		for _, g := range []struct{ op, title string }{{"query", "Query"}, {"mutation", "Mutation"}, {"subscription", "Subscription"}} {
			rt := s.Root(g.op)
			if rt == nil {
				continue
			}
			n := flintext.NewNode(root+g.op, g.title)
			switch {
			case g.op == "subscription":
				n.Color(flintext.ViewMuted).Desc("needs a websocket: not in this version")
			case active != "" && active != g.op:
				n.Color(flintext.ViewMuted).Desc("a request has one operation: this one is a " + active)
			case active == g.op || active == "" && g.op == "query":
				n.WithKids(flintext.KidsOpen).Desc(fmt.Sprintf("%d fields", len(rt.Fields)))
			default:
				n.WithKids(flintext.KidsClosed).Desc(fmt.Sprintf("%d fields", len(rt.Fields)))
			}
			out = append(out, n)
		}
		return out
	}
	if s == nil {
		return nil
	}
	p, ok := parseTickPath(path)
	if !ok {
		return nil
	}
	out := []*flintext.Node{}
	if p.Arg != "" {
		in := schemaInput(s, p)
		if in == nil {
			return nil
		}
		for _, f := range s.Type(in.Type.Base()).InputFields {
			out = append(out, a.inputNode(t, path+"/"+f.Name, f))
		}
		return out
	}
	var typ *SchemaType
	if len(p.Fields) == 0 {
		if activeOp(t.doc) != "" && activeOp(t.doc) != p.Op || p.Op == "subscription" {
			return nil
		}
		typ = s.Root(p.Op)
	} else {
		f := schemaField(s, p)
		if f == nil {
			return nil
		}
		for _, arg := range f.Args {
			out = append(out, a.inputNode(t, path+"/@"+arg.Name, arg))
		}
		typ = s.Type(f.Type.Base())
	}
	if typ == nil {
		return nil
	}
	for _, f := range typ.Fields {
		id := path + "/" + f.Name
		fp, _ := parseTickPath(id)
		on := Ticked(t.doc, fp)
		n := flintext.NewNode(root+id, f.Name).Desc(f.Type.String()).Check(on)
		if f.Description != "" {
			n.Tip(f.Description)
		}
		if f.IsDeprecated {
			n.Color(flintext.ViewMuted).Desc(f.Type.String() + " · deprecated")
		}
		if len(f.Args) > 0 || s.Composite(f.Type.Base()) {
			n.WithKids(flintext.KidsClosed)
			if on {
				n.WithKids(flintext.KidsOpen)
			}
		}
		out = append(out, n)
	}
	return out
}

// inputNode is an argument's or input field's row: its name and type, then its value.
func (a *app) inputNode(t *tab, id string, in *InputValue) *flintext.Node {
	p, _ := parseTickPath(id)
	v := valueAt(t.doc, p)
	desc := in.Type.String()
	switch {
	case v == nil:
	case v.Kind == "var":
		vars, _ := ParseVars(t.req.Variables)
		if raw, ok := vars.Get(v.Text); ok {
			desc += " = " + BoxText(raw)
		} else {
			desc += " · $" + v.Text + " has no value"
		}
	case v.Kind != "object":
		desc += " = " + v.String()
	}
	n := flintext.NewNode(builderRoot(t)+":"+id, in.Name+":").Desc(desc).Check(v != nil).Color("c5")
	tip := in.Description
	if st := t.schema.Type(in.Type.Base()); st != nil && st.Kind == "INPUT_OBJECT" {
		n.WithKids(flintext.KidsClosed)
		if v != nil && v.Kind == "object" {
			n.WithKids(flintext.KidsOpen)
		}
	} else {
		tip = strings.TrimSpace(tip + "\nEnter or a click sets its value.")
	}
	if tip != "" {
		n.Tip(tip)
	}
	return n
}

// ViewChildren gives the tree a builder node's children when it is expanded.
func (a *app) ViewChildren(ext *flintext.Ext, req flintext.ChildrenRequest) (*flintext.Patch, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	t, path, ok := a.builderPath(string(req.Node))
	if !ok || req.View != a.sideView {
		return nil, errors.New("no such node")
	}
	kids := a.builderKids(t, path)
	if kids == nil {
		return nil, errors.New("no such node")
	}
	t.loaded[path] = true
	return flintext.NewPatch().Kids(req.Node, kids, false), nil
}

func (a *app) ViewMore(ext *flintext.Ext, req flintext.ChildrenRequest) (*flintext.Patch, error) {
	return nil, errors.New("nothing more")
}

// builderEvent is a tick, a click or a button in the builder.
func (a *app) builderEvent(ev flintext.RetainedEvent) bool {
	id := string(ev.ID())
	t := a.builderTab()
	if t == nil || !strings.HasPrefix(id, builderRoot(t)) {
		return false
	}
	if ev.Kind == "action" && ev.Key == "reload" {
		a.loadSchema(t, true)
		return true
	}
	_, path, ok := a.builderPath(id)
	if !ok {
		return true
	}
	p, ok := parseTickPath(path)
	if !ok || len(p.Fields) == 0 {
		return true
	}
	switch ev.Kind {
	case "check":
		a.tick(t, p, ev.On)
	case "activate":
		if p.Arg == "" {
			a.tick(t, p, !Ticked(t.doc, p))
		} else {
			a.askValue(t, p)
		}
	}
	return true
}

// tick applies a tick to the tab's query: the text, the variables and the tree follow.
func (a *app) tick(t *tab, p tickPath, on bool) {
	if t.schema == nil {
		return
	}
	if t.doc == nil {
		t.doc = &Document{}
	}
	vars, verr := ParseVars(t.req.Variables)
	if on {
		if err := Tick(t.doc, t.schema, p); err != nil {
			a.ext.Toast(strings.ToUpper(err.Error()[:1]) + err.Error()[1:])
		}
	} else {
		Untick(t.doc, p)
	}
	Prune(t.doc, vars)
	t.req.Query, t.queryErr = t.doc.String(), ""
	if verr == nil {
		t.req.Variables = vars.String()
	}
	a.save(t)
	a.showForm(t, "")
	a.showBuilder(false)
}

// askValue asks for an argument's value: one of an enum's values, true or false, or text.
func (a *app) askValue(t *tab, p tickPath) {
	if !Ticked(t.doc, p) {
		a.tick(t, p, true)
	}
	v := valueAt(t.doc, p)
	if v == nil {
		return
	}
	if v.Kind != "var" {
		if v.Kind != "object" {
			a.ext.Toast("Its value is written in the query: " + v.String())
		}
		return
	}
	d := varDef(t.doc, v.Text)
	if d == nil {
		return
	}
	typ := parseTypeRef(d.Type)
	cur := ""
	if vars, err := ParseVars(t.req.Variables); err == nil {
		if raw, ok := vars.Get(d.Name); ok {
			cur = BoxText(raw)
		}
	}
	title := "$" + d.Name + ": " + d.Type
	var step *flintext.QuickStep
	st := t.schema.Type(typ.Base())
	switch {
	case !typ.IsList() && st != nil && st.Kind == "ENUM":
		items := []*flintext.QuickItem{}
		for _, e := range st.EnumValues {
			items = append(items, flintext.NewQuickItem("v:"+e.Name, e.Name).Desc(e.Description))
		}
		items = append(items, flintext.NewQuickItem("none", noValue).Desc("the variable is left out").Always())
		step = flintext.QuickPick(title).Items(items...)
		if cur != "" {
			step.Active("v:" + cur)
		}
	case !typ.IsList() && typ.Base() == "Boolean":
		step = flintext.QuickPick(title).Items(flintext.NewQuickItem("v:true", "true"), flintext.NewQuickItem("v:false", "false"),
			flintext.NewQuickItem("none", noValue).Desc("the variable is left out").Always())
	default:
		step = flintext.QuickInput(title).Value(0, cur).
			Prompt("Its value in the variables. {{name}} takes it from the environment; empty leaves the variable out.")
	}
	if s := a.ask("gql-value", step); s != nil {
		s.view, s.name = t.view, d.Name
	}
}

// ---- the response

// writeGraphQL draws a GraphQL response: its errors first when it has any, then its data. false:
// the body is not a GraphQL answer.
func writeGraphQL(b *strings.Builder, r *Response) bool {
	var ans struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message   string `json:"message"`
			Path      []any  `json:"path"`
			Locations []struct {
				Line   int `json:"line"`
				Column int `json:"column"`
			} `json:"locations"`
		} `json:"errors"`
	}
	if json.Unmarshal(r.Body, &ans) != nil || ans.Data == nil && ans.Errors == nil {
		return false
	}
	if len(ans.Errors) > 0 {
		fmt.Fprintf(b, "### Errors (%d)\n\n", len(ans.Errors))
		for i, e := range ans.Errors {
			fmt.Fprintf(b, "%d. **%s**", i+1, cell(e.Message))
			if len(e.Path) > 0 {
				parts := make([]string, len(e.Path))
				for j, p := range e.Path {
					parts[j] = fmt.Sprint(p)
				}
				b.WriteString(" at `" + strings.Join(parts, ".") + "`")
			}
			if len(e.Locations) > 0 {
				fmt.Fprintf(b, " (line %d, column %d of the query)", e.Locations[0].Line, e.Locations[0].Column)
			}
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}
	b.WriteString("### Data\n\n")
	if ans.Data == nil || string(ans.Data) == "null" {
		b.WriteString("The response has no data.\n")
		return true
	}
	var out bytes.Buffer
	if json.Indent(&out, ans.Data, "", "  ") != nil {
		out.Reset()
		out.Write(ans.Data)
	}
	b.WriteString(fence("json", clip(out.String())))
	return true
}

// ---- completion in a request file open as text

// Complete offers the schema's fields, arguments, input fields and enum values where the cursor
// is in a .graphql request's query.
func (a *app) Complete(ext *flintext.Ext, req flintext.Request) flintext.CompletionList {
	a.mu.Lock()
	defer a.mu.Unlock()
	path, ok := a.docs[req.Doc]
	if !ok || kindOf(path) != KindGraphQL {
		return flintext.CompletionList{}
	}
	text, _, err := ext.Text(req.Doc)
	if err != nil {
		return flintext.CompletionList{}
	}
	r, err := ParseFile(path, string(text))
	if err != nil {
		return flintext.CompletionList{}
	}
	s := a.schemaOf(path, r)
	if s == nil {
		return flintext.CompletionList{}
	}
	// the query starts after the first empty line under the request line
	lines := strings.SplitAfter(string(text), "\n")
	start, at := 0, 0
	for i, l := range lines {
		if i+1 < req.At.Line {
			at += len(l)
		}
	}
	at += req.At.Col - 1
	off, found := 0, false
	for i, l := range lines {
		if i+1 > r.Line && strings.TrimSpace(l) == "" {
			start, found = off+len(l), true
			break
		}
		off += len(l)
	}
	if !found || at < start || at > len(text) || strings.Contains(string(text[start:at]), "# @variables") {
		return flintext.CompletionList{}
	}
	word := flintext.WordStart(text, req.At)
	prefix := string(text[start : at-(req.At.Col-word.Col)])
	var list flintext.CompletionList
	for _, c := range completeAt(s, prefix) {
		list.Items = append(list.Items, flintext.CompletionItem{Range: flintext.Range{Start: word, End: req.At},
			Label: c.Label, Insert: c.Insert, Detail: c.Detail, Doc: c.Doc})
	}
	return list
}

type candidate struct{ Label, Insert, Detail, Doc string }

// completeAt is what can be written after prefix, the query text up to the word being typed.
func completeAt(s *Schema, prefix string) []candidate {
	toks, err := gqlLex(prefix)
	if err != nil {
		return nil
	}
	type frame struct {
		kind  string       // sel, args, obj
		typ   *SchemaType  // sel: the type whose fields are selected; obj: the input type
		field *SchemaField // args: the field
		last  *SchemaField // sel: the field last named
		input *InputValue  // args, obj: the argument or input field whose value is being written
	}
	var stack []*frame
	top := func() *frame {
		if len(stack) == 0 {
			return nil
		}
		return stack[len(stack)-1]
	}
	op, vardefs := "query", 0
	toks = toks[:len(toks)-1] // without eof
	for i, t := range toks {
		next := ""
		if i+1 < len(toks) {
			next = toks[i+1].text
		}
		f := top()
		switch {
		case vardefs > 0: // the operation's variable definitions
			if t.kind == "punct" && t.text == ")" {
				vardefs = 0
			}
		case f == nil:
			switch {
			case t.kind == "name" && (t.text == "query" || t.text == "mutation" || t.text == "subscription"):
				op = t.text
			case t.kind == "punct" && t.text == "(":
				vardefs = 1
			case t.kind == "punct" && t.text == "{":
				stack = append(stack, &frame{kind: "sel", typ: s.Root(op)})
			case t.kind == "name" && t.text == "fragment":
				return nil
			}
		case t.kind == "punct" && t.text == "{":
			switch f.kind {
			case "sel":
				var typ *SchemaType
				if f.last != nil {
					typ = s.Type(f.last.Type.Base())
				}
				stack = append(stack, &frame{kind: "sel", typ: typ})
			default:
				var typ *SchemaType
				if f.input != nil {
					typ = s.Type(f.input.Type.Base())
				}
				stack = append(stack, &frame{kind: "obj", typ: typ})
			}
		case t.kind == "punct" && (t.text == "}" || t.text == ")"):
			stack = stack[:len(stack)-1]
			if nf := top(); nf != nil && nf.kind != "sel" && t.text == "}" {
				nf.input = nil
			}
		case t.kind == "punct" && t.text == "(" && f.kind == "sel":
			stack = append(stack, &frame{kind: "args", field: f.last})
		case t.kind == "name" && f.kind == "sel":
			if next != ":" { // not an alias
				f.last = f.typ.Field(t.text)
			}
		case t.kind == "name" && next == ":" && f.kind == "args":
			f.input = nil
			if f.field != nil {
				f.input = f.field.Arg(t.text)
			}
		case t.kind == "name" && next == ":" && f.kind == "obj":
			f.input = f.typ.InputField(t.text)
		case f.kind != "sel" && t.kind != "punct":
			f.input = nil // a value was written
		case f.kind != "sel" && t.kind == "punct" && t.text == "$":
		}
	}
	f := top()
	if f == nil {
		return nil
	}
	var out []candidate
	afterColon := len(toks) > 0 && toks[len(toks)-1].text == ":" && toks[len(toks)-1].kind == "punct"
	inputs := func(vals []*InputValue) {
		for _, v := range vals {
			out = append(out, candidate{Label: v.Name, Insert: v.Name + ": ", Detail: v.Type.String(), Doc: v.Description})
		}
	}
	switch {
	case f.kind == "sel":
		if f.typ != nil {
			for _, fd := range f.typ.Fields {
				out = append(out, candidate{Label: fd.Name, Detail: fd.Type.String(), Doc: fd.Description})
			}
		}
	case afterColon && f.input != nil:
		if st := s.Type(f.input.Type.Base()); st != nil && st.Kind == "ENUM" {
			for _, v := range st.EnumValues {
				out = append(out, candidate{Label: v.Name, Detail: st.Name, Doc: v.Description})
			}
		} else if f.input.Type.Base() == "Boolean" {
			out = append(out, candidate{Label: "true"}, candidate{Label: "false"})
		}
	case afterColon:
	case f.kind == "args" && f.field != nil:
		inputs(f.field.Args)
	case f.kind == "obj" && f.typ != nil:
		inputs(f.typ.InputFields)
	}
	return out
}
