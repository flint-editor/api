package main

// The query builder: ticking a field, an argument or an input object's field in the schema tree
// changes the request's query document (gql_query.go) and its variables; the ticks shown are read
// back from the document, so text edited by hand and the tree always agree.
//
// A tick is named by a path: "query/team/invoices" is a field, "query/team/@id" an argument,
// "query/team/invoices/@filter/status" a field of an input object argument.

import (
	"bytes"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
)

// tickPath is a path's parts.
type tickPath struct {
	Op     string
	Fields []string
	Arg    string   // "" for a field
	Input  []string // the input object fields under the argument
}

func parseTickPath(id string) (tickPath, bool) {
	parts := strings.Split(id, "/")
	p := tickPath{Op: parts[0]}
	if p.Op != "query" && p.Op != "mutation" && p.Op != "subscription" {
		return p, false
	}
	for _, s := range parts[1:] {
		switch {
		case s == "":
			return p, false
		case p.Arg != "":
			p.Input = append(p.Input, s)
		case strings.HasPrefix(s, "@"):
			p.Arg = s[1:]
		default:
			p.Fields = append(p.Fields, s)
		}
	}
	return p, len(p.Fields) > 0 || p.Arg == ""
}

func findSel(sel []*Selection, name string) *Selection {
	for _, s := range sel {
		if s.Spread == "" && s.Name == name {
			return s
		}
	}
	return nil
}

func findArg(args []*Argument, name string) *Argument {
	for _, a := range args {
		if a.Name == name {
			return a
		}
	}
	return nil
}

func findObjField(v *Value, name string) *ObjectField {
	if v != nil && v.Kind == "object" {
		for _, f := range v.Fields {
			if f.Name == name {
				return f
			}
		}
	}
	return nil
}

// selAt is the selection a path's fields name, or nil.
func selAt(doc *Document, p tickPath) *Selection {
	if doc == nil || doc.Op == nil || doc.Op.Type != p.Op {
		return nil
	}
	sel := doc.Op.Sel
	var s *Selection
	for _, name := range p.Fields {
		if s = findSel(sel, name); s == nil {
			return nil
		}
		sel = s.Sel
	}
	return s
}

// valueAt is the value a path names: an argument's, or an input object field's under it.
func valueAt(doc *Document, p tickPath) *Value {
	s := selAt(doc, p)
	if s == nil || p.Arg == "" {
		return nil
	}
	a := findArg(s.Args, p.Arg)
	if a == nil {
		return nil
	}
	v := a.Value
	for _, name := range p.Input {
		f := findObjField(v, name)
		if f == nil {
			return nil
		}
		v = f.Value
	}
	return v
}

// Ticked: the document has what the path names.
func Ticked(doc *Document, p tickPath) bool {
	if p.Arg == "" {
		return selAt(doc, p) != nil
	}
	return valueAt(doc, p) != nil
}

// schemaField is the schema's field for a path's fields, or nil.
func schemaField(s *Schema, p tickPath) *SchemaField {
	t := s.Root(p.Op)
	var f *SchemaField
	for _, name := range p.Fields {
		if f = t.Field(name); f == nil {
			return nil
		}
		t = s.Type(f.Type.Base())
	}
	return f
}

// schemaInput is the schema's argument or input field for a path, or nil.
func schemaInput(s *Schema, p tickPath) *InputValue {
	f := schemaField(s, p)
	if f == nil || p.Arg == "" {
		return nil
	}
	v := f.Arg(p.Arg)
	for _, name := range p.Input {
		if v == nil {
			return nil
		}
		v = s.Type(v.Type.Base()).InputField(name)
	}
	return v
}

// newVar adds a variable for an argument named want of that type and returns its name: want, or
// want2, want3… when the operation already has one of that name.
func newVar(op *Operation, want, typ string) string {
	name := want
	for n := 2; ; n++ {
		taken := false
		for _, v := range op.Vars {
			if v.Name == name {
				taken = true
			}
		}
		if !taken {
			break
		}
		name = want + strconv.Itoa(n)
	}
	op.Vars = append(op.Vars, &VarDef{Name: name, Type: typ})
	return name
}

