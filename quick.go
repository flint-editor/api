package main

// The questions asked in flint's quick input: a new request's name, a new environment's name,
// which environment to use, and a secret's value (typed masked, kept in the keychain).

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/flint-editor/extension-protocol/go/flintext"
)

// quickState is the question on screen.
type quickState struct {
	q    int64
	kind string // request, environment, use, secret-name, secret-value
	env  string
	name string
	view flintext.View // gql-value: the request tab
}

func (a *app) ask(kind string, step *flintext.QuickStep) *quickState {
	if a.quick != nil {
		a.ext.QuickClose(a.quick.q)
		a.quick = nil
	}
	q, err := a.ext.Quick(step)
	if err != nil {
		a.ext.Toast("API Client: " + err.Error())
		return nil
	}
	a.quick = &quickState{q: q, kind: kind}
	return a.quick
}

func (a *app) needProject() bool {
	if a.root == "" {
		a.ext.Toast("Open a folder first: requests are files in the project")
		return false
	}
	return true
}

func (a *app) askNewEnvironment() {
	if !a.needProject() {
		return
	}
	a.ask("environment", flintext.QuickInput("New Environment").Placeholder("local").
		Prompt("The environment is saved as .flint/api/environments/NAME.env"))
}

func (a *app) askEnvironment() {
	if !a.needProject() {
		return
	}
	items := []*flintext.QuickItem{}
	for _, e := range a.envs {
		it := flintext.NewQuickItem("e:"+e.Name, e.Name).Desc(a.rel(e.Path))
		if e.Name == a.active {
			it.Desc("in use").Icon("check", "success")
		}
		items = append(items, it)
	}
	items = append(items, flintext.NewQuickItem("none", "No environment").Always(),
		flintext.NewQuickItem("new", "New environment…").Icon("plus", "muted").Always())
	step := flintext.QuickPick("Environment").Placeholder("Choose the environment whose variables fill {{names}}").Items(items...)
	if a.active != "" {
		step.Active("e:" + a.active)
	}
	a.ask("use", step)
}

func (a *app) askSecret() {
	if a.env() == nil {
		a.ext.Toast("Choose an environment first: a secret belongs to one")
		return
	}
	a.askSecretOf(a.active)
}

// askSecretOf asks which of an environment's secrets to set, then its value.
func (a *app) askSecretOf(envName string) {
	var env *Env
	for _, e := range a.envs {
		if e.Name == envName {
			env = e
		}
	}
	if env == nil {
		return
	}
	var items []*flintext.QuickItem
	for _, v := range env.Vars {
		if v.Secret {
			items = append(items, flintext.NewQuickItem(v.Name, v.Name).Desc("{{"+v.Name+"}}"))
		}
	}
	if len(items) == 0 {
		a.ext.Toast("Declare a secret in " + a.rel(env.Path) + " first: a line \"# @secret token\"")
		return
	}
	if len(items) == 1 {
		a.askSecretValue(env.Name, string(env.Vars[indexSecret(env)].Name))
		return
	}
	if s := a.ask("secret-name", flintext.QuickPick("Set a Secret of "+env.Name).Items(items...)); s != nil {
		s.env = env.Name
	}
}

func indexSecret(e *Env) int {
	for i, v := range e.Vars {
		if v.Secret {
			return i
		}
	}
	return 0
}

func (a *app) askSecretValue(env, name string) {
	s := a.ask("secret-value", flintext.QuickInput("Value of {{"+name+"}} in "+env).Flags("password").
		Prompt("Kept in your keychain, not in the environment's file. Empty forgets it."))
	if s != nil {
		s.env, s.name = env, name
	}
}

