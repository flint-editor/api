// api: an API client for flint. Requests are plain text files in the project (.flint/api/, one
// request a file, folders are collections) and so are environments (.flint/api/environments/);
// format.go and env.go read and write them. The sidebar (sidebar.go) lists them, a request opens
// in a tab of fields (editor.go) that edits its file, send.go performs it with net/http and
// response.go draws what came back in the Response view. HTTP is the only kind of request so far.
// Protocol: https://github.com/flint-editor/extension-protocol (v1 and v1.1).
package main

import (
	"context"
	"errors"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/flint-editor/extension-protocol/go/flintext"
	"google.golang.org/protobuf/reflect/protoregistry"
)

const version = "0.1.0"

const maxHistory = 10 // responses kept per request, in memory

// entry is a request file found under .flint/api/.
type entry struct {
	path   string // absolute
	rel    string // under .flint/api/, with slashes
	name   string
	method string
	bad    string // why it cannot be read as a request
}

// flight is a request being sent.
type flight struct {
	path   string
	cancel context.CancelFunc
	prog   int64
	drawn  time.Time // when a stream's messages were last shown
}

type app struct {
	mu      sync.Mutex // the handler and the goroutines that send share everything below
	ext     *flintext.Ext
	project string
	root    string // PROJECT/.flint/api

	sideView flintext.View
	respView flintext.View
	listed   string // what the sidebar shows, to patch it only when that changes

	entries []*entry
	envs    []*Env
	active  string // the environment in use, "" for none

	tabs    map[flintext.View]*tab
	current flintext.View // the request tab on screen, 0 for none
	docs    map[flintext.Doc]string

	flights            map[string]*flight
	schemas            map[string]*schemaEntry   // GraphQL schemas by endpoint URL
	grpc               map[string]*grpcEntry     // gRPC descriptors a server\'s reflection gave, by address
	levels             map[string]*level         // the folders that have a collection or folder file, by path under .flint/api/
	colTabs            map[flintext.View]*colTab // the settings tabs of collections and folders
	dirs               []string                  // every folder under .flint/api/, with slashes
	envSig             string                    // the environments as the tabs last showed them
	tabKey, statusText string                    // the context key and the status item as they were last sent
	hist               map[string][]*exchange    // newest first
	all                []*exchange               // every request's sends, newest first: the sidebar's History
	sent               int                       // sends so far: an exchange's id
	histTabs           map[flintext.View]*histTab
	shown              *exchange
	part               string

	quick   *quickState
	rescan  *time.Timer
	watched bool
}

func main() {
	a := &app{tabs: map[flintext.View]*tab{}, docs: map[flintext.Doc]string{}, flights: map[string]*flight{}, schemas: map[string]*schemaEntry{}, grpc: map[string]*grpcEntry{}, colTabs: map[flintext.View]*colTab{},
		hist: map[string][]*exchange{}, part: "body", histTabs: map[flintext.View]*histTab{}}
	err := flintext.RunWith([]string{flintext.FeatureCommandArgs, flintext.FeatureViewTree, flintext.FeatureViewForm,
		flintext.FeatureViewDoc, flintext.FeatureQuickInput, flintext.FeatureNotify, flintext.FeatureProgress,
		flintext.FeatureSecrets, flintext.FeatureCodeLens, flintext.FeatureWorkspaceWatch, flintext.FeatureComplete,
		flintext.FeatureStatusItems, flintext.FeatureContextKeys, featureFormTabs}, a)
	if err != nil {
		os.Exit(1)
	}
}

func (a *app) Ready(ext *flintext.Ext, project string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.ext = ext
	a.setProject(project)
}

func (a *app) setProject(project string) {
	a.project, a.root = project, ""
	if project != "" {
		a.root = filepath.Join(project, ".flint", "api")
	}
	a.active = a.loadActive()
	a.scan()
	if !a.watched && project != "" && a.ext.Has(flintext.FeatureWorkspaceWatch) {
		if _, err := a.ext.WatchWorkspace(); err == nil {
			a.watched = true
		}
	}
}

// Run is how a flint without command-args runs commands.
func (a *app) Run(ext *flintext.Ext, command string, doc flintext.Doc) {
	a.Invoke(ext, flintext.Invocation{Command: command, Doc: doc})
}

