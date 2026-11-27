//go:build linux

package systemdtest

import "syscall"

// sysProcAttr makes the private dbus-daemon die with the process that
// started it, so a crashed test or fake leaves no bus behind.
func sysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
}
