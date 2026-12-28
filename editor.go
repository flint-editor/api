package main

// The request tab: a form view in an editor tab. What it shows is the request file, and every
// change is written back to it at once. The first row is the method, the URL and Send; a row of
// buttons chooses which part is shown below (Params, Headers, Body, Auth, Settings).

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/flint-editor/extension-protocol/go/flintext"
)

// tab is a request open in a form tab.
type tab struct {
	view      flintext.View
	path      string
	req       *Request
	written   string           // the file's text as this tab last read or wrote it
	section   string           // params, headers, body, auth or settings
	seq       map[string]int64 // each field's count of the user's edits, to set its value
	last      *exchange        // what the last Send came to
	title     string
	problem   string   // why the file cannot be read or written
	secTitles []string // the tabs' titles as last sent, in the sections' order

	// a GraphQL request
	doc        *Document // the query as it last parsed: what the builder works on
	queryErr   string    // why the text does not parse now
	schema     *Schema
	schemaInfo string          // where the schema came from, or why there is none
	loading    bool            // the schema is being fetched
	loaded     map[string]bool // the builder's nodes whose children the tree has
}

type section struct{ key, title string }

// the menu at the end of the tabs' row
const (
	moreTitle  = "More"
	moreText   = "Open as Text"
	moreCurl   = "Show as curl"
	moreImport = "Import curl…"
)

var moreItems = []string{moreText, moreCurl, moreImport}

// importCurl makes the tab's request what the curl command says (its name, notes and timeout
// stay), writes the file and says what was read.
func (a *app) importCurl(t *tab, text string) {
	n, left, err := ParseCurl(text)
	if err != nil {
		a.ext.Toast("Import curl: " + err.Error())
		a.showForm(t, "")
		return
	}
	if t.req.Kind != KindHTTP {
		a.ext.Toast("Import curl: this is not an HTTP request")
		return
	}
	r := t.req
	r.Method, r.URL, r.Headers, r.BodyType, r.Body, r.Auth, r.NoRedirects = n.Method, n.URL, n.Headers, n.BodyType, n.Body, n.Auth, n.NoRedirects
	a.save(t)
	if r.Body != "" {
		t.section = "body"
	} else {
		t.section = "params"
	}
	a.showForm(t, "")
	msg := "Imported from curl: " + r.Method + " " + r.URL
	if len(left) > 0 {
		msg += " · left out: " + strings.Join(left, ", ")
	}
	a.ext.Toast(msg)
}

var sections = []section{
	{"params", "Params"}, {"headers", "Headers"}, {"body", "Body"}, {"auth", "Auth"}, {"settings", "Settings"},
}

// a GraphQL request's parts
var gqlSections = []section{
	{"query", "Query"}, {"variables", "Variables"}, {"headers", "Headers"}, {"auth", "Auth"}, {"settings", "Settings"},
}

// openRequest opens a request file in its tab, or shows the tab it already has.
func (a *app) openRequest(path string) {
	for _, t := range a.tabs {
		if t.path == path {
			// the protocol has no request that brings a retained view's tab forward (vfront is for
			// picture views only), so say where the request is
			a.ext.Toast(a.rel(path) + " is already open in a tab")
			return
		}
	}
	text, err := os.ReadFile(path)
	if err != nil {
		a.fail("Cannot open the request: " + err.Error())
		return
	}
	req, perr := ParseFile(path, string(text))
	t := &tab{path: path, req: req, written: string(text), section: "params", seq: map[string]int64{}}
	if perr != nil {
		t.problem = perr.Error() + ": fill in the URL, or open the file as text"
	}
	if req.BodyType != BodyNone && req.BodyType != "" {
		t.section = "body"
	}
	if req.Kind == KindGRPC {
		t.section = "message"
	}
	if req.Kind == KindGraphQL {
		t.section, t.loaded = "query", map[string]bool{}
		a.parseQuery(t)
		a.loadSchema(t, false)
	}
	t.title = a.tabTitle(t)
	view, err := a.ext.TabView("form", t.title)
	if err != nil {
		a.fail("Cannot open a tab for the request: " + err.Error())
		return
	}
	t.view = view
	a.tabs[view] = t
	a.current = view
	a.showForm(t, "")
	a.showBuilder(true)
}

func (a *app) rel(path string) string {
	if r, err := filepath.Rel(a.root, path); err == nil && !strings.HasPrefix(r, "..") {
		return filepath.ToSlash(r)
	}
	return path
}