func (a *app) Invoke(ext *flintext.Ext, inv flintext.Invocation) {
	a.mu.Lock()
	defer a.mu.Unlock()
	arg := strings.TrimSpace(string(inv.Body))
	if inv.From != flintext.FromRef {
		arg = ""
	}
	if key, ok := strings.CutPrefix(inv.Name(), "row_"); ok {
		// an item of a sidebar row's menu: the body's first line is "item VIEW ID"
		line, _, _ := strings.Cut(string(inv.Body), "\n")
		if f := strings.SplitN(line, " ", 3); inv.From == flintext.FromMenu && len(f) == 3 && f[0] == "item" {
			a.rowAction(key, f[2])
		}
		return
	}
	switch inv.Name() {
	case "new_collection":
		a.askNewCollection()
	case "new_request":
		a.askNewRequestIn("")
	case "new_environment":
		a.askNewEnvironment()
	case "send":
		a.sendCommand(inv, false)
	case "show_curl":
		a.sendCommand(inv, true)
	case "cancel":
		if len(a.flights) == 0 {
			a.ext.Toast("No request is being sent")
		}
		for _, f := range a.flights {
			f.cancel()
		}
	case "switch_environment":
		a.askEnvironment()
	case "use_environment":
		a.useEnvironment(arg)
	case "set_secret":
		a.askSecret()
	case "open_history":
		a.openHistory(atoi(arg))
	case "open_request":
		if arg == "" {
			arg = a.docs[inv.Doc]
		}
		if arg == "" {
			a.ext.Toast("Choose a request in the API sidebar")
			return
		}
		a.openRequest(arg)
	case "open_text":
		if t := a.tabs[a.current]; t != nil {
			a.ext.Open(t.path, flintext.Pos{})
		} else {
			a.ext.Toast("Open a request first")
		}
	case "load_services":
		if t := a.tabs[a.current]; t != nil && t.req.Kind == KindGRPC {
			a.loadServices(t)
		} else {
			a.ext.Toast("Open a gRPC request first")
		}
	case "load_schema":
		if t := a.tabs[a.current]; t != nil && t.req.Kind == KindGraphQL {
			a.loadSchema(t, true)
		} else {
			a.ext.Toast("Open a GraphQL request first")
		}
	case "refresh":
		a.listed = ""
		a.scan()
		a.reloadTabs()
	}
}

// sendCommand is Send (or Show as curl) from the palette, a key or a lens: the request file open
// as text when the command names its document, else the request tab on screen.
func (a *app) sendCommand(inv flintext.Invocation, curl bool) {
	path, isDoc := a.docs[inv.Doc]
	t := a.tabs[a.current]
	if isDoc && (inv.From == flintext.FromRef || t == nil) {
		text, _, err := a.ext.Text(inv.Doc)
		if err != nil {
			a.fail("Cannot read the request: " + err.Error())
			return
		}
		req, err := ParseFile(path, string(text))
		if err != nil {
			a.fail(filepath.Base(path) + ": " + err.Error())
			return
		}
		a.send(path, req, curl)
		return
	}
	if t == nil {
		a.ext.Toast("Open a request first: choose one in the API sidebar")
		return
	}
	a.send(t.path, t.req, curl)
}

func (a *app) Event(ext *flintext.Ext, ev flintext.Event) {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch ev.Name {
	case "opened":
		if o, ok := flintext.ParseOpened(ev); ok && a.isRequestFile(o.Path) {
			a.docs[o.Doc] = o.Path
		}
	case "closed":
		if doc, ok := flintext.ParseDoc(ev); ok {
			delete(a.docs, doc)
		}
	case "project":
		project := ""
		if len(ev.Args) > 0 {
			project = ev.Args[len(ev.Args)-1]
		}
		if project != a.project {
			a.listed = ""
			a.setProject(project)
		}
	case "watch":
		// files changed somewhere in the project: look again shortly, once for a burst
		if a.rescan == nil {
			a.rescan = time.AfterFunc(300*time.Millisecond, func() {
				a.mu.Lock()
				defer a.mu.Unlock()
				a.rescan = nil
				a.scan()
				a.reloadTabs()
			})
		}
	}
}

