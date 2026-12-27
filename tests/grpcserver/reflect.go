package grpcserver

import (
	"google.golang.org/grpc"
	reflv1 "google.golang.org/grpc/reflection/grpc_reflection_v1"
)

func reflectionV1(s *grpc.Server, svr reflv1.ServerReflectionServer) {
	reflv1.RegisterServerReflectionServer(s, svr)
}
