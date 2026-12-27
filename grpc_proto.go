package main

// A .proto file as descriptors: enough of the language to call a service (messages with nested
// types, enums, oneofs, maps, optional and repeated fields, imports, services and their rpcs).
// Options are read past, extensions and groups are not supported. The result is the
// FileDescriptorProto protoc would write, which the protobuf library checks and links.

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"

	// the well-known types a .proto file may import
	_ "google.golang.org/protobuf/types/known/anypb"
	_ "google.golang.org/protobuf/types/known/durationpb"
	_ "google.golang.org/protobuf/types/known/emptypb"
	_ "google.golang.org/protobuf/types/known/fieldmaskpb"
	_ "google.golang.org/protobuf/types/known/structpb"
	_ "google.golang.org/protobuf/types/known/timestamppb"
	_ "google.golang.org/protobuf/types/known/wrapperspb"
)

type protoTok struct {
	kind string // ident, int, float, string, sym, eof
	text string
	line int
}

func protoLex(src string) ([]protoTok, error) {
	var out []protoTok
	line := 1
	for i := 0; i < len(src); {
		c := src[i]
		switch {
		case c == '\n':
			line++
			i++
		case strings.HasPrefix(src[i:], "\ufeff"):
			i += 3
		case c == ' ' || c == '\t' || c == '\r':
			i++
		case strings.HasPrefix(src[i:], "//"):
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case strings.HasPrefix(src[i:], "/*"):
			end := strings.Index(src[i+2:], "*/")
			if end < 0 {
				return nil, fmt.Errorf("line %d: a comment is not closed", line)
			}
			line += strings.Count(src[i:i+2+end], "\n")
			i += end + 4
		case c == '"' || c == '\'':
			j := i + 1
			var b strings.Builder
			for ; j < len(src) && src[j] != c; j++ {
				if src[j] == '\n' {
					return nil, fmt.Errorf("line %d: a string is not closed", line)
				}
				if src[j] == '\\' && j+1 < len(src) {
					j++
					switch src[j] {
					case 'n':
						b.WriteByte('\n')
					case 't':
						b.WriteByte('\t')
					case 'r':
						b.WriteByte('\r')
					default:
						b.WriteByte(src[j])
					}
					continue
				}
				b.WriteByte(src[j])
			}
			if j >= len(src) {
				return nil, fmt.Errorf("line %d: a string is not closed", line)
			}
			out = append(out, protoTok{"string", b.String(), line})
			i = j + 1
		case c == '_' || unicode.IsLetter(rune(c)):
			j := i
			for j < len(src) && (src[j] == '_' || src[j] == '.' || unicode.IsLetter(rune(src[j])) || unicode.IsDigit(rune(src[j]))) {
				j++
			}
			out = append(out, protoTok{"ident", src[i:j], line})
			i = j
		case c == '.' && i+1 < len(src) && (src[i+1] == '_' || unicode.IsLetter(rune(src[i+1]))):
			j := i + 1
			for j < len(src) && (src[j] == '_' || src[j] == '.' || unicode.IsLetter(rune(src[j])) || unicode.IsDigit(rune(src[j]))) {
				j++
			}
			out = append(out, protoTok{"ident", src[i:j], line}) // a fully qualified name
			i = j
		case unicode.IsDigit(rune(c)) || (c == '-' || c == '+' || c == '.') && i+1 < len(src) && unicode.IsDigit(rune(src[i+1])):
			j := i + 1
			kind := "int"
			for j < len(src) && (unicode.IsDigit(rune(src[j])) || unicode.IsLetter(rune(src[j])) || src[j] == '.' ||
				(src[j] == '-' || src[j] == '+') && (src[j-1] == 'e' || src[j-1] == 'E')) {
				if src[j] == '.' {
					kind = "float"
				}
				j++
			}
			out = append(out, protoTok{kind, src[i:j], line})
			i = j
		default:
			out = append(out, protoTok{"sym", string(c), line})
			i++
		}
	}
	return append(out, protoTok{"eof", "", line}), nil
}

type protoParser struct {
	toks []protoTok
	pos  int
	file *descriptorpb.FileDescriptorProto
}

type protoError struct{ msg string }

