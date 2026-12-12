//go:build windows

package main

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

const fsctlSetSparse = 0x000900c4

func makeSparse(f *os.File) {
	var n uint32
	_ = windows.DeviceIoControl(windows.Handle(f.Fd()), fsctlSetSparse, nil, 0, nil, 0, &n, nil)
}

func freeSpace(dir string) int64 {
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return -1
	}
	var avail, total, free uint64
	if windows.GetDiskFreeSpaceEx(p, &avail, &total, &free) != nil {
		return -1
	}
	return int64(avail)
}

// maxFileSize returns 4 GB - 1 on FAT/FAT32 drives, 0 when there is no such limit.
func maxFileSize(dir string) int64 {
	vol := filepath.VolumeName(dir)
	if vol == "" {
		return 0
	}
	root, err := windows.UTF16PtrFromString(vol + `\`)
	if err != nil {
		return 0
	}
	var fs [64]uint16
	if windows.GetVolumeInformation(root, nil, 0, nil, nil, nil, &fs[0], uint32(len(fs))) != nil {
		return 0
	}
	if strings.HasPrefix(strings.ToUpper(windows.UTF16ToString(fs[:])), "FAT") {
		return 1<<32 - 1
	}
	return 0
}
