//go:build !linux

package systemdtest

import "syscall"

func sysProcAttr() *syscall.SysProcAttr { return nil }
