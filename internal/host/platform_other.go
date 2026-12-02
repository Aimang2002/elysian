//go:build !linux

package host

import "os/exec"

// supported: host sampling only works on Linux.
const supported = false

func setChildAttrs(*exec.Cmd) {}
