package systemdtest

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Daemon is a private dbus-daemon on a unix socket: the bus the fake
// systemd serves on. It is never the real session or system bus.
type Daemon struct {
	socket string
	config string

	mu   sync.Mutex
	cmd  *exec.Cmd
	done chan struct{}
}

// busConfig is a minimal session bus: EXTERNAL auth (same uid only), any
// name may be owned, every message allowed.
const busConfig = `<!DOCTYPE busconfig PUBLIC "-//freedesktop//DTD D-Bus Bus Configuration 1.0//EN"
 "http://www.freedesktop.org/standards/dbus/1.0/busconfig.dtd">
<busconfig>
  <type>session</type>
  <listen>unix:path=%s</listen>
  <auth>EXTERNAL</auth>
  <policy context="default">
    <allow send_destination="*" eavesdrop="true"/>
    <allow eavesdrop="true"/>
    <allow own="*"/>
  </policy>
</busconfig>
`

// DaemonBinary is the dbus-daemon executable.
var DaemonBinary = "dbus-daemon"

// StartDaemon starts dbus-daemon listening on socket (an absolute path of
// at most 107 bytes). The configuration file is written next to it.
func StartDaemon(socket string) (*Daemon, error) {
	if len(socket) > 107 {
		return nil, fmt.Errorf("socket path %q is too long for a unix socket", socket)
	}
	d := &Daemon{socket: socket, config: strings.TrimSuffix(socket, filepath.Ext(socket)) + ".conf"}
	if err := os.WriteFile(d.config, fmt.Appendf(nil, busConfig, socket), 0o600); err != nil {
		return nil, err
	}
	return d, d.Start()
}

// Address is the D-Bus address of the bus.
func (d *Daemon) Address() string { return "unix:path=" + d.socket }

// Socket is the bus socket path.
func (d *Daemon) Socket() string { return d.socket }

// Start runs the daemon (again) on the same socket and returns once it
// accepts connections.
func (d *Daemon) Start() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.cmd != nil {
		return nil
	}
	_ = os.Remove(d.socket)
	cmd := exec.Command(DaemonBinary, "--nofork", "--nopidfile", "--config-file="+d.config, "--print-address")
	cmd.SysProcAttr = sysProcAttr()
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return fmt.Errorf("dbus-daemon is needed for the fake systemd (install the dbus package): %w", err)
		}
		return err
	}
	ready := make(chan error, 1)
	go func() {
		line, err := bufio.NewReader(out).ReadString('\n')
		if err != nil {
			ready <- fmt.Errorf("dbus-daemon did not start: %w", err)
			return
		}
		if !strings.Contains(line, d.socket) {
			ready <- fmt.Errorf("dbus-daemon listens on %q, want %s", strings.TrimSpace(line), d.socket)
			return
		}
		ready <- nil
	}()
	select {
	case err := <-ready:
		if err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return err
		}
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return errors.New("dbus-daemon did not start within 10s")
	}
	d.cmd = cmd
	d.done = make(chan struct{})
	go func(done chan struct{}) {
		_ = cmd.Wait()
		close(done)
	}(d.done)
	return nil
}

// Stop ends the daemon (every connection drops) and waits for it.
func (d *Daemon) Stop() {
	d.mu.Lock()
	cmd, done := d.cmd, d.done
	d.cmd = nil
	d.mu.Unlock()
	if cmd == nil {
		return
	}
	_ = cmd.Process.Kill()
	<-done
	_ = os.Remove(d.socket)
}

// Running reports whether the daemon runs.
func (d *Daemon) Running() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.cmd != nil
}
