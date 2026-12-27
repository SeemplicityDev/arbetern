// Command codegen writes the files the console takes from the server's Go code; "go generate ." runs both of its parts.
package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"

	"github.com/justmike1/arbetern/api"
	"github.com/justmike1/arbetern/internal/apidoc"
)

const usage = "usage: go run ./cmd/codegen api-types|guide-facts [[-check] <file>]"

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	var module []byte
	var err error
	switch os.Args[1] {
	case "api-types":
		module = apidoc.TypeScript(api.Ops(), apidoc.SourceConstants("."), "go generate .")
	case "guide-facts":
		module, err = guideFacts(".")
	default:
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if err == nil {
		err = writeGenerated(os.Args[2:], module)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", os.Args[1], err)
		os.Exit(1)
	}
}

func writeGenerated(args []string, module []byte) error {
	if len(args) == 0 {
		_, err := os.Stdout.Write(module)
		return err
	}
	if args[0] != "-check" {
		return os.WriteFile(args[0], module, 0o644)
	}
	if len(args) < 2 {
		return errors.New("-check needs the file to compare with")
	}
	have, err := os.ReadFile(args[1])
	if err != nil {
		return err
	}
	if !bytes.Equal(have, module) {
		return fmt.Errorf("%s is out of date: run \"go generate .\" to rewrite it", args[1])
	}
	return nil
}