func (p *protoParser) fail(format string, args ...any) {
	panic(&protoError{fmt.Sprintf("line %d: ", p.toks[p.pos].line) + fmt.Sprintf(format, args...)})
}

func (p *protoParser) peek() protoTok { return p.toks[p.pos] }
func (p *protoParser) next() protoTok {
	t := p.toks[p.pos]
	if t.kind != "eof" {
		p.pos++
	}
	return t
}
func (p *protoParser) is(text string) bool {
	t := p.peek()
	return (t.kind == "sym" || t.kind == "ident") && t.text == text
}
func (p *protoParser) accept(text string) bool {
	if p.is(text) {
		p.pos++
		return true
	}
	return false
}
func (p *protoParser) expect(text string) {
	if !p.accept(text) {
		p.fail("%q where %q was expected", p.peek().text, text)
	}
}
func (p *protoParser) ident() string {
	t := p.next()
	if t.kind != "ident" {
		p.fail("%q where a name was expected", t.text)
	}
	return t.text
}
func (p *protoParser) number() int32 {
	t := p.next()
	n, err := strconv.ParseInt(t.text, 0, 32)
	if t.kind != "int" || err != nil {
		p.fail("%q where a number was expected", t.text)
	}
	return int32(n)
}

// skipStatement reads past an option or another statement this parser has no use for: to its
// ";" or over its "{ }" block.
func (p *protoParser) skipStatement() {
	depth := 0
	for {
		t := p.next()
		switch {
		case t.kind == "eof":
			p.fail("the file ends inside a statement")
		case t.kind == "sym" && t.text == "{":
			depth++
		case t.kind == "sym" && t.text == "}":
			depth--
			if depth == 0 {
				p.accept(";")
				return
			}
		case t.kind == "sym" && t.text == ";" && depth == 0:
			return
		}
	}
}

// skipOptions reads past a field's "[ ... ]".
func (p *protoParser) skipOptions() {
	if !p.accept("[") {
		return
	}
	for depth := 1; depth > 0; {
		t := p.next()
		switch {
		case t.kind == "eof":
			p.fail("the file ends inside [ ]")
		case t.kind == "sym" && (t.text == "[" || t.text == "{"):
			depth++
		case t.kind == "sym" && (t.text == "]" || t.text == "}"):
			depth--
		}
	}
}

// ParseProto reads one .proto file. Type names are left as written: linkProtos resolves them.
func ParseProto(name, src string) (fd *descriptorpb.FileDescriptorProto, err error) {
	toks, err := protoLex(src)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	p := &protoParser{toks: toks, file: &descriptorpb.FileDescriptorProto{Name: proto.String(name), Syntax: proto.String("proto2")}}
	defer func() {
		if r := recover(); r != nil {
			pe, ok := r.(*protoError)
			if !ok {
				panic(r)
			}
			fd, err = nil, errors.New(name+": "+pe.msg)
		}
	}()
	for p.peek().kind != "eof" {
		switch {
		case p.accept(";"):
		case p.accept("syntax"):
			p.expect("=")
			p.file.Syntax = proto.String(p.next().text)
			p.expect(";")
		case p.accept("edition"):
			p.fail("editions are not supported: use syntax = \"proto3\"")
		case p.accept("package"):
			p.file.Package = proto.String(p.ident())
			p.expect(";")
		case p.accept("import"):
			public := p.accept("public")
			p.accept("weak")
			t := p.next()
			if t.kind != "string" {
				p.fail("import needs a file name in quotes")
			}
			p.file.Dependency = append(p.file.Dependency, t.text)
			if public {
				p.file.PublicDependency = append(p.file.PublicDependency, int32(len(p.file.Dependency)-1))
			}
			p.expect(";")
		case p.accept("option"), p.accept("extend"):
			p.skipStatement()
		case p.accept("message"):
			p.file.MessageType = append(p.file.MessageType, p.message())
		case p.accept("enum"):
			p.file.EnumType = append(p.file.EnumType, p.enum())
		case p.accept("service"):
			p.file.Service = append(p.file.Service, p.service())
		default:
			p.fail("%q is not something a .proto file has at this place", p.peek().text)
		}
	}
	if p.file.GetSyntax() == "proto2" {
		p.file.Syntax = nil
	}
	return p.file, nil
}

