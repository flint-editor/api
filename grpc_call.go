package main

// gRPC: a service's descriptors by server reflection, and a call (unary or streaming) with its
// messages as JSON. The messages are dynamic: nothing is generated for a service.

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	refl "google.golang.org/grpc/reflection/grpc_reflection_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
)

// How a .grpc request reaches its server ("# @tls").
const (
	TLSOn       = "on"       // TLS, the certificate checked (the default)
	TLSInsecure = "insecure" // TLS, any certificate
	TLSOff      = "off"      // plaintext
)

// grpcDial opens the connection a prepared gRPC request names. Nothing is sent until a call.
func grpcDial(p *Prepared) (*grpc.ClientConn, error) {
	addr := strings.TrimSpace(p.URL)
	for _, scheme := range []string{"grpc://", "grpcs://", "http://", "https://"} {
		addr = strings.TrimPrefix(addr, scheme)
	}
	addr = strings.TrimSuffix(addr, "/")
	if addr == "" || strings.ContainsAny(addr, " /") {
		return nil, fmt.Errorf("%q is not an address (host:port)", p.URL)
	}
	var creds credentials.TransportCredentials
	switch p.TLS {
	case TLSOff:
		creds = insecure.NewCredentials()
	case TLSInsecure:
		creds = credentials.NewTLS(&tls.Config{InsecureSkipVerify: true})
	default:
		creds = credentials.NewTLS(&tls.Config{})
	}
	return grpc.NewClient("passthrough:///"+addr, grpc.WithTransportCredentials(creds),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(maxBody)))
}

// grpcContext adds the request's metadata to the context: its headers, names in lower case.
func grpcContext(ctx context.Context, p *Prepared) context.Context {
	for _, h := range p.Headers {
		name := strings.ToLower(h.Name)
		if name == "content-type" || name == "accept" {
			continue
		}
		ctx = metadata.AppendToOutgoingContext(ctx, name, h.Value)
	}
	return ctx
}

// grpcError is an error of a call in the words the tab shows: a status that never reached a
// method (no connection, a timeout, Cancel) is an error, any other is a response.
func grpcError(ctx context.Context, err error, timeout time.Duration) error {
	if ctx.Err() == context.Canceled {
		return errors.New("cancelled")
	}
	st, _ := status.FromError(err)
	switch st.Code() {
	case codes.DeadlineExceeded:
		if timeout > 0 {
			return fmt.Errorf("no answer in %s (the timeout)", timeout)
		}
	case codes.Unavailable:
		msg := st.Message()
		if i := strings.Index(msg, "desc = "); i >= 0 {
			msg = msg[i+7:]
		}
		return errors.New("no connection: " + strings.Trim(msg, `"`))
	}
	return err
}

// Reflect asks the server for its services' descriptors (server reflection v1, or v1alpha where
// the server has only that; the two speak the same messages).
func Reflect(ctx context.Context, p *Prepared) (*descriptorpb.FileDescriptorSet, error) {
	conn, err := grpcDial(p)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	timeout := 15 * time.Second
	ctx, cancel := context.WithTimeout(grpcContext(ctx, p), timeout)
	defer cancel()
	var set *descriptorpb.FileDescriptorSet
	for _, service := range []string{"grpc.reflection.v1.ServerReflection", "grpc.reflection.v1alpha.ServerReflection"} {
		set, err = reflectWith(ctx, conn, "/"+service+"/ServerReflectionInfo")
		if status.Code(err) != codes.Unimplemented {
			break
		}
	}
	if status.Code(err) == codes.Unimplemented {
		return nil, errors.New("the server has no reflection: name a .proto file in the request's Settings")
	}
	if err != nil {
		return nil, grpcError(ctx, err, timeout)
	}
	return set, nil
}

