package logs

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
)

// RotateIfLarger rotates path with copy-truncate when it is at least
// maxSize bytes, keeping keep numbered copies (<path>.1 is the newest).
//
// Copy-truncate is used because supervised processes write to the file
// through their own descriptor (ADR-0006: output does not pass through the
// manager), so the file cannot be renamed under them. Processes must open
// the file with O_APPEND (the native runner does) so that writes after the
// truncation land at the new end. Bytes appended while the copy runs are
// copied too (until the size stops growing), so only a write landing
// between that last size check and the truncation can be lost; the window
// is a single stat and truncate.
func RotateIfLarger(path string, maxSize int64, keep int) (bool, error) {
	fi, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("rotate %s: %w", path, err)
	}
	if maxSize <= 0 || fi.Size() < maxSize {
		return false, nil
	}
	if keep > 0 {
		for i := keep - 1; i >= 1; i-- {
			from := path + "." + strconv.Itoa(i)
			if _, err := os.Stat(from); err == nil {
				if err := os.Rename(from, path+"."+strconv.Itoa(i+1)); err != nil {
					return false, fmt.Errorf("rotate %s: %w", path, err)
				}
			}
		}
		n, err := copyFile(path, path+".1")
		if err != nil {
			return false, fmt.Errorf("rotate %s: %w", path, err)
		}
		if err := catchUp(path, path+".1", n); err != nil {
			return false, fmt.Errorf("rotate %s: %w", path, err)
		}
	}
	if err := os.Truncate(path, 0); err != nil {
		return false, fmt.Errorf("rotate %s: %w", path, err)
	}
	return true, nil
}

// copyFile copies src to dst atomically and returns the bytes copied.
func copyFile(src, dst string) (int64, error) {
	in, err := os.Open(src)
	if err != nil {
		return 0, err
	}
	defer in.Close()
	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o640)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, in)
	if err != nil {
		_ = out.Close()
		return n, err
	}
	if err := out.Close(); err != nil {
		return n, err
	}
	return n, os.Rename(tmp, dst)
}

// catchUp appends to dst what was written to src after its first copied
// bytes, until a size check finds nothing new (at most a few rounds, so a
// writer faster than the copy cannot keep the rotation from finishing).
func catchUp(src, dst string, copied int64) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return err
	}
	for range 8 {
		fi, err := in.Stat()
		if err != nil {
			_ = out.Close()
			return err
		}
		if fi.Size() <= copied {
			break
		}
		n, err := io.Copy(out, io.NewSectionReader(in, copied, fi.Size()-copied))
		copied += n
		if err != nil {
			_ = out.Close()
			return err
		}
	}
	return out.Close()
}
