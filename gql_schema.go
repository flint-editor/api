package main

// A GraphQL schema, in the shape introspection returns it. It is read from an introspection
// result (JSON) or from a schema file in the schema language (SDL), and kept per endpoint in the
// extension's state folder.

import (
	"encoding/json"
	"errors"
	"strings"
)

// TypeRef is a type as a field or argument names it: a named type, or NON_NULL or LIST of one.
type TypeRef struct {
	Kind   string   `json:"kind"`
	Name   string   `json:"name"`
	OfType *TypeRef `json:"ofType"`
}

// String is the type as GraphQL writes it: "[Invoice!]!".
func (t *TypeRef) String() string {
	if t == nil {
		return ""
	}
	switch t.Kind {
	case "NON_NULL":
		return t.OfType.String() + "!"
	case "LIST":
		return "[" + t.OfType.String() + "]"
	}
	return t.Name
}

// Base is the named type under the lists and non-nulls.
func (t *TypeRef) Base() string {
	for t != nil && t.OfType != nil {
		t = t.OfType
	}
	if t == nil {
		return ""
	}
	return t.Name
}

// Required: a non-null type.
func (t *TypeRef) Required() bool { return t != nil && t.Kind == "NON_NULL" }

// IsList: a list under an optional non-null.
func (t *TypeRef) IsList() bool {
	if t != nil && t.Kind == "NON_NULL" {
		t = t.OfType
	}
	return t != nil && t.Kind == "LIST"
}

// parseTypeRef reads "[Invoice!]!".
func parseTypeRef(s string) *TypeRef {
	s = strings.TrimSpace(s)
	if strings.HasSuffix(s, "!") {
		return &TypeRef{Kind: "NON_NULL", OfType: parseTypeRef(s[:len(s)-1])}
	}
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		return &TypeRef{Kind: "LIST", OfType: parseTypeRef(s[1 : len(s)-1])}
	}
	return &TypeRef{Kind: "NAMED", Name: s}
}

// InputValue is an argument or an input object's field.
type InputValue struct {
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	Type         *TypeRef `json:"type"`
	DefaultValue *string  `json:"defaultValue"`
}

// Required: it must be given (non-null and no default).
func (v *InputValue) Required() bool { return v.Type.Required() && v.DefaultValue == nil }

// SchemaField is a field of an object or interface type.
type SchemaField struct {
	Name              string        `json:"name"`
	Description       string        `json:"description"`
	Args              []*InputValue `json:"args"`
	Type              *TypeRef      `json:"type"`
	IsDeprecated      bool          `json:"isDeprecated"`
	DeprecationReason *string       `json:"deprecationReason"`
}

// Arg is the argument of that name.
func (f *SchemaField) Arg(name string) *InputValue {
	for _, a := range f.Args {
		if a.Name == name {
			return a
		}
	}
	return nil
}

// EnumValue is a value of an enum type.
type EnumValue struct {
	Name         string `json:"name"`
	Description  string `json:"description"`
	IsDeprecated bool   `json:"isDeprecated"`
}

// SchemaType is a named type.
type SchemaType struct {
	Kind          string         `json:"kind"` // SCALAR OBJECT INTERFACE UNION ENUM INPUT_OBJECT
	Name          string         `json:"name"`
	Description   string         `json:"description"`
	Fields        []*SchemaField `json:"fields"`
	InputFields   []*InputValue  `json:"inputFields"`
	Interfaces    []*TypeRef     `json:"interfaces"`
	EnumValues    []*EnumValue   `json:"enumValues"`
	PossibleTypes []*TypeRef     `json:"possibleTypes"`
}

// Field is the field of that name.
func (t *SchemaType) Field(name string) *SchemaField {
	if t != nil {
		for _, f := range t.Fields {
			if f.Name == name {
				return f
			}
		}
	}
	return nil
}

// InputField is the input field of that name.
func (t *SchemaType) InputField(name string) *InputValue {
	if t != nil {
		for _, f := range t.InputFields {
			if f.Name == name {
				return f
			}
		}
	}
	return nil
}

type rootRef struct {
	Name string `json:"name"`
}

// Schema is introspection's __schema.
type Schema struct {
	QueryType        *rootRef      `json:"queryType"`
	MutationType     *rootRef      `json:"mutationType"`
	SubscriptionType *rootRef      `json:"subscriptionType"`
	Types            []*SchemaType `json:"types"`
	byName           map[string]*SchemaType
}

