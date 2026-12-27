package main

// Environments: .flint/api/environments/NAME.env, "name = value" lines that fill {{name}} in a
// request's URL, headers, body and auth. A secret is declared by name ("# @secret token") and its
// value is kept by flint in the system keychain, never in the file.

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Var is a variable of an environment.
type Var struct {
	Name   string
	Value  string
	Secret bool // the value is in the keychain
}

// Env is an environment file.
type Env struct {
	Name string
	Path string
	Vars []Var
}

var varName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]*$`)

// ParseEnv reads an environment file's text.
func ParseEnv(name, text string) *Env {
	e := &Env{Name: name}
	seen := map[string]int{}
	put := func(v Var) {
		if i, ok := seen[v.Name]; ok {
			e.Vars[i] = v
			return
		}
		seen[v.Name] = len(e.Vars)
		e.Vars = append(e.Vars, v)
	}
	for _, l := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		l = strings.TrimSpace(l)
		if rest, ok := strings.CutPrefix(l, "# @secret"); ok {
			for _, n := range strings.Fields(rest) {
				if varName.MatchString(n) {
					put(Var{Name: n, Secret: true})
				}
			}
			continue
		}
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		n, v, ok := strings.Cut(l, "=")
		n = strings.TrimSpace(n)
		if !ok || !varName.MatchString(n) {
			continue
		}
		put(Var{Name: n, Value: strings.TrimSpace(v)})
	}
	return e
}

// Var is the variable of that name.
func (e *Env) Var(name string) (Var, bool) {
	if e != nil {
		for _, v := range e.Vars {
			if v.Name == name {
				return v, true
			}
		}
	}
	return Var{}, false
}

var varRef = regexp.MustCompile(`\{\{\s*(\$?[A-Za-z_][A-Za-z0-9_.-]*)\s*\}\}`)

// Refs is the names of the {{variables}} s uses, each once, in order.
func Refs(s string) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range varRef.FindAllStringSubmatch(s, -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			out = append(out, m[1])
		}
	}
	return out
}

// Lookup gives a variable's value.
type Lookup func(name string) (string, bool)

// Substitute replaces every {{name}} lookup knows; the names it does not know stay as written and
// are returned.
func Substitute(s string, lookup Lookup) (string, []string) {
	var missing []string
	seen := map[string]bool{}
	out := varRef.ReplaceAllStringFunc(s, func(m string) string {
		name := varRef.FindStringSubmatch(m)[1]
		if v, ok := lookup(name); ok {
			return v
		}
		if !seen[name] {
			seen[name] = true
			missing = append(missing, name)
		}
		return m
	})
	return out, missing
}

// dynamic is the built-in variables: {{$timestamp}} (Unix seconds) and {{$uuid}}.
func dynamic(name string) (string, bool) {
	switch name {
	case "$timestamp":
		return strconv.FormatInt(time.Now().Unix(), 10), true
	case "$uuid":
		var b [16]byte
		rand.Read(b[:])
		b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
		return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), true
	}
	return "", false
}

// secretKey is the keychain key of an environment's secret in a project: flint keeps an
// extension's secrets under 1 to 64 bytes of a-z 0-9 _ . -, so it is a hash of the three.
func secretKey(project, env, name string) string {
	h := sha256.Sum256([]byte(project + "\x00" + env + "\x00" + name))
	return "var." + hex.EncodeToString(h[:16])
}
