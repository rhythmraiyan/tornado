package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func setSubtitles(m *Manager, lang string) {
	b, _ := json.Marshal(lang)
	m.UpdateSettings(map[string]json.RawMessage{"subtitles": b})
}

func TestSubtitlesAskedFor(t *testing.T) {
	dir := fakeYtDlp(t, "ok")
	m, _ := newTestManager(t)
	setSubtitles(m, "bn")
	it := m.Add(AddOptions{URL: "https://www.youtube.com/watch?v=abc", Video: true})
	waitStatus(t, it, "Completed")
	args, _ := os.ReadFile(filepath.Join(dir, "args.txt"))
	a := string(args)
	if !strings.Contains(a, "--write-subs") || !strings.Contains(a, "bn,bn-.*,-live_chat") || !strings.Contains(a, "--ignore-errors") {
		t.Fatalf("subtitle options missing:\n%s", a)
	}
}

func TestNoSubtitlesForAudioOrWhenOff(t *testing.T) {
	dir := fakeYtDlp(t, "ok")
	m, _ := newTestManager(t)
	it := m.Add(AddOptions{URL: "https://www.youtube.com/watch?v=abc", Video: true})
	waitStatus(t, it, "Completed")
	if a, _ := os.ReadFile(filepath.Join(dir, "args.txt")); strings.Contains(string(a), "--write-subs") || strings.Contains(string(a), "--ignore-errors") {
		t.Fatal("subtitles are off by default")
	}
	setSubtitles(m, "en")
	it = m.Add(AddOptions{URL: "https://www.youtube.com/watch?v=xyz", Video: true, Quality: "audio"})
	waitStatus(t, it, "Completed")
	if a, _ := os.ReadFile(filepath.Join(dir, "args.txt")); strings.Contains(string(a), "--write-subs") {
		t.Fatal("an MP3 has no subtitles")
	}
}

func TestRefusedSubtitlesDontFailTheVideo(t *testing.T) {
	fakeYtDlp(t, "subsfail")
	m, _ := newTestManager(t)
	setSubtitles(m, "en")
	it := m.Add(AddOptions{URL: "https://www.youtube.com/watch?v=abc", Video: true})
	v := waitStatus(t, it, "Completed", "Error")
	if v.Status != "Completed" {
		t.Fatalf("the video was saved, only subtitles failed: %+v", v)
	}
}

func TestBadSubtitleLanguageFallsBack(t *testing.T) {
	a := strings.Join(subtitleArgs("en; rm -rf", true), " ")
	if !strings.Contains(a, "en,en-.*") || !strings.Contains(a, "--embed-subs") {
		t.Fatal(a)
	}
}
