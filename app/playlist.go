package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"strings"
	"time"
)

// IsPlaylistURL tells a link to a list of videos (a playlist, a channel's videos, an
// album) from a link to one video. A video watched inside a playlist
// (youtube.com/watch?v=…&list=…) is one video, as in IDM.
func IsPlaylistURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	for _, p := range []string{"www.", "m.", "music."} {
		h = strings.TrimPrefix(h, p)
	}
	p := strings.TrimSuffix(u.Path, "/")
	q := u.Query()
	switch h {
	case "youtube.com":
		if p == "/playlist" && q.Get("list") != "" {
			return true
		}
		if strings.HasPrefix(p, "/@") || strings.HasPrefix(p, "/channel/") || strings.HasPrefix(p, "/c/") {
			for _, tab := range []string{"/videos", "/shorts", "/streams"} {
				if strings.HasSuffix(p, tab) {
					return true
				}
			}
		}
	case "vimeo.com":
		return strings.Contains(p, "/showcase/") || strings.Contains(p, "/album/") || strings.HasSuffix(p, "/videos")
	case "dailymotion.com":
		return strings.HasPrefix(p, "/playlist/")
	case "soundcloud.com":
		return strings.Contains(p, "/sets/")
	case "bilibili.com":
		return strings.Contains(p, "/favlist") || strings.Contains(p, "/channel/collectiondetail")
	}
	return false
}

const maxPlaylist = 2000

// listPlaylist asks yt-dlp for the videos in a playlist without downloading anything.
// It returns nil (no error) when the link is a single video.
func listPlaylist(ctx context.Context, link string) (title string, videos []map[string]string, err error) {
	y := toolPath("yt-dlp")
	if y == "" {
		return "", nil, errors.New("The video engine isn't installed. Reinstall Tornado.")
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	args := []string{"--ignore-config", "--no-warnings", "--flat-playlist", "-J",
		"--playlist-end", "2000", "--socket-timeout", "30"}
	if p := proxyURLForTools(); p != "" {
		args = append(args, "--proxy", p)
	}
	cmd := exec.CommandContext(ctx, y, append(args, "--", link)...)
	hideWindow(cmd)
	out, err := cmd.Output()
	if err != nil {
		msg := ""
		if ee, ok := err.(*exec.ExitError); ok {
			msg = lastErrorLine(string(ee.Stderr))
		}
		if ctx.Err() != nil {
			msg = "The site took too long to answer."
		}
		if msg == "" {
			msg = err.Error()
		}
		return "", nil, errors.New(msg)
	}
	return parsePlaylist(out)
}

func lastErrorLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); strings.HasPrefix(l, "ERROR:") {
			l = strings.TrimSpace(strings.TrimPrefix(l, "ERROR:"))
			if j := strings.Index(l, "]"); strings.HasPrefix(l, "[") && j > 0 {
				l = strings.TrimSpace(l[j+1:])
			}
			return l
		}
	}
	return ""
}

func parsePlaylist(js []byte) (string, []map[string]string, error) {
	var pl struct {
		Type    string `json:"_type"`
		Title   string `json:"title"`
		Entries []struct {
			Type     string  `json:"_type"`
			URL      string  `json:"url"`
			Page     string  `json:"webpage_url"`
			ID       string  `json:"id"`
			Title    string  `json:"title"`
			IE       string  `json:"ie_key"`
			Duration float64 `json:"duration"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(js, &pl); err != nil {
		return "", nil, errors.New("The video engine gave an answer Tornado couldn't read.")
	}
	if pl.Type != "playlist" {
		return "", nil, nil
	}
	seen := map[string]bool{}
	var out []map[string]string
	for _, e := range pl.Entries {
		link := e.URL
		if e.Page != "" && strings.HasPrefix(e.Page, "http") {
			link = e.Page
		}
		if !strings.HasPrefix(link, "http") && e.IE == "Youtube" && e.ID != "" {
			link = "https://www.youtube.com/watch?v=" + url.QueryEscape(e.ID)
		}
		if !LooksLikeURL(link) || seen[link] || e.Type == "playlist" {
			continue // a nested list (a channel's tabs) isn't one video
		}
		seen[link] = true
		name := strings.TrimSpace(e.Title)
		if name == "" || name == "[Private video]" || name == "[Deleted video]" {
			if name != "" {
				continue // can't be downloaded
			}
			name = link
		}
		v := map[string]string{"url": link, "name": name, "ext": "video", "category": "Video", "video": "1"}
		if e.Duration > 0 {
			v["duration"] = formatDuration(e.Duration)
		}
		out = append(out, v)
		if len(out) >= maxPlaylist {
			break
		}
	}
	return pl.Title, out, nil
}

func formatDuration(sec float64) string {
	s := int(sec + 0.5)
	if s >= 3600 {
		return fmt.Sprintf("%d:%02d:%02d", s/3600, s/60%60, s%60)
	}
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

// OpenPlaylist lists a playlist in the background and shows it in Grab Links, where the
// user picks the videos to download (IDM shows the same kind of list).
func (m *Manager) OpenPlaylist(link string) {
	m.push("playlist", "Reading the playlist…", "")
	go func() {
		title, videos, err := listPlaylist(context.Background(), link)
		if err != nil {
			m.push("playlistError", err.Error(), "")
			return
		}
		if len(videos) == 0 {
			// not a list after all: download it as one video
			m.Add(AddOptions{URL: link, Video: true, ShowWindow: true})
			return
		}
		m.mu.Lock()
		m.pendingGrab = videos
		m.grabPage = link
		m.grabTitle = title
		m.mu.Unlock()
		m.shell.ShowMain("grab")
	}()
}