func (a *app) tabTitle(t *tab) string {
	name := t.req.Name
	if name == "" {
		name = strings.TrimSuffix(filepath.Base(t.path), filepath.Ext(t.path))
	}
	if t.req.Kind == KindGraphQL {
		return "GQL " + name
	}
	if t.req.Kind == KindGRPC {
		return "gRPC " + name
	}
	return t.req.Method + " " + name
}

// showForm sends the tab's fields. A field keeps what the user typed unless the value sent names
// the user's last edit of it; the field the user is typing in (editing) gets no value at all.
func (a *app) showForm(t *tab, editing string) {
	r := t.req
	val := func(f *formField, v string) *formField {
		if f.Key == editing && f.Type != "select" {
			return f // what is being typed stays the user's; a select's choice is sent back, since
			// its options may have changed around it
		}
		return f.Value(t.seq[f.Key], v)
	}
	field := newField
	sending := a.flights[t.path] != nil

	// the first row has no labels above its fields, so Send sits level with them
	url := val(field("url", "text", 1, 8, ""), r.URL).Placeholder("URL: https://example.com/path?name=value, with {{variables}}")
	eff := a.effective(t.path, r) // with what its collection and folders give it
	if miss := a.unresolved(eff); len(miss) > 0 {
		url.Msg("warning", "No value for "+braces(miss)+": "+a.envName()+". Send will not send it.")
	}
	send := field("send", "button", 1, 2, "Send").Primary()
	if sending {
		send = field("send", "button", 1, 2, "Cancel")
	}
	url.Weight = 6
	fields := []*formField{
		val(field("method", "select", 1, 2, ""), r.Method).Options(methods...),
		url, a.envField(t), send,
	}
	secs := sections
	if r.Kind == KindGraphQL {
		url.Weight = 8
		url.Placeholder("https://example.com/graphql, with {{variables}}")
		fields = fields[1:]
		secs = gqlSections
	}
	if r.Kind == KindGRPC {
		fields = a.grpcTop(t, val, send)
		secs = grpcSections
	}

	tabbed := a.ext.Has(featureFormTabs)
	info := a.rel(t.path) + " · a plain text file in the project"
	if r.Kind != KindGRPC && !tabbed { // a gRPC tab has its method there, and the services under it
		fields = append(fields, field("info", "label", 2, 12, info))
	}
	if t.problem != "" {
		fields = append(fields, field("problem", "label", 3, 12, "").Msg("error", t.problem))
	}

	counts := map[string]int{"params": countLines(QueryLines(r.URL)), "headers": len(r.HeaderList())}
	if t.doc != nil && t.doc.Op != nil {
		counts["variables"] = len(t.doc.Op.Vars)
	}
	var titles []string
	chosen := ""
	for _, s := range secs {
		title := s.title
		if n := counts[s.key]; n > 0 {
			title = fmt.Sprintf("%s (%d)", title, n)
		}
		if s.key == "body" && r.BodyType != BodyNone && r.BodyType != "" {
			title += " · " + r.BodyType
		}
		if s.key == "auth" && r.Auth.Type != AuthNone && r.Auth.Type != "" {
			title += " · " + r.Auth.Type
		} else if s.key == "auth" && r.Auth.Type == "" && eff.Auth.Type != "" && eff.Auth.Type != AuthNone {
			title += " · inherited"
		}
		if s.key == "headers" {
			if n := countInherited(eff, false); n > 0 {
				title += fmt.Sprintf(" +%d", n)
			}
		}
		titles = append(titles, title)
		if s.key == t.section {
			chosen = title
		}
		if !tabbed {
			if s.key == t.section {
				title = "▸ " + title
			}
			fields = append(fields, field("sec."+s.key, "button", 4, 2, title))
		}
	}
	if tabbed {
		// a strip of tabs in place of the buttons, and the rest of what a request can do in a menu
		t.secTitles = titles
		fields = append(fields, field("sec", "tabs", 4, 10, "").Value(t.seq["sec"], chosen).Options(titles...),
			field("more", "select", 4, 2, "").Value(t.seq["more"], moreTitle).Options(moreItems...))
	} else {
		fields = append(fields, field("text", "button", 4, 2, "Open as Text"))
	}

	switch t.section {
	case "query", "variables":
		fields = append(fields, a.gqlFields(t, val)...)
	case "message":
		fields = append(fields, a.grpcMessage(t, val)...)
	case "headers":
		label, hint := "Headers: Name: value, one a line; a line starting with # is off", "Accept: application/json"
		if r.Kind == KindGRPC {
			label, hint = "Metadata: name: value, one a line; a line starting with # is off", "x-request-id: {{$uuid}}"
		}
		fields = append(fields, val(field("headers", "area", 5, 12, label), r.Headers).Placeholder(hint).Lines(8))
		row := 6
		for _, o := range eff.inherit {
			if o.What != "Authorization" {
				fields = append(fields, field(fmt.Sprintf("inherited%d", row), "label", row, 12, o.What+": "+o.Value+" · from "+o.From))
				row++
			}
		}
		if row > 6 {
			fields = append(fields, field("inheritedhint", "label", row, 12, "Those come with every request there. One named here is this request's own; a line \"# Name: value\" here leaves it out."))
		}
	case "body":
		typ := r.BodyType
		if typ == "" {
			typ = BodyNone
		}
		hint := map[string]string{
			BodyNone: "The request has no body.",
			BodyJSON: "Sent as application/json unless a Content-Type header says otherwise.",
			BodyText: "Sent as text/plain unless a Content-Type header says otherwise.",
			BodyForm: "name=value, one a line: sent as application/x-www-form-urlencoded.",
		}[typ]
		fields = append(fields,
			val(field("bodytype", "select", 5, 3, "Body"), typ).Options(BodyNone, BodyJSON, BodyText, BodyForm),
			field("bodyhint", "label", 5, 9, hint))
		if typ != BodyNone {
			fields = append(fields, val(field("body", "area", 6, 12, "Content"), r.Body).Lines(12))
		}
	case "auth":
		typ := r.Auth.Type
		opts := []string{AuthNone, AuthBearer, AuthBasic}
		if a.authAbove(t.path) {
			// a collection or folder above has an auth: the request may take it, or say its own
			opts = append([]string{authInherit}, opts...)
			if typ == "" {
				typ = authInherit
			}
		} else if typ == "" {
			typ = AuthNone
		}
		fields = append(fields, val(field("authtype", "select", 5, 3, "Auth"), typ).Options(opts...))
		if typ == authInherit {
			text := "Nothing above says an auth: no Authorization header is added."
			for _, o := range eff.inherit {
				if o.What == "Authorization" {
					text = "Authorization · " + o.Value + " · from " + o.From
				}
			}
			fields = append(fields, field("authhint", "label", 5, 9, text))
			break
		}
		keep := "What you type here is saved in the request's file: keep a token or a password in an environment's secret and name it, as {{token}}."
		switch typ {
		case AuthBearer:
			fields = append(fields, val(field("token", "text", 5, 9, "Token"), r.Auth.Token).Placeholder("{{token}}"),
				field("authhint", "label", 6, 12, keep))
		case AuthBasic:
			fields = append(fields, val(field("user", "text", 5, 4, "User"), r.Auth.User),
				val(field("password", "text", 5, 5, "Password"), r.Auth.Password).Placeholder("{{password}}"),
				field("authhint", "label", 6, 12, keep))
		default:
			fields = append(fields, field("authhint", "label", 5, 9, "No Authorization header is added."))
		}
	case "settings":
		timeout := ""
		if r.Timeout > 0 {
			timeout = strconv.Itoa(r.Timeout)
		}
		follow := "yes"
		if r.NoRedirects {
			follow = "no"
		}
		fields = append(fields, val(field("name", "text", 5, 6, "Name"), r.Name).Placeholder(strings.TrimSuffix(filepath.Base(t.path), filepath.Ext(t.path))),
			val(field("timeout", "number", 5, 3, "Timeout, seconds"), timeout).Placeholder(strconv.Itoa(defaultTimeout)).Record("range 1 3600 1", nil))
		if r.Kind == KindGRPC {
			fields = append(fields, val(field("proto", "text", 6, 12, "A .proto file of the project that has the service (without one the server is asked: reflection)"), r.ProtoFile).
				Placeholder("protos/service.proto"),
				field("settingshint", "label", 7, 12, "A call that streams has no timeout unless one is set here; any other has "+strconv.Itoa(defaultTimeout)+" seconds."))
		} else {
			fields = append(fields, val(field("redirects", "check", 5, 3, "Follow redirects"), follow))
		}
	default:
		fields = append(fields, val(field("params", "area", 5, 12, "Query parameters: name=value, one a line (they are the URL's ?query)"), QueryLines(r.URL)).
			Placeholder("expand=team").Lines(6))
	}

	if vars := a.varsLine(eff); vars != "" {
		fields = append(fields, field("vars", "label", 190, 12, vars))
	}
	status := "Not sent yet. The response shows in the Response view, under the editor."
	sev := ""
	switch {
	case sending && r.Kind == KindGRPC:
		status = "Calling… its messages show in the Response view as they come. Cancel ends it."
	case sending:
		status = "Sending…"
	case t.last != nil && t.last.err != nil:
		status, sev = t.last.err.Error(), "error"
	case t.last != nil:
		status = t.last.summary() + " · " + t.last.resp.At.Format("15:04:05") + " · in the Response view"
	}
	st := field("status", "label", 191, 12, status)
	if sev != "" {
		st = field("status", "label", 191, 12, "").Msg(sev, status)
	}
	fields = append(fields, st)

	p := flintext.NewPatch()
	if title := a.tabTitle(t); title != t.title {
		t.title = title
		p.Title(title)
	}
	formOp(p, fields)
	if _, err := a.ext.PatchView(t.view, p); err != nil {
		a.ext.Logf("form %s: %v", t.path, err)
	}
}

