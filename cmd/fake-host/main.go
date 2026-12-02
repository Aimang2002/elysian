// Command fake-host gives the development instance a machine to sample
// (SPEC-0008 3.6): it copies a fixture set of testdata/host into a
// directory and keeps its counters moving, so the host sampler sees live
// CPU, disk and network rates, memory and temperatures that drift, and a
// fake nvidia-smi whose mode can be switched. It never touches the real
// /proc, /sys or GPU.
//
//	fake-host serve -dir .dev/fake-host -set owner [-interval 5s]
//	fake-host ctl -dir .dev/fake-host <command>
//
// Point the dev instance at it in .dev/config.yaml:
//
//	host:
//	  proc_root:   <dir>/root/proc
//	  sys_root:    <dir>/root/sys
//	  statfs_file: <dir>/root/statfs
//	  nvidia_smi:  <dir>/nvidia-smi
//
// ctl commands (they edit the files; serve need not be running):
//
//	set owner|cloud|nvidia2|amd|intel  copy another fixture set (restart the
//	                                   panel: GPUs are probed at start)
//	cpu <percent>|auto                 hold the CPU busy at percent
//	mem <available percent>|auto       hold MemAvailable at percent
//	power ac|battery|low               mains on; on battery at 76%; at 15%
//	gpu ok|two|driver_error|stuck|none the fake nvidia-smi's mode (set picks
//	                                   ok for owner, two for nvidia2, none
//	                                   for the others)
//	gpu-temp <celsius>                 the first NVIDIA card's temperature
package main

import (
	"bufio"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"math/rand/v2"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	switch os.Args[1] {
	case "serve":
		fs := flag.NewFlagSet("serve", flag.ExitOnError)
		dir := fs.String("dir", ".dev/fake-host", "working directory")
		set := fs.String("set", "owner", "fixture set of testdata/host")
		fixtures := fs.String("fixtures", "testdata/host", "fixture directory")
		interval := fs.Duration("interval", 5*time.Second, "how often counters move")
		_ = fs.Parse(os.Args[2:])
		if err := serve(*dir, *fixtures, *set, *interval); err != nil {
			log.Fatal(err)
		}
	case "ctl":
		fs := flag.NewFlagSet("ctl", flag.ExitOnError)
		dir := fs.String("dir", ".dev/fake-host", "working directory")
		fixtures := fs.String("fixtures", "testdata/host", "fixture directory")
		_ = fs.Parse(os.Args[2:])
		if err := ctl(*dir, *fixtures, fs.Args()); err != nil {
			log.Fatal(err)
		}
	default:
		usage()
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: fake-host serve -dir DIR -set SET | fake-host ctl -dir DIR COMMAND (see the package comment)")
	os.Exit(2)
}

func serve(dir, fixtures, set string, interval time.Duration) error {
	if _, err := os.Stat(filepath.Join(dir, "root")); errors.Is(err, fs.ErrNotExist) {
		if err := install(dir, fixtures, set); err != nil {
			return err
		}
	}
	log.Printf("fake-host: animating %s every %s", filepath.Join(dir, "root"), interval)
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-sig:
			return nil
		case <-t.C:
			if err := tick(dir, interval); err != nil {
				log.Printf("tick: %v", err)
			}
		}
	}
}

// install copies a fixture set into dir/root and the fake nvidia-smi into
// dir.
func install(dir, fixtures, set string) error {
	src := filepath.Join(fixtures, set)
	if fi, err := os.Stat(filepath.Join(src, "proc")); err != nil || !fi.IsDir() {
		return fmt.Errorf("%s is not a fixture set", src)
	}
	root := filepath.Join(dir, "root")
	if err := os.RemoveAll(root); err != nil {
		return err
	}
	if err := copyTree(src, root); err != nil {
		return err
	}
	smi, err := os.ReadFile(filepath.Join(fixtures, "fake-nvidia-smi"))
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "nvidia-smi"), smi, 0o755); err != nil {
		return err
	}
	// The fake nvidia-smi matches the set: one card, two, or none (a
	// driver without a card, like a machine with nvidia-utils but no GPU).
	mode := map[string]string{"owner": "ok", "nvidia2": "two"}[set]
	if mode == "" {
		mode = "none"
	}
	return os.WriteFile(filepath.Join(dir, "nvidia-smi.mode"), []byte(mode+"\n"), 0o644)
}

func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
}

// knob reads dir/<name> as a number ("auto" or missing: ok false).
func knob(dir, name string) (float64, bool) {
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		return 0, false
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(string(b)), 64)
	return v, err == nil
}

// editLines rewrites a file line by line.
func editLines(path string, f func(fields []string) []string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var out []string
	sc := bufio.NewScanner(strings.NewReader(string(data)))
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if f := f(strings.Fields(line)); f != nil {
			line = strings.Join(f, " ")
		}
		out = append(out, line)
	}
	return writeAtomic(path, []byte(strings.Join(out, "\n")+"\n"), 0o644)
}

func add(s string, d uint64) string {
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return s
	}
	return strconv.FormatUint(n+d, 10)
}

