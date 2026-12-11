// Package archtest enforces the dependency-direction rules of ADR-0004 and
// CLAUDE.md ("architecture rules") on the import graph of the module.
package archtest

import (
	"bytes"
	"encoding/json"
	"io"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const module = "github.com/Aimang2002/elysian"

type pkg struct {
	ImportPath   string
	Imports      []string
	TestImports  []string
	XTestImports []string
}

func listPackages(t *testing.T) []pkg {
	t.Helper()
	goBin, err := exec.LookPath("go")
	if err != nil {
		goBin = filepath.Join(runtime.GOROOT(), "bin", "go")
	}
	cmd := exec.Command(goBin, "list", "-json", "./...")
	cmd.Dir = filepath.Join("..", "..")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	var pkgs []pkg
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var p pkg
		if err := dec.Decode(&p); err == io.EOF {
			break
		} else if err != nil {
			t.Fatalf("decode go list output: %v", err)
		}
		pkgs = append(pkgs, p)
	}
	if len(pkgs) == 0 {
		t.Fatal("go list returned no packages")
	}
	return pkgs
}

func rel(path string) string {
	return strings.TrimPrefix(strings.TrimPrefix(path, module), "/")
}

func internalImports(p pkg) []string {
	var out []string
	seen := map[string]bool{}
	for _, list := range [][]string{p.Imports, p.TestImports, p.XTestImports} {
		for _, imp := range list {
			if strings.HasPrefix(imp, module+"/") && !seen[imp] {
				seen[imp] = true
				out = append(out, rel(imp))
			}
		}
	}
	return out
}

func under(path, prefix string) bool {
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

// providerOf returns the provider implementation an import path belongs to
// ("process" for internal/provider/process/runner), or "" when the path is
// not inside a provider implementation.
func providerOf(path string) string {
	const base = "internal/provider/"
	if !strings.HasPrefix(path, base) {
		return ""
	}
	return strings.SplitN(strings.TrimPrefix(path, base), "/", 2)[0]
}

// appLayer lists packages that extension implementations and the domain core
// must never import.
var appLayer = []string{
	"internal/api", "internal/app", "internal/jobs", "internal/reconcile",
	"internal/boot", "internal/alert", "internal/policy", "internal/registry",
	"internal/discovery", "cmd",
}

// implLayer lists extension-point implementation packages.
var implLayer = []string{
	"internal/provider", "internal/probe", "internal/logs", "internal/notify",
	"internal/store", "internal/auth", "internal/procfs", "internal/config", "internal/fsutil", "internal/tlscert",
}

func TestCoreImportsNothingInternal(t *testing.T) {
	for _, p := range listPackages(t) {
		if !under(rel(p.ImportPath), "internal/core") {
			continue
		}
		for _, imp := range internalImports(p) {
			if !under(imp, "internal/core") {
				t.Errorf("%s imports %s: internal/core must not import other module packages", rel(p.ImportPath), imp)
			}
		}
	}
}

func TestProvidersDoNotImportEachOther(t *testing.T) {
	for _, p := range listPackages(t) {
		self := providerOf(rel(p.ImportPath))
		if self == "" {
			continue
		}
		for _, imp := range internalImports(p) {
			if other := providerOf(imp); other != "" && other != self {
				t.Errorf("%s imports %s: providers must not import each other", rel(p.ImportPath), imp)
			}
		}
	}
}

func TestImplementationsDoNotImportAppLayer(t *testing.T) {
	for _, p := range listPackages(t) {
		path := rel(p.ImportPath)
		isImpl := false
		for _, l := range implLayer {
			if under(path, l) {
				isImpl = true
			}
		}
		if !isImpl {
			continue
		}
		for _, imp := range internalImports(p) {
			for _, a := range appLayer {
				if under(imp, a) {
					t.Errorf("%s imports %s: extension implementations must not depend on the application layer", path, imp)
				}
			}
		}
	}
}

func TestProviderFamilyHelpers(t *testing.T) {
	cases := map[string]string{
		"internal/provider":                       "",
		"internal/provider/process":               "process",
		"internal/provider/process/runner/native": "process",
		"internal/probe":                          "",
	}
	for in, want := range cases {
		if got := providerOf(in); got != want {
			t.Errorf("providerOf(%q) = %q, want %q", in, got, want)
		}
	}
}
