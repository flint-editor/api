package main

// GraphQL text: a lexer shared by the query and schema parsers, and the query document of a
// request, parsed into a tree the builder changes and printed back as text. The tree keeps what
// the builder does not make itself (aliases, literal arguments, directives, fragments), so
// ticking a field never loses what was written by hand.

import (
	"fmt"
	"strings"
)

// ---- lexer

type gqlTok struct {
	kind string // name, int, float, string, block, punct, eof
	text string // a string's text is its value; a punctuator is itself ("..." is one)
	pos  int    // byte offset
	desc bool   // a string or block string
}

type gqlLexer struct {
	src  string
	pos  int
	toks []gqlTok
}

type gqlError struct {
	Pos int
	Msg string
}

func (e *gqlError) Error() string { return e.Msg }

func gqlLex(src string) ([]gqlTok, error) {
	var out []gqlTok
	i := 0
	isName := func(c byte, first bool) bool {
		return c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || !first && c >= '0' && c <= '9'
	}
	for i < len(src) {
		c := src[i]
		switch {
		case c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == ',' || c == 0xEF && strings.HasPrefix(src[i:], "\uFEFF"):
			if c == 0xEF {
				i += 3
			} else {
				i++
			}
		case c == '#':
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case isName(c, true):
			s := i
			for i < len(src) && isName(src[i], false) {
				i++
			}
			out = append(out, gqlTok{kind: "name", text: src[s:i], pos: s})
		case c == '-' || c >= '0' && c <= '9':
			s, kind := i, "int"
			i++
			for i < len(src) && (src[i] >= '0' && src[i] <= '9' || src[i] == '.' || src[i] == 'e' || src[i] == 'E' ||
				(src[i] == '+' || src[i] == '-') && (src[i-1] == 'e' || src[i-1] == 'E')) {
				if src[i] == '.' || src[i] == 'e' || src[i] == 'E' {
					kind = "float"
				}
				i++
			}
			if src[s:i] == "-" {
				return nil, &gqlError{s, "a - without a number"}
			}
			out = append(out, gqlTok{kind: kind, text: src[s:i], pos: s})
		case strings.HasPrefix(src[i:], `"""`):
			end := strings.Index(src[i+3:], `"""`)
			for end > 0 && src[i+3+end-1] == '\\' { // \""" inside a block string
				next := strings.Index(src[i+3+end+3:], `"""`)
				if next < 0 {
					end = -1
					break
				}
				end += 3 + next
			}
			if end < 0 {
				return nil, &gqlError{i, `a """ block string that does not end`}
			}
			out = append(out, gqlTok{kind: "block", text: src[i+3 : i+3+end], pos: i})
			i += end + 6
		case c == '"':
			s := i
			i++
			var b strings.Builder
			for {
				if i >= len(src) || src[i] == '\n' {
					return nil, &gqlError{s, "a string that does not end"}
				}
				if src[i] == '"' {
					i++
					break
				}
				if src[i] == '\\' && i+1 < len(src) {
					i++
					switch src[i] {
					case 'n':
						b.WriteByte('\n')
					case 't':
						b.WriteByte('\t')
					case 'r':
						b.WriteByte('\r')
					case 'b':
						b.WriteByte('\b')
					case 'f':
						b.WriteByte('\f')
					case 'u':
						if i+4 < len(src) {
							var r rune
							fmt.Sscanf(src[i+1:i+5], "%04x", &r)
							b.WriteRune(r)
							i += 4
						}
					default:
						b.WriteByte(src[i])
					}
					i++
					continue
				}
				b.WriteByte(src[i])
				i++
			}
			out = append(out, gqlTok{kind: "string", text: b.String(), pos: s})
		case strings.HasPrefix(src[i:], "..."):
			out = append(out, gqlTok{kind: "punct", text: "...", pos: i})
			i += 3
		case strings.IndexByte("!$&()=:@[]{|}", c) >= 0:
			out = append(out, gqlTok{kind: "punct", text: string(c), pos: i})
			i++
		default:
			return nil, &gqlError{i, fmt.Sprintf("unexpected %q", string(c))}
		}
	}
	return append(out, gqlTok{kind: "eof", pos: len(src)}), nil
}

