package main

// A gRPC request in the editor: where its service's descriptors come from (a .proto file of the
// project, or the server's reflection, kept per address), the tab's fields, and the response.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
)

// a gRPC request's parts
var grpcSections = []section{
	{"message", "Message"}, {"headers", "Metadata"}, {"auth", "Auth"}, {"settings", "Settings"},
}

var tlsTitles = []struct{ value, title string }{
	{TLSOn, "TLS"}, {TLSInsecure, "TLS, any certificate"}, {TLSOff, "Plaintext"},
}

func tlsTitle(v string) string {
	for _, t := range tlsTitles {
		if t.value == v {
			return t.title
		}
	}
	return tlsTitles[0].title
}

type grpcEntry struct {
	files *protoregistry.Files
	info  string
}

// servicesCache is the file a server's reflected descriptors are kept in (a FileDescriptorSet).
func servicesCache(addr string) string {
	dir := os.Getenv("FLINT_STATE")
	if dir == "" {
		return ""
	}
	h := sha256.Sum256([]byte(addr))
	return filepath.Join(dir, "grpc", hex.EncodeToString(h[:12])+".pb")
}

func servicesInfo(files *protoregistry.Files, from string) string {
	ms := rpcMethods(files)
	services := map[string]bool{}
	for _, m := range ms {
		services[strings.SplitN(m.Full, "/", 2)[0]] = true
	}
	return fmt.Sprintf("Services: %s, %s, %s", plural(len(services), "service"), plural(len(ms), "method"), from)
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return fmt.Sprintf("%d %ss", n, word)
}

// grpcKnown is a request's descriptors without asking the network: its .proto file, or what its
// server's reflection gave before; info says which, or why there are none.
func (a *app) grpcKnown(path string, r *Request) (*protoregistry.Files, string) {
	if r.ProtoFile != "" {
		file := r.ProtoFile
		if !filepath.IsAbs(file) {
			file = filepath.Join(a.project, filepath.FromSlash(file))
			if _, err := os.Stat(file); err != nil {
				file = filepath.Join(filepath.Dir(path), filepath.FromSlash(r.ProtoFile))
			}
		}
		if _, err := os.Stat(file); err != nil {
			return nil, "No services: " + r.ProtoFile + " cannot be read"
		}
		files, err := LoadProtos(a.project, file)
		if err != nil {
			return nil, "No services: " + err.Error()
		}
		return files, servicesInfo(files, "from "+r.ProtoFile)
	}
	none := "No services yet: Load Services asks the server (reflection), or name a .proto file in Settings"
	addr, miss := Substitute(strings.TrimSpace(r.URL), a.lookup(a.effective(path, r), a.env(), nil, false))
	if len(miss) > 0 {
		return nil, "No services: the address has no value for " + braces(miss)
	}
	if e := a.grpc[addr]; e != nil {
		return e.files, e.info
	}
	file := servicesCache(addr)
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, none
	}
	set := &descriptorpb.FileDescriptorSet{}
	if proto.Unmarshal(data, set) != nil {
		return nil, none
	}
	files, err := protodesc.NewFiles(set)
	if err != nil {
		return nil, none
	}
	at := time.Now()
	if st, err := os.Stat(file); err == nil {
		at = st.ModTime()
	}
	e := &grpcEntry{files: files, info: servicesInfo(files, "from the server, "+at.Format("2 Jan 15:04"))}
	a.grpc[addr] = e
	return e.files, e.info
}

// reflectInto asks the server of a prepared request for its descriptors and keeps them. It is
// called without the lock held.
func (a *app) reflectInto(ctx context.Context, p *Prepared) (*protoregistry.Files, error) {
	set, err := Reflect(ctx, p)
	if err != nil {
		return nil, err
	}
	files, err := protodesc.NewFiles(set)
	if err != nil {
		return nil, fmt.Errorf("the server's descriptors do not fit together: %v", err)
	}
	addr := strings.TrimSpace(p.URL)
	a.mu.Lock()
	a.grpc[addr] = &grpcEntry{files: files, info: servicesInfo(files, "from the server, "+time.Now().Format("2 Jan 15:04"))}
	a.mu.Unlock()
	if file := servicesCache(addr); file != "" {
		if data, err := proto.Marshal(set); err == nil {
			writeFile(file, string(data))
		}
	}
	return files, nil
}