var protoScalars = map[string]descriptorpb.FieldDescriptorProto_Type{
	"double": descriptorpb.FieldDescriptorProto_TYPE_DOUBLE, "float": descriptorpb.FieldDescriptorProto_TYPE_FLOAT,
	"int64": descriptorpb.FieldDescriptorProto_TYPE_INT64, "uint64": descriptorpb.FieldDescriptorProto_TYPE_UINT64,
	"int32": descriptorpb.FieldDescriptorProto_TYPE_INT32, "fixed64": descriptorpb.FieldDescriptorProto_TYPE_FIXED64,
	"fixed32": descriptorpb.FieldDescriptorProto_TYPE_FIXED32, "bool": descriptorpb.FieldDescriptorProto_TYPE_BOOL,
	"string": descriptorpb.FieldDescriptorProto_TYPE_STRING, "bytes": descriptorpb.FieldDescriptorProto_TYPE_BYTES,
	"uint32": descriptorpb.FieldDescriptorProto_TYPE_UINT32, "sfixed32": descriptorpb.FieldDescriptorProto_TYPE_SFIXED32,
	"sfixed64": descriptorpb.FieldDescriptorProto_TYPE_SFIXED64, "sint32": descriptorpb.FieldDescriptorProto_TYPE_SINT32,
	"sint64": descriptorpb.FieldDescriptorProto_TYPE_SINT64,
}

// setType gives a field its type: a scalar, or a name linkProtos resolves to a message or an enum.
func setType(f *descriptorpb.FieldDescriptorProto, typ string) {
	if t, ok := protoScalars[typ]; ok {
		f.Type = t.Enum()
	} else {
		f.TypeName = proto.String(typ)
	}
}

func (p *protoParser) message() *descriptorpb.DescriptorProto {
	m := &descriptorpb.DescriptorProto{Name: proto.String(p.ident())}
	p.expect("{")
	var optionals []*descriptorpb.FieldDescriptorProto
	for !p.accept("}") {
		switch {
		case p.peek().kind == "eof":
			p.fail("message %s is not closed", m.GetName())
		case p.accept(";"):
		case p.accept("option"), p.accept("extend"), p.accept("reserved"), p.accept("extensions"):
			p.skipStatement()
		case p.accept("message"):
			m.NestedType = append(m.NestedType, p.message())
		case p.accept("enum"):
			m.EnumType = append(m.EnumType, p.enum())
		case p.accept("group"):
			p.fail("groups are not supported")
		case p.accept("oneof"):
			index := int32(len(m.OneofDecl))
			m.OneofDecl = append(m.OneofDecl, &descriptorpb.OneofDescriptorProto{Name: proto.String(p.ident())})
			p.expect("{")
			for !p.accept("}") {
				if p.accept("option") {
					p.skipStatement()
					continue
				}
				if p.accept(";") {
					continue
				}
				f := p.field(m, "")
				f.OneofIndex = proto.Int32(index)
				m.Field = append(m.Field, f)
			}
		default:
			label := ""
			for _, l := range []string{"optional", "repeated", "required"} {
				if p.is(l) && p.toks[p.pos+1].kind == "ident" {
					p.pos++
					label = l
					break
				}
			}
			f := p.field(m, label)
			m.Field = append(m.Field, f)
			if label == "optional" && p.file.GetSyntax() == "proto3" {
				f.Proto3Optional = proto.Bool(true)
				optionals = append(optionals, f)
			}
		}
	}
	// a proto3 optional field is alone in a oneof of its own, after the real ones
	for _, f := range optionals {
		f.OneofIndex = proto.Int32(int32(len(m.OneofDecl)))
		m.OneofDecl = append(m.OneofDecl, &descriptorpb.OneofDescriptorProto{Name: proto.String("_" + f.GetName())})
	}
	return m
}