// CodeLenses puts Send, Open in API Client and the environment above a request file's request line.
func (a *app) CodeLenses(ext *flintext.Ext, q flintext.LinesRequest) []flintext.CodeLens {
	a.mu.Lock()
	defer a.mu.Unlock()
	path, ok := a.docs[q.Doc]
	if !ok {
		return nil
	}
	text, _, err := ext.Text(q.Doc)
	if err != nil {
		return nil
	}
	req, err := ParseFile(path, string(text))
	if err != nil {
		return nil
	}
	env := "No environment"
	if a.active != "" {
		env = "Environment: " + a.active
	}
	return []flintext.CodeLens{
		{Line: req.Line, Title: "Send", Tip: "Send this request and show the response", Command: &flintext.CommandRef{Name: "send"}},
		{Line: req.Line, Title: "Open in API Client", Command: &flintext.CommandRef{Name: "open_request", Args: []byte(path)}},
		{Line: req.Line, Title: env, Tip: "Switch the environment", Command: &flintext.CommandRef{Name: "switch_environment"}},
	}
}

func (a *app) ProgressCancel(ext *flintext.Ext, p int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, f := range a.flights {
		if f.prog == p {
			f.cancel()
		}
	}
}

// fail tells the user something went wrong.
func (a *app) fail(msg string) {
	if a.ext.Has(flintext.FeatureNotify) {
		if _, err := a.ext.Notify("error", flintext.NewNote(msg).Detail("API Client")); err == nil {
			return
		}
	}
	a.ext.Toast(msg)
}

// ---- the files

// scan reads .flint/api/: the request files and the environments, then the sidebar.
func (a *app) scan() {
	a.entries, a.envs, a.levels, a.dirs = nil, nil, map[string]*level{}, nil
	if a.root != "" {
		filepath.WalkDir(a.root, func(p string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			rel, _ := filepath.Rel(a.root, p)
			rel = filepath.ToSlash(rel)
			if d.IsDir() {
				if rel == "environments" || strings.HasPrefix(d.Name(), ".") && rel != "." {
					return filepath.SkipDir
				}
				if rel != "." {
					a.dirs = append(a.dirs, rel)
				}
				return nil
			}
			if name := d.Name(); name == collectionFile && !strings.Contains(path.Dir(rel), "/") && path.Dir(rel) != "." ||
				name == folderFile && strings.Contains(path.Dir(rel), "/") {
				if text, err := os.ReadFile(p); err == nil {
					a.levels[path.Dir(rel)] = &level{dir: path.Dir(rel), file: p, d: ParseDefaults(string(text))}
				}
				return nil
			}
			if kindOf(p) == "" || len(a.entries) >= 5000 {
				return nil
			}
			e := &entry{path: p, rel: rel, name: strings.TrimSuffix(d.Name(), filepath.Ext(d.Name()))}
			if text, err := os.ReadFile(p); err != nil {
				e.bad = err.Error()
			} else if req, err := ParseFile(p, string(text)); err != nil {
				e.bad = err.Error()
			} else {
				e.method = req.Method
				if req.Kind == KindGraphQL {
					e.method = "GQL"
				}
				if req.Kind == KindGRPC {
					e.method = "gRPC"
				}
				if req.Name != "" {
					e.name = req.Name
				}
			}
			a.entries = append(a.entries, e)
			return nil
		})
		files, _ := os.ReadDir(filepath.Join(a.root, "environments"))
		for _, f := range files {
			if f.IsDir() || filepath.Ext(f.Name()) != ".env" {
				continue
			}
			p := filepath.Join(a.root, "environments", f.Name())
			text, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			env := ParseEnv(strings.TrimSuffix(f.Name(), ".env"), string(text))
			env.Path = p
			a.envs = append(a.envs, env)
		}
		sort.Slice(a.envs, func(i, j int) bool { return a.envs[i].Name < a.envs[j].Name })
	}
	if a.active != "" && a.env() == nil {
		a.active = ""
	}
	a.showSidebar()
	a.showStatus()
	// an environment or a collection's file added, removed or changed shows in every tab: its
	// switcher, the values, what is inherited
	sig := a.active
	for _, dir := range a.dirs {
		if l := a.levels[dir]; l != nil {
			sig += "\x02" + dir + "\x02" + l.d.Format()
		}
	}
	for _, e := range a.envs {
		sig += "\x00" + e.Name
		for _, v := range e.Vars {
			sig += "\x01" + v.Name + "=" + v.Value
		}
	}
	if sig != a.envSig {
		a.envSig = sig
		for _, t := range a.tabs {
			a.showForm(t, "")
		}
	}
}

// env is the environment in use, or nil.
func (a *app) env() *Env {
	for _, e := range a.envs {
		if e.Name == a.active {
			return e
		}
	}
	return nil
}

