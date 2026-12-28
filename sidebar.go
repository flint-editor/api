package main

// The sidebar: a tree in the panel bar. Collections (the folders of .flint/api/) with their
// requests, then the environments with the one in use checked. A request's row opens its tab;
// its buttons send it or open its file as text.

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/flint-editor/extension-protocol/go/flintext"
)

// methodColor is a method's color in the sidebar.
func methodColor(m string) flintext.ViewColor {
	switch m {
	case "GET", "HEAD", "OPTIONS":
		return flintext.ViewSuccess
	case "POST":
		return flintext.ViewWarning
	case "PUT", "PATCH":
		return flintext.ViewMod
	case "DELETE":
		return flintext.ViewError
	}
	return flintext.ViewMuted
}

// showSidebar patches the tree when what it lists changed.
func (a *app) showSidebar() {
	if a.sideView == 0 {
		return
	}
	var sig strings.Builder
	fmt.Fprintf(&sig, "%s|%s|", a.root, a.active)
	for _, e := range a.entries {
		fmt.Fprintf(&sig, "%s\x00%s\x00%s\x00%s\n", e.rel, e.name, e.method, e.bad)
	}
	for _, e := range a.envs {
		fmt.Fprintf(&sig, "env %s %d\n", e.Name, len(e.Vars))
	}
	for _, dir := range a.dirs {
		name := ""
		if l := a.levels[dir]; l != nil {
			name = "\x00" + l.d.Name
		}
		fmt.Fprintf(&sig, "dir %s%s\n", dir, name)
	}
	if sig.String() == a.listed {
		return
	}
	p := flintext.NewPatch().
		Action("new", "plus", flintext.WhereTitle, "New Request").
		Action("newcol", "folder", flintext.WhereTitle, "New Collection").
		Action("newreq", "plus", flintext.WhereNode, "New Request").
		Action("settings", "gear", flintext.WhereNode, "Settings").
		Action("env", "gear", flintext.WhereTitle, "Switch Environment").
		Action("refresh", "refresh", flintext.WhereTitle, "Refresh").
		Action("send", "arrow-up", flintext.WhereNode, "Send").
		Action("text", "file", flintext.WhereNode, "Open as Text").
		Action("secret", "pin", flintext.WhereNode, "Set a Secret's Value").
		Action("reload", "refresh", flintext.WhereNode, "Load the Schema Again")
	switch {
	case a.root == "":
		p.Message("").State("empty", "Open a folder to keep requests in it, as files under .flint/api/.")
	case len(a.entries) == 0 && len(a.envs) == 0 && len(a.dirs) == 0:
		p.Message("").State("empty", "No requests yet. A request is a plain text file under .flint/api/.", "new")
	default:
		if a.active != "" {
			p.Message("Environment: " + a.active)
		} else {
			p.Message("No environment in use")
		}
		a.tree(p)
	}
	if _, err := a.ext.PatchView(a.sideView, p); err != nil {
		a.ext.Logf("sidebar: %v", err)
		return
	}
	a.listed = sig.String()
}