// gqlParser walks tokens; a failed expectation panics with a *gqlError that parse functions recover.
type gqlParser struct {
	toks []gqlTok
	i    int
}

func (p *gqlParser) peek() gqlTok { return p.toks[p.i] }
func (p *gqlParser) next() gqlTok {
	t := p.toks[p.i]
	if t.kind != "eof" {
		p.i++
	}
	return t
}
func (p *gqlParser) is(text string) bool {
	t := p.peek()
	return (t.kind == "punct" || t.kind == "name") && t.text == text
}
func (p *gqlParser) accept(text string) bool {
	if p.is(text) {
		p.i++
		return true
	}
	return false
}
func (p *gqlParser) fail(msg string) {
	t := p.peek()
	got := t.text
	if t.kind == "eof" {
		got = "the end"
	}
	panic(&gqlError{t.pos, msg + ", found " + got})
}
func (p *gqlParser) expect(text string) {
	if !p.accept(text) {
		p.fail("expected " + text)
	}
}
func (p *gqlParser) name() string {
	if p.peek().kind != "name" {
		p.fail("expected a name")
	}
	return p.next().text
}

// typeRef reads a type as text: "ID!", "[Invoice!]!".
func (p *gqlParser) typeText() string {
	var s string
	if p.accept("[") {
		s = "[" + p.typeText() + "]"
		p.expect("]")
	} else {
		s = p.name()
	}
	if p.accept("!") {
		s += "!"
	}
	return s
}

// ---- the query document

// Value is an argument's value.
type Value struct {
	Kind   string // var, int, float, string, bool, null, enum, list, object
	Text   string // the variable's or enum's name, the number, the string's value, true or false
	Items  []*Value
	Fields []*ObjectField
}

// ObjectField is a field of an input object value.
type ObjectField struct {
	Name  string
	Value *Value
}

// Argument is "name: value".
type Argument struct {
	Name  string
	Value *Value
}

// Directive is "@name(args)".
type Directive struct {
	Name string
	Args []*Argument
}

// Selection is a field, or a fragment spread or inline fragment (Spread != "").
type Selection struct {
	Alias      string
	Name       string
	Args       []*Argument
	Directives []*Directive
	Sel        []*Selection
	Spread     string // "...Name", or "..." / "... on Type" for an inline fragment (its Sel follows)
}

// VarDef is "$name: Type = default".
type VarDef struct {
	Name    string
	Type    string
	Default *Value
}

// Operation is a request's operation.
type Operation struct {
	Type       string // query, mutation, subscription
	Name       string
	Vars       []*VarDef
	Directives []*Directive
	Sel        []*Selection
}

// Document is a request's query text: its first operation, and the rest (more operations,
// fragments) kept as written.
type Document struct {
	Op   *Operation
	Rest string
}

// ParseQuery reads a query text. Empty text is an empty document.
func ParseQuery(src string) (doc *Document, err error) {
	toks, err := gqlLex(src)
	if err != nil {
		return nil, err
	}
	defer func() {
		if r := recover(); r != nil {
			if ge, ok := r.(*gqlError); ok {
				doc, err = nil, ge
				return
			}
			panic(r)
		}
	}()
	p := &gqlParser{toks: toks}
	doc = &Document{}
	if p.peek().kind == "eof" {
		return doc, nil
	}
	if p.is("fragment") {
		// fragments before the operation: all of it is kept as written, nothing to build on
		doc.Rest = strings.TrimSpace(src)
		p.skipDefinitions()
		return doc, nil
	}
	doc.Op = p.operation()
	if p.peek().kind != "eof" {
		start := p.peek().pos
		p.skipDefinitions()
		doc.Rest = strings.TrimSpace(src[start:])
	}
	return doc, nil
}

