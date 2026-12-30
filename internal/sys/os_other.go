//go:build !linux

package sys

import (
	"errors"
	"os/exec"
)

// patchtide only runs on Linux. These stubs let the unit tests run elsewhere.

func detach(*exec.Cmd) {}

// ErrLocked means another patchtide process is running.
var ErrLocked = errors.New("another patchtide run is in progress")

// Lock is a no-op outside Linux.
func Lock(string) (func(), error) { return func() {}, nil }

// RootOnly is a no-op outside Linux.
func RootOnly(string) error { return nil }