// tree lists the folders and requests, then the environments.
func (a *app) tree(p *flintext.Patch) {
	kids := map[string][]*flintext.Node{} // by the folder's path under .flint/api, "" the root
	dirs := map[string]bool{"": true}
	var order []string
	var addDir func(dir string)
	addDir = func(dir string) {
		if dirs[dir] {
			return
		}
		dirs[dir] = true
		parent := path.Dir(dir)
		if parent == "." {
			parent = ""
		}
		addDir(parent)
		order = append(order, dir)
		n := flintext.NewNode("d:"+dir, path.Base(dir)).WithKids(flintext.KidsOpen).Icon("folder", "").
			Inline("newreq", "settings").Context("folder")
		if l := a.levels[dir]; l != nil {
			// a folder with a collection (or folder) file: its name, and what its requests inherit
			if l.d.Name != "" {
				n = flintext.NewNode("d:"+dir, l.d.Name).WithKids(flintext.KidsOpen).
					Inline("newreq", "settings").Context("folder")
			}
			var has []string
			if l.d.Auth.Type != "" {
				has = append(has, "auth")
			}
			if c := len((&Request{Headers: l.d.Headers}).HeaderList()); c > 0 {
				has = append(has, plural(c, "header"))
			}
			if c := len(l.d.Vars()); c > 0 {
				has = append(has, plural(c, "variable"))
			}
			n.Icon("folder", flintext.ViewAccent).Desc(strings.Join(has, ", ")).Tip(l.file)
		}
		kids[parent] = append(kids[parent], n)
	}
	for _, dir := range a.dirs { // a folder without requests is listed too
		addDir(dir)
	}
	entries := append([]*entry(nil), a.entries...)
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].rel < entries[j].rel })
	for _, e := range entries {
		dir := path.Dir(e.rel)
		if dir == "." {
			dir = ""
		}
		addDir(dir)
		n := flintext.NewNode("r:"+e.rel, e.name).Tip(e.path).Command("open_request", []byte(e.path)).
			Inline("send", "text").Context("request")
		if e.bad != "" {
			n.Desc(e.bad).Icon("dot", flintext.ViewError)
		} else {
			n.Desc(e.method).Icon("dot", methodColor(e.method))
			if e.method == "GQL" {
				n.Icon("dot", "c5")
			}
			if e.method == "gRPC" {
				n.Icon("dot", "c6")
			}
		}
		kids[dir] = append(kids[dir], n)
	}
	// folders before requests in each folder
	for dir, ns := range kids {
		sort.SliceStable(ns, func(i, j int) bool { return ns[i].Kids != flintext.KidsLeaf && ns[j].Kids == flintext.KidsLeaf })
		kids[dir] = ns
	}
	envs := []*flintext.Node{}
	for _, e := range a.envs {
		n := flintext.NewNode("e:"+e.Name, e.Name).Tip(e.Path).Command("use_environment", []byte(e.Name)).Inline("text")
		secrets := 0
		for _, v := range e.Vars {
			if v.Secret {
				secrets++
			}
		}
		if secrets > 0 {
			n.Inline("secret", "text").Menu("text", "secret")
		}
		if e.Name == a.active {
			n.Icon("check", flintext.ViewSuccess).Desc("in use")
		} else {
			n.Icon("dot", flintext.ViewMuted).Desc(fmt.Sprintf("%d variables", len(e.Vars)))
		}
		envs = append(envs, n)
	}
	if len(envs) == 0 {
		envs = append(envs, flintext.NewNode("e-new", "New environment…").Icon("plus", flintext.ViewMuted).
			Command("new_environment", nil))
	} else if a.active != "" {
		envs = append(envs, flintext.NewNode("e-none", "No environment").Icon("close", flintext.ViewMuted).
			Command("use_environment", []byte("-")))
	}
	root := append(kids[""], flintext.NewNode("envs", "Environments").WithKids(flintext.KidsOpen).Icon("gear", ""))
	hist := a.historyNodes()
	if len(hist) > 0 {
		root = append(root, flintext.NewNode("hist", "History").WithKids(flintext.KidsOpen).Icon("list", "").
			Desc(plural(len(hist), "send")))
	}
	if b := a.builderNode(); b != nil {
		// the builder of the GraphQL request on screen comes first: it is what is being worked on
		root = append([]*flintext.Node{b}, root...)
	}
	p.Kids(nil, root, false)
	a.builderOps(p)
	for _, dir := range order {
		p.Kids([]byte("d:"+dir), kids[dir], false)
	}
	p.Kids([]byte("envs"), envs, false)
	if len(hist) > 0 {
		p.Kids([]byte("hist"), hist, false)
	}
}

func (a *app) sidebarEvent(ev flintext.RetainedEvent) {
	if a.builderEvent(ev) || ev.Kind != "action" {
		return
	}
	a.rowAction(ev.Key, string(ev.ID()))
}

// rowAction is an action of the sidebar's title or of a row (id): a button on it, or an item of
// its menu, which the manifest's [menu.view_item] lists (a row's menu is flint's to draw).
func (a *app) rowAction(key, id string) {
	switch key {
	case "new":
		a.askNewRequestIn("")
	case "newcol":
		a.askNewCollection()
	case "newreq":
		if dir, ok := strings.CutPrefix(id, "d:"); ok {
			a.askNewRequestIn(dir)
		}
	case "newfolder":
		if dir, ok := strings.CutPrefix(id, "d:"); ok {
			a.askNewFolder(dir)
		}
	case "settings":
		if dir, ok := strings.CutPrefix(id, "d:"); ok {
			a.openSettings(dir)
		}
	case "rename":
		a.askRename(id)
	case "duplicate":
		a.duplicate(id)
	case "move":
		a.askMove(id)
	case "delete":
		a.askDelete(id)
	case "env":
		a.askEnvironment()
	case "refresh":
		a.listed = ""
		a.scan()
		a.reloadTabs()
	case "send":
		if rel, ok := strings.CutPrefix(id, "r:"); ok {
			p := filepath.Join(a.root, filepath.FromSlash(rel))
			text, err := os.ReadFile(p)
			if err != nil {
				a.fail(err.Error())
				return
			}
			req, err := ParseFile(p, string(text))
			if err != nil {
				a.fail(rel + ": " + err.Error())
				return
			}
			a.send(p, req, false)
		}
	case "text":
		if rel, ok := strings.CutPrefix(id, "r:"); ok {
			a.ext.Open(filepath.Join(a.root, filepath.FromSlash(rel)), flintext.Pos{})
		} else if name, ok := strings.CutPrefix(id, "e:"); ok {
			a.ext.Open(filepath.Join(a.root, "environments", name+".env"), flintext.Pos{})
		}
	case "secret":
		if name, ok := strings.CutPrefix(id, "e:"); ok {
			a.askSecretOf(name)
		}
	}
}