// varsLine says where the request's variables come from.
func (a *app) varsLine(r *Request) string {
	env := a.env()
	var parts []string
	for _, n := range Refs(varText(r)) {
		if _, ok := dynamic(n); ok {
			continue
		}
		v, ok := env.Var(n)
		val, inherited := r.vars[n]
		switch {
		case !ok && inherited:
			parts = append(parts, "{{"+n+"}} = "+val+" (from "+r.varFrom[n]+")")
		case !ok:
			parts = append(parts, "{{"+n+"}} has no value")
		case v.Secret:
			parts = append(parts, "{{"+n+"}} = a secret in your keychain")
		default:
			parts = append(parts, "{{"+n+"}} = "+v.Value)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	from := "Variables"
	if env != nil {
		from = "From " + env.Name
	}
	return from + ": " + strings.Join(parts, " · ")
}

// formEvent is what the user did in a request tab.
func (a *app) formEvent(t *tab, ev flintext.RetainedEvent) {
	switch ev.Kind {
	case "visible":
		if ev.On {
			a.current = t.view
		} else if a.current == t.view {
			a.current = 0
		}
		a.showStatus()
		a.showBuilder(true)
	case "closed":
		delete(a.tabs, t.view)
		if a.current == t.view {
			a.current = 0
		}
		a.showStatus()
		a.showBuilder(true)
	case "submit":
		if ev.Key == "url" {
			a.send(t.path, t.req, false)
		}
	case "press":
		switch {
		case ev.Key == "send":
			a.send(t.path, t.req, false)
		case ev.Key == "text":
			a.ext.Open(t.path, flintext.Pos{})
		case ev.Key == "load" && t.req.Kind == KindGRPC:
			a.loadServices(t)
		case ev.Key == "fill":
			a.fillMessage(t)
		case ev.Key == "load":
			a.loadSchema(t, true)
		case strings.HasPrefix(ev.Key, "sec."):
			t.section = strings.TrimPrefix(ev.Key, "sec.")
			a.showForm(t, "")
		}
	case "change":
		t.seq[ev.Key] = ev.Seq
		v := string(ev.Body)
		r := t.req
		switch ev.Key {
		case "sec":
			// the tab chosen, by its title as it was sent (a title carries a count, so it changes)
			secs := sections
			if r.Kind == KindGraphQL {
				secs = gqlSections
			}
			if r.Kind == KindGRPC {
				secs = grpcSections
			}
			for i, title := range t.secTitles {
				if title == v && i < len(secs) {
					t.section = secs[i].key
				}
			}
			a.showForm(t, "")
			return
		case "more":
			switch v {
			case moreText:
				a.ext.Open(t.path, flintext.Pos{})
			case moreCurl:
				a.send(t.path, t.req, true)
			case moreImport:
				if s := a.ask("curl", flintext.QuickInput("Import curl").Placeholder("curl -X POST https://example.com/users -H 'Accept: application/json' -d '{…}'").
					Prompt("Paste a curl command: its method, URL, headers, body and auth replace this request's")); s != nil {
					s.view = t.view
				}
			}
			a.showForm(t, "") // the menu shows its title again
			return
		case "env":
			// the environment is the project's, not the request's: nothing to write to the file
			if v == noEnvironment {
				v = ""
			}
			if v != a.active {
				a.useEnvironment(v)
			}
			return
		case "method":
			r.Method = v
		case "tls":
			r.TLS = ""
			for _, tt := range tlsTitles {
				if tt.title == v && tt.value != TLSOn {
					r.TLS = tt.value
				}
			}
		case "rpc":
			if v == noMethod {
				v = ""
			}
			r.RPC = strings.TrimPrefix(oneLine(v), "/")
		case "proto":
			r.ProtoFile = oneLine(v)
		case "url":
			if r.Kind == KindHTTP && isCurl(v) { // a curl command pasted into the URL: the request is what it says
				a.importCurl(t, v)
				return
			}
			r.URL = oneLine(v)
		case "params":
			r.URL = WithQueryLines(r.URL, v)
		case "headers":
			r.Headers = v
		case "bodytype":
			r.BodyType = v
		case "body":
			r.Body = v
		case "authtype":
			r.Auth.Type = v
			if v == authInherit || v == AuthNone && !a.authAbove(t.path) {
				r.Auth = Auth{} // nothing to say: no "# @auth" line in the file
			}
		case "token":
			r.Auth.Token = v
		case "user":
			r.Auth.User = v
		case "password":
			r.Auth.Password = v
		case "name":
			r.Name = oneLine(v)
		case "timeout":
			r.Timeout, _ = strconv.Atoi(strings.TrimSpace(v))
		case "redirects":
			r.NoRedirects = v != "yes"
		case "query":
			r.Query = v
			a.parseQuery(t)
		case "variables":
			r.Variables = v
		default:
			if name, ok := strings.CutPrefix(ev.Key, "var."); ok {
				if v == noValue {
					v = ""
				}
				a.setVariable(t, name, v, ev.Key)
				return
			}
			return
		}
		if r.Kind == KindGRPC {
			t.schemaInfo = "" // what the last Load Services said is about the request as it was
		}
		a.save(t)
		a.showForm(t, ev.Key)
		if ev.Key == "query" || ev.Key == "variables" || ev.Key == "url" {
			a.showBuilder(false)
		}
	}
}

// save writes the tab's request to its file.
func (a *app) save(t *tab) {
	text := t.req.Format()
	if text == t.written {
		return
	}
	if err := writeFile(t.path, text); err != nil {
		t.problem = "Not saved: " + err.Error()
		return
	}
	t.problem, t.written = "", text
}

// reloadTabs reads again the files of open tabs that changed on disk (edited as text, by Git, by
// another program): the tab shows the file.
func (a *app) reloadTabs() {
	a.reloadSettings()
	for _, t := range a.tabs {
		text, err := os.ReadFile(t.path)
		if err != nil || string(text) == t.written {
			continue
		}
		req, perr := ParseFile(t.path, string(text))
		t.req, t.written, t.problem = req, string(text), ""
		a.parseQuery(t)
		if perr != nil {
			t.problem = perr.Error() + ": fill in the URL, or open the file as text"
		}
		a.showForm(t, "")
		a.showBuilder(false)
	}
}

const noEnvironment = "No environment"

// envField is the environment switcher every kind of request tab has: the environment in use,
// the others and "No environment". The choice is the project's (see useEnvironment).
func (a *app) envField(t *tab) *formField {
	opts := []string{}
	for _, e := range a.envs {
		opts = append(opts, e.Name)
	}
	opts = append(opts, noEnvironment)
	v := a.active
	if v == "" {
		v = noEnvironment
	}
	return newField("env", "select", 1, 2, "").Value(t.seq["env"], v).Options(opts...)
}

// showStatus keeps the status bar's item: the environment in use, shown while a request's tab or
// a file under .flint/api/ is in front; a click asks for another.
func (a *app) showStatus() {
	if !a.ext.Has(flintext.FeatureStatusItems) {
		return
	}
	if a.ext.Has(flintext.FeatureContextKeys) {
		tab := "false"
		if a.current != 0 {
			tab = "true"
		}
		if tab != a.tabKey {
			a.tabKey = tab
			a.ext.SetContext("tab", tab)
		}
	}
	text := "$(sliders) " + a.active
	if a.active == "" {
		text = "$(sliders) " + noEnvironment
	}
	if text == a.statusText {
		return
	}
	a.statusText = text
	err := a.ext.SetStatusItem(flintext.StatusItem{
		Name: "environment", Align: "right", Priority: 50, Text: text,
		Tooltip: "API Client: the environment that fills {{variables}}. Click for another.",
		Command: "switch_environment", Color: "fg",
		When: "(activeTab == view && api.tab) || (activeTab == doc && resourcePath =~ '*/.flint/api/*')",
	})
	if err != nil {
		a.ext.Logf("status item: %v", err)
	}
}

const authInherit = "inherit"

// authAbove: a collection or folder above the request file says an auth.
func (a *app) authAbove(path string) bool {
	rel, err := filepath.Rel(a.root, path)
	if a.root == "" || err != nil {
		return false
	}
	for _, l := range chain(a.levels, filepath.ToSlash(rel)) {
		if l.d.Auth.Type != "" {
			return true
		}
	}
	return false
}

// countInherited is how many headers (or with auth, also the auth) a request has from above.
func countInherited(r *Request, auth bool) int {
	n := 0
	for _, o := range r.inherit {
		if auth || o.What != "Authorization" {
			n++
		}
	}
	return n
}
