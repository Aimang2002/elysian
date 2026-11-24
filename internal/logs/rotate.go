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
// truncation land at the new end. Lines written between the copy and the
// truncation can be lost; the window is a few milliseconds.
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
		if err := copyFile(path, path+".1"); err != nil {
			return false, fmt.Errorf("rotate %s: %w", path, err)
		}
	}
	if err := os.Truncate(path, 0); err != nil {
		return false, fmt.Errorf("rotate %s: %w", path, err)
	}
	return true, nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o640)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}