// The environment in use is the user's choice, not the project's: it is kept in the extension's
// state folder, a line "PROJECT<TAB>NAME" per project.
func (a *app) activeFile() string {
	dir := os.Getenv("FLINT_STATE")
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "environments")
}

func (a *app) loadActive() string {
	text, err := os.ReadFile(a.activeFile())
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(string(text), "\n") {
		if p, name, ok := strings.Cut(l, "\t"); ok && p == a.project {
			return name
		}
	}
	return ""
}

func (a *app) saveActive() {
	file := a.activeFile()
	if file == "" || a.project == "" {
		return
	}
	var out []string
	if text, err := os.ReadFile(file); err == nil {
		for _, l := range strings.Split(string(text), "\n") {
			if p, _, ok := strings.Cut(l, "\t"); ok && p != a.project {
				out = append(out, l)
			}
		}
	}
	if a.active != "" {
		out = append(out, a.project+"\t"+a.active)
	}
	os.WriteFile(file, []byte(strings.Join(out, "\n")+"\n"), 0o600)
}

func (a *app) useEnvironment(name string) {
	if name == "-" {
		name = ""
	}
	a.active = name
	if name != "" && a.env() == nil {
		a.active = ""
		a.fail("There is no environment " + name + " in .flint/api/environments/")
	}
	a.saveActive()
	a.showStatus()
	a.listed = ""
	a.showSidebar()
	for _, t := range a.tabs {
		a.showForm(t, "")
	}
}

// writeFile replaces a file's content at once (a temporary file renamed over it).
func writeFile(path, text string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(text), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// ---- sending

// lookup gives the variables of the environment in use; secrets holds the values of its secrets,
// and mask shows a secret as its {{name}} instead (for what is drawn).
func (a *app) lookup(r *Request, env *Env, secrets map[string]string, mask bool) Lookup {
	depth := 0
	var look Lookup
	look = func(name string) (string, bool) {
		if v, ok := dynamic(name); ok {
			return v, true
		}
		v, ok := env.Var(name)
		if !ok {
			// not the environment's: the request's folder or collection may have it
			if r != nil {
				if val, ok := r.vars[name]; ok {
					// its value may name the environment's variables: "endpoint = {{base}}/graphql"
					if !strings.Contains(val, "{{") {
						return val, true
					}
					if depth >= 4 {
						return "", false // made of itself
					}
					depth++
					out, miss := Substitute(val, look)
					depth--
					return out, len(miss) == 0
				}
			}
			return "", false
		}
		if v.Secret {
			s, ok := secrets[name]
			if ok && mask {
				return "{{" + name + "}}", true
			}
			return s, ok
		}
		return v.Value, true
	}
	return look
}

// unresolved is the variables a request uses that the environment in use has no entry for.
func (a *app) unresolved(r *Request) []string {
	env := a.env()
	var out []string
	seen := map[string]bool{}
	var check func(text string, depth int)
	check = func(text string, depth int) {
		for _, n := range Refs(text) {
			if _, ok := dynamic(n); ok || seen[n] {
				continue
			}
			seen[n] = true
			if _, ok := env.Var(n); ok {
				continue
			}
			if val, ok := r.vars[n]; ok && depth < 4 {
				check(val, depth+1) // a collection's variable may name others
			} else {
				out = append(out, n)
			}
		}
	}
	check(varText(r), 0)
	return out
}

// effective is a request with what its collection and folders give it (see Inherit): what is
// checked, shown as sent, and sent.
func (a *app) effective(path string, r *Request) *Request {
	rel, err := filepath.Rel(a.root, path)
	if a.root == "" || err != nil || strings.HasPrefix(rel, "..") {
		return Inherit(r, nil)
	}
	return Inherit(r, chain(a.levels, filepath.ToSlash(rel)))
}

// varText is the parts of a request where {{variables}} are filled.
func varText(r *Request) string {
	return strings.Join([]string{r.URL, r.RPC, r.Headers, r.Body, r.Variables, r.Auth.Token, r.Auth.User, r.Auth.Password}, "\n")
}

// isRequestFile: a request file under the project's .flint/api/.
func (a *app) isRequestFile(path string) bool {
	if kindOf(path) == "" || a.root == "" {
		return false
	}
	rel, err := filepath.Rel(a.root, path)
	return err == nil && !strings.HasPrefix(rel, "..")
}

func braces(names []string) string {
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = "{{" + n + "}}"
	}
	return strings.Join(out, ", ")
}

