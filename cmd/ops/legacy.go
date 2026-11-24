package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Aimang2002/operations/internal/core"
	"github.com/Aimang2002/operations/internal/fsutil"
	"github.com/Aimang2002/operations/internal/legacy"
	"github.com/Aimang2002/operations/internal/probe"
	"github.com/Aimang2002/operations/internal/provider/process"
	"github.com/Aimang2002/operations/internal/provider/process/runner"
	"github.com/Aimang2002/operations/internal/provider/process/runner/native"
	"github.com/Aimang2002/operations/internal/provider/process/runtime"
	"github.com/Aimang2002/operations/internal/registry"
)

// importLegacy converts old services.d/*.json files. It only reads the
// input directory and refuses to overwrite existing unit files unless
// --force is given.
func importLegacy(args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("import-legacy", flag.ContinueOnError)
	fs.SetOutput(stderr)
	from := fs.String("from", "", "directory with the old services.d/*.json files (read only)")
	to := fs.String("to", "", "output directory (default $OPS_HOME/units.d)")
	protect := fs.String("protect", "", "comma-separated unit names to mark protected (for example frp)")
	force := fs.Bool("force", false, "overwrite existing unit files")
	dry := fs.Bool("dry-run", false, "print the converted specs instead of writing them")
	if err := fs.Parse(args); err != nil {
		return usageError{err.Error()}
	}
	if *from == "" {
		return usageError{"import-legacy needs --from DIR"}
	}
	out := *to
	if out == "" && !*dry {
		cfg, err := loadConfig()
		if err != nil {
			return err
		}
		out = cfg.UnitsDir()
	}
	protected := map[string]bool{}
	for _, n := range strings.Split(*protect, ",") {
		if n = strings.TrimSpace(n); n != "" {
			protected[n] = true
		}
	}
	files, err := filepath.Glob(filepath.Join(*from, "*.json"))
	if err != nil {
		return err
	}
	sort.Strings(files)
	if len(files) == 0 {
		return fmt.Errorf("no *.json files in %s", *from)
	}
	runners := runner.NewRegistry()
	_ = runners.Register(native.Name, native.New(core.SystemClock{}))
	providers := core.NewRegistry[core.Provider]("provider")
	_ = providers.Register(process.Kind, process.ValidatorOnly(runners, runtime.NewRegistry()))
	validator := registry.NewValidator(core.LocalNode, providers, probe.NewRegistry(core.SystemClock{}))

	var results []legacy.Result
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		probeName := legacy.SanitizeName(strings.TrimSuffix(filepath.Base(f), ".json"))
		res, err := legacy.Convert(f, data, false)
		if err != nil {
			return err
		}
		if protected[res.Unit.Metadata.Name] || protected[probeName] {
			res.Unit.Spec.Protected = true
		}
		results = append(results, res)
	}
	var set []core.Unit
	for _, r := range results {
		set = append(set, r.Unit)
	}
	failed := false
	for _, r := range results {
		if err := validator.ValidateUnit(r.Unit, set); err != nil {
			fmt.Fprintf(stderr, "%s: converted spec is invalid: %v\n", r.Source, err)
			failed = true
		}
	}
	if failed {
		return errors.New("nothing written")
	}
	if !*dry {
		if err := os.MkdirAll(out, 0o750); err != nil {
			return err
		}
	}
	for _, r := range results {
		content, err := legacy.Render(r)
		if err != nil {
			return err
		}
		if *dry {
			fmt.Fprintf(stdout, "---\n%s", content)
			continue
		}
		target := filepath.Join(out, r.Unit.Metadata.Name+".yaml")
		if _, err := os.Stat(target); err == nil && !*force {
			return fmt.Errorf("%s exists; use --force to overwrite", target)
		}
		if err := fsutil.AtomicWrite(target, content, 0o640); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "%s -> %s\n", filepath.Base(r.Source), target)
		for _, n := range r.Notes {
			fmt.Fprintf(stdout, "  note: %s\n", n)
		}
	}
	return nil
}
