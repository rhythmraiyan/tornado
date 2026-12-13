package main

import (
	"context"
	"os"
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

func TestLiveVideoDownload(t *testing.T) {
	if os.Getenv("TORNADO_LIVE") == "" {
		t.Skip("set TORNADO_LIVE=1")
	}
	m, _ := newTestManager(t)
	// "Me at the zoo", 19 s: the first YouTube video
	it := m.Add(AddOptions{URL: "https://www.youtube.com/watch?v=jNQXAC9IVRw", Video: true, Quality: "360p"})
	for start := time.Now(); time.Since(start) < 4*time.Minute; time.Sleep(time.Second) {
		switch v := it.View(); v.Status {
		case "Completed":
			t.Logf("downloaded: %+v", v)
			return
		case "Error", "Failed":
			t.Fatalf("failed: %+v", v)
		}
	}
	t.Fatalf("still not done: %+v", it.View())
}