// skipDefinitions checks the definitions after the first operation.
func (p *gqlParser) skipDefinitions() {
	for p.peek().kind != "eof" {
		if p.accept("fragment") {
			p.name()
			p.expect("on")
			p.name()
			p.directives()
			p.selectionSet()
		} else {
			p.operation()
		}
	}
}

func (p *gqlParser) operation() *Operation {
	op := &Operation{Type: "query"}
	if p.is("{") {
		op.Sel = p.selectionSet()
		return op
	}
	t := p.name()
	if t != "query" && t != "mutation" && t != "subscription" {
		p.i--
		p.fail("expected query, mutation, subscription or {")
	}
	op.Type = t
	if p.peek().kind == "name" {
		op.Name = p.name()
	}
	if p.accept("(") {
		for !p.accept(")") {
			p.expect("$")
			v := &VarDef{Name: p.name()}
			p.expect(":")
			v.Type = p.typeText()
			if p.accept("=") {
				v.Default = p.value(true)
			}
			p.directives()
			op.Vars = append(op.Vars, v)
		}
	}
	op.Directives = p.directives()
	op.Sel = p.selectionSet()
	return op
}

func (p *gqlParser) selectionSet() []*Selection {
	p.expect("{")
	var out []*Selection
	for !p.accept("}") {
		if p.peek().kind == "eof" {
			p.fail("expected }")
		}
		if p.accept("...") {
			s := &Selection{Spread: "..."}
			switch {
			case p.is("on"):
				p.next()
				s.Spread = "... on " + p.name()
				s.Directives = p.directives()
				s.Sel = p.selectionSet()
			case p.peek().kind == "name":
				s.Spread = "..." + p.name()
				s.Directives = p.directives()
			default:
				s.Directives = p.directives()
				s.Sel = p.selectionSet()
			}
			out = append(out, s)
			continue
		}
		s := &Selection{Name: p.name()}
		if p.accept(":") {
			s.Alias, s.Name = s.Name, p.name()
		}
		s.Args = p.arguments(false)
		s.Directives = p.directives()
		if p.is("{") {
			s.Sel = p.selectionSet()
		}
		out = append(out, s)
	}
	return out
}

func (p *gqlParser) arguments(constant bool) []*Argument {
	var out []*Argument
	if !p.accept("(") {
		return nil
	}
	for !p.accept(")") {
		a := &Argument{Name: p.name()}
		p.expect(":")
		a.Value = p.value(constant)
		out = append(out, a)
	}
	return out
}

func (p *gqlParser) directives() []*Directive {
	var out []*Directive
	for p.accept("@") {
		d := &Directive{Name: p.name()}
		d.Args = p.arguments(false)
		out = append(out, d)
	}
	return out
}

func (p *gqlParser) value(constant bool) *Value {
	t := p.peek()
	switch {
	case t.kind == "punct" && t.text == "$":
		if constant {
			p.fail("a variable cannot be used here")
		}
		p.next()
		return &Value{Kind: "var", Text: p.name()}
	case t.kind == "int" || t.kind == "float":
		p.next()
		return &Value{Kind: t.kind, Text: t.text}
	case t.kind == "string" || t.kind == "block":
		p.next()
		return &Value{Kind: "string", Text: t.text}
	case t.kind == "name":
		p.next()
		switch t.text {
		case "true", "false":
			return &Value{Kind: "bool", Text: t.text}
		case "null":
			return &Value{Kind: "null", Text: "null"}
		}
		return &Value{Kind: "enum", Text: t.text}
	case t.kind == "punct" && t.text == "[":
		p.next()
		v := &Value{Kind: "list"}
		for !p.accept("]") {
			v.Items = append(v.Items, p.value(constant))
		}
		return v
	case t.kind == "punct" && t.text == "{":
		p.next()
		v := &Value{Kind: "object"}
		for !p.accept("}") {
			f := &ObjectField{Name: p.name()}
			p.expect(":")
			f.Value = p.value(constant)
			v.Fields = append(v.Fields, f)
		}
		return v
	}
	p.fail("expected a value")
	return nil
}