func (a *app) QuickEvent(ext *flintext.Ext, ev flintext.QuickEvent) {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.quick
	if s == nil || s.q != ev.Q {
		return
	}
	switch ev.Kind {
	case "hide":
		a.quick = nil
		return
	case "accept":
	default:
		return
	}
	a.quick = nil
	ext.QuickClose(s.q)
	text := strings.TrimSpace(ev.Text)
	id := ""
	if len(ev.IDs) > 0 {
		id = ev.IDs[0]
	}
	switch s.kind {
	case "request":
		a.newRequest(s.name, text+strings.TrimPrefix(s.env, ".http"))
	case "request-kind":
		if id != "" {
			a.askNewRequestName(s.name, id)
		}
	case "collection":
		a.newCollection(text)
	case "folder":
		a.newFolder(s.name, text)
	case "rename":
		a.rename(s.name, text)
	case "move":
		if dir, ok := strings.CutPrefix(id, "to:"); ok {
			a.move(s.name, dir)
		}
	case "delete":
		if id == "yes" {
			a.remove(s.name)
		}
	case "environment":
		a.newEnvironment(text)
	case "curl":
		if t := a.tabs[s.view]; t != nil {
			a.importCurl(t, text)
		}
	case "use":
		switch {
		case id == "new":
			a.askNewEnvironment()
		case id == "none":
			a.useEnvironment("")
		case strings.HasPrefix(id, "e:"):
			a.useEnvironment(strings.TrimPrefix(id, "e:"))
		}
	case "gql-value":
		if t := a.tabs[s.view]; t != nil {
			switch {
			case id == "none":
				a.setVariable(t, s.name, "", "")
			case strings.HasPrefix(id, "v:"):
				a.setVariable(t, s.name, strings.TrimPrefix(id, "v:"), "")
			default:
				a.setVariable(t, s.name, ev.Text, "")
			}
		}
	case "secret-name":
		if id != "" {
			a.askSecretValue(s.env, id)
		}
	case "secret-value":
		key := secretKey(a.project, s.env, s.name)
		var err error
		if ev.Text == "" {
			err = ext.SecretDeleteContext(context.Background(), key)
		} else {
			err = ext.SecretSetContext(context.Background(), key, []byte(ev.Text))
		}
		switch {
		case err != nil:
			a.fail("The secret was not saved: " + err.Error())
		case ev.Text == "":
			ext.Toast("{{" + s.name + "}} of " + s.env + " was forgotten")
		default:
			ext.Toast("{{" + s.name + "}} of " + s.env + " is in your keychain")
		}
	}
}

// newRequest makes a request file in a folder (base, under .flint/api/; "" is that folder itself)
// from a name ("folder/name" puts it in a folder below; ".graphql" or ".grpc" at its end says
// the kind) and opens it.
func (a *app) newRequest(base, name string) {
	if name == "" || strings.HasPrefix(name, ".") || base != "" && a.abs(base) == "" {
		return
	}
	parts := strings.Split(filepath.ToSlash(name), "/")
	title := strings.TrimSpace(parts[len(parts)-1])
	dir := filepath.Join(a.root, filepath.FromSlash(base))
	for _, p := range parts[:len(parts)-1] {
		if p = slug(p); p != "" {
			dir = filepath.Join(dir, p)
		}
	}
	ext := ".http"
	if base, ok := strings.CutSuffix(title, ".graphql"); ok {
		title, ext = strings.TrimSpace(base), ".graphql" // "invoices.graphql" is a GraphQL request
	}
	if base, ok := strings.CutSuffix(title, ".grpc"); ok {
		title, ext = strings.TrimSpace(base), ".grpc" // "greet.grpc" is a gRPC request
	}
	path := filepath.Join(dir, slug(title)+ext)
	if _, err := os.Stat(path); err == nil {
		a.ext.Toast(a.rel(path) + " exists: opening it")
		a.openRequest(path)
		return
	}
	url := "https://example.com/"
	if _, ok := a.env().Var("base"); ok {
		url = "{{base}}/"
	} else if _, ok := a.effective(path, &Request{}).vars["base"]; ok {
		url = "{{base}}/" // the collection's
	}
	req := &Request{Kind: KindHTTP, Name: title, Method: "GET", URL: url, BodyType: BodyNone}
	if ext == ".graphql" {
		req.Kind, req.Method, req.URL = KindGraphQL, "POST", url+"graphql"
	}
	if ext == ".grpc" {
		req.Kind, req.Method, req.URL, req.TLS = KindGRPC, "GRPC", "localhost:50051", TLSOff
		if _, ok := a.env().Var("grpc"); ok {
			req.URL, req.TLS = "{{grpc}}", ""
		}
	}
	if err := writeFile(path, req.Format()); err != nil {
		a.fail("The request was not saved: " + err.Error())
		return
	}
	a.scan()
	a.openRequest(path)
}

// newEnvironment makes an environment file, uses it and opens it as text.
func (a *app) newEnvironment(name string) {
	name = slug(name)
	if name == "" {
		return
	}
	path := filepath.Join(a.root, "environments", name+".env")
	if _, err := os.Stat(path); err != nil {
		text := "# Variables of the " + name + " environment: name = value. A request uses one as {{name}}.\n" +
			"base = http://localhost:8080\n\n" +
			"# A secret has a name here and its value in your keychain (API: Set Secret), never in this file:\n" +
			"# @secret token\n"
		if err := writeFile(path, text); err != nil {
			a.fail("The environment was not saved: " + err.Error())
			return
		}
	}
	a.scan()
	a.useEnvironment(name)
	a.ext.Open(path, flintext.Pos{})
}
