//go:build !linux

package main

import (
	"errors"

	"example.org/code-patch-sandbox/internal/protocol"
)

// The worker only runs inside a Linux sandbox. These stubs keep the rest of the
// package testable on a developer machine and refuse to start patched code there.
var errPlatform = errors.New("the worker needs Linux")

func hide() error                    { return errPlatform }
func launch([]string) error          { return errPlatform }
func killOthers()                    {}
func confined() bool                 { return false }
func sweep() int                     { return 0 }
func inspectSelf() (measured, error) { return measured{}, errPlatform }
func counters() (s protocol.Summary) { return s }