// ---- printing

func (v *Value) String() string {
	switch v.Kind {
	case "var":
		return "$" + v.Text
	case "string":
		return quoteGQL(v.Text)
	case "list":
		parts := make([]string, len(v.Items))
		for i, it := range v.Items {
			parts[i] = it.String()
		}
		return "[" + strings.Join(parts, ", ") + "]"
	case "object":
		if len(v.Fields) == 0 {
			return "{}"
		}
		parts := make([]string, len(v.Fields))
		for i, f := range v.Fields {
			parts[i] = f.Name + ": " + f.Value.String()
		}
		return "{ " + strings.Join(parts, ", ") + " }"
	}
	return v.Text
}

func quoteGQL(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

func printArgs(args []*Argument) string {
	if len(args) == 0 {
		return ""
	}
	parts := make([]string, len(args))
	for i, a := range args {
		parts[i] = a.Name + ": " + a.Value.String()
	}
	return "(" + strings.Join(parts, ", ") + ")"
}

func printDirectives(ds []*Directive) string {
	var b strings.Builder
	for _, d := range ds {
		b.WriteString(" @" + d.Name + printArgs(d.Args))
	}
	return b.String()
}

func printSel(b *strings.Builder, sel []*Selection, indent string) {
	for _, s := range sel {
		b.WriteString(indent)
		if s.Spread != "" {
			b.WriteString(s.Spread)
		} else {
			if s.Alias != "" {
				b.WriteString(s.Alias + ": ")
			}
			b.WriteString(s.Name + printArgs(s.Args))
		}
		b.WriteString(printDirectives(s.Directives))
		if len(s.Sel) > 0 {
			b.WriteString(" {\n")
			printSel(b, s.Sel, indent+"  ")
			b.WriteString(indent + "}")
		}
		b.WriteString("\n")
	}
}

// String is the document as text: the operation, two spaces a level, then the rest as written.
func (d *Document) String() string {
	var b strings.Builder
	if op := d.Op; op != nil && len(op.Sel) > 0 {
		b.WriteString(op.Type)
		if op.Name != "" {
			b.WriteString(" " + op.Name)
		}
		if len(op.Vars) > 0 {
			parts := make([]string, len(op.Vars))
			for i, v := range op.Vars {
				parts[i] = "$" + v.Name + ": " + v.Type
				if v.Default != nil {
					parts[i] += " = " + v.Default.String()
				}
			}
			b.WriteString("(" + strings.Join(parts, ", ") + ")")
		}
		b.WriteString(printDirectives(op.Directives))
		b.WriteString(" {\n")
		printSel(&b, op.Sel, "  ")
		b.WriteString("}\n")
	}
	if d.Rest != "" {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString(d.Rest + "\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

// usedVars is the variables a selection tree and directives use.
func usedVars(op *Operation) map[string]bool {
	used := map[string]bool{}
	var val func(v *Value)
	val = func(v *Value) {
		if v == nil {
			return
		}
		if v.Kind == "var" {
			used[v.Text] = true
		}
		for _, it := range v.Items {
			val(it)
		}
		for _, f := range v.Fields {
			val(f.Value)
		}
	}
	dirs := func(ds []*Directive) {
		for _, d := range ds {
			for _, a := range d.Args {
				val(a.Value)
			}
		}
	}
	var sel func(ss []*Selection)
	sel = func(ss []*Selection) {
		for _, s := range ss {
			for _, a := range s.Args {
				val(a.Value)
			}
			dirs(s.Directives)
			sel(s.Sel)
		}
	}
	dirs(op.Directives)
	sel(op.Sel)
	return used
}
