package main

// Collections in the editor: what the sidebar's rows can do with the files (new, rename,
// duplicate, move, delete, all inside .flint/api/), and a collection's or folder's settings in
// a tab of fields.

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/flint-editor/extension-protocol/go/flintext"
)

// abs is the file or folder a path under .flint/api/ (with slashes) names, or "" where that
// would be outside it, the folder itself or the environments: nothing here touches those.
func (a *app) abs(rel string) string {
	rel = path.Clean(strings.Trim(rel, "/"))
	if a.root == "" || rel == "." || rel == ".." || strings.HasPrefix(rel, "../") || rel == "environments" || strings.HasPrefix(rel, "environments/") {
		return ""
	}
	return filepath.Join(a.root, filepath.FromSlash(rel))
}

// dirTitle is a folder as the questions name it: "collection billing", "folder billing/invoices".
func (a *app) dirTitle(dir string) string {
	if l := a.levels[dir]; l != nil && !strings.Contains(dir, "/") {
		return l.title()
	}
	if !strings.Contains(dir, "/") {
		return "collection " + dir
	}
	return "folder " + dir
}

// after shows the files as they now are: the sidebar, the open tabs.
func (a *app) after() {
	a.listed = ""
	a.scan()
	a.reloadTabs()
}

// ---- new

func (a *app) askNewCollection() {
	if !a.needProject() {
		return
	}
	a.ask("collection", flintext.QuickInput("New Collection").Placeholder("billing").
		Prompt("A folder under .flint/api/ with a collection.api file: its requests inherit its headers, auth and variables"))
}

func (a *app) newCollection(name string) {
	dir := slug(name)
	if name == "" || a.abs(dir) == "" {
		return
	}
	file := filepath.Join(a.abs(dir), collectionFile)
	if _, err := os.Stat(file); err == nil {
		a.ext.Toast("There is a collection " + dir + " already")
		return
	}
	if err := writeFile(file, (&Defaults{Name: name}).Format()); err != nil {
		a.fail("The collection was not made: " + err.Error())
		return
	}
	a.after()
	a.openSettings(dir)
}

func (a *app) askNewFolder(dir string) {
	if s := a.ask("folder", flintext.QuickInput("New Folder in "+a.dirTitle(dir)).Placeholder("invoices")); s != nil {
		s.name = dir
	}
}

func (a *app) newFolder(dir, name string) {
	p := a.abs(dir + "/" + slug(name))
	if name == "" || p == "" {
		return
	}
	if err := os.MkdirAll(p, 0o755); err != nil {
		a.fail("The folder was not made: " + err.Error())
		return
	}
	a.after()
}

var requestKinds = []struct{ ext, title, hint string }{
	{".http", "HTTP", "a method, a URL, headers and a body"},
	{".graphql", "GraphQL", "a query and its variables, with the Query Builder"},
	{".grpc", "gRPC", "a method of a service and its message"},
}

// askNewRequestIn asks for the kind of a new request, then its name; dir is the folder it goes
// in, "" for .flint/api/ itself.
func (a *app) askNewRequestIn(dir string) {
	if !a.needProject() {
		return
	}
	var items []*flintext.QuickItem
	for _, k := range requestKinds {
		items = append(items, flintext.NewQuickItem(k.ext, k.title).Desc(k.hint))
	}
	where := ".flint/api/"
	if dir != "" {
		where = a.dirTitle(dir)
	}
	if s := a.ask("request-kind", flintext.QuickPick("New Request in "+where).Placeholder("The kind of request").Items(items...)); s != nil {
		s.name = dir
	}
}

func (a *app) askNewRequestName(dir, ext string) {
	title, hint := "New HTTP Request", "get user"
	for _, k := range requestKinds {
		if k.ext == ext {
			title = "New " + k.title + " Request"
		}
	}
	if dir == "" {
		hint = "get user, or users/get user to put it in a folder"
	}
	if s := a.ask("request", flintext.QuickInput(title).Placeholder(hint).Prompt("Saved as a "+ext+" file under .flint/api/"+dir)); s != nil {
		s.name, s.env = dir, ext
	}
}

// ---- rename, duplicate, move, delete

// target is what a sidebar row's id names: a request file ("r:") or a folder ("d:").
func target(id string) (rel string, folder, ok bool) {
	if rel, ok := strings.CutPrefix(id, "r:"); ok {
		return rel, false, true
	}
	if rel, ok := strings.CutPrefix(id, "d:"); ok {
		return rel, true, true
	}
	return "", false, false
}