func title(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

var errOneOperation = errors.New("a request has one operation: untick the fields of the other kind first")

// Tick adds what the path names to the document: a field with its parents and the arguments it
// requires, an argument as a variable, or an input object's field as a variable of its own.
func Tick(doc *Document, s *Schema, p tickPath) error {
	if len(p.Fields) == 0 {
		return errors.New("tick a field")
	}
	if doc.Op == nil || len(doc.Op.Sel) == 0 {
		doc.Op = &Operation{Type: p.Op, Name: title(p.Fields[0])}
	} else if doc.Op.Type != p.Op {
		return errOneOperation
	}
	op := doc.Op
	// the field and its parents
	parent, t := &op.Sel, s.Root(p.Op)
	var sel *Selection
	var field *SchemaField
	for _, name := range p.Fields {
		field = t.Field(name)
		if field == nil {
			return errors.New("the schema has no field " + name + " there")
		}
		if sel = findSel(*parent, name); sel == nil {
			sel = &Selection{Name: name}
			*parent = append(*parent, sel)
			// what the field cannot be asked without
			for _, a := range field.Args {
				if a.Required() {
					sel.Args = append(sel.Args, &Argument{Name: a.Name, Value: &Value{Kind: "var", Text: newVar(op, a.Name, a.Type.String())}})
				}
			}
		}
		parent, t = &sel.Sel, s.Type(field.Type.Base())
	}
	if p.Arg == "" {
		return nil
	}
	in := field.Arg(p.Arg)
	if in == nil {
		return errors.New(field.Name + " has no argument " + p.Arg)
	}
	arg := findArg(sel.Args, p.Arg)
	if len(p.Input) == 0 {
		if arg == nil {
			sel.Args = append(sel.Args, &Argument{Name: p.Arg, Value: &Value{Kind: "var", Text: newVar(op, p.Arg, in.Type.String())}})
		}
		return nil
	}
	// a field of the argument's input object: the argument becomes "{ field: $field }"
	if arg == nil {
		arg = &Argument{Name: p.Arg, Value: &Value{Kind: "object"}}
		sel.Args = append(sel.Args, arg)
	} else if arg.Value.Kind != "object" {
		arg.Value = &Value{Kind: "object"}
	}
	obj := arg.Value
	for i, name := range p.Input {
		in = s.Type(in.Type.Base()).InputField(name)
		if in == nil {
			return errors.New("the schema has no input field " + name + " there")
		}
		f := findObjField(obj, name)
		if i == len(p.Input)-1 {
			if f == nil {
				obj.Fields = append(obj.Fields, &ObjectField{Name: name, Value: &Value{Kind: "var", Text: newVar(op, name, in.Type.String())}})
			}
			break
		}
		if f == nil {
			f = &ObjectField{Name: name, Value: &Value{Kind: "object"}}
			obj.Fields = append(obj.Fields, f)
		} else if f.Value.Kind != "object" {
			f.Value = &Value{Kind: "object"}
		}
		obj = f.Value
	}
	return nil
}

// Untick removes what the path names, with what is under it.
func Untick(doc *Document, p tickPath) {
	if doc.Op == nil || doc.Op.Type != p.Op || len(p.Fields) == 0 {
		return
	}
	parent := &doc.Op.Sel
	var sel *Selection
	for i, name := range p.Fields {
		if sel = findSel(*parent, name); sel == nil {
			return
		}
		if i == len(p.Fields)-1 && p.Arg == "" {
			*parent = removeSel(*parent, sel)
			if len(doc.Op.Sel) == 0 {
				doc.Op = nil
			}
			return
		}
		parent = &sel.Sel
	}
	arg := findArg(sel.Args, p.Arg)
	if arg == nil {
		return
	}
	dropArg := len(p.Input) == 0
	if !dropArg {
		// remove the input field, then every object left empty above it
		chain := []*Value{arg.Value}
		for _, name := range p.Input[:len(p.Input)-1] {
			f := findObjField(chain[len(chain)-1], name)
			if f == nil {
				return
			}
			chain = append(chain, f.Value)
		}
		for i := len(chain) - 1; i >= 0; i-- {
			obj := chain[i]
			if obj.Kind != "object" {
				return
			}
			name := p.Input[i]
			for j, f := range obj.Fields {
				if f.Name == name {
					obj.Fields = append(obj.Fields[:j], obj.Fields[j+1:]...)
					break
				}
			}
			if len(obj.Fields) > 0 {
				break
			}
			dropArg = i == 0
		}
	}
	if dropArg {
		for i, a := range sel.Args {
			if a == arg {
				sel.Args = append(sel.Args[:i], sel.Args[i+1:]...)
				break
			}
		}
	}
}

func removeSel(sel []*Selection, s *Selection) []*Selection {
	for i, x := range sel {
		if x == s {
			return append(sel[:i], sel[i+1:]...)
		}
	}
	return sel
}

// Prune drops the variables nothing uses any more, from the operation and from vars.
func Prune(doc *Document, vars *VarsJSON) {
	if doc.Op == nil {
		if doc.Rest == "" {
			for _, k := range append([]string(nil), vars.keys...) {
				vars.Delete(k)
			}
		}
		return
	}
	used := usedVars(doc.Op)
	kept := doc.Op.Vars[:0]
	for _, v := range doc.Op.Vars {
		if used[v.Name] || strings.Contains(doc.Rest, "$"+v.Name) {
			kept = append(kept, v)
		} else {
			vars.Delete(v.Name)
		}
	}
	doc.Op.Vars = kept
}

// Problem is something wrong with a query; Blocks: the request is not sent with it.
type Problem struct {
	Text   string
	Blocks bool
}

// Problems checks the document against the schema: fields the schema does not have, and object
// fields with nothing selected under them, which no server accepts.
func Problems(doc *Document, s *Schema) []Problem {
	var out []Problem
	if doc == nil || doc.Op == nil {
		return nil
	}
	if doc.Op.Type == "subscription" {
		out = append(out, Problem{"Subscriptions need a websocket, which this version does not have: the request is not sent.", true})
	}
	root := s.Root(doc.Op.Type)
	if s == nil || root == nil {
		return out
	}
	var walk func(sel []*Selection, t *SchemaType, where string)
	walk = func(sel []*Selection, t *SchemaType, where string) {
		for _, x := range sel {
			if x.Spread != "" {
				continue // fragments are not checked
			}
			if strings.HasPrefix(x.Name, "__") {
				continue
			}
			f := t.Field(x.Name)
			if f == nil {
				if t != nil && t.Kind != "UNION" {
					out = append(out, Problem{t.Name + " has no field " + x.Name + ".", false})
				}
				continue
			}
			path := where + x.Name
			if s.Composite(f.Type.Base()) {
				if len(x.Sel) == 0 {
					out = append(out, Problem{path + " is a " + f.Type.Base() + ": tick at least one of its fields. The request is not sent without one.", true})
				} else {
					walk(x.Sel, s.Type(f.Type.Base()), path+".")
				}
			}
		}
	}
	walk(doc.Op.Sel, root, "")
	return out
}

// ---- the variables JSON

// VarsJSON is the variables object with its keys in the order written.
type VarsJSON struct {
	keys []string
	vals map[string]json.RawMessage
}

// ParseVars reads the variables text: a JSON object, or nothing.
func ParseVars(text string) (*VarsJSON, error) {
	v := &VarsJSON{vals: map[string]json.RawMessage{}}
	if strings.TrimSpace(text) == "" {
		return v, nil
	}
	dec := json.NewDecoder(strings.NewReader(text))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return v, errors.New("the variables are not a JSON object")
	}
	for dec.More() {
		t, err := dec.Token()
		key, ok := t.(string)
		if err != nil || !ok {
			return v, errors.New("the variables are not a JSON object")
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return v, errors.New("the variables are not valid JSON: " + err.Error())
		}
		v.Set(key, raw)
	}
	if _, err := dec.Token(); err != nil {
		return v, errors.New("the variables are not valid JSON: " + err.Error())
	}
	return v, nil
}