// field reads "TYPE name = N [options];" (or a map field, which adds its entry message to m).
func (p *protoParser) field(m *descriptorpb.DescriptorProto, label string) *descriptorpb.FieldDescriptorProto {
	f := &descriptorpb.FieldDescriptorProto{Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum()}
	switch label {
	case "repeated":
		f.Label = descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum()
	case "required":
		f.Label = descriptorpb.FieldDescriptorProto_LABEL_REQUIRED.Enum()
	}
	typ := p.ident()
	if typ == "map" && p.is("<") {
		p.expect("<")
		key := p.ident()
		p.expect(",")
		val := p.ident()
		p.expect(">")
		f.Name = proto.String(p.ident())
		entry := &descriptorpb.DescriptorProto{
			Name:    proto.String(camel(f.GetName()) + "Entry"),
			Options: &descriptorpb.MessageOptions{MapEntry: proto.Bool(true)},
			Field: []*descriptorpb.FieldDescriptorProto{
				{Name: proto.String("key"), Number: proto.Int32(1), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), JsonName: proto.String("key")},
				{Name: proto.String("value"), Number: proto.Int32(2), Label: descriptorpb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(), JsonName: proto.String("value")},
			},
		}
		if _, ok := protoScalars[key]; !ok {
			p.fail("a map's key is a scalar type, not %s", key)
		}
		setType(entry.Field[0], key)
		setType(entry.Field[1], val)
		m.NestedType = append(m.NestedType, entry)
		f.Label = descriptorpb.FieldDescriptorProto_LABEL_REPEATED.Enum()
		f.TypeName = proto.String(entry.GetName())
	} else {
		setType(f, typ)
		f.Name = proto.String(p.ident())
	}
	p.expect("=")
	f.Number = proto.Int32(p.number())
	f.JsonName = proto.String(jsonName(f.GetName()))
	p.skipOptions()
	p.expect(";")
	return f
}

func (p *protoParser) enum() *descriptorpb.EnumDescriptorProto {
	e := &descriptorpb.EnumDescriptorProto{Name: proto.String(p.ident())}
	p.expect("{")
	for !p.accept("}") {
		switch {
		case p.peek().kind == "eof":
			p.fail("enum %s is not closed", e.GetName())
		case p.accept(";"):
		case p.accept("option"):
			t := p.peek()
			if t.text == "allow_alias" {
				e.Options = &descriptorpb.EnumOptions{AllowAlias: proto.Bool(true)}
			}
			p.skipStatement()
		case p.accept("reserved"):
			p.skipStatement()
		default:
			v := &descriptorpb.EnumValueDescriptorProto{Name: proto.String(p.ident())}
			p.expect("=")
			v.Number = proto.Int32(p.number())
			p.skipOptions()
			p.expect(";")
			e.Value = append(e.Value, v)
		}
	}
	return e
}

func (p *protoParser) service() *descriptorpb.ServiceDescriptorProto {
	s := &descriptorpb.ServiceDescriptorProto{Name: proto.String(p.ident())}
	p.expect("{")
	for !p.accept("}") {
		switch {
		case p.peek().kind == "eof":
			p.fail("service %s is not closed", s.GetName())
		case p.accept(";"):
		case p.accept("option"):
			p.skipStatement()
		case p.accept("rpc"):
			m := &descriptorpb.MethodDescriptorProto{Name: proto.String(p.ident())}
			p.expect("(")
			if p.is("stream") && p.toks[p.pos+1].kind == "ident" {
				p.pos++
				m.ClientStreaming = proto.Bool(true)
			}
			m.InputType = proto.String(p.ident())
			p.expect(")")
			p.expect("returns")
			p.expect("(")
			if p.is("stream") && p.toks[p.pos+1].kind == "ident" {
				p.pos++
				m.ServerStreaming = proto.Bool(true)
			}
			m.OutputType = proto.String(p.ident())
			p.expect(")")
			if p.is("{") {
				p.skipStatement()
				m.Options = &descriptorpb.MethodOptions{} // as protoc has a method with a body
			} else {
				p.expect(";")
			}
			s.Method = append(s.Method, m)
		default:
			p.fail("%q is not something a service has", p.peek().text)
		}
	}
	return s
}

// camel is a field's name as its map entry message has it: foo_bar is FooBar.
func camel(s string) string {
	var b strings.Builder
	up := true
	for _, r := range s {
		if r == '_' {
			up = true
			continue
		}
		if up {
			r = unicode.ToUpper(r)
			up = false
		}
		b.WriteRune(r)
	}
	return b.String()
}

