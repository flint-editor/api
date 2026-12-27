package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/flint-editor/api/tests/grpcserver"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
)

const greeterProto = "tests/grpcserver/greeter.proto"

func greeterFiles(t *testing.T) *protoregistry.Files {
	t.Helper()
	files, err := LoadProtos("", greeterProto)
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func startGreeter(t *testing.T, reflection bool) *grpcserver.Server {
	t.Helper()
	s, err := grpcserver.Start("127.0.0.1:0", reflection)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Stop)
	return s
}

// grpcRequest is a .grpc file's text prepared with the variables given.
func grpcRequest(t *testing.T, text string, vars map[string]string) *Prepared {
	t.Helper()
	r, err := ParseFile("call.grpc", text)
	if err != nil {
		t.Fatal(err)
	}
	p, missing, err := Prepare(r, func(name string) (string, bool) { v, ok := vars[name]; return v, ok })
	if err != nil || len(missing) > 0 {
		t.Fatalf("prepare: %v, missing %v", err, missing)
	}
	return p
}

func TestProtoFileIsParsedAsProtocCompilesIt(t *testing.T) {
	text, err := os.ReadFile(greeterProto)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseProto("greeter.proto", string(text))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := linkProtos([]*descriptorpb.FileDescriptorProto{got}); err != nil {
		t.Fatal(err)
	}
	set := &descriptorpb.FileDescriptorSet{}
	if err := proto.Unmarshal(grpcserver.Descriptor, set); err != nil {
		t.Fatal(err)
	}
	var want *descriptorpb.FileDescriptorProto
	for _, f := range set.File {
		if f.GetName() == "greeter.proto" {
			want = f
		}
	}
	want.SourceCodeInfo = nil
	if !proto.Equal(got, want) {
		t.Errorf("the parser's descriptor is not protoc's.\ngot:\n%s\nwant:\n%s", prototext.Format(got), prototext.Format(want))
	}
}

func TestProtoErrorsNameTheLine(t *testing.T) {
	for src, want := range map[string]string{
		"syntax = \"proto3\";\nmessage A {\n  string name 1;\n}":        `a.proto: line 3: "1" where "=" was expected`,
		"syntax = \"proto3\";\nmessage A {\n  Missing m = 1;\n}":        "a.proto: there is no type Missing",
		"syntax = \"proto3\";\nimport \"nowhere.proto\";\nmessage A {}": "a.proto imports nowhere.proto, which is not there",
	} {
		fd, err := ParseProto("a.proto", src)
		if err == nil {
			_, err = linkProtos([]*descriptorpb.FileDescriptorProto{fd})
		}
		if err == nil || err.Error() != want {
			t.Errorf("%q: got %v, want %s", src, err, want)
		}
	}
}

func TestProtoImportsAreFoundInTheProject(t *testing.T) {
	root := t.TempDir()
	write := func(name, text string) {
		os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755)
		os.WriteFile(filepath.Join(root, name), []byte(text), 0o644)
	}
	write("protos/shop/v1/orders.proto", "syntax = \"proto3\";\npackage shop.v1;\nimport \"shop/v1/money.proto\";\nimport \"google/protobuf/empty.proto\";\n"+
		"service Orders { rpc Total(google.protobuf.Empty) returns (Money); rpc Watch(Order.Ref) returns (stream .shop.v1.Order); }\n"+
		"message Order { message Ref { string id = 1; } Ref ref = 1; Money total = 2; repeated Order parts = 3; }\n")
	write("protos/shop/v1/money.proto", "syntax = \"proto3\";\npackage shop.v1;\nmessage Money { string currency = 1; int64 units = 2; }\n")
	files, err := LoadProtos(root, filepath.Join(root, "protos/shop/v1/orders.proto"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range rpcMethods(files) {
		got = append(got, m.Full+" "+m.Kind()+" "+string(m.Desc.Input().FullName())+" "+string(m.Desc.Output().FullName()))
	}
	want := []string{"shop.v1.Orders/Total unary google.protobuf.Empty shop.v1.Money",
		"shop.v1.Orders/Watch server streaming shop.v1.Order.Ref shop.v1.Order"}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got %q", got)
	}
}

