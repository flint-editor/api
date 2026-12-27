package main

// Collections. A top-level folder under .flint/api/ with a collection.api file in it is a
// collection; a folder below it may have a folder.api of the same form. The file names the
// collection and holds what its requests inherit: headers (a gRPC call's metadata), auth and
// variables. A request's own value wins over its folder's, the folder's over the collection's;
// the environment's variables win over both.

import (
	"path"
	"strings"
)

const (
	collectionFile = "collection.api"
	folderFile     = "folder.api"
)

// Defaults is a collection.api or folder.api file.
type Defaults struct {
	Name        string   // the "### name" line; "" takes the folder's name
	Description string   // the comment lines, without their "# "
	Notes       []string // "# @setting" lines this version does not know, as written
	Auth        Auth     // Type "" says nothing: the level above decides
	Headers     string   // the [headers] block as written: "Name: value" lines, "#" lines are off
	Variables   string   // the [variables] block as written: "name = value" lines
}

// ParseDefaults reads a collection or folder file. Nothing in it is an error: a line it cannot
// place is kept with the block it stands in.
func ParseDefaults(text string) *Defaults {
	d := &Defaults{}
	section := ""
	var desc, headers, vars []string
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		l := strings.TrimSpace(line)
		switch strings.ToLower(l) {
		case "[headers]", "[metadata]":
			section = "headers"
			continue
		case "[variables]":
			section = "variables"
			continue
		}
		switch section {
		case "headers":
			headers = append(headers, strings.TrimRight(line, " \t"))
		case "variables":
			vars = append(vars, strings.TrimRight(line, " \t"))
		default:
			switch {
			case l == "":
			case strings.HasPrefix(l, "###"):
				d.Name = strings.TrimSpace(l[3:])
			case strings.HasPrefix(l, "# @") || strings.HasPrefix(l, "#@"):
				key, val, _ := strings.Cut(strings.TrimSpace(l[strings.IndexByte(l, '@')+1:]), " ")
				if key == "auth" {
					d.Auth = parseAuth(strings.TrimSpace(val))
				} else {
					d.Notes = append(d.Notes, l)
				}
			case strings.HasPrefix(l, "#"):
				desc = append(desc, strings.TrimSpace(l[1:]))
			default:
				headers = append(headers, l) // a header before any [section]
			}
		}
	}
	d.Description = strings.Join(desc, "\n")
	d.Headers = strings.Trim(strings.Join(headers, "\n"), "\n")
	d.Variables = strings.Trim(strings.Join(vars, "\n"), "\n")
	return d
}

// Format is the file's text.
func (d *Defaults) Format() string {
	var b strings.Builder
	if d.Name != "" {
		b.WriteString("### " + oneLine(d.Name) + "\n")
	}
	for _, l := range strings.Split(d.Description, "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "@") && !strings.HasPrefix(l, "##") {
			b.WriteString("# " + l + "\n")
		}
	}
	for _, n := range d.Notes {
		b.WriteString(n + "\n")
	}
	switch d.Auth.Type {
	case AuthNone:
		b.WriteString("# @auth none\n")
	case AuthBearer:
		b.WriteString("# @auth bearer " + oneLine(d.Auth.Token) + "\n")
	case AuthBasic:
		b.WriteString(strings.TrimRight("# @auth basic "+firstField(d.Auth.User)+" "+oneLine(d.Auth.Password), " ") + "\n")
	}
	block := func(title, text string) {
		var lines []string
		for _, l := range strings.Split(text, "\n") {
			if t := strings.TrimSpace(l); t != "" && !(strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]")) {
				lines = append(lines, strings.TrimRight(l, " \t\r"))
			}
		}
		if len(lines) > 0 {
			if b.Len() > 0 {
				b.WriteString("\n")
			}
			b.WriteString(title + "\n" + strings.Join(lines, "\n") + "\n")
		}
	}
	block("[headers]", d.Headers)
	block("[variables]", d.Variables)
	return b.String()
}

// Vars is the [variables] block's variables.
func (d *Defaults) Vars() []Var { return ParseEnv("", d.Variables).Vars }

// level is a folder of the tree that has a collection or folder file.
type level struct {
	dir  string // under .flint/api/, with slashes
	file string // absolute
	d    *Defaults
}

// title is the level as the request tab names it: "collection billing", "folder invoices".
func (l *level) title() string {
	name := l.d.Name
	if name == "" {
		name = path.Base(l.dir)
	}
	if strings.Contains(l.dir, "/") {
		return "folder " + name
	}
	return "collection " + name
}

// origin is a value a request has from a level above it.
type origin struct {
	What  string // the header's name, "Authorization" for auth
	Value string
	From  string // the level's title
}

// chain is the levels a request file (a path under .flint/api/ with slashes) inherits from, the
// collection first.
func chain(levels map[string]*level, rel string) []*level {
	var out []*level
	dir := path.Dir(rel)
	if dir == "." {
		return nil
	}
	parts := strings.Split(dir, "/")
	for i := range parts {
		if l := levels[strings.Join(parts[:i+1], "/")]; l != nil {
			out = append(out, l)
		}
	}
	return out
}

// headerNames is the names a header block speaks of, in lower case: its headers, and those it
// switches off with a "#" line.
func blockNames(block string) map[string]bool {
	names := map[string]bool{}
	for _, l := range strings.Split(block, "\n") {
		l = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), "#"))
		if name, _, ok := strings.Cut(l, ":"); ok && strings.TrimSpace(name) != "" {
			names[strings.ToLower(strings.TrimSpace(name))] = true
		}
	}
	return names
}

// Inherit gives a request what the levels above it say and it does not: their headers (one the
// request names, even switched off with "#", stays the request's), the nearest auth where the
// request has none of its own, and their variables. The request given is not changed.
func Inherit(r *Request, levels []*level) *Request {
	e := *r
	e.inherit, e.vars, e.varFrom = nil, map[string]string{}, map[string]string{}
	taken := blockNames(r.Headers)
	var lines []string
	for i := len(levels) - 1; i >= 0; i-- { // the nearest level first: it wins over those above
		l := levels[i]
		for _, h := range (&Request{Headers: l.d.Headers}).HeaderList() {
			if name := strings.ToLower(h.Name); !taken[name] {
				taken[name] = true
				lines = append(lines, h.Name+": "+h.Value)
				e.inherit = append(e.inherit, origin{h.Name, h.Value, l.title()})
			}
		}
		if e.Auth.Type == "" && l.d.Auth.Type != "" {
			e.Auth = l.d.Auth
			e.inherit = append(e.inherit, origin{"Authorization", authText(l.d.Auth), l.title()})
		}
		for _, v := range l.d.Vars() {
			if _, ok := e.vars[v.Name]; !ok {
				e.vars[v.Name], e.varFrom[v.Name] = v.Value, l.title()
			}
		}
	}
	if len(lines) > 0 {
		e.Headers = strings.Trim(strings.Join(lines, "\n")+"\n"+r.Headers, "\n")
	}
	return &e
}

// authText is an auth setting in a few words.
func authText(a Auth) string {
	switch a.Type {
	case AuthBearer:
		return "bearer " + a.Token
	case AuthBasic:
		return "basic " + a.User
	case AuthNone:
		return "none"
	}
	return ""
}