// jsonName is a field's name in JSON: foo_bar is fooBar.
func jsonName(s string) string {
	var b strings.Builder
	up := false
	for _, r := range s {
		if r == '_' {
			up = true
			continue
		}
		if up {
			r = unicode.ToUpper(r)
			up = false
		}
		b.WriteRune(r)
	}
	return b.String()
}

// linkProtos resolves the type names of parsed files (each against its own scopes, then outwards,
// as protoc does) and builds the registry. The files' imports must be among them or well-known.
func linkProtos(fds []*descriptorpb.FileDescriptorProto) (*protoregistry.Files, error) {
	kinds := map[string]bool{} // full name -> is an enum
	var collect func(prefix string, msgs []*descriptorpb.DescriptorProto, enums []*descriptorpb.EnumDescriptorProto)
	collect = func(prefix string, msgs []*descriptorpb.DescriptorProto, enums []*descriptorpb.EnumDescriptorProto) {
		for _, e := range enums {
			kinds[prefix+e.GetName()] = true
		}
		for _, m := range msgs {
			kinds[prefix+m.GetName()] = false
			collect(prefix+m.GetName()+".", m.NestedType, m.EnumType)
		}
	}
	prefixOf := func(fd *descriptorpb.FileDescriptorProto) string {
		if fd.GetPackage() == "" {
			return ""
		}
		return fd.GetPackage() + "."
	}
	set := &descriptorpb.FileDescriptorSet{}
	have := map[string]bool{}
	var add func(fd *descriptorpb.FileDescriptorProto) error
	add = func(fd *descriptorpb.FileDescriptorProto) error {
		if have[fd.GetName()] {
			return nil
		}
		have[fd.GetName()] = true
		for _, dep := range fd.Dependency {
			found := false
			for _, o := range fds {
				if o.GetName() == dep {
					found = true
					if err := add(o); err != nil {
						return err
					}
				}
			}
			if !found && !have[dep] {
				known, err := protoregistry.GlobalFiles.FindFileByPath(dep)
				if err != nil {
					return fmt.Errorf("%s imports %s, which is not there", fd.GetName(), dep)
				}
				if err := add(protodesc.ToFileDescriptorProto(known)); err != nil {
					return err
				}
				continue
			}
		}
		collect(prefixOf(fd), fd.MessageType, fd.EnumType)
		set.File = append(set.File, fd)
		return nil
	}
	for _, fd := range fds {
		if err := add(fd); err != nil {
			return nil, err
		}
	}
	var firstErr error
	resolve := func(file, scope, name string) (string, bool) {
		if strings.HasPrefix(name, ".") {
			enum, ok := kinds[name[1:]]
			if !ok && firstErr == nil {
				firstErr = fmt.Errorf("%s: there is no type %s", file, name[1:])
			}
			return name, enum
		}
		for s := scope; ; {
			full := name
			if s != "" {
				full = s + "." + name
			}
			if enum, ok := kinds[full]; ok {
				return "." + full, enum
			}
			if s == "" {
				break
			}
			if i := strings.LastIndexByte(s, '.'); i >= 0 {
				s = s[:i]
			} else {
				s = ""
			}
		}
		if firstErr == nil {
			firstErr = fmt.Errorf("%s: there is no type %s", file, name)
		}
		return name, false
	}
	var fix func(file, scope string, msgs []*descriptorpb.DescriptorProto)
	fix = func(file, scope string, msgs []*descriptorpb.DescriptorProto) {
		for _, m := range msgs {
			inner := m.GetName()
			if scope != "" {
				inner = scope + "." + inner
			}
			for _, f := range m.Field {
				if f.TypeName == nil || f.Type != nil {
					continue
				}
				full, enum := resolve(file, inner, f.GetTypeName())
				f.TypeName = proto.String(full)
				if enum {
					f.Type = descriptorpb.FieldDescriptorProto_TYPE_ENUM.Enum()
				} else {
					f.Type = descriptorpb.FieldDescriptorProto_TYPE_MESSAGE.Enum()
				}
			}
			fix(file, inner, m.NestedType)
		}
	}
	for _, fd := range set.File {
		if protoregistryHas(fd.GetName()) {
			continue // a well-known file is linked already
		}
		fix(fd.GetName(), fd.GetPackage(), fd.MessageType)
		for _, s := range fd.Service {
			for _, m := range s.Method {
				if !strings.HasPrefix(m.GetInputType(), ".") || !strings.HasPrefix(m.GetOutputType(), ".") {
					in, _ := resolve(fd.GetName(), fd.GetPackage(), m.GetInputType())
					out, _ := resolve(fd.GetName(), fd.GetPackage(), m.GetOutputType())
					m.InputType, m.OutputType = proto.String(in), proto.String(out)
				}
			}
		}
	}
	if firstErr != nil {
		return nil, firstErr
	}
	return protodesc.NewFiles(set)
}

