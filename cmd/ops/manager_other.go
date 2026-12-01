//go:build !linux

package main

import (
	"errors"
	"fmt"
	"io"
)

// The manager itself (serve, the legacy import) runs on Linux only; the
// macOS build is for clients: `ops mcp --url` and the CLI against a
// remote panel (ADR-0016).

var errLinuxOnly = errors.New("this command runs on the Linux server only; on this machine use `ops mcp --url …`")

func serve(_ []string, stderr io.Writer) int {
	fmt.Fprintln(stderr, "ops:", errLinuxOnly)
	return 2
}

func importLegacy(_ []string, _, _ io.Writer) error { return errLinuxOnly }

func readPassword(_ io.Reader, _ io.Writer, _ string) (string, error) { return "", errLinuxOnly }
