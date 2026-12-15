package main

import (
	"bytes"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A file of the same name in the folder: "Keep both" numbers the new one,
// "Replace old file" writes over it.
func TestConfirmReplaceOrKeepBoth(t *testing.T) {
	data := randData(256 << 10)
	srv := httptest.NewServer(&fileServer{data: data, ranges: true})
	defer srv.Close()
	m, _ := newTestManager(t)

	for _, replace := range []bool{false, true} {
		it := m.Add(AddOptions{URL: srv.URL + "/report.pdf", Pending: true})
		info := m.PreviewInfo(it)
		folder := info["folder"].(string)
		old := filepath.Join(folder, "report.pdf")
		if err := os.MkdirAll(folder, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(old, []byte("old version"), 0o644); err != nil {
			t.Fatal(err)
		}
		if info = m.PreviewInfo(it); info["fileExists"] != true {
			t.Fatalf("existing file not reported: %v", info)
		}
		m.Confirm(it, ConfirmOptions{Start: true, Replace: replace})
		v := waitDone(t, it, 20*time.Second)
		checkFile(t, v, data)
		got, _ := os.ReadFile(old)
		if replace && (v.Path != old || !bytes.Equal(got, data)) {
			t.Fatalf("replace: saved to %s, old file now %d bytes", v.Path, len(got))
		}
		if !replace && (v.Path == old || string(got) != "old version") {
			t.Fatalf("keep both: saved to %s, old file %q", v.Path, got)
		}
		m.Remove(it, false)
		os.Remove(old)
	}
}

// The same link already in the list is reported with its id, so the dialog can go to it.
func TestPreviewReportsDuplicateInList(t *testing.T) {
	data := randData(64 << 10)
	srv := httptest.NewServer(&fileServer{data: data, ranges: true})
	defer srv.Close()
	m, _ := newTestManager(t)
	first := m.Add(AddOptions{URL: srv.URL + "/a.zip"})
	waitDone(t, first, 20*time.Second)
	second := m.Add(AddOptions{URL: srv.URL + "/a.zip", Pending: true})
	info := m.PreviewInfo(second)
	if info["dupId"] != first.ID || info["dupDone"] != true {
		t.Fatalf("duplicate not reported: %v", info)
	}
}