// tick moves every counter by one interval.
func tick(dir string, interval time.Duration) error {
	root := filepath.Join(dir, "root")
	jiffies := uint64(interval.Seconds() * 100) // USER_HZ
	busy, fixed := knob(dir, "cpu")
	if err := tickCPU(filepath.Join(root, "proc", "stat"), jiffies, busy, fixed); err != nil {
		return err
	}
	_ = editLines(filepath.Join(root, "proc", "diskstats"), func(f []string) []string {
		if len(f) < 14 {
			return nil
		}
		f[5] = add(f[5], uint64(rand.IntN(20000)))
		f[9] = add(f[9], uint64(rand.IntN(40000)))
		f[12] = add(f[12], uint64(rand.IntN(int(interval.Milliseconds()/2+1))))
		return f
	})
	_ = editNetDev(filepath.Join(root, "proc", "net", "dev"), interval)
	if avail, ok := knob(dir, "mem"); ok {
		_ = setAvailable(filepath.Join(root, "proc", "meminfo"), avail)
	}
	return nil
}

// tickCPU moves every core by jiffies (busy percent of them, or a random
// share) and the aggregate line by their sum.
func tickCPU(path string, jiffies uint64, busy float64, fixed bool) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	var sum [4]uint64 // user, system, idle, iowait
	agg := -1
	for i, l := range lines {
		f := strings.Fields(l)
		if len(f) < 9 || !strings.HasPrefix(f[0], "cpu") {
			continue
		}
		if f[0] == "cpu" {
			agg = i
			continue
		}
		share := busy / 100
		if !fixed {
			share = 0.1 + rand.Float64()*0.4
		}
		b := uint64(float64(jiffies) * min(max(share, 0), 1))
		d := [4]uint64{b * 7 / 10, b * 2 / 10, jiffies - b, b - b*7/10 - b*2/10}
		for k, col := range []int{1, 3, 4, 5} {
			f[col] = add(f[col], d[k])
			sum[k] += d[k]
		}
		lines[i] = strings.Join(f, " ")
	}
	if agg >= 0 {
		f := strings.Fields(lines[agg])
		for k, col := range []int{1, 3, 4, 5} {
			f[col] = add(f[col], sum[k])
		}
		lines[agg] = strings.Join(f, " ")
	}
	return writeAtomic(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
}

func editNetDev(path string, interval time.Duration) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	for i, l := range lines {
		name, rest, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		f := strings.Fields(rest)
		if len(f) < 9 {
			continue
		}
		f[0] = add(f[0], uint64(rand.IntN(int(interval.Seconds()*2_000_000)+1)))
		f[8] = add(f[8], uint64(rand.IntN(int(interval.Seconds()*500_000)+1)))
		lines[i] = name + ": " + strings.Join(f, " ")
	}
	return writeAtomic(path, []byte(strings.Join(lines, "\n")+"\n"), 0o644)
}

func setAvailable(path string, percent float64) error {
	var total uint64
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	for _, l := range strings.Split(string(data), "\n") {
		if f := strings.Fields(l); len(f) >= 2 && f[0] == "MemTotal:" {
			total, _ = strconv.ParseUint(f[1], 10, 64)
		}
	}
	return editLines(path, func(f []string) []string {
		if len(f) >= 2 && f[0] == "MemAvailable:" {
			f[1] = strconv.FormatUint(uint64(float64(total)*percent/100), 10)
			return f
		}
		return nil
	})
}

// writeAtomic replaces a file in one step, so the sampler never reads it
// half written.
func writeAtomic(path string, data []byte, mode os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func writeFile(path, text string) error { return writeAtomic(path, []byte(text+"\n"), 0o644) }

func ctl(dir, fixtures string, args []string) error {
	if len(args) < 2 {
		usage()
	}
	cmd, arg := args[0], args[1]
	root := filepath.Join(dir, "root")
	switch cmd {
	case "set":
		return install(dir, fixtures, arg)
	case "cpu", "mem":
		if arg == "auto" {
			return os.Remove(filepath.Join(dir, cmd))
		}
		if _, err := strconv.ParseFloat(arg, 64); err != nil {
			return fmt.Errorf("%s takes a percentage or auto", cmd)
		}
		if cmd == "mem" {
			if err := setAvailable(filepath.Join(root, "proc", "meminfo"), mustFloat(arg)); err != nil {
				return err
			}
		}
		return writeFile(filepath.Join(dir, cmd), arg)
	case "power":
		ps := filepath.Join(root, "sys", "class", "power_supply")
		if _, err := os.Stat(filepath.Join(ps, "BAT0")); err != nil {
			return errors.New("this fixture set has no battery")
		}
		online, status, capacity, current := "1", "Full", "100", "0"
		switch arg {
		case "ac":
		case "battery":
			online, status, capacity, current = "0", "Discharging", "76", "1500000"
		case "low":
			online, status, capacity, current = "0", "Discharging", "15", "1500000"
		default:
			return errors.New("power takes ac, battery or low")
		}
		charge := strconv.Itoa(4000000 * mustInt(capacity) / 100)
		for f, v := range map[string]string{"AC/online": online, "BAT0/status": status, "BAT0/capacity": capacity,
			"BAT0/current_now": current, "BAT0/charge_now": charge} {
			if err := writeFile(filepath.Join(ps, f), v); err != nil {
				return err
			}
		}
		return nil
	case "gpu":
		switch arg {
		case "ok", "two", "driver_error", "stuck", "none":
			return writeFile(filepath.Join(dir, "nvidia-smi.mode"), arg)
		}
		return errors.New("gpu takes ok, two, driver_error, stuck or none")
	case "gpu-temp":
		if _, err := strconv.Atoi(arg); err != nil {
			return errors.New("gpu-temp takes whole degrees")
		}
		return writeFile(filepath.Join(dir, "nvidia-smi.temp"), arg)
	}
	usage()
	return nil
}

func mustFloat(s string) float64 { v, _ := strconv.ParseFloat(s, 64); return v }
func mustInt(s string) int       { v, _ := strconv.Atoi(s); return v }