// loadServices asks a tab's server for its services (with the request's metadata and auth), for
// the method list. A request with a .proto file reads that again.
func (a *app) loadServices(t *tab) {
	r := t.req
	if r.ProtoFile != "" || t.loading {
		a.showForm(t, "")
		return
	}
	if miss := a.unresolved(a.effective(t.path, r)); len(miss) > 0 {
		t.schemaInfo = "No services: no value for " + braces(miss) + " (" + a.envName() + ")"
		a.showForm(t, "")
		return
	}
	t.loading, t.schemaInfo = true, ""
	a.showForm(t, "")
	ask, env, path := *a.effective(t.path, r), a.env(), t.path
	go func() {
		ctx := context.Background()
		secrets, missing := a.secrets(ctx, env, &ask)
		var err error
		if len(missing) > 0 {
			err = &missingError{names: missing, env: a.envName(), secret: true}
		} else {
			var p *Prepared
			if p, _, err = Prepare(&ask, a.lookup(&ask, env, secrets, false)); err == nil {
				_, err = a.reflectInto(ctx, p)
			}
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		a.tabsOf(path, func(t *tab) {
			t.loading, t.schemaInfo = false, ""
			if err != nil {
				t.schemaInfo = "No services: " + err.Error()
			}
		})
		for _, o := range a.tabs {
			if o.req.Kind == KindGRPC {
				a.showForm(o, "")
			}
		}
	}()
}

// grpcTop is the tab's rows above its parts: how to connect, the address, the method.
func (a *app) grpcTop(t *tab, val func(*formField, string) *formField, send *formField) []*formField {
	r := t.req
	titles := make([]string, len(tlsTitles))
	for i, tt := range tlsTitles {
		titles[i] = tt.title
	}
	addr := val(newField("url", "text", 1, 6, "Address"), r.URL).Placeholder("host:port, with {{variables}}")
	if miss := a.unresolved(a.effective(t.path, r)); len(miss) > 0 {
		addr.Msg("warning", "No value for "+braces(miss)+": "+a.envName()+". Send will not send it.")
	}
	fields := []*formField{
		val(newField("tls", "select", 1, 2, "Security"), tlsTitle(r.TLS)).Options(titles...),
		addr, a.envField(t), send,
	}
	files, info := a.grpcKnown(t.path, r)
	if t.schemaInfo != "" {
		info = t.schemaInfo // why the last Load Services failed
	}
	if t.loading {
		info = "Asking the server for its services…"
	}
	methods := rpcMethods(files)
	load := "Load Services"
	if files != nil && r.ProtoFile == "" {
		load = "Reload Services"
	}
	if len(methods) > 0 {
		opts, found := []string{}, false
		for _, m := range methods {
			opts = append(opts, m.Full)
			found = found || m.Full == r.RPC
		}
		if !found {
			// the file's method is not one the service has (or none is chosen yet): it stays as written
			none := r.RPC
			if none == "" {
				none = noMethod
			}
			opts = append([]string{none}, opts...)
		}
		rpc := r.RPC
		if rpc == "" {
			rpc = noMethod
		}
		f := val(newField("rpc", "select", 2, 9, "Method"), rpc).Options(opts...)
		if !found && r.RPC != "" {
			f.Msg("warning", "The service has no method "+r.RPC)
		}
		fields = append(fields, f)
	} else {
		fields = append(fields, val(newField("rpc", "text", 2, 9, "Method"), r.RPC).Placeholder("package.Service/Method"))
	}
	if r.ProtoFile == "" {
		fields = append(fields, newField("load", "button", 2, 3, load))
	}
	if m, ok := findMethod(files, r.RPC); ok && t.schemaInfo == "" && !t.loading {
		// what the method takes and gives first: it is what the line is read for
		info = fmt.Sprintf("%s: %s → %s · %s", strings.ToUpper(m.Kind()[:1])+m.Kind()[1:], m.Desc.Input().Name(), m.Desc.Output().Name(), info)
	}
	return append(fields, newField("services", "label", 3, 12, info))
}

const noMethod = "(choose a method)"

// grpcMessage is the Message part: the request's message as JSON.
func (a *app) grpcMessage(t *tab, val func(*formField, string) *formField) []*formField {
	r := t.req
	files, _ := a.grpcKnown(t.path, r)
	label := "Message, as JSON"
	hint := "{{variables}} are filled. Load the services to have the message's fields written for you."
	var fields []*formField
	if m, ok := findMethod(files, r.RPC); ok {
		label = fmt.Sprintf("Message: a %s, as JSON", m.Desc.Input().FullName())
		hint = "{{variables}} are filled."
		if m.Desc.IsStreamingClient() {
			label = fmt.Sprintf("Messages: %s, as JSON, one after another", m.Desc.Input().FullName())
			hint = "Every message is sent in order, then the stream is closed. {{variables}} are filled."
		}
		fields = append(fields, newField("msghint", "label", 5, 9, hint), newField("fill", "button", 5, 3, "Write Its Fields"))
	} else {
		fields = append(fields, newField("msghint", "label", 5, 12, hint))
	}
	return append(fields, val(newField("body", "area", 6, 12, label), r.Body).Placeholder("{}").Lines(12))
}

// fillMessage writes the message's fields, each empty, where the request has no message yet.
func (a *app) fillMessage(t *tab) {
	files, _ := a.grpcKnown(t.path, t.req)
	m, ok := findMethod(files, t.req.RPC)
	if !ok {
		return
	}
	if b := strings.TrimSpace(t.req.Body); b != "" && b != "{}" {
		a.ext.Toast("The message has text already: clear it to have the fields written")
		return
	}
	t.req.Body = messageTemplate(m.Desc.Input())
	a.save(t)
	a.showForm(t, "")
}

// writeGRPC is a gRPC call's Messages part.
func writeGRPC(b *strings.Builder, r *Response) {
	if r.Message != "" {
		fmt.Fprintf(b, "**%s**: %s\n\n", r.Status, cell(r.Message))
	}
	switch {
	case len(r.Messages) == 0 && r.Open:
		b.WriteString("Waiting for the first message…\n")
	case len(r.Messages) == 0:
		b.WriteString("No message came back.\n")
	case len(r.Messages) == 1 && !strings.Contains(r.Stream, "streaming") || len(r.Messages) == 1 && r.Stream == "client streaming":
		b.WriteString(fence("json", clip(r.Messages[0])))
	default:
		// the newest message first while they come, so that it is on screen; in order at the end
		order := make([]int, len(r.Messages))
		for i := range order {
			order[i] = i
			if r.Open {
				order[i] = len(r.Messages) - 1 - i
			}
		}
		shown := 0
		for _, i := range order {
			if shown += len(r.Messages[i]); shown > maxShown {
				b.WriteString("… (the rest is not shown)\n")
				break
			}
			at := ""
			if i < len(r.Times) {
				at = " · " + took(r.Times[i])
			}
			fmt.Fprintf(b, "#### %d%s\n\n%s\n", i+1, at, fence("json", r.Messages[i]))
		}
	}
}
