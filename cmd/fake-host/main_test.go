package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func readMilli(t *testing.T, p string) int {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	v, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// SPEC-0024: "ctl temp" holds a sensor (by name or name/device) and "auto"
// lets it drift around the fixture reading again.
func TestTempHold(t *testing.T) {
	dir := t.TempDir()
	fixtures := filepath.Join("..", "..", "testdata", "host")
	if err := ctl(dir, fixtures, []string{"set", "owner"}); err != nil {
		t.Fatal(err)
	}
	hw := filepath.Join(dir, "root", "sys", "class", "hwmon")
	cpu, nvme0, nvme1 := filepath.Join(hw, "hwmon6", "temp1_input"), filepath.Join(hw, "hwmon3", "temp1_input"), filepath.Join(hw, "hwmon4", "temp1_input")
	if err := ctl(dir, fixtures, []string{"temp", "coretemp", "88"}); err != nil {
		t.Fatal(err)
	}
	if err := ctl(dir, fixtures, []string{"temp", "nvme/nvme1", "82"}); err != nil {
		t.Fatal(err)
	}
	if err := tickTemps(dir); err != nil {
		t.Fatal(err)
	}
	if v := readMilli(t, cpu); v != 88000 {
		t.Fatalf("coretemp %d, want held at 88000", v)
	}
	if v := readMilli(t, filepath.Join(hw, "hwmon6", "temp3_input")); v != 88000 {
		t.Fatalf("every input of the sensor is held, got %d", v)
	}
	if v := readMilli(t, nvme1); v != 82000 {
		t.Fatalf("nvme1 %d, want 82000", v)
	}
	if v := readMilli(t, nvme0); v < 42850-1500 || v > 42850+1500 {
		t.Fatalf("nvme0 %d, want drifting around its fixture reading", v)
	}
	if err := ctl(dir, fixtures, []string{"temp", "coretemp", "auto"}); err != nil {
		t.Fatal(err)
	}
	if v := readMilli(t, cpu); v < 70000-1500 || v > 70000+1500 {
		t.Fatalf("coretemp %d after auto, want around the fixture 70000", v)
	}
	if err := ctl(dir, fixtures, []string{"temp", "coretemp", "hot"}); err == nil {
		t.Fatal("temp accepted a non-number")
	}
}
