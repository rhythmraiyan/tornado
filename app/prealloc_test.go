package main

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNotEnoughSpaceIsRefusedUpFront(t *testing.T) {
	dir := t.TempDir()
	free := freeSpace(dir)
	if free < 0 {
		t.Skip("free space unknown on this system")
	}
	err := preparePartFile(filepath.Join(dir, "huge.bin"+PartExt), free+(1<<30))
	var nr *errNoRoom
	if !errors.As(err, &nr) || !strings.Contains(FriendlyError(err), "Not enough disk space") {
		t.Fatalf("expected a disk-space refusal, got %v", err)
	}
}

// Writing near the end of a freshly prepared big file must not stall (NTFS zero-fill).
func TestWriteAtEndOfBigPartFileIsFast(t *testing.T) {
	dir := t.TempDir()
	const size = 6 << 30
	if free := freeSpace(dir); free >= 0 && free < size {
		t.Skip("not enough free space for the check")
	}
	p := filepath.Join(dir, "big.bin"+PartExt)
	if err := preparePartFile(p, size); err != nil {
		t.Fatal(err)
	}
	t0 := time.Now()
	if err := writeAtForTest(p, size-(1<<20), make([]byte, 1<<20)); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(t0); d > 3*time.Second {
		t.Fatalf("writing 1 MB at the end of a 6 GB part file took %v: the file isn't sparse", d)
	}
	checkSparseForTest(t, p)
}
