// Package version exposes build metadata injected at link time.
package version

// Version is the build version. It is set with -ldflags at build time and
// must not be modified at runtime.
var Version = "dev"