func reflectWith(ctx context.Context, conn *grpc.ClientConn, method string) (*descriptorpb.FileDescriptorSet, error) {
	stream, err := conn.NewStream(ctx, &grpc.StreamDesc{ClientStreams: true, ServerStreams: true}, method)
	if err != nil {
		return nil, err
	}
	ask := func(req *refl.ServerReflectionRequest) (*refl.ServerReflectionResponse, error) {
		if err := stream.SendMsg(req); err != nil {
			// the status is the stream's: it comes with the next message
			var resp refl.ServerReflectionResponse
			if rerr := stream.RecvMsg(&resp); rerr != nil {
				return nil, rerr
			}
			return nil, err
		}
		var resp refl.ServerReflectionResponse
		if err := stream.RecvMsg(&resp); err != nil {
			return nil, err
		}
		if e := resp.GetErrorResponse(); e != nil {
			return nil, status.Error(codes.Code(e.ErrorCode), e.ErrorMessage)
		}
		return &resp, nil
	}
	resp, err := ask(&refl.ServerReflectionRequest{MessageRequest: &refl.ServerReflectionRequest_ListServices{}})
	if err != nil {
		return nil, err
	}
	files := map[string]*descriptorpb.FileDescriptorProto{}
	var order []string
	take := func(resp *refl.ServerReflectionResponse) error {
		for _, raw := range resp.GetFileDescriptorResponse().GetFileDescriptorProto() {
			fd := &descriptorpb.FileDescriptorProto{}
			if err := proto.Unmarshal(raw, fd); err != nil {
				return fmt.Errorf("the server's descriptor is not one: %w", err)
			}
			if files[fd.GetName()] == nil {
				files[fd.GetName()] = fd
				order = append(order, fd.GetName())
			}
		}
		return nil
	}
	for _, s := range resp.GetListServicesResponse().GetService() {
		if strings.HasPrefix(s.GetName(), "grpc.reflection.") {
			continue
		}
		resp, err := ask(&refl.ServerReflectionRequest{MessageRequest: &refl.ServerReflectionRequest_FileContainingSymbol{FileContainingSymbol: s.GetName()}})
		if err != nil {
			return nil, err
		}
		if err := take(resp); err != nil {
			return nil, err
		}
	}
	// the files those import, until every one is here
	for i := 0; i < len(order); i++ {
		for _, dep := range files[order[i]].Dependency {
			if files[dep] != nil {
				continue
			}
			if protoregistryHas(dep) {
				known, _ := protoregistry.GlobalFiles.FindFileByPath(dep)
				files[dep] = protodesc.ToFileDescriptorProto(known)
				order = append(order, dep)
				continue
			}
			resp, err := ask(&refl.ServerReflectionRequest{MessageRequest: &refl.ServerReflectionRequest_FileByFilename{FileByFilename: dep}})
			if err != nil {
				return nil, err
			}
			if err := take(resp); err != nil {
				return nil, err
			}
		}
	}
	stream.CloseSend()
	set := &descriptorpb.FileDescriptorSet{}
	for _, name := range order {
		set.File = append(set.File, files[name])
	}
	return set, nil
}

// grpcMessages is the request's messages: the JSON values of the body, one after another (one
// for a method that takes one message; an empty body is one empty message there).
func grpcMessages(body []byte, m rpcMethod, types *dynamicpb.Types) ([]proto.Message, error) {
	var out []proto.Message
	dec := json.NewDecoder(bytes.NewReader(body))
	for n := 1; ; n++ {
		var raw json.RawMessage
		err := dec.Decode(&raw)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("the message is not JSON: %v", err)
		}
		msg := dynamicpb.NewMessage(m.Desc.Input())
		if err := (protojson.UnmarshalOptions{Resolver: types}).Unmarshal(raw, msg); err != nil {
			text := strings.TrimSpace(strings.TrimPrefix(err.Error(), "proto:"))
			if strings.HasPrefix(text, "(line ") { // the place in a message that is one line here
				if i := strings.Index(text, "): "); i > 0 {
					text = text[i+3:]
				}
			}
			which := ""
			if m.Desc.IsStreamingClient() {
				which = fmt.Sprintf(" %d", n)
			}
			return nil, fmt.Errorf("message%s is not a %s: %s", which, m.Desc.Input().FullName(), text)
		}
		out = append(out, msg)
	}
	if !m.Desc.IsStreamingClient() {
		switch len(out) {
		case 0:
			out = append(out, dynamicpb.NewMessage(m.Desc.Input()))
		case 1:
		default:
			return nil, fmt.Errorf("%s takes one message, and the request has %d", m.Desc.Name(), len(out))
		}
	}
	return out, nil
}

func mdHeader(md metadata.MD) http.Header {
	h := http.Header{}
	for k, v := range md {
		h[k] = append([]string(nil), v...)
	}
	return h
}