// Type is the type of that name, or nil.
func (s *Schema) Type(name string) *SchemaType {
	if s == nil {
		return nil
	}
	if s.byName == nil {
		s.byName = map[string]*SchemaType{}
		for _, t := range s.Types {
			s.byName[t.Name] = t
		}
	}
	return s.byName[name]
}

// Root is the root type of an operation type (query, mutation, subscription), or nil.
func (s *Schema) Root(op string) *SchemaType {
	if s == nil {
		return nil
	}
	var r *rootRef
	switch op {
	case "query":
		r = s.QueryType
	case "mutation":
		r = s.MutationType
	case "subscription":
		r = s.SubscriptionType
	}
	if r == nil {
		return nil
	}
	return s.Type(r.Name)
}

// Composite: a type whose fields must be selected (an object, interface or union).
func (s *Schema) Composite(name string) bool {
	t := s.Type(name)
	return t != nil && (t.Kind == "OBJECT" || t.Kind == "INTERFACE" || t.Kind == "UNION")
}

// ParseSchema reads a schema: an introspection result ({"data": {"__schema": …}}, {"__schema": …}
// or the schema object itself) or a schema in the schema language.
func ParseSchema(text []byte) (*Schema, error) {
	trimmed := strings.TrimSpace(string(text))
	if strings.HasPrefix(trimmed, "{") {
		var outer struct {
			Data *struct {
				Schema *Schema `json:"__schema"`
			} `json:"data"`
			Schema *Schema `json:"__schema"`
			Errors []struct {
				Message string `json:"message"`
			} `json:"errors"`
		}
		if err := json.Unmarshal(text, &outer); err == nil {
			switch {
			case outer.Data != nil && outer.Data.Schema != nil:
				return checkSchema(outer.Data.Schema)
			case outer.Schema != nil:
				return checkSchema(outer.Schema)
			case len(outer.Errors) > 0:
				return nil, errors.New("the server answered: " + outer.Errors[0].Message)
			}
			var s Schema
			if json.Unmarshal(text, &s) == nil && len(s.Types) > 0 {
				return checkSchema(&s)
			}
			return nil, errors.New("no __schema in the answer")
		}
	}
	return ParseSDL(string(text))
}

func checkSchema(s *Schema) (*Schema, error) {
	if s.QueryType == nil || s.Type(s.QueryType.Name) == nil {
		return nil, errors.New("the schema has no query type")
	}
	return s, nil
}

