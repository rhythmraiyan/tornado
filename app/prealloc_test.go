package main

import (
	"errors"
	"net/http/httptest"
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

// Servers may answer "bytes=0-" with a plain 200 even though they support ranges.
// Such downloads used to get one connection and no resume: slow, and any drop meant
// starting a big file over.
func TestRangeSupportDetectedWhenServerAnswers200ToFullRange(t *testing.T) {
	data := randData(4 << 20)
	fs := &fileServer{data: data, ranges: true, fullFor0: true, perConnBS: 1 << 20}
	srv := httptest.NewServer(fs)
	defer srv.Close()
	m, _ := newTestManager(t)
	it := m.Add(AddOptions{URL: srv.URL + "/movie.mkv", Connections: 8})
	time.Sleep(600 * time.Millisecond)
	v := it.View()
	if !v.Resumable || v.MaxConns != 8 || len(v.Segments) < 2 {
		t.Fatalf("expected a resumable multi-part download, got resumable=%v parts=%d", v.Resumable, len(v.Segments))
	}
	it.Pause()
	it.Wait(5 * time.Second)
	done := it.View().Done
	m.Resume(it)
	v = waitDone(t, it, 30*time.Second)
	if v.Status != "Completed" {
		t.Fatalf("status %s: %s", v.Status, v.Error)
	}
	checkFile(t, v, data)
	if done == 0 {
		t.Fatal("nothing was downloaded before the pause")
	}
}