// nameOf is a row's name as it shows: the request's or collection's own, else the file's.
func (a *app) nameOf(rel string, folder bool) string {
	if folder {
		if l := a.levels[rel]; l != nil && l.d.Name != "" {
			return l.d.Name
		}
		return path.Base(rel)
	}
	for _, e := range a.entries {
		if e.rel == rel {
			return e.name
		}
	}
	return strings.TrimSuffix(path.Base(rel), path.Ext(rel))
}

func (a *app) askRename(id string) {
	rel, folder, ok := target(id)
	if !ok || a.abs(rel) == "" {
		return
	}
	name := a.nameOf(rel, folder)
	if s := a.ask("rename", flintext.QuickInput("Rename "+name).Value(0, name).Prompt("The file is renamed with it")); s != nil {
		s.name = id
	}
}

// rename gives a request or a folder another name: the "### name" line where the file has one
// to say it, and the file's or folder's own name.
func (a *app) rename(id, name string) {
	rel, folder, ok := target(id)
	from := a.abs(rel)
	if !ok || from == "" || name == "" || slug(name) == "" {
		return
	}
	to := filepath.Join(filepath.Dir(from), slug(name))
	if !folder {
		to += filepath.Ext(from)
	}
	if to != from {
		if _, err := os.Stat(to); err == nil {
			a.ext.Toast("There is a " + filepath.Base(to) + " there already")
			return
		}
		if err := os.Rename(from, to); err != nil {
			a.fail("Not renamed: " + err.Error())
			return
		}
		a.moved(from, to)
	}
	if folder {
		for _, file := range []string{collectionFile, folderFile} {
			if text, err := os.ReadFile(filepath.Join(to, file)); err == nil {
				d := ParseDefaults(string(text))
				d.Name = name
				writeFile(filepath.Join(to, file), d.Format())
			}
		}
	} else if text, err := os.ReadFile(to); err == nil {
		if req, err := ParseFile(to, string(text)); err == nil {
			req.Name = name
			writeFile(to, req.Format())
		}
	}
	a.after()
}

// moved keeps the open tabs with their files after a rename or a move.
func (a *app) moved(from, to string) {
	for _, t := range a.tabs {
		if t.path == from {
			t.path, t.written = to, ""
		} else if rest, ok := strings.CutPrefix(t.path, from+string(filepath.Separator)); ok {
			t.path, t.written = filepath.Join(to, rest), ""
		}
	}
	for _, t := range a.colTabs {
		full := filepath.Join(a.root, filepath.FromSlash(t.dir))
		if full == from {
			t.dir = a.rel(to)
		} else if rest, ok := strings.CutPrefix(full, from+string(filepath.Separator)); ok {
			t.dir = a.rel(filepath.Join(to, rest))
		}
	}
}

// duplicate copies a request beside itself as "name copy".
func (a *app) duplicate(id string) {
	rel, folder, ok := target(id)
	from := a.abs(rel)
	if !ok || folder || from == "" {
		return
	}
	text, err := os.ReadFile(from)
	if err != nil {
		a.fail("Not duplicated: " + err.Error())
		return
	}
	name := a.nameOf(rel, false) + " copy"
	ext := filepath.Ext(from)
	to := filepath.Join(filepath.Dir(from), slug(name)+ext)
	for n := 2; ; n++ {
		if _, err := os.Stat(to); err != nil {
			break
		}
		name = fmt.Sprintf("%s copy %d", a.nameOf(rel, false), n)
		to = filepath.Join(filepath.Dir(from), slug(name)+ext)
	}
	out := string(text)
	if req, err := ParseFile(from, out); err == nil {
		req.Name = name
		out = req.Format()
	}
	if err := writeFile(to, out); err != nil {
		a.fail("Not duplicated: " + err.Error())
		return
	}
	a.after()
	a.openRequest(to)
}

func (a *app) askMove(id string) {
	rel, folder, ok := target(id)
	if !ok || folder || a.abs(rel) == "" {
		return
	}
	here := path.Dir(rel)
	if here == "." {
		here = ""
	}
	items := []*flintext.QuickItem{}
	if here != "" {
		items = append(items, flintext.NewQuickItem("to:", ".flint/api/").Desc("in no collection"))
	}
	for _, dir := range a.dirs {
		if dir != here {
			items = append(items, flintext.NewQuickItem("to:"+dir, dir).Desc(a.dirTitle(dir)))
		}
	}
	if len(items) == 0 {
		a.ext.Toast("There is no other folder: make a collection first")
		return
	}
	if s := a.ask("move", flintext.QuickPick("Move "+a.nameOf(rel, false)+" to…").Items(items...)); s != nil {
		s.name = id
	}
}