// CallGRPC calls the request's method and reads its answer to the end. each is told every message
// as it arrives (with the response as it is so far); nil for no such telling.
func CallGRPC(ctx context.Context, p *Prepared, files *protoregistry.Files, each func(*Response)) (*Response, error) {
	m, ok := findMethod(files, p.RPC)
	if !ok {
		if p.RPC == "" {
			return nil, errors.New("the request names no method (address/package.Service/Method)")
		}
		return nil, fmt.Errorf("the service has no method %s", p.RPC)
	}
	types := dynamicpb.NewTypes(files)
	msgs, err := grpcMessages(p.Body, m, types)
	if err != nil {
		return nil, err
	}
	conn, err := grpcDial(p)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	timeout := p.Timeout
	if timeout == 0 && !m.Desc.IsStreamingServer() {
		timeout = defaultTimeout * time.Second // a stream runs until it ends or is cancelled
	}
	cctx := grpcContext(ctx, p)
	if timeout > 0 {
		var cancel context.CancelFunc
		cctx, cancel = context.WithTimeout(cctx, timeout)
		defer cancel()
	}
	start := time.Now()
	resp := &Response{Method: "GRPC", URL: strings.TrimSpace(p.URL) + "/" + m.Full, Proto: "gRPC", GRPC: true,
		Stream: m.Kind(), Header: http.Header{}, Trailer: http.Header{}, At: start}
	done := func(st *status.Status) *Response {
		resp.Took = time.Since(start)
		resp.Code = int(st.Code())
		resp.Status = fmt.Sprintf("%d %s", st.Code(), codeName(st.Code()))
		resp.Message = st.Message()
		resp.Open = false
		return resp
	}
	stream, err := conn.NewStream(cctx, &grpc.StreamDesc{ClientStreams: true, ServerStreams: true}, "/"+m.Full)
	if err == nil {
		for _, msg := range msgs {
			if err = stream.SendMsg(msg); err != nil {
				break
			}
		}
		if err == io.EOF {
			err = nil // the server ended the call: its status comes with the next message
		}
	}
	if err == nil {
		err = stream.CloseSend()
	}
	if err == nil {
		var md metadata.MD
		if md, err = stream.Header(); err == nil {
			resp.Header = mdHeader(md)
		}
	}
	out := protojson.MarshalOptions{Multiline: true, Indent: "  ", Resolver: types, EmitUnpopulated: false}
	for err == nil {
		msg := dynamicpb.NewMessage(m.Desc.Output())
		if err = stream.RecvMsg(msg); err != nil {
			break
		}
		text, merr := out.Marshal(msg)
		if merr != nil {
			text = []byte(fmt.Sprintf("(a message that is not shown: %v)", merr))
		}
		// protojson varies its spacing on purpose: the JSON is indented again, the same every time
		var buf bytes.Buffer
		if json.Indent(&buf, text, "", "  ") == nil {
			text = buf.Bytes()
		}
		resp.Messages = append(resp.Messages, string(text))
		resp.Body = append(append(resp.Body, text...), '\n')
		resp.Times = append(resp.Times, time.Since(start))
		resp.Took, resp.Open = time.Since(start), true
		if each != nil {
			each(resp)
		}
		if len(resp.Body) > maxBody {
			resp.Truncated = true
			err = status.Error(codes.ResourceExhausted, "more than "+size(maxBody)+" of messages: the call was ended")
			break
		}
	}
	if stream != nil {
		resp.Trailer = mdHeader(stream.Trailer())
	}
	if err == io.EOF {
		return done(status.New(codes.OK, "")), nil
	}
	st, _ := status.FromError(err)
	cancelled := ctx.Err() == context.Canceled
	if cancelled && len(resp.Messages) > 0 {
		// Cancel ends a stream: what came before it is the response
		return done(status.New(codes.Canceled, "cancelled here: the stream was ended")), nil
	}
	reached := len(resp.Header) > 0 || len(resp.Trailer) > 0 || len(resp.Messages) > 0
	if cancelled || !reached && (st.Code() == codes.Unavailable || st.Code() == codes.DeadlineExceeded || st.Code() == codes.Unknown && !strings.Contains(err.Error(), "rpc error")) {
		return nil, grpcError(ctx, err, timeout)
	}
	return done(st), nil
}

