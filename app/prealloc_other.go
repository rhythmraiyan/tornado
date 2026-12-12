//go:build !windows

package main

import (
	"os"
	"syscall"
)

func makeSparse(*os.File) {} // Linux and macOS file systems are sparse already

func freeSpace(dir string) int64 {
	var st syscall.Statfs_t
	if syscall.Statfs(dir, &st) != nil {
		return -1
	}
	return int64(st.Bavail) * int64(st.Bsize)
}

func maxFileSize(string) int64 { return 0 }