func (v *VarsJSON) Get(key string) (json.RawMessage, bool) { r, ok := v.vals[key]; return r, ok }

func (v *VarsJSON) Set(key string, raw json.RawMessage) {
	if _, ok := v.vals[key]; !ok {
		v.keys = append(v.keys, key)
	}
	v.vals[key] = raw
}

func (v *VarsJSON) Delete(key string) {
	if _, ok := v.vals[key]; !ok {
		return
	}
	delete(v.vals, key)
	for i, k := range v.keys {
		if k == key {
			v.keys = append(v.keys[:i], v.keys[i+1:]...)
			break
		}
	}
}

// compact is the object on one line; String is it indented, "" when it has no keys.
func (v *VarsJSON) compact() []byte {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, k := range v.keys {
		if i > 0 {
			b.WriteByte(',')
		}
		key, _ := json.Marshal(k)
		b.Write(key)
		b.WriteByte(':')
		b.Write(v.vals[k])
	}
	b.WriteByte('}')
	return b.Bytes()
}

func (v *VarsJSON) String() string {
	if len(v.keys) == 0 {
		return ""
	}
	var out bytes.Buffer
	if json.Indent(&out, v.compact(), "", "  ") != nil {
		return string(v.compact())
	}
	return out.String()
}

func isNumber(s string) bool {
	if s == "" || !(s[0] == '-' || s[0] >= '0' && s[0] <= '9') {
		return false
	}
	_, err := strconv.ParseFloat(s, 64)
	return err == nil && json.Valid([]byte(s))
}

