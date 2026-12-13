//go:build !windows

package main

import "testing"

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
