package main

import (
	"fmt"
	"os"
	"path/filepath"
)

// preparePartFile creates the part file at its full size, ready for every connection to
// write its own range.
//
// On Windows the file is made sparse first. Without that, NTFS zero-fills everything
// before a write that lands past the data written so far: the connection fetching the
// end of a 20 GB file had to wait while ~17 GB of zeros hit the disk, tripped the idle
// watchdog, reconnected, and so on, so big multi-part downloads crawled or failed.
func preparePartFile(path string, size int64) error {
	if err := checkRoom(filepath.Dir(path), size); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	makeSparse(f)
	if err := f.Truncate(size); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

type errNoRoom struct{ msg string }

func (e *errNoRoom) Error() string { return e.msg }

// checkRoom refuses up front a file that cannot fit, instead of failing hours later.
func checkRoom(dir string, size int64) error {
	if size <= 0 {
		return nil
	}
	if limit := maxFileSize(dir); limit > 0 && size > limit {
		return &errNoRoom{fmt.Sprintf("This file (%s) is too big for that drive: it's formatted as FAT32, "+
			"which can't hold files over 4 GB. Pick a folder on another drive, or reformat the drive as exFAT or NTFS.", humanSize(size))}
	}
	if free := freeSpace(dir); free >= 0 && size > free {
		return &errNoRoom{fmt.Sprintf("Not enough disk space: this file needs %s but only %s is free on that drive.",
			humanSize(size), humanSize(free))}
	}
	return nil
}

func humanSize(n int64) string {
	f := float64(n)
	for _, u := range []string{"bytes", "KB", "MB", "GB"} {
		if f < 1024 {
			if u == "bytes" {
				return fmt.Sprintf("%d bytes", n)
			}
			return fmt.Sprintf("%.1f %s", f, u)
		}
		f /= 1024
	}
	return fmt.Sprintf("%.1f TB", f)
}
