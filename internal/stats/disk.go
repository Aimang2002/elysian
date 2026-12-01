package stats

import (
	"github.com/Aimang2002/operations/internal/core"
)

// Disk samples the file systems holding paths (statfs), once per file
// system: two paths on one partition give one entry, named after the first
// path. Paths that cannot be read are skipped. The alerting rule
// disk_usage calls it once a minute (SPEC-0006 3.2).
func (s *Sampler) Disk(paths []string) []core.DiskUsage {
	return SampleDisk(paths)
}

// SampleDisk is Disk without a sampler.
func SampleDisk(paths []string) []core.DiskUsage {
	out := []core.DiskUsage{}
	seen := map[string]bool{}
	for _, p := range paths {
		d, ok := statDisk(p)
		if !ok || seen[d.Device] {
			continue
		}
		seen[d.Device] = true
		out = append(out, d)
	}
	return out
}
