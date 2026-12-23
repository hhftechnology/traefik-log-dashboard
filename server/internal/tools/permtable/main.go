// Command permtable writes the policy package's route and permission table
// from the API contract. go generate runs it in internal/policy.
//
// Usage: permtable -spec ../../../api/openapi.yaml -out routes_gen.go
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/hhftechnology/traefik-log-dashboard/server/internal/policy/routegen"
)

func main() {
	spec := flag.String("spec", "", "path of api/openapi.yaml")
	out := flag.String("out", "", "file to write")
	flag.Parse()
	if *spec == "" || *out == "" {
		fmt.Fprintln(os.Stderr, "usage: permtable -spec api/openapi.yaml -out routes_gen.go")
		os.Exit(2)
	}
	in, err := os.ReadFile(*spec)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	src, err := routegen.Generate(in)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := os.WriteFile(*out, src, 0o644); err != nil { //nolint:gosec // a source file, readable by all
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