func (a *app) move(id, dir string) {
	rel, _, ok := target(id)
	from := a.abs(rel)
	if !ok || from == "" {
		return
	}
	to := filepath.Join(a.root, filepath.FromSlash(dir), filepath.Base(from))
	if dir != "" && a.abs(dir) == "" {
		return
	}
	if _, err := os.Stat(to); err == nil {
		a.ext.Toast("There is a " + filepath.Base(to) + " there already")
		return
	}
	if err := os.Rename(from, to); err != nil {
		a.fail("Not moved: " + err.Error())
		return
	}
	a.moved(from, to)
	a.after()
}

func (a *app) askDelete(id string) {
	rel, folder, ok := target(id)
	if !ok || a.abs(rel) == "" {
		return
	}
	what, keep := "Delete "+a.nameOf(rel, false)+" ("+rel+")", "Keep it"
	if folder {
		n := 0
		for _, e := range a.entries {
			if strings.HasPrefix(e.rel, rel+"/") {
				n++
			}
		}
		what = fmt.Sprintf("Delete %s and its %s", a.dirTitle(rel), plural(n, "request"))
	}
	s := a.ask("delete", flintext.QuickPick(what+"?").Placeholder("The files are deleted from the project: Git has them if they were committed").
		Items(flintext.NewQuickItem("no", keep), flintext.NewQuickItem("yes", what).Icon("trash", "error")).Active("no"))
	if s != nil {
		s.name = id
	}
}

// remove deletes a request file or a folder with what is in it, inside .flint/api/ only.
func (a *app) remove(id string) {
	rel, folder, ok := target(id)
	p := a.abs(rel)
	if !ok || p == "" {
		return
	}
	// the path that is deleted is the one found again from the folder: no link leads out of it
	if real, err := filepath.EvalSymlinks(p); err != nil || !strings.HasPrefix(real, func() string { r, _ := filepath.EvalSymlinks(a.root); return r }()+string(filepath.Separator)) {
		a.fail("Not deleted: " + rel + " is not a file of .flint/api/")
		return
	}
	var err error
	if folder {
		err = os.RemoveAll(p)
	} else {
		err = os.Remove(p)
	}
	if err != nil {
		a.fail("Not deleted: " + err.Error())
		return
	}
	a.after()
}

// ---- a collection's or folder's settings, in a tab

type colTab struct {
	view flintext.View
	dir  string // under .flint/api/, with slashes
	d    *Defaults
	seq  map[string]int64
	note string // why it was not saved
}

func (a *app) levelFile(dir string) string {
	name := folderFile
	if !strings.Contains(dir, "/") {
		name = collectionFile
	}
	return filepath.Join(a.root, filepath.FromSlash(dir), name)
}

// openSettings opens the settings of a folder: its collection.api (a top-level folder) or
// folder.api, which is written with the first change.
func (a *app) openSettings(dir string) {
	if a.abs(dir) == "" {
		return
	}
	for _, t := range a.colTabs {
		if t.dir == dir {
			a.ext.Toast("The settings of " + a.dirTitle(dir) + " are open in a tab already")
			return
		}
	}
	t := &colTab{dir: dir, d: &Defaults{}, seq: map[string]int64{}}
	if text, err := os.ReadFile(a.levelFile(dir)); err == nil {
		t.d = ParseDefaults(string(text))
	}
	view, err := a.ext.TabView("form", a.settingsTitle(t))
	if err != nil {
		a.fail("Cannot open a tab for the settings: " + err.Error())
		return
	}
	t.view = view
	a.colTabs[view] = t
	a.showSettings(t, "")
}

func (a *app) settingsTitle(t *colTab) string {
	name := t.d.Name
	if name == "" {
		name = path.Base(t.dir)
	}
	return name + " settings"
}

