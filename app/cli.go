package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// Command line, for scripts and other programs (like IDM's "idman /d URL"):
//
//	Tornado.exe https://example.com/file.zip [more links…]
//	Tornado.exe --add https://example.com/ep[01-10].mp4 --folder D:\Shows --paused
//	Tornado.exe --video https://youtu.be/… --quality 720p
//
// Links go to the running copy of Tornado; if none is running, Tornado starts in the
// tray and adds them. Batch patterns like [01-10] work here too.
type cliAdd struct {
	URLs    []string `json:"urls"`
	Folder  string   `json:"folder,omitempty"`
	Video   bool     `json:"video,omitempty"`
	Quality string   `json:"quality,omitempty"`
	Paused  bool     `json:"paused,omitempty"`
}

func parseCLI(args []string) cliAdd {
	var c cliAdd
	for i := 0; i < len(args); i++ {
		a := args[i]
		next := func() string {
			if i+1 < len(args) {
				i++
				return args[i]
			}
			return ""
		}
		switch strings.ToLower(a) {
		case "--add", "/d":
			if u := next(); LooksLikeURL(u) {
				c.URLs = append(c.URLs, u)
			}
		case "--folder", "/p":
			c.Folder = next()
		case "--video":
			c.Video = true
		case "--quality":
			c.Quality = next()
		case "--paused", "/a":
			c.Paused = true
		default:
			if LooksLikeURL(a) {
				c.URLs = append(c.URLs, a)
			}
		}
	}
	return c
}

// sendToRunning hands the links to an already running Tornado.
func sendToRunning(c cliAdd) bool {
	b, _ := json.Marshal(c)
	cl := &http.Client{Timeout: 3 * time.Second}
	req, _ := http.NewRequest("POST", fmt.Sprintf("http://127.0.0.1:%d/cli", BridgePort), bytes.NewReader(b))
	req.Header.Set("X-Tornado-Ext", "1")
	req.Header.Set("Content-Type", "application/json")
	resp, err := cl.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == 200
}

// addFromCLI adds the links and returns how many downloads were created.
func (m *Manager) addFromCLI(c cliAdd) (int, error) {
	urls, err := expandLinks(c.URLs)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, u := range urls {
		if !LooksLikeURL(u) {
			continue
		}
		it := m.Add(AddOptions{URL: u, Folder: c.Folder, Video: c.Video || IsStreamURL(u) || IsVideoSite(u),
			Quality: c.Quality, Paused: c.Paused, ShowWindow: len(urls) == 1 && !c.Paused})
		if n == 0 {
			m.push("added", it.DisplayName(), it.ID)
		}
		n++
	}
	return n, nil
}