// TypedValue is what a value box's text is as JSON for a variable of that type: a number for Int
// and Float, true or false for Boolean, JSON as written for a list or an input object, a string
// otherwise; nil for an empty box (the variable is left out). A {{name}} stays a string here and
// gets its type when the request is sent (Coerce).
func TypedValue(text string, typ *TypeRef, s *Schema) json.RawMessage {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	str, _ := json.Marshal(text)
	base := typ.Base()
	if typ.IsList() || s.Type(base) != nil && s.Type(base).Kind == "INPUT_OBJECT" {
		if json.Valid([]byte(text)) {
			return json.RawMessage(text)
		}
		return str
	}
	switch base {
	case "Int", "Float":
		if isNumber(text) {
			return json.RawMessage(text)
		}
	case "Boolean":
		if text == "true" || text == "false" {
			return json.RawMessage(text)
		}
	}
	return str
}

// BoxText is a variable's value as its value box shows it.
func BoxText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var out bytes.Buffer
	if json.Compact(&out, raw) == nil {
		return out.String()
	}
	return string(raw)
}

// Coerce gives the variables their declared types once {{names}} are filled: a string for an Int
// or Float variable that reads as a number becomes one, "true" and "false" for a Boolean too.
func Coerce(vars *VarsJSON, op *Operation) {
	if op == nil {
		return
	}
	for _, d := range op.Vars {
		raw, ok := vars.Get(d.Name)
		var s string
		if !ok || json.Unmarshal(raw, &s) != nil {
			continue
		}
		t := parseTypeRef(d.Type)
		if t.IsList() {
			continue
		}
		switch t.Base() {
		case "Int", "Float":
			if isNumber(strings.TrimSpace(s)) {
				vars.Set(d.Name, json.RawMessage(strings.TrimSpace(s)))
			}
		case "Boolean":
			if s == "true" || s == "false" {
				vars.Set(d.Name, json.RawMessage(s))
			}
		}
	}
}

// varDef is the operation's variable of that name, or nil.
func varDef(doc *Document, name string) *VarDef {
	if doc != nil && doc.Op != nil {
		for _, v := range doc.Op.Vars {
			if v.Name == name {
				return v
			}
		}
	}
	return nil
}