func (a *app) showSettings(t *colTab, editing string) {
	d := t.d
	val := func(f *formField, v string) *formField {
		if f.Key == editing && f.Type != "select" {
			return f
		}
		return f.Value(t.seq[f.Key], v)
	}
	kind, file := "Folder", folderFile
	if !strings.Contains(t.dir, "/") {
		kind, file = "Collection", collectionFile
	}
	n := 0
	for _, e := range a.entries {
		if strings.HasPrefix(e.rel, t.dir+"/") {
			n++
		}
	}
	typ := d.Auth.Type
	if typ == "" {
		typ = authNotSet
	}
	fields := []*formField{
		val(newField("name", "text", 1, 8, kind+" name"), d.Name).Placeholder(path.Base(t.dir)),
		newField("text", "button", 1, 4, "Open as Text"),
		newField("info", "label", 2, 12, fmt.Sprintf("%s/%s · a plain text file in the project · %s inherit what it says", t.dir, file, plural(n, "request"))),
		val(newField("description", "area", 3, 12, "Description"), d.Description).Lines(3),
		val(newField("authtype", "select", 4, 3, "Auth of its requests"), typ).Options(authNotSet, AuthNone, AuthBearer, AuthBasic),
	}
	switch d.Auth.Type {
	case AuthBearer:
		fields = append(fields, val(newField("token", "text", 4, 9, "Token"), d.Auth.Token).Placeholder("{{token}}"))
	case AuthBasic:
		fields = append(fields, val(newField("user", "text", 4, 4, "User"), d.Auth.User),
			val(newField("password", "text", 4, 5, "Password"), d.Auth.Password).Placeholder("{{password}}"))
	case AuthNone:
		fields = append(fields, newField("authhint", "label", 4, 9, "No Authorization header, whatever is said above this folder."))
	default:
		fields = append(fields, newField("authhint", "label", 4, 9, "Nothing is said here: a request has its own auth, or what is said above."))
	}
	fields = append(fields,
		val(newField("headers", "area", 5, 12, "Headers of its requests (a gRPC call's metadata): Name: value, one a line; a line starting with # is off"), d.Headers).
			Placeholder("Accept: application/json").Lines(6),
		val(newField("variables", "area", 6, 12, "Variables: name = value, one a line. The environment in use wins where it has the same name"), d.Variables).
			Placeholder("base = https://example.com").Lines(6),
		newField("order", "label", 7, 12, "A request's own value wins, then its folder's, then its collection's. A token or a password belongs in an environment's secret: name it here, as {{token}}."))
	if t.note != "" {
		fields = append(fields, newField("note", "label", 8, 12, "").Msg("error", t.note))
	}
	p := flintext.NewPatch().Title(a.settingsTitle(t))
	formOp(p, fields)
	if _, err := a.ext.PatchView(t.view, p); err != nil {
		a.ext.Logf("settings %s: %v", t.dir, err)
	}
}

const authNotSet = "(not set)"

func (a *app) settingsEvent(t *colTab, ev flintext.RetainedEvent) {
	switch ev.Kind {
	case "closed":
		delete(a.colTabs, t.view)
	case "press":
		if ev.Key == "text" {
			if _, err := os.Stat(a.levelFile(t.dir)); err != nil {
				writeFile(a.levelFile(t.dir), t.d.Format())
			}
			a.ext.Open(a.levelFile(t.dir), flintext.Pos{})
		}
	case "change":
		t.seq[ev.Key] = ev.Seq
		v := string(ev.Body)
		d := t.d
		switch ev.Key {
		case "name":
			d.Name = oneLine(v)
		case "description":
			d.Description = v
		case "authtype":
			d.Auth.Type = v
			if v == authNotSet {
				d.Auth = Auth{}
			}
		case "token":
			d.Auth.Token = v
		case "user":
			d.Auth.User = v
		case "password":
			d.Auth.Password = v
		case "headers":
			d.Headers = v
		case "variables":
			d.Variables = v
		default:
			return
		}
		t.note = ""
		if err := writeFile(a.levelFile(t.dir), d.Format()); err != nil {
			t.note = "Not saved: " + err.Error()
		}
		a.showSettings(t, ev.Key)
		a.listed = ""
		a.scan() // the requests under it show what they inherit now
	}
}

// reloadSettings reads again the files of open settings tabs that changed on disk.
func (a *app) reloadSettings() {
	for _, t := range a.colTabs {
		text, err := os.ReadFile(a.levelFile(t.dir))
		if err != nil || string(text) == t.d.Format() {
			continue
		}
		t.d = ParseDefaults(string(text))
		a.showSettings(t, "")
	}
}
