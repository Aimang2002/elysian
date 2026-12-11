package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestRunCommands(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"version"}, nil, &out, &errOut); code != 0 || !strings.HasPrefix(out.String(), "elysian ") {
		t.Fatalf("version: %d %q", code, out.String())
	}
	if code := run(nil, nil, &out, &errOut); code != 2 {
		t.Fatalf("no args: %d", code)
	}
	if code := run([]string{"bogus"}, nil, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "unknown command") {
		t.Fatalf("unknown: %d %q", code, errOut.String())
	}
}
