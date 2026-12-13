//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestParseScutilProxy(t *testing.T) {
	out := []byte(`<dictionary> {
  HTTPEnable : 1
  HTTPPort : 8080
  HTTPProxy : proxy.corp.example
  HTTPSEnable : 0
}`)
	if got := parseScutilProxy(out); got != "http://proxy.corp.example:8080" {
		t.Fatal(got)
	}
	if parseScutilProxy([]byte("<dictionary> {\n  HTTPEnable : 0\n}")) != "" {
		t.Fatal("disabled proxy used")
	}
}

func TestSyncDirCopiesOnlyChanges(t *testing.T) {
	src, dst := t.TempDir(), t.TempDir()
	os.MkdirAll(filepath.Join(src, "icons"), 0o755)
	os.WriteFile(filepath.Join(src, "manifest.json"), []byte(`{"version":"1"}`), 0o644)
	os.WriteFile(filepath.Join(src, "icons", "i.png"), []byte("png"), 0o644)
	if err := syncDir(src, dst); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dst, "icons", "i.png")); string(b) != "png" {
		t.Fatal("icon not copied")
	}
	os.WriteFile(filepath.Join(src, "manifest.json"), []byte(`{"version":"2"}`), 0o644)
	if err := syncDir(src, dst); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dst, "manifest.json")); string(b) != `{"version":"2"}` {
		t.Fatalf("not refreshed: %s", b)
	}
}
