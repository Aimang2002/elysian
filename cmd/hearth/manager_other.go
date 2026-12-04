//go:build !linux

package main

import (
	"errors"
	"fmt"
	"io"
)

// The manager itself (serve, the legacy import) runs on Linux only; the
// macOS build is for clients: `hearth mcp --url` and the CLI against a
// remote panel (ADR-0016).

var errLinuxOnly = errors.New("this command runs on the Linux server only; on this machine use `hearth mcp --url …`")

func serve(_ []string, stderr io.Writer) int {
	fmt.Fprintln(stderr, "hearth:", errLinuxOnly)
	return 2
}

func importLegacy(_ []string, _, _ io.Writer) error { return errLinuxOnly }

func readPassword(_ io.Reader, _ io.Writer, _ string) (string, error) { return "", errLinuxOnly }
