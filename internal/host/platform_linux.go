package host

import (
	"os/exec"
	"syscall"
)

// supported: host sampling reads Linux's /proc and /sys.
const supported = true

// setChildAttrs makes nvidia-smi die with the panel (it is the panel's
// helper, not a managed service).
func setChildAttrs(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
}