// ParseSDL reads a schema written in the schema language.
func ParseSDL(src string) (s *Schema, err error) {
	toks, err := gqlLex(src)
	if err != nil {
		return nil, err
	}
	defer func() {
		if r := recover(); r != nil {
			if ge, ok := r.(*gqlError); ok {
				s, err = nil, ge
				return
			}
			panic(r)
		}
	}()
	p := &gqlParser{toks: toks}
	s = &Schema{}
	roots := map[string]string{}
	types := map[string]*SchemaType{}
	get := func(kind, name string) *SchemaType {
		t := types[name]
		if t == nil {
			t = &SchemaType{Kind: kind, Name: name}
			types[name] = t
			s.Types = append(s.Types, t)
		}
		return t
	}
	desc := func() string {
		if t := p.peek(); t.kind == "string" || t.kind == "block" {
			p.next()
			return strings.TrimSpace(t.text)
		}
		return ""
	}
	inputValues := func(open, close string) []*InputValue {
		var out []*InputValue
		if !p.accept(open) {
			return nil
		}
		for !p.accept(close) {
			v := &InputValue{Description: desc()}
			v.Name = p.name()
			p.expect(":")
			v.Type = parseTypeRef(p.typeText())
			if p.accept("=") {
				d := p.value(true).String()
				v.DefaultValue = &d
			}
			p.directives()
			out = append(out, v)
		}
		return out
	}
	for p.peek().kind != "eof" {
		d := desc()
		p.accept("extend")
		switch kw := p.name(); kw {
		case "schema":
			p.directives()
			p.expect("{")
			for !p.accept("}") {
				op := p.name()
				p.expect(":")
				roots[op] = p.name()
			}
		case "scalar":
			get("SCALAR", p.name()).Description = d
			p.directives()
		case "type", "interface":
			kind := "OBJECT"
			if kw == "interface" {
				kind = "INTERFACE"
			}
			t := get(kind, p.name())
			if d != "" {
				t.Description = d
			}
			if p.accept("implements") {
				p.accept("&")
				for p.peek().kind == "name" {
					t.Interfaces = append(t.Interfaces, &TypeRef{Kind: "INTERFACE", Name: p.name()})
					if !p.accept("&") {
						break
					}
				}
			}
			p.directives()
			if p.accept("{") {
				for !p.accept("}") {
					f := &SchemaField{Description: desc()}
					f.Name = p.name()
					f.Args = inputValues("(", ")")
					p.expect(":")
					f.Type = parseTypeRef(p.typeText())
					for _, dir := range p.directives() {
						if dir.Name == "deprecated" {
							f.IsDeprecated = true
						}
					}
					t.Fields = append(t.Fields, f)
				}
			}
		case "input":
			t := get("INPUT_OBJECT", p.name())
			if d != "" {
				t.Description = d
			}
			p.directives()
			t.InputFields = append(t.InputFields, inputValues("{", "}")...)
		case "enum":
			t := get("ENUM", p.name())
			if d != "" {
				t.Description = d
			}
			p.directives()
			p.expect("{")
			for !p.accept("}") {
				v := &EnumValue{Description: desc()}
				v.Name = p.name()
				for _, dir := range p.directives() {
					if dir.Name == "deprecated" {
						v.IsDeprecated = true
					}
				}
				t.EnumValues = append(t.EnumValues, v)
			}
		case "union":
			t := get("UNION", p.name())
			if d != "" {
				t.Description = d
			}
			p.directives()
			if p.accept("=") {
				p.accept("|")
				for p.peek().kind == "name" {
					t.PossibleTypes = append(t.PossibleTypes, &TypeRef{Kind: "OBJECT", Name: p.name()})
					if !p.accept("|") {
						break
					}
				}
			}
		case "directive":
			p.expect("@")
			p.name()
			inputValues("(", ")")
			p.accept("repeatable")
			p.expect("on")
			p.accept("|")
			for p.peek().kind == "name" {
				p.name()
				if !p.accept("|") {
					break
				}
			}
		default:
			p.i--
			p.fail("expected a type definition")
		}
	}
	// the kinds of the types fields name, the built-in scalars, and the root types
	for _, n := range []string{"String", "Int", "Float", "Boolean", "ID"} {
		get("SCALAR", n)
	}
	var fix func(t *TypeRef)
	fix = func(t *TypeRef) {
		for ; t != nil; t = t.OfType {
			if t.Kind == "NAMED" {
				t.Kind = "SCALAR"
				if d := types[t.Name]; d != nil {
					t.Kind = d.Kind
				}
			}
		}
	}
	for _, t := range s.Types {
		for _, f := range t.Fields {
			fix(f.Type)
			for _, a := range f.Args {
				fix(a.Type)
			}
		}
		for _, f := range t.InputFields {
			fix(f.Type)
		}
	}
	root := func(op, def string) *rootRef {
		name := roots[op]
		if name == "" {
			name = def
		}
		if types[name] == nil {
			return nil
		}
		return &rootRef{Name: name}
	}
	s.QueryType, s.MutationType, s.SubscriptionType = root("query", "Query"), root("mutation", "Mutation"), root("subscription", "Subscription")
	return checkSchema(s)
}

// introspectionQuery is the standard introspection query (types nested seven levels deep).
const introspectionQuery = `query IntrospectionQuery {
  __schema {
    queryType { name }
    mutationType { name }
    subscriptionType { name }
    types { ...FullType }
  }
}
fragment FullType on __Type {
  kind name description
  fields(includeDeprecated: true) {
    name description
    args { ...InputValue }
    type { ...TypeRef }
    isDeprecated deprecationReason
  }
  inputFields { ...InputValue }
  interfaces { ...TypeRef }
  enumValues(includeDeprecated: true) { name description isDeprecated deprecationReason }
  possibleTypes { ...TypeRef }
}
fragment InputValue on __InputValue { name description type { ...TypeRef } defaultValue }
fragment TypeRef on __Type {
  kind name
  ofType { kind name ofType { kind name ofType { kind name ofType { kind name ofType { kind name ofType { kind name ofType { kind name } } } } } } }
}`