func TestGRPCFileRoundTrip(t *testing.T) {
	text := "### say hello\n# a note\n# @auth bearer {{token}}\n# @tls off\n# @proto protos/greeter.proto\n# @timeout 5\n" +
		"GRPC {{grpc}}/demo.v1.Greeter/SayHello\nx-trace: 1\n\n{\n  \"name\": \"{{name}}\"\n}\n"
	r, err := ParseFile("hello.grpc", text)
	if err != nil {
		t.Fatal(err)
	}
	if r.Kind != KindGRPC || r.URL != "{{grpc}}" || r.RPC != "demo.v1.Greeter/SayHello" || r.TLS != TLSOff ||
		r.ProtoFile != "protos/greeter.proto" || r.Timeout != 5 || r.Auth.Token != "{{token}}" {
		t.Errorf("parsed %+v", r)
	}
	if got := r.Format(); got != text {
		t.Errorf("written:\n%s\nwant:\n%s", got, text)
	}
	if r, err := ParseFile("x.grpc", "GRPC localhost:50051\n"); err != nil || r.URL != "localhost:50051" || r.RPC != "" {
		t.Errorf("an address alone: %+v %v", r, err)
	}
	if _, err := ParseFile("x.grpc", "### nothing\n"); err == nil {
		t.Error("a file without a request line is an error")
	}
	// the same variables as any request, and one without a value stops it
	_, missing, _ := Prepare(r, func(string) (string, bool) { return "", false })
	if strings.Join(missing, ",") != "grpc,token,name" {
		t.Errorf("missing %v", missing)
	}
}

