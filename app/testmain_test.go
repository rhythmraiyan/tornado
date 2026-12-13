package main

import (
	"os"
	"testing"
)

// Tests never touch the real Tornado data folder (settings, logins, the Mac's yt-dlp copy).
func TestMain(m *testing.M) {
	d, err := os.MkdirTemp("", "tornado-test-data")
	if err != nil {
		panic(err)
	}
	os.Setenv("APPDATA", d)
	code := m.Run()
	os.RemoveAll(d)
	os.Exit(code)
}
