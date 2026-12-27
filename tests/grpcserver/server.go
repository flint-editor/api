// Package grpcserver is the gRPC server the tests call: the Greeter service of greeter.proto, with
// server reflection, on 127.0.0.1. Its messages are dynamic (no generated code).
package grpcserver

import (
	_ "embed"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/reflection"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Descriptor is greeter.proto as protoc compiles it (a FileDescriptorSet with its imports).
//
//go:embed greeter.pb
var Descriptor []byte

// Call is a call the server got.
type Call struct {
	Method   string
	Metadata map[string]string
	Messages int
}

// Server is a running test server.
type Server struct {
	Addr string
	srv  *grpc.Server
	mu   sync.Mutex
	seen []Call
}

// Seen is the calls so far, without reflection's.
func (s *Server) Seen() []Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Call(nil), s.seen...)
}

func (s *Server) Stop() { s.srv.Stop() }

type services map[string]grpc.ServiceInfo

func (s services) GetServiceInfo() map[string]grpc.ServiceInfo { return s }

// Start serves on addr ("127.0.0.1:0" for any free port); withReflection false is a server that
// has none, as some are.
func Start(addr string, withReflection bool) (*Server, error) {
	set := &descriptorpb.FileDescriptorSet{}
	if err := proto.Unmarshal(Descriptor, set); err != nil {
		return nil, err
	}
	files, err := protodesc.NewFiles(set)
	if err != nil {
		return nil, err
	}
	lis, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, err
	}
	s := &Server{Addr: lis.Addr().String()}
	msg := func(name string) *dynamicpb.Message {
		d, err := files.FindDescriptorByName(protoreflect.FullName("demo.v1." + name))
		if err != nil {
			panic(err)
		}
		return dynamicpb.NewMessage(d.(protoreflect.MessageDescriptor))
	}
	set1 := func(m *dynamicpb.Message, field string, v any) {
		m.Set(m.Descriptor().Fields().ByName(protoreflect.Name(field)), protoreflect.ValueOf(v))
	}
	get := func(m *dynamicpb.Message, field string) protoreflect.Value {
		return m.Get(m.Descriptor().Fields().ByName(protoreflect.Name(field)))
	}
	handler := func(_ any, stream grpc.ServerStream) error {
		method, _ := grpc.MethodFromServerStream(stream)
		md, _ := metadata.FromIncomingContext(stream.Context())
		call := Call{Method: method, Metadata: map[string]string{}}
		for k, v := range md {
			call.Metadata[k] = strings.Join(v, ", ")
		}
		record := func() {
			s.mu.Lock()
			s.seen = append(s.seen, call)
			s.mu.Unlock()
		}
		if !strings.HasPrefix(method, "/grpc.reflection.") { // asked of a server started without it
			defer record()
		}
		stream.SetHeader(metadata.Pairs("x-served-by", "grpcserver"))
		switch method {
		case "/demo.v1.Greeter/SayHello":
			in := msg("HelloRequest")
			if err := stream.RecvMsg(in); err != nil {
				return err
			}
			call.Messages = 1
			name := get(in, "name").String()
			stream.SetTrailer(metadata.Pairs("x-cost", "1"))
			if name == "nobody" {
				return status.Error(codes.NotFound, "there is no nobody")
			}
			if name == "" {
				name = "world"
			}
			text := "Hello, " + name
			switch string(in.Descriptor().Fields().ByName("mood").Enum().Values().ByNumber(get(in, "mood").Enum()).Name()) {
			case "CHEERFUL":
				text += "!"
			case "FORMAL":
				text = "Good day, " + name + "."
			}
			if city := get(in, "address").Message().Get(in.Descriptor().Fields().ByName("address").Message().Fields().ByName("city")).String(); city != "" {
				text += " How is " + city + "?"
			}
			out := msg("HelloReply")
			set1(out, "message", text)
			set1(out, "token", call.Metadata["authorization"])
			set1(out, "at", timestamppb.New(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)).ProtoReflect())
			set1(out, "tag_count", int32(get(in, "tags").List().Len()))
			return stream.SendMsg(out)
		case "/demo.v1.Greeter/Countdown":
			in := msg("CountdownRequest")
			if err := stream.RecvMsg(in); err != nil {
				return err
			}
			call.Messages = 1
			delay := time.Duration(get(in, "delay_ms").Int()) * time.Millisecond
			for n := int32(get(in, "from").Int()); n > 0; n-- {
				out := msg("Tick")
				set1(out, "n", n)
				set1(out, "text", fmt.Sprintf("%d to go", n-1))
				if err := stream.SendMsg(out); err != nil {
					return err
				}
				select {
				case <-time.After(delay):
				case <-stream.Context().Done():
					return status.FromContextError(stream.Context().Err()).Err()
				}
			}
			stream.SetTrailer(metadata.Pairs("x-cost", "3"))
			return nil
		case "/demo.v1.Greeter/Sum":
			var sum int64
			for {
				in := msg("Number")
				err := stream.RecvMsg(in)
				if err == io.EOF {
					break
				}
				if err != nil {
					return err
				}
				call.Messages++
				sum += get(in, "value").Int()
			}
			out := msg("Total")
			set1(out, "sum", sum)
			set1(out, "count", int32(call.Messages))
			return stream.SendMsg(out)
		case "/demo.v1.Greeter/Chat":
			for {
				in := msg("Note")
				err := stream.RecvMsg(in)
				if err == io.EOF {
					return nil
				}
				if err != nil {
					return err
				}
				call.Messages++
				out := msg("Note")
				set1(out, "text", "you said: "+get(in, "text").String())
				if err := stream.SendMsg(out); err != nil {
					return err
				}
			}
		}
		return status.Errorf(codes.Unimplemented, "no method %s", method)
	}
	s.srv = grpc.NewServer(grpc.UnknownServiceHandler(handler))
	if withReflection {
		info := grpc.ServiceInfo{Metadata: "greeter.proto"}
		for _, m := range []string{"SayHello", "Countdown", "Sum", "Chat"} {
			info.Methods = append(info.Methods, grpc.MethodInfo{Name: m})
		}
		svr := reflection.NewServerV1(reflection.ServerOptions{
			Services:           services{"demo.v1.Greeter": info},
			DescriptorResolver: resolver{files},
		})
		reflectionV1(s.srv, svr)
	}
	go s.srv.Serve(lis)
	return s, nil
}

// resolver finds the service's files, and the well-known ones they import.
type resolver struct{ files *protoregistry.Files }

func (r resolver) FindFileByPath(path string) (protoreflect.FileDescriptor, error) {
	if fd, err := r.files.FindFileByPath(path); err == nil {
		return fd, nil
	}
	return protoregistry.GlobalFiles.FindFileByPath(path)
}

func (r resolver) FindDescriptorByName(name protoreflect.FullName) (protoreflect.Descriptor, error) {
	if d, err := r.files.FindDescriptorByName(name); err == nil {
		return d, nil
	}
	return protoregistry.GlobalFiles.FindDescriptorByName(name)
}
