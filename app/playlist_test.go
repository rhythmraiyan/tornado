package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestIsPlaylistURL(t *testing.T) {
	yes := []string{
		"https://www.youtube.com/playlist?list=PLabc",
		"https://m.youtube.com/playlist?list=PLabc",
		"https://music.youtube.com/playlist?list=OLAK5",
		"https://www.youtube.com/@SomeChannel/videos",
		"https://www.youtube.com/channel/UC123/shorts/",
		"https://vimeo.com/showcase/123",
		"https://soundcloud.com/artist/sets/album",
		"https://www.dailymotion.com/playlist/x6hynp",
	}
	no := []string{
		"https://www.youtube.com/watch?v=abc&list=PLabc", // one video inside a playlist
		"https://www.youtube.com/watch?v=abc",
		"https://www.youtube.com/@SomeChannel",
		"https://vimeo.com/123456",
		"https://example.com/playlist?list=x",
	}
	for _, u := range yes {
		if !IsPlaylistURL(u) {
			t.Errorf("%s should be a playlist", u)
		}
	}
	for _, u := range no {
		if IsPlaylistURL(u) {
			t.Errorf("%s is not a playlist", u)
		}
	}
}

const samplePlaylist = `{"_type":"playlist","title":"Go talks","entries":[
 {"_type":"url","ie_key":"Youtube","id":"aaa","url":"https://www.youtube.com/watch?v=aaa","title":"Intro","duration":75},
 {"_type":"url","ie_key":"Youtube","id":"bbb","url":"bbb","title":"Concurrency","duration":3725.4},
 {"_type":"url","ie_key":"Youtube","id":"ccc","url":"https://www.youtube.com/watch?v=ccc","title":"[Private video]"},
 {"_type":"url","ie_key":"Youtube","id":"aaa","url":"https://www.youtube.com/watch?v=aaa","title":"Intro again"},
 {"_type":"playlist","url":"https://www.youtube.com/@x/shorts","title":"Shorts"}
]}`

func TestParsePlaylist(t *testing.T) {
	title, v, err := parsePlaylist([]byte(samplePlaylist))
	if err != nil || title != "Go talks" {
		t.Fatal(title, err)
	}
	if len(v) != 2 {
		t.Fatalf("want 2 downloadable videos, got %d: %v", len(v), v)
	}
	if v[0]["url"] != "https://www.youtube.com/watch?v=aaa" || v[0]["duration"] != "1:15" || v[0]["video"] != "1" {
		t.Fatalf("first: %v", v[0])
	}
	if v[1]["url"] != "https://www.youtube.com/watch?v=bbb" || v[1]["duration"] != "1:02:05" {
		t.Fatalf("an id-only entry should become a watch link: %v", v[1])
	}
	if _, v, _ := parsePlaylist([]byte(`{"_type":"video","id":"x"}`)); v != nil {
		t.Fatal("a single video is not a playlist")
	}
}

func TestPlaylistOpensInGrabLinks(t *testing.T) {
	dir := fakeYtDlp(t, "ok")
	os.WriteFile(filepath.Join(dir, "playlist.json"), []byte(samplePlaylist), 0o644)
	m, _ := newTestManager(t)
	m.OpenPlaylist("https://www.youtube.com/playlist?list=PLgo")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		m.mu.Lock()
		n, title := len(m.pendingGrab), m.grabTitle
		m.mu.Unlock()
		if n > 0 {
			if n != 2 || title != "Go talks" {
				t.Fatalf("%d videos, title %q", n, title)
			}
			if len(m.Items()) != 0 {
				t.Fatal("nothing should download before the user picks")
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the playlist never reached Grab Links")
}

func TestSingleVideoFromPlaylistLinkJustDownloads(t *testing.T) {
	fakeYtDlp(t, "ok") // answers "a single video"
	m, _ := newTestManager(t)
	m.OpenPlaylist("https://www.youtube.com/@solo/videos")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && len(m.Items()) == 0 {
		time.Sleep(20 * time.Millisecond)
	}
	if len(m.Items()) != 1 || m.Items()[0].Kind != "video" {
		t.Fatal("a list with one video should download that video")
	}
}
