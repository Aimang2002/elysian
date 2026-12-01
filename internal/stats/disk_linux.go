package stats

import (
	"fmt"

	"golang.org/x/sys/unix"

	"github.com/Aimang2002/operations/internal/core"
)

// statDisk measures the file system holding path like df does: used is
// total minus free, and the percentage is used / (used + available), so
// the blocks reserved for root count as full.
func statDisk(path string) (core.DiskUsage, bool) {
	var st unix.Statfs_t
	if err := unix.Statfs(path, &st); err != nil {
		return core.DiskUsage{}, false
	}
	bs := uint64(st.Bsize)
	total := st.Blocks * bs
	used := (st.Blocks - st.Bfree) * bs
	avail := st.Bavail * bs
	d := core.DiskUsage{Path: path, TotalBytes: total, UsedBytes: used,
		Device: fmt.Sprintf("%x:%x", st.Fsid.Val[0], st.Fsid.Val[1])}
	if used+avail > 0 {
		d.Percent = float64(used) * 100 / float64(used+avail)
	}
	return d, true
}