// codeName is a status code as gRPC writes it: NOT_FOUND.
func codeName(c codes.Code) string {
	names := map[codes.Code]string{
		codes.OK: "OK", codes.Canceled: "CANCELLED", codes.Unknown: "UNKNOWN", codes.InvalidArgument: "INVALID_ARGUMENT",
		codes.DeadlineExceeded: "DEADLINE_EXCEEDED", codes.NotFound: "NOT_FOUND", codes.AlreadyExists: "ALREADY_EXISTS",
		codes.PermissionDenied: "PERMISSION_DENIED", codes.ResourceExhausted: "RESOURCE_EXHAUSTED",
		codes.FailedPrecondition: "FAILED_PRECONDITION", codes.Aborted: "ABORTED", codes.OutOfRange: "OUT_OF_RANGE",
		codes.Unimplemented: "UNIMPLEMENTED", codes.Internal: "INTERNAL", codes.Unavailable: "UNAVAILABLE",
		codes.DataLoss: "DATA_LOSS", codes.Unauthenticated: "UNAUTHENTICATED",
	}
	if n, ok := names[c]; ok {
		return n
	}
	return "CODE_" + fmt.Sprint(int(c))
}

// messageTemplate is a message of the type with every field at an empty value, as JSON to fill in.
func messageTemplate(md protoreflect.MessageDescriptor) string {
	var b strings.Builder
	writeTemplate(&b, md, "", map[protoreflect.FullName]bool{})
	return b.String()
}

func writeTemplate(b *strings.Builder, md protoreflect.MessageDescriptor, indent string, inside map[protoreflect.FullName]bool) {
	switch md.FullName() {
	case "google.protobuf.Timestamp":
		b.WriteString(`"2026-01-01T00:00:00Z"`)
		return
	case "google.protobuf.Duration":
		b.WriteString(`"0s"`)
		return
	case "google.protobuf.Empty", "google.protobuf.Struct", "google.protobuf.Any":
		b.WriteString("{}")
		return
	case "google.protobuf.FieldMask":
		b.WriteString(`""`)
		return
	}
	if inside[md.FullName()] || md.Fields().Len() == 0 {
		b.WriteString("{}")
		return
	}
	inside[md.FullName()] = true
	defer delete(inside, md.FullName())
	b.WriteString("{\n")
	fields := md.Fields()
	for i := 0; i < fields.Len(); i++ {
		f := fields.Get(i)
		b.WriteString(indent + "  " + fmt.Sprintf("%q", f.JSONName()) + ": ")
		switch {
		case f.IsMap():
			b.WriteString("{}")
		case f.IsList():
			b.WriteString("[")
			writeValue(b, f, indent+"  ", inside)
			b.WriteString("]")
		default:
			writeValue(b, f, indent+"  ", inside)
		}
		if i < fields.Len()-1 {
			b.WriteString(",")
		}
		b.WriteString("\n")
	}
	b.WriteString(indent + "}")
}

func writeValue(b *strings.Builder, f protoreflect.FieldDescriptor, indent string, inside map[protoreflect.FullName]bool) {
	switch f.Kind() {
	case protoreflect.MessageKind, protoreflect.GroupKind:
		writeTemplate(b, f.Message(), indent, inside)
	case protoreflect.EnumKind:
		name := ""
		if f.Enum().Values().Len() > 0 {
			name = string(f.Enum().Values().Get(0).Name())
		}
		fmt.Fprintf(b, "%q", name)
	case protoreflect.BoolKind:
		b.WriteString("false")
	case protoreflect.StringKind, protoreflect.BytesKind:
		b.WriteString(`""`)
	case protoreflect.Int64Kind, protoreflect.Uint64Kind, protoreflect.Sint64Kind, protoreflect.Fixed64Kind, protoreflect.Sfixed64Kind:
		b.WriteString(`"0"`) // JSON has 64-bit numbers as strings
	default:
		b.WriteString("0")
	}
}

// Grpcurl is the request as a grpcurl command.
func (p *Prepared) Grpcurl() string {
	parts := []string{"grpcurl"}
	switch p.TLS {
	case TLSOff:
		parts = append(parts, "-plaintext")
	case TLSInsecure:
		parts = append(parts, "-insecure")
	}
	for _, h := range p.Headers {
		parts = append(parts, "-H "+shellQuote(h.Name+": "+h.Value))
	}
	if body := strings.TrimSpace(string(p.Body)); body != "" {
		parts = append(parts, "-d "+shellQuote(body))
	}
	parts = append(parts, shellQuote(strings.TrimSpace(p.URL)), shellQuote(p.RPC))
	return strings.Join(parts, " \\\n  ")
}