func protoregistryHas(name string) bool {
	_, err := protoregistry.GlobalFiles.FindFileByPath(name)
	return err == nil
}

// LoadProtos reads a .proto file and the files it imports. An import is looked for beside the
// file, then in each folder above it up to root (the project), then in root.
func LoadProtos(root, file string) (*protoregistry.Files, error) {
	var fds []*descriptorpb.FileDescriptorProto
	seen := map[string]bool{}
	var load func(path, name string) error
	load = func(path, name string) error {
		if seen[name] {
			return nil
		}
		seen[name] = true
		text, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("%s: %w", name, errors.Unwrap(err))
		}
		fd, err := ParseProto(name, string(text))
		if err != nil {
			return err
		}
		fds = append(fds, fd)
		for _, dep := range fd.Dependency {
			if protoregistryHas(dep) || seen[dep] {
				continue
			}
			found := ""
			for dir := filepath.Dir(path); ; dir = filepath.Dir(dir) {
				if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(dep))); err == nil {
					found = filepath.Join(dir, filepath.FromSlash(dep))
					break
				}
				if rel, err := filepath.Rel(root, dir); root == "" || err != nil || rel == "." || strings.HasPrefix(rel, "..") || dir == filepath.Dir(dir) {
					break
				}
			}
			if found == "" {
				return fmt.Errorf("%s imports %s, which is not beside it or in a folder above it", name, dep)
			}
			if err := load(found, dep); err != nil {
				return err
			}
		}
		return nil
	}
	if err := load(file, filepath.Base(file)); err != nil {
		return nil, err
	}
	return linkProtos(fds)
}

// rpcMethod is a method that can be called: "pkg.Service/Method" and its descriptor.
type rpcMethod struct {
	Full string
	Desc protoreflect.MethodDescriptor
}

// Kind says how the method streams.
func (m rpcMethod) Kind() string {
	switch {
	case m.Desc.IsStreamingClient() && m.Desc.IsStreamingServer():
		return "bidirectional streaming"
	case m.Desc.IsStreamingClient():
		return "client streaming"
	case m.Desc.IsStreamingServer():
		return "server streaming"
	}
	return "unary"
}

// rpcMethods lists the methods of the files' services by name, without the reflection service
// itself.
func rpcMethods(files *protoregistry.Files) []rpcMethod {
	var out []rpcMethod
	if files == nil {
		return nil
	}
	files.RangeFiles(func(fd protoreflect.FileDescriptor) bool {
		for i := 0; i < fd.Services().Len(); i++ {
			s := fd.Services().Get(i)
			if strings.HasPrefix(string(s.FullName()), "grpc.reflection.") {
				continue
			}
			for j := 0; j < s.Methods().Len(); j++ {
				m := s.Methods().Get(j)
				out = append(out, rpcMethod{string(s.FullName()) + "/" + string(m.Name()), m})
			}
		}
		return true
	})
	sortMethods(out)
	return out
}

func sortMethods(ms []rpcMethod) {
	for i := 1; i < len(ms); i++ {
		for j := i; j > 0 && ms[j].Full < ms[j-1].Full; j-- {
			ms[j], ms[j-1] = ms[j-1], ms[j]
		}
	}
}

// findMethod is the method "pkg.Service/Method" names (a leading "/" is allowed).
func findMethod(files *protoregistry.Files, full string) (rpcMethod, bool) {
	full = strings.TrimPrefix(full, "/")
	for _, m := range rpcMethods(files) {
		if m.Full == full {
			return m, true
		}
	}
	return rpcMethod{}, false
}
