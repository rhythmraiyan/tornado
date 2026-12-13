package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Live checks against real sites, off by default: TORNADO_LIVE=1 go test -run Live
// (needs yt-dlp on PATH and internet). The UI check workflow runs them.
func TestLivePlaylist(t *testing.T) {
	if os.Getenv("TORNADO_LIVE") == "" {
		t.Skip("set TORNADO_LIVE=1")
	}
	link := "https://www.youtube.com/@YouTube/videos"
	if !IsPlaylistURL(link) {
		t.Fatal("not seen as a playlist")
	}
	title, videos, err := listPlaylist(context.Background(), link)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%q: %d videos; first %v", title, len(videos), videos[0])
	if len(videos) < 5 {
		t.Fatalf("only %d videos", len(videos))
	}
}

// liveDownload downloads one real video; YouTube's bot check (common from data centres,
// rare at home) skips instead of failing.
func liveDownload(t *testing.T, link, subs string) {
	if os.Getenv("TORNADO_LIVE") == "" {
		t.Skip("set TORNADO_LIVE=1")
	}
	m, _ := newTestManager(t)
	if subs != "" {
		setSubtitles(m, subs)
	}
	it := m.Add(AddOptions{URL: link, Video: true, Quality: "360p"})
	for start := time.Now(); time.Since(start) < 4*time.Minute; time.Sleep(time.Second) {
		switch v := it.View(); v.Status {
		case "Completed":
			fi, err := os.Stat(v.Path)
			if err != nil || fi.Size() < 10000 {
				t.Fatalf("no real file: %+v", v)
			}
			t.Logf("downloaded %s (%d bytes)", filepath.Base(v.Path), fi.Size())
			if subs != "" {
				out, _ := exec.Command("ffprobe", "-v", "error", "-select_streams", "s", "-show_entries", "stream=index:stream_tags=language", "-of", "csv=p=0", v.Path).Output()
				t.Logf("subtitle tracks in the file: %q", strings.TrimSpace(string(out)))
			}
			return
		case "Error", "Failed":
			if strings.Contains(v.Error, "bot check") {
				t.Skip("YouTube's bot check from this machine: " + v.Error)
			}
			t.Fatalf("failed: %+v", v)
		}
	}
	t.Fatalf("still not done: %+v", it.View())
}

// "Me at the zoo", 19 s: the first YouTube video
func TestLiveYouTubeVideo(t *testing.T) {
	liveDownload(t, "https://www.youtube.com/watch?v=jNQXAC9IVRw", "")
}

func TestLiveYouTubeWithSubtitles(t *testing.T) {
	liveDownload(t, "https://www.youtube.com/watch?v=jNQXAC9IVRw", "en")
}

// a public-domain film on archive.org (no bot checks for data centres), subtitles asked
// for but not available: the video must still complete
func TestLiveArchiveOrgVideo(t *testing.T) {
	liveDownload(t, "https://archive.org/details/Cops1922", "en")
}
