package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/probe"
	"github.com/Aimang2002/operations/internal/provider/process"
	"github.com/Aimang2002/operations/internal/provider/process/runner"
	"github.com/Aimang2002/operations/internal/provider/process/runner/native"
	"github.com/Aimang2002/operations/internal/provider/process/runtime"
	"github.com/Aimang2002/operations/internal/registry"
	"github.com/Aimang2002/operations/internal/store/specfs"
)

// TestImportLegacyFrp converts the repository's sample of the old frp
// service (never the live ~/Operations files) into a valid spec.
func TestImportLegacyFrp(t *testing.T) {
	src := "../../testdata/legacy/services.d"
	before, err := os.ReadFile(filepath.Join(src, "frp.json"))
	if err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	var stdout, stderr bytes.Buffer
	if code := run([]string{"import-legacy", "--from", src, "--to", out, "--protect", "frp"}, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s %s", code, stdout.String(), stderr.String())
	}
	content, err := os.ReadFile(filepath.Join(out, "frp.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"# Imported from frp.json", "log_file", "adopt_existing", "healthcheck type \"process\""} {
		if !strings.Contains(string(content), want) {
			t.Errorf("output lacks %q:\n%s", want, content)
		}
	}
	runners := runner.NewRegistry()
	_ = runners.Register(native.Name, native.New(core.SystemClock{}))
	providers := core.NewRegistry[core.Provider]("provider")
	_ = providers.Register(process.Kind, process.ValidatorOnly(runners, runtime.NewRegistry()))
	st, err := specfs.Open(specfs.Options{Dir: out, Validator: registry.NewValidator("local", providers, probe.NewRegistry(core.SystemClock{}))})
	if err != nil {
		t.Fatal(err)
	}
	if probs := st.Problems(t.Context()); len(probs) != 0 {
		t.Fatalf("converted spec is invalid: %+v", probs)
	}
	u, err := st.Get(t.Context(), "frp")
	if err != nil {
		t.Fatal(err)
	}
	proc := u.Spec.Config["process"].(map[string]any)
	restart := proc["restart"].(map[string]any)
	if !u.Spec.Enabled || !u.Spec.Protected || u.Metadata.Title != "frp client (SSH and panel tunnels)" ||
		restart["policy"] != "always" || restart["delay"] != "3s" || restart["max_delay"] != "1m0s" ||
		proc["stop"].(map[string]any)["timeout"] != "10s" || proc["cwd"] != "/opt/legacy/frp" ||
		len(u.Metadata.Tags) != 2 || u.Spec.Health != nil {
		t.Fatalf("converted unit %+v", u)
	}
	// Existing files are not overwritten; the input is untouched.
	if code := run([]string{"import-legacy", "--from", src, "--to", out}, nil, &stdout, &stderr); code == 0 {
		t.Fatal("overwrote an existing unit file without --force")
	}
	after, _ := os.ReadFile(filepath.Join(src, "frp.json"))
	if !bytes.Equal(before, after) {
		t.Fatal("input file modified")
	}
	stdout.Reset()
	if code := run([]string{"import-legacy", "--from", src, "--dry-run"}, nil, &stdout, &stderr); code != 0 || !strings.Contains(stdout.String(), "name: frp") {
		t.Fatalf("dry run: %d %s", code, stdout.String())
	}
}
