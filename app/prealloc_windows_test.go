//go:build windows

package main

import (
	"testing"

	"golang.org/x/sys/windows"
)

func checkSparseForTest(t *testing.T, p string) {
	t.Helper()
	ptr, _ := windows.UTF16PtrFromString(p)
	attrs, err := windows.GetFileAttributes(ptr)
	if err != nil {
		t.Fatal(err)
	}
	if attrs&windows.FILE_ATTRIBUTE_SPARSE_FILE == 0 {
		t.Fatal("part file is not sparse")
	}
}
