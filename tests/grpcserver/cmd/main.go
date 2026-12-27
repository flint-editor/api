// The test server as a program, for tests that are not Go: it prints "listening ADDR", serves
// until its standard input closes, and then prints the calls it got, one a line as
// "call METHOD MESSAGES name=value ...".
package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"sort"

	"github.com/flint-editor/api/tests/grpcserver"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:0", "the address to serve on")
	noReflection := flag.Bool("no-reflection", false, "serve without server reflection")
	flag.Parse()
	s, err := grpcserver.Start(*addr, !*noReflection)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println("listening", s.Addr)
	io.Copy(io.Discard, os.Stdin)
	s.Stop()
	for _, c := range s.Seen() {
		line := fmt.Sprintf("call %s %d", c.Method, c.Messages)
		names := make([]string, 0, len(c.Metadata))
		for k := range c.Metadata {
			names = append(names, k)
		}
		sort.Strings(names)
		for _, k := range names {
			line += fmt.Sprintf(" %s=%q", k, c.Metadata[k])
		}
		fmt.Println(line)
	}
}