func TestReflectionListsTheServersMethods(t *testing.T) {
	s := startGreeter(t, true)
	p := grpcRequest(t, "# @tls off\nGRPC "+s.Addr+"\n", nil)
	set, err := Reflect(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	files, err := protodesc.NewFiles(set)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, m := range rpcMethods(files) {
		got = append(got, m.Full+": "+m.Kind())
	}
	want := "demo.v1.Greeter/Chat: bidirectional streaming, demo.v1.Greeter/Countdown: server streaming, " +
		"demo.v1.Greeter/SayHello: unary, demo.v1.Greeter/Sum: client streaming"
	if strings.Join(got, ", ") != want {
		t.Errorf("got %q", got)
	}

	bare := startGreeter(t, false)
	_, err = Reflect(context.Background(), grpcRequest(t, "# @tls off\nGRPC "+bare.Addr+"\n", nil))
	if err == nil || !strings.Contains(err.Error(), "has no reflection") {
		t.Errorf("a server without reflection: %v", err)
	}
	_, err = Reflect(context.Background(), grpcRequest(t, "# @tls off\nGRPC 127.0.0.1:1\n", nil))
	if err == nil || !strings.HasPrefix(err.Error(), "no connection: ") {
		t.Errorf("no server: %v", err)
	}
}

func TestUnaryCallWithVariablesMetadataAndAuth(t *testing.T) {
	s := startGreeter(t, false)
	p := grpcRequest(t, "# @auth bearer {{token}}\n# @tls off\nGRPC {{grpc}}/demo.v1.Greeter/SayHello\nX-Trace: {{trace}}\n\n"+
		`{"name": "{{name}}", "mood": "CHEERFUL", "tags": ["a", "b"], "labels": {"k": "v"}, "times": 2, "address": {"city": "Oslo"}, "email": "x@example.com"}`+"\n",
		map[string]string{"grpc": s.Addr, "token": "abc", "trace": "t-1", "name": "Ada"})
	resp, err := CallGRPC(context.Background(), p, greeterFiles(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Status != "0 OK" || len(resp.Messages) != 1 || resp.Stream != "unary" {
		t.Fatalf("response %+v", resp)
	}
	want := "{\n  \"message\": \"Hello, Ada! How is Oslo?\",\n  \"token\": \"Bearer abc\",\n  \"at\": \"2026-01-02T03:04:05Z\",\n  \"tagCount\": 2\n}"
	if resp.Messages[0] != want {
		t.Errorf("message:\n%s", resp.Messages[0])
	}
	if resp.Header["x-served-by"][0] != "grpcserver" || resp.Trailer["x-cost"][0] != "1" {
		t.Errorf("header %v trailer %v", resp.Header, resp.Trailer)
	}
	seen := s.Seen()
	if len(seen) != 1 || seen[0].Method != "/demo.v1.Greeter/SayHello" || seen[0].Metadata["x-trace"] != "t-1" || seen[0].Metadata["authorization"] != "Bearer abc" {
		t.Errorf("the server saw %+v", seen)
	}
}

func TestAStatusThatIsNotOKIsAResponse(t *testing.T) {
	s := startGreeter(t, false)
	files := greeterFiles(t)
	resp, err := CallGRPC(context.Background(), grpcRequest(t, "# @tls off\nGRPC "+s.Addr+"/demo.v1.Greeter/SayHello\n\n{\"name\": \"nobody\"}\n", nil), files, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Status != "5 NOT_FOUND" || resp.Message != "there is no nobody" || len(resp.Messages) != 0 || resp.Trailer["x-cost"][0] != "1" {
		t.Errorf("response %+v", resp)
	}
	for body, want := range map[string]string{
		`{"nam": "x"}`:                `message is not a demo.v1.HelloRequest: unknown field "nam"`,
		`{"name": "a"} {"name": "b"}`: "SayHello takes one message, and the request has 2",
		`{"name": `:                   "the message is not JSON: unexpected EOF",
	} {
		_, err := CallGRPC(context.Background(), grpcRequest(t, "# @tls off\nGRPC "+s.Addr+"/demo.v1.Greeter/SayHello\n\n"+body+"\n", nil), files, nil)
		if err == nil || err.Error() != want {
			t.Errorf("%s: got %v, want %s", body, err, want)
		}
	}
	_, err = CallGRPC(context.Background(), grpcRequest(t, "# @tls off\nGRPC "+s.Addr+"/demo.v1.Greeter/Nope\n", nil), files, nil)
	if err == nil || err.Error() != "the service has no method demo.v1.Greeter/Nope" {
		t.Errorf("an unknown method: %v", err)
	}
	_, err = CallGRPC(context.Background(), grpcRequest(t, "# @tls off\nGRPC 127.0.0.1:1/demo.v1.Greeter/SayHello\n", nil), files, nil)
	if err == nil || !strings.HasPrefix(err.Error(), "no connection: ") {
		t.Errorf("no server: %v", err)
	}
	// TLS to a server that speaks plaintext is no connection either
	_, err = CallGRPC(context.Background(), grpcRequest(t, "GRPC "+s.Addr+"/demo.v1.Greeter/SayHello\n", nil), files, nil)
	if err == nil || !strings.HasPrefix(err.Error(), "no connection: ") {
		t.Errorf("TLS to a plaintext server: %v", err)
	}
}

func TestAServerStreamIsToldMessageByMessageAndCanBeCancelled(t *testing.T) {
	s := startGreeter(t, false)
	files := greeterFiles(t)
	var counts []int
	resp, err := CallGRPC(context.Background(), grpcRequest(t, "# @tls off\nGRPC "+s.Addr+"/demo.v1.Greeter/Countdown\n\n{\"from\": 3, \"delayMs\": 5}\n", nil), files,
		func(r *Response) { counts = append(counts, len(r.Messages)) })
	if err != nil {
		t.Fatal(err)
	}
	if resp.Status != "0 OK" || len(resp.Messages) != 3 || len(counts) != 3 || counts[2] != 3 || resp.Trailer["x-cost"][0] != "3" {
		t.Errorf("response %+v, told %v", resp, counts)
	}
	if resp.Messages[0] != "{\n  \"n\": 3,\n  \"text\": \"2 to go\"\n}" {
		t.Errorf("first message: %s", resp.Messages[0])
	}

	// Cancel after the second of many: what came is kept
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	resp, err = CallGRPC(ctx, grpcRequest(t, "# @tls off\nGRPC "+s.Addr+"/demo.v1.Greeter/Countdown\n\n{\"from\": 1000, \"delayMs\": 20}\n", nil), files,
		func(r *Response) {
			if len(r.Messages) == 2 {
				cancel()
			}
		})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Status != "1 CANCELLED" || len(resp.Messages) < 2 || len(resp.Messages) > 4 {
		t.Errorf("cancelled: %s with %d messages", resp.Status, len(resp.Messages))
	}

	// a timeout of the request's own
	start := time.Now()
	_, err = CallGRPC(context.Background(), grpcRequest(t, "# @tls off\n# @timeout 1\nGRPC "+s.Addr+"/demo.v1.Greeter/Countdown\n\n{\"from\": 2, \"delayMs\": 5000}\n", nil), files, nil)
	if time.Since(start) > 3*time.Second {
		t.Errorf("the timeout took %s", time.Since(start))
	}
	_ = err // the first tick came: the call is a response with DEADLINE_EXCEEDED
}

func TestClientAndBidirectionalStreamsSendEveryMessageOfTheBody(t *testing.T) {
	s := startGreeter(t, false)
	files := greeterFiles(t)
	resp, err := CallGRPC(context.Background(), grpcRequest(t, "# @tls off\nGRPC "+s.Addr+"/demo.v1.Greeter/Sum\n\n{\"value\": 2}\n{\"value\": \"40\"}\n", nil), files, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Status != "0 OK" || len(resp.Messages) != 1 || resp.Messages[0] != "{\n  \"sum\": \"42\",\n  \"count\": 2\n}" {
		t.Errorf("sum: %+v", resp)
	}
	resp, err = CallGRPC(context.Background(), grpcRequest(t, "# @tls off\nGRPC "+s.Addr+"/demo.v1.Greeter/Chat\n\n{\"text\": \"one\"}\n\n{\"text\": \"two\"}\n", nil), files, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Messages) != 2 || !strings.Contains(resp.Messages[1], "you said: two") {
		t.Errorf("chat: %+v", resp.Messages)
	}
}

func TestMessageTemplate(t *testing.T) {
	m, _ := findMethod(greeterFiles(t), "demo.v1.Greeter/SayHello")
	want := `{
  "name": "",
  "mood": "MOOD_UNSPECIFIED",
  "tags": [""],
  "labels": {},
  "times": 0,
  "address": {
    "city": "",
    "countryCode": ""
  },
  "email": "",
  "phone": ""
}`
	if got := messageTemplate(m.Desc.Input()); got != want {
		t.Errorf("template:\n%s", got)
	}
}
