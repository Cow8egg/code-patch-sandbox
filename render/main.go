// Command render prints a Go text template for one integer, the toolchain of the
// bundled shipping project. Usage: render FILE CENTS
package main

import (
	"fmt"
	"os"
	"strconv"
	"text/template"
)

func render(args []string) error {
	if len(args) != 2 {
		return fmt.Errorf("usage: render FILE CENTS")
	}
	cents, err := strconv.Atoi(args[1])
	if err != nil {
		return err
	}
	data, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	t, err := template.New("view").Parse(string(data))
	if err != nil {
		return err
	}
	return t.Execute(os.Stdout, cents)
}

func main() {
	if err := render(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
