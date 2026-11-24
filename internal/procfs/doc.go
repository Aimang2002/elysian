// Package procfs reads process information from /proc and wraps signal
// delivery with the safety guards required on the shared server: it never
// signals pid or process group values <= 1 (kill(-1) or kill(0) would hit
// unrelated processes, including the SSH tunnel) nor the manager's own
// process or group.
package procfs