func (a *app) envName() string {
	if a.active == "" {
		return "no environment is in use"
	}
	return "environment " + a.active
}

// send performs a request (or, with curl, only shows it as a curl command) and shows what came
// of it in the Response view. A request with variables that have no value is not sent.
func (a *app) send(path string, req *Request, curl bool) {
	if f := a.flights[path]; f != nil {
		f.cancel() // Send while it is being sent cancels it
		return
	}
	name := req.Name
	if name == "" {
		name = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}
	x := &exchange{path: path, name: name, kind: req.Kind}
	if req.Kind == KindGraphQL && !curl {
		// what no server accepts is not sent: a subscription, an object field with nothing under it
		doc, _ := ParseQuery(req.Query)
		for _, p := range Problems(doc, a.schemaOf(path, req)) {
			if p.Blocks {
				x.err = errors.New("not sent: " + p.Text)
				a.finish(x, nil, curl)
				return
			}
		}
	}
	req = a.effective(path, req)
	if miss := a.unresolved(req); len(miss) > 0 {
		x.err = &missingError{names: miss, env: a.envName()}
		a.finish(x, nil, curl)
		return
	}
	copyReq := *req
	env := a.env()
	var files *protoregistry.Files // a gRPC request's descriptors, as far as they are known
	if req.Kind == KindGRPC && !curl {
		var info string
		if files, info = a.grpcKnown(path, req); files == nil && req.ProtoFile != "" {
			x.err = errors.New("not sent: " + strings.TrimPrefix(info, "No services: "))
			a.finish(x, nil, curl)
			return
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	fl := &flight{path: path, cancel: cancel}
	if !curl {
		a.flights[path] = fl
		if a.ext.Has(flintext.FeatureProgress) {
			title := req.Method + " " + name
			if req.Kind == KindGRPC {
				title = "gRPC " + name
			}
			fl.prog, _ = a.ext.Progress("status", true, title)
		}
		a.tabsOf(path, func(t *tab) { a.showForm(t, "") })
	}
	go func() {
		defer cancel()
		secrets, missing := a.secrets(ctx, env, &copyReq)
		var resp *Response
		var err error
		shown, _, _ := Prepare(&copyReq, a.lookup(&copyReq, env, secrets, true))
		if len(missing) > 0 {
			err = &missingError{names: missing, env: a.envName(), secret: true}
		} else {
			var p *Prepared
			var miss []string
			p, miss, err = Prepare(&copyReq, a.lookup(&copyReq, env, secrets, false))
			switch {
			case len(miss) > 0:
				err = &missingError{names: miss, env: a.envName()}
			case err == nil && !curl && p.Kind == KindGRPC:
				if files == nil { // no .proto file and nothing kept: the server says what it has
					if files, err = a.reflectInto(ctx, p); err == nil {
						a.mu.Lock() // the tab has its methods now, while the call runs
						a.tabsOf(path, func(t *tab) { a.showForm(t, "") })
						a.mu.Unlock()
					}
				}
				if err == nil {
					resp, err = CallGRPC(ctx, p, files, func(r *Response) { a.streamed(x, fl, shown, r) })
				}
			case err == nil && !curl:
				resp, err = Do(ctx, p)
			}
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		x.shown, x.resp, x.err = shown, resp, err
		a.finish(x, fl, curl)
	}()
}

// streamed shows a call's messages as they come: the Response view follows, a few times a second.
func (a *app) streamed(x *exchange, fl *flight, shown *Prepared, r *Response) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.flights[x.path] != fl || time.Since(fl.drawn) < 150*time.Millisecond {
		return
	}
	fl.drawn = time.Now()
	part := *r
	part.Messages = append([]string(nil), r.Messages...)
	x.shown, x.resp = shown, &part
	reveal := a.shown != x
	a.shown, a.part = x, "body"
	a.showResponse(reveal)
}

// secrets is the values of the secrets a request uses, from the keychain (which may ask the user
// first), and the names of those that have none. It is called without the lock held.
func (a *app) secrets(ctx context.Context, env *Env, r *Request) (secrets map[string]string, missing []string) {
	secrets = map[string]string{}
	text := varText(r)
	for _, val := range r.vars { // a collection's variable may name a secret
		text += "\n" + val
	}
	for _, n := range Refs(text) {
		if v, ok := env.Var(n); ok && v.Secret {
			val, found, err := a.ext.SecretGetContext(ctx, secretKey(a.project, env.Name, n))
			if err != nil || !found {
				missing = append(missing, n)
				continue
			}
			secrets[n] = string(val)
		}
	}
	return secrets, missing
}

// missingError is a request that was not sent because variables have no value.
type missingError struct {
	names  []string
	env    string
	secret bool
}

func (e *missingError) Error() string {
	if e.secret {
		return "not sent: the secret " + braces(e.names) + " has no value yet (API: Set Secret)"
	}
	return "not sent: no value for " + braces(e.names) + " (" + e.env + ")"
}

// finish shows an exchange's outcome: the Response view, the request's tabs, a card for an error
// no tab shows.
func (a *app) finish(x *exchange, fl *flight, curl bool) {
	if fl != nil {
		if a.flights[x.path] == fl {
			delete(a.flights, x.path)
		}
		if fl.prog != 0 {
			a.ext.ProgressEnd(fl.prog)
		}
	}
	shownIn := false
	a.tabsOf(x.path, func(t *tab) {
		shownIn = true
		if !curl || x.err != nil {
			t.last = x
		}
		a.showForm(t, "")
	})
	if curl && x.err == nil {
		x.curl = true
		a.shown, a.part = x, "request"
		a.showResponse(true)
		return
	}
	if x.resp != nil {
		h := append([]*exchange{x}, a.hist[x.path]...)
		if len(h) > maxHistory {
			h = h[:maxHistory]
		}
		a.hist[x.path] = h
		a.sent++
		x.id = a.sent
		a.all = append([]*exchange{x}, a.all...)
		if len(a.all) > maxAllHistory {
			a.all = a.all[:maxAllHistory]
		}
		a.listed = ""
		a.showSidebar()
	}
	if _, ok := x.err.(*missingError); ok || x.err != nil && (x.err.Error() == "cancelled" || strings.HasPrefix(x.err.Error(), "not sent: ")) {
		if !shownIn {
			a.fail(x.name + ": " + x.err.Error())
		}
		return // nothing came back: the last response stays in the view
	}
	a.shown, a.part = x, "body"
	a.showResponse(true)
	if x.err != nil && !shownIn {
		a.fail(x.name + ": " + x.err.Error())
	}
}

// tabsOf calls f for every tab that edits the file.
func (a *app) tabsOf(path string, f func(*tab)) {
	for _, t := range a.tabs {
		if t.path == path {
			f(t)
		}
	}
}

// showResponse draws the exchange in the Response view; reveal also brings the view on screen.
func (a *app) showResponse(reveal bool) {
	if a.respView == 0 {
		return
	}
	p := flintext.NewPatch()
	if a.shown == nil {
		p.Doc("Send a request to see its response here: the status, time and size, then the body, the headers and the raw response.\n")
	} else {
		p.Doc(render(a.shown, a.part, a.hist[a.shown.path]))
	}
	if _, err := a.ext.PatchView(a.respView, p); err != nil {
		a.ext.Logf("response: %v", err)
	}
	if reveal {
		a.ext.ShowView("response", false)
	}
}

// ---- views

func (a *app) ViewOpen(ext *flintext.Ext, open flintext.ViewOpen) {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch open.Name {
	case "requests":
		a.sideView, a.listed = open.View, ""
		a.showSidebar()
	case "response":
		a.respView = open.View
		a.showResponse(false)
	}
}

func (a *app) ViewEvent(ext *flintext.Ext, view flintext.View, ev flintext.RetainedEvent) {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch {
	case view == a.sideView:
		a.sidebarEvent(ev)
	case view == a.respView:
		if ev.Kind != "link" || a.shown == nil {
			return
		}
		target, ok := strings.CutPrefix(string(ev.Body), "api:")
		if !ok {
			return
		}
		if n, ok := strings.CutPrefix(target, "history:"); ok {
			h := a.hist[a.shown.path]
			if i := atoi(n); i >= 0 && i < len(h) {
				a.shown, a.part = h[i], "body"
			}
		} else {
			a.part = target
		}
		a.showResponse(false)
	default:
		if t := a.tabs[view]; t != nil {
			a.formEvent(t, ev)
		} else if h := a.histTabs[view]; h != nil {
			a.histEvent(view, h, ev)
		} else if t := a.colTabs[view]; t != nil {
			a.settingsEvent(t, ev)
		}
	}
}

func atoi(s string) int {
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return -1
		}
		n = n*10 + int(c-'0')
	}
	if s == "" {
		return -1
	}
	return n
}
