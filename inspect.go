package main

import (
	"fmt"
	"io"

	"example.org/code-patch-sandbox/internal/patch"
)

// readPatch accepts at most the diff limit plus one byte, so oversize input is
// recognized and refused instead of being cut off.
func readPatch(input io.Reader) (string, error) {
	data, err := io.ReadAll(io.LimitReader(input, patch.MaxBytes+1))
	return string(data), err
}

type counts struct{ Files, Added, Removed int }

// inspect checks a diff against a scope without a snapshot. Only counts leave this
// function. Passing never grants execution or says that the diff applies.
func inspect(input io.Reader, scope patch.Scope) (counts, error) {
	data, err := readPatch(input)
	if err != nil {
		return counts{}, err
	}
	changes, err := patch.Parse(data)
	if err != nil {
		return counts{}, err
	}
	for _, p := range append(append([]string{}, scope.Allow...), scope.Protect...) {
		if !patch.ValidDirectory(p) {
			return counts{}, fmt.Errorf("invalid directory")
		}
	}
	if err = scope.Check(changes); err != nil {
		return counts{}, err
	}
	added, removed := patch.Totals(changes)
	return counts{len(changes), added, removed}, nil
}

func inspectReport(input io.Reader, scope patch.Scope) error {
	c, err := inspect(input, scope)
	if err != nil {
		return exitError{exitBlocked, err}
	}
	fmt.Printf("Scope only · %d files · +%d / -%d · no execution or merge approval\n", c.Files, c.Added, c.Removed)
	return nil
}
