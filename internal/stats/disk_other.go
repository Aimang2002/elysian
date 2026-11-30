//go:build !linux

package stats

import "github.com/Aimang2002/operations/internal/core"

func statDisk(string) (core.DiskUsage, bool) { return core.DiskUsage{}, false }
