package main

import (
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

//go:embed ui
var uiFS embed.FS

var (
	uiToken        = randToken()
	errSizeChanged = errors.New("size changed")
)

type Server struct {
	m     *Manager
	shell Shell
	srv   *http.Server
}

func (s *Server) hostOK(r *http.Request) bool {
	h := r.Host
	return h == fmt.Sprintf("127.0.0.1:%d", BridgePort) || h == fmt.Sprintf("localhost:%d", BridgePort)
}

func (s *Server) uiOK(r *http.Request) bool {
	return s.hostOK(r) && subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Tornado-Token")), []byte(uiToken)) == 1
}

// The extension sends a custom header. Web pages cannot send custom headers to another
// origin without a CORS preflight, and this server never approves one.
func (s *Server) extOK(r *http.Request) bool {
	o := r.Header.Get("Origin")
	return s.hostOK(r) && r.Header.Get("X-Tornado-Ext") == "1" &&
		!strings.HasPrefix(o, "http://") && !strings.HasPrefix(o, "https://") && o != "null"
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) page(w http.ResponseWriter, name string) {
	b, err := uiFS.ReadFile("ui/" + name)
	if err != nil {
		http.NotFound(w, nil)
		return
	}
	html := strings.ReplaceAll(string(b), "__TOKEN__", uiToken)
	html = strings.ReplaceAll(html, "__VERSION__", AppVersion)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'; img-src 'self' data:")
	_, _ = io.WriteString(w, html)
}

func (s *Server) Start() error {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", BridgePort))
	if err != nil {
		return err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if !s.hostOK(r) {
			http.Error(w, "forbidden", 403)
			return
		}
		switch r.URL.Path {
		case "/":
			s.page(w, "index.html")
		case "/progress":
			s.page(w, "progress.html")
		case "/setup-browser":
			s.page(w, "setup-browser.html")
		case "/confirm":
			s.page(w, "confirm.html")
		case "/icon.png", "/static/common.js", "/static/base.css":
			name := path.Base(r.URL.Path)
			b, err := uiFS.ReadFile("ui/" + name)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			ct := map[string]string{".png": "image/png", ".js": "text/javascript; charset=utf-8", ".css": "text/css; charset=utf-8"}[path.Ext(name)]
			w.Header().Set("Content-Type", ct)
			w.Header().Set("Cache-Control", "no-cache")
			_, _ = w.Write(b)
		default:
			http.NotFound(w, r)
		}
	})
	mux.HandleFunc("/api/", s.handleAPI)
	mux.HandleFunc("/ping", func(w http.ResponseWriter, r *http.Request) {
		if !s.extOK(r) {
			http.Error(w, "forbidden", 403)
			return
		}
		st := currentSettings()
		var known []string
		for _, c := range Categories {
			known = append(known, c.Exts...)
		}
		// knownTypes lets the extension tell "the user turned this type off" (in knownTypes,
		// not in catchTypes) from "a type Tornado has no category for" (caught by default)
		writeJSON(w, 200, map[string]any{"app": AppName, "version": AppVersion, "enabled": st.BrowserIntegration,
			"video": VideoAvailable(), "catchTypes": strings.Fields(strings.ToLower(st.CatchTypes)), "knownTypes": known,
			"excludedSites": strings.Fields(strings.ToLower(st.ExcludedSites))})
	})
	mux.HandleFunc("/add", func(w http.ResponseWriter, r *http.Request) { s.handleExt(w, r, "file") })
	mux.HandleFunc("/video", func(w http.ResponseWriter, r *http.Request) { s.handleExt(w, r, "video") })
	mux.HandleFunc("/grab", func(w http.ResponseWriter, r *http.Request) { s.handleExt(w, r, "grab") })
	mux.HandleFunc("/cli", func(w http.ResponseWriter, r *http.Request) {
		if !s.extOK(r) || r.Method != "POST" {
			http.Error(w, "forbidden", 403)
			return
		}
		var c cliAdd
		if readBody(r, &c) != nil {
			writeJSON(w, 400, map[string]any{"error": "bad request"})
			return
		}
		n, err := s.m.addFromCLI(c)
		if err != nil {
			writeJSON(w, 400, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "added": n})
	})
	mux.HandleFunc("/show", func(w http.ResponseWriter, r *http.Request) {
		if !s.extOK(r) {
			http.Error(w, "forbidden", 403)
			return
		}
		s.shell.ShowMain("")
		writeJSON(w, 200, map[string]any{"ok": true})
	})
	mux.HandleFunc("/quit", func(w http.ResponseWriter, r *http.Request) {
		if !s.extOK(r) || r.Method != "POST" {
			http.Error(w, "forbidden", 403)
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true})
		go func() { time.Sleep(200 * time.Millisecond); s.shell.Quit() }()
	})
	s.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = s.srv.Serve(ln) }()
	return nil
}

func readBody(r *http.Request, v any) error {
	b, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		return err
	}
	if len(b) == 0 {
		return nil
	}
	return json.Unmarshal(b, v)
}

type extPayload struct {
	URL       string   `json:"url"`
	Referrer  string   `json:"referrer"`
	Cookies   string   `json:"cookies"`
	UserAgent string   `json:"userAgent"`
	Filename  string   `json:"filename"`
	PageURL   string   `json:"pageUrl"`
	Title     string   `json:"title"`
	Links     []string `json:"links"`
	Quality   string   `json:"quality"`
	CookieJar string   `json:"cookieJar"` // the browser's cookies with domains and flags, for videos
}

func (s *Server) handleExt(w http.ResponseWriter, r *http.Request, kind string) {
	if !s.extOK(r) || r.Method != "POST" {
		http.Error(w, "forbidden", 403)
		return
	}
	var p extPayload
	if readBody(r, &p) != nil {
		writeJSON(w, 400, map[string]any{"error": "bad request"})
		return
	}
	st := currentSettings()
	if !st.BrowserIntegration {
		writeJSON(w, 409, map[string]any{"ok": false, "error": "disabled"})
		return
	}
	if kind == "grab" {
		var links []map[string]string
		seen := map[string]bool{}
		for _, l := range p.Links {
			if LooksLikeURL(l) && !seen[l] {
				seen[l] = true
				n := NameFromURL(l)
				links = append(links, map[string]string{"url": l, "name": n, "ext": extOf(n), "category": CategoryFor(n)})
			}
			if len(links) >= 2000 {
				break
			}
		}
		s.m.mu.Lock()
		s.m.pendingGrab = links
		s.m.grabPage = p.PageURL
		s.m.grabTitle = ""
		s.m.mu.Unlock()
		s.shell.ShowMain("grab")
		writeJSON(w, 200, map[string]any{"ok": true})
		return
	}
	if !LooksLikeURL(p.URL) {
		writeJSON(w, 400, map[string]any{"error": "bad url"})
		return
	}
	if kind == "video" && IsPlaylistURL(p.URL) {
		s.m.OpenPlaylist(p.URL) // pick the videos in Grab Links
		writeJSON(w, 200, map[string]any{"ok": true, "playlist": true})
		return
	}
	h := map[string]string{}
	if p.Referrer != "" {
		h["Referer"] = trunc(p.Referrer, 2000)
	}
	if p.Cookies != "" {
		h["Cookie"] = trunc(p.Cookies, 16000)
	}
	if p.UserAgent != "" {
		h["User-Agent"] = trunc(p.UserAgent, 500)
	}
	if kind == "video" || IsStreamURL(p.URL) {
		if jar := cleanCookieJar(p.CookieJar); jar != "" {
			h[cookieJarHeader] = jar
		}
	}
	// a download whose link expired is waiting for a fresh address
	if kind == "file" {
		for _, it := range s.m.Items() {
			it.lock()
			waiting := it.awaitRefresh && it.Kind == "file"
			it.unlock()
			if waiting {
				if err := s.m.Refresh(it, p.URL, h); err == nil {
					s.m.push("refreshed", it.DisplayName(), it.ID)
					writeJSON(w, 200, map[string]any{"ok": true, "refreshed": true})
					return
				}
			}
		}
	}
	video := kind == "video" || IsStreamURL(p.URL)
	// the same video sent again (a second click, a page that reloads, the browser
	// button and the right-click menu): point to the one already in the list instead
	// of downloading it again (Restart in the list downloads it afresh on purpose)
	if video {
		if it := s.m.findSameVideo(p.URL, p.Quality); it != nil {
			it.lock()
			st := it.Status
			it.unlock()
			if st == "Paused" || st == "Error" {
				it.Start()
			}
			kind := "duplicate"
			if st == "Completed" {
				kind = "duplicateDone"
			}
			s.m.push(kind, it.DisplayName(), it.ID)
			writeJSON(w, 200, map[string]any{"ok": true, "id": it.ID, "duplicate": true})
			return
		}
	}
	fn := ""
	if p.Filename != "" && !video {
		fn = SafeFilename(p.Filename)
	}
	ask := !video && st.AskBeforeDownload
	it := s.m.Add(AddOptions{URL: p.URL, Filename: fn, Headers: h, Video: video, Quality: p.Quality,
		PageURL: p.PageURL, FromBrowser: true, ShowWindow: !ask, Pending: ask})
	if ask {
		s.shell.OpenConfirm(it.ID)
	} else {
		s.m.push("added", it.DisplayName(), it.ID)
	}
	writeJSON(w, 200, map[string]any{"ok": true, "id": it.ID})
}

func trunc(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// ------------------------------------------------------------------ UI API

func (s *Server) handleAPI(w http.ResponseWriter, r *http.Request) {
	if !s.uiOK(r) {
		http.Error(w, "forbidden", 403)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/api/")
	if r.Method == "GET" {
		switch name {
		case "state":
			since, _ := strconv.Atoi(r.URL.Query().Get("since"))
			writeJSON(w, 200, s.state(since))
		case "item":
			it := s.m.Get(r.URL.Query().Get("id"))
			if it == nil {
				writeJSON(w, 404, map[string]any{"gone": true})
				return
			}
			st := currentSettings()
			writeJSON(w, 200, map[string]any{"item": it.View(), "showComplete": st.ShowComplete})
		case "logins":
			writeJSON(w, 200, map[string]any{"logins": listLogins()})
		case "browsers":
			writeJSON(w, 200, map[string]any{"browsers": s.shell.DetectBrowsers()})
		case "preview":
			it := s.m.Get(r.URL.Query().Get("id"))
			if it == nil {
				writeJSON(w, 404, map[string]any{"gone": true})
				return
			}
			writeJSON(w, 200, s.m.PreviewInfo(it))
		default:
			writeJSON(w, 404, map[string]any{"error": "not found"})
		}
		return
	}
	var p map[string]json.RawMessage
	if err := readBody(r, &p); err != nil {
		writeJSON(w, 400, map[string]any{"ok": false, "error": "bad request"})
		return
	}
	str := func(k string) string {
		var v string
		_ = json.Unmarshal(p[k], &v)
		return v
	}
	boolean := func(k string) bool {
		var v bool
		_ = json.Unmarshal(p[k], &v)
		return v
	}
	num := func(k string) int {
		var v float64
		_ = json.Unmarshal(p[k], &v)
		return int(v)
	}
	m := s.m
	it := m.Get(str("id"))
	ok := func() { writeJSON(w, 200, map[string]any{"ok": true}) }
	fail := func(msg string) { writeJSON(w, 200, map[string]any{"ok": false, "error": msg}) }

	switch name {
	case "add":
		var urls []string
		raw := strings.NewReplacer(",", "\n", " ", "\n", "\t", "\n").Replace(str("urls"))
		for _, u := range strings.Split(raw, "\n") {
			if u = strings.TrimSpace(u); LooksLikeURL(u) {
				urls = append(urls, u)
			}
		}
		var list []string
		_ = json.Unmarshal(p["list"], &list)
		for _, u := range list {
			if LooksLikeURL(u) {
				urls = append(urls, u)
			}
		}
		if len(urls) == 0 {
			fail("Paste at least one link that starts with http:// or https://")
			return
		}
		urls, err := expandLinks(urls) // batch patterns like img[001-120].jpg
		if err != nil {
			fail(err.Error())
			return
		}
		if len(urls) == 1 && IsPlaylistURL(urls[0]) {
			m.OpenPlaylist(urls[0])
			writeJSON(w, 200, map[string]any{"ok": true, "added": 0, "playlist": true})
			return
		}
		for _, u := range urls {
			m.Add(AddOptions{URL: u, Folder: str("folder"), Connections: num("connections"),
				Video: boolean("video") || IsStreamURL(u), Quality: str("quality"), Paused: boolean("paused"),
				ShowWindow: len(urls) == 1 && boolean("showWindow")})
			m.mu.Lock()
			if m.clipSuggest != nil && m.clipSuggest["url"] == u {
				m.clipSuggest = nil
			}
			m.mu.Unlock()
		}
		writeJSON(w, 200, map[string]any{"ok": true, "added": len(urls)})
	case "dismissClipboard":
		m.mu.Lock()
		m.clipSuggest = nil
		m.mu.Unlock()
		ok()
	case "dismissGrab":
		m.mu.Lock()
		m.pendingGrab = nil
		m.mu.Unlock()
		ok()
	case "pause":
		if it != nil {
			it.Pause()
		}
		ok()
	case "resume":
		if it != nil {
			m.Resume(it)
		}
		ok()
	case "restart":
		if it != nil {
			go func() { it.Reset(); m.forgetAnnounced(it.ID); m.Tick() }()
		}
		ok()
	case "remove":
		if it != nil {
			go m.Remove(it, boolean("deleteFile"))
		}
		ok()
	case "open":
		if it != nil {
			it.lock()
			pth := it.Path
			it.unlock()
			writeJSON(w, 200, map[string]any{"ok": s.shell.OpenPath(pth)})
			return
		}
		ok()
	case "reveal":
		if it != nil {
			it.lock()
			pth, folder := it.Path, it.Folder
			it.unlock()
			s.shell.Reveal(pth, folder)
		}
		ok()
	case "openFolder":
		f := currentSettings().Folder
		_ = os.MkdirAll(f, 0o755)
		s.shell.OpenPath(f)
		ok()
	case "pauseAll":
		m.PauseAll()
		ok()
	case "resumeAll":
		m.ResumeAll()
		ok()
	case "clearCompleted":
		m.ClearCompleted()
		ok()
	case "settings":
		var patch map[string]json.RawMessage
		_ = json.Unmarshal(p["settings"], &patch)
		m.UpdateSettings(patch)
		ok()
	case "pickFolder":
		f := s.shell.PickFolder(str("current"))
		writeJSON(w, 200, map[string]any{"ok": f != "", "folder": f})
	case "refresh":
		if it == nil {
			fail("Download not found")
			return
		}
		if u := str("url"); u != "" {
			if !LooksLikeURL(u) {
				fail("That doesn't look like a link.")
				return
			}
			if err := m.Refresh(it, u, nil); err != nil {
				if errors.Is(err, errSizeChanged) {
					fail("That link points to a different file (the size doesn't match).")
				} else {
					fail(FriendlyError(err))
				}
				return
			}
			ok()
			return
		}
		// capture mode: next download caught from the browser becomes the new address
		it.Pause()
		it.lock()
		it.awaitRefresh = true
		page := it.PageURL
		if page == "" {
			if ref := it.Headers["Referer"]; ref != "" {
				page = ref
			}
		}
		it.unlock()
		if page != "" {
			s.shell.OpenURL(page)
		}
		writeJSON(w, 200, map[string]any{"ok": true, "page": page})
	case "cancelRefresh":
		if it != nil {
			it.lock()
			it.awaitRefresh = false
			it.unlock()
		}
		ok()
	case "hash":
		if it != nil {
			m.Hash(it)
		}
		ok()
	case "grab":
		if u := str("url"); IsVideoSite(u) || IsPlaylistURL(u) {
			// a playlist or channel: list its videos (a single video falls through)
			title, videos, err := listPlaylist(r.Context(), u)
			if err == nil && len(videos) > 0 {
				writeJSON(w, 200, map[string]any{"ok": true, "links": videos, "title": title})
				return
			}
			if err != nil && IsPlaylistURL(u) {
				fail(err.Error())
				return
			}
		}
		links, err := grabLinks(str("url"))
		if err != nil {
			fail(FriendlyError(err))
			return
		}
		writeJSON(w, 200, map[string]any{"ok": true, "links": links})
	case "updateVideo":
		out, err := UpdateVideoEngine()
		if err != nil && out == "" {
			out = err.Error()
		}
		writeJSON(w, 200, map[string]any{"ok": err == nil, "message": out})
	case "showProgress":
		if it != nil {
			s.shell.OpenProgress(it.ID)
		}
		ok()
	case "closeProgress":
		s.shell.CloseProgress(str("id"))
		ok()
	case "showMain":
		s.shell.ShowMain(str("view"))
		ok()
	case "openExtensionFolder":
		s.shell.Reveal("", extensionDir(str("browser")))
		ok()
	case "openBrowser":
		writeJSON(w, 200, map[string]any{"ok": s.shell.OpenBrowserExtensions(str("browser"))})
	case "copy":
		s.shell.WriteClipboard(str("text"))
		ok()
	case "confirm":
		if it == nil {
			fail("This download is no longer in the list.")
			return
		}
		if boolean("dontAsk") {
			m.UpdateSettings(map[string]json.RawMessage{"ask_before_download": json.RawMessage("false")})
		}
		m.Confirm(it, ConfirmOptions{Filename: str("filename"), Folder: str("folder"), Start: boolean("start"), Replace: boolean("replace")})
		s.shell.CloseProgress("c:" + it.ID)
		ok()
	case "cancelPending":
		if it != nil {
			go m.Remove(it, false)
			s.shell.CloseProgress("c:" + it.ID)
		}
		ok()
	case "useExisting":
		// the File Info dialog found this file in the list: drop the new copy, go to the old one
		if it != nil {
			go m.Remove(it, false)
			s.shell.CloseProgress("c:" + it.ID)
		}
		if old := m.Get(str("existing")); old != nil {
			old.lock()
			done, pth, folder := old.Status == "Completed", old.Path, old.Folder
			old.unlock()
			if done {
				s.shell.Reveal(pth, folder)
			} else {
				m.Resume(old)
				s.shell.OpenProgress(old.ID)
			}
		}
		ok()
	case "closeConfirm":
		s.shell.CloseProgress("c:" + str("id"))
		ok()
	case "forgetLogin":
		forgetLogin(str("host"))
		ok()
	case "login":
		if it == nil {
			fail("Download not found")
			return
		}
		if err := m.SetLogin(it, str("user"), str("pass"), boolean("remember")); err != nil {
			fail(err.Error())
			return
		}
		ok()
	case "speedLimit":
		if it != nil {
			it.lock()
			it.SpeedLimitKB = max(0, num("kb"))
			it.unlock()
			m.Save()
		}
		ok()
	case "checkUpdate":
		u, err := CheckForUpdate()
		switch {
		case err != nil:
			writeJSON(w, 200, map[string]any{"ok": false, "error": "Couldn't check for updates right now."})
		case u == nil:
			writeJSON(w, 200, map[string]any{"ok": true, "upToDate": true, "version": AppVersion})
		default:
			writeJSON(w, 200, map[string]any{"ok": true, "update": u})
		}
	case "installUpdate":
		InstallUpdate(s.shell)
		ok()
	case "quit":
		ok()
		go func() { time.Sleep(200 * time.Millisecond); s.shell.Quit() }()
	default:
		fail("unknown action")
	}
}

func (s *Server) state(since int) map[string]any {
	items := s.m.Items()
	views := make([]ItemView, 0, len(items))
	for _, it := range items {
		views = append(views, it.View())
	}
	s.m.evMu.Lock()
	var ev []Event
	for _, e := range s.m.events {
		if e.Seq > since {
			ev = append(ev, e)
		}
	}
	seq := s.m.evSeq
	s.m.evMu.Unlock()
	s.m.mu.Lock()
	clip := s.m.clipSuggest
	grab := s.m.pendingGrab
	grabPage := s.m.grabPage
	grabTitle := s.m.grabTitle
	s.m.mu.Unlock()
	return map[string]any{"downloads": views, "settings": currentSettings(), "totalSpeed": s.m.TotalSpeed(),
		"clipboard": clip, "events": ev, "eventSeq": seq, "videoAvailable": VideoAvailable(),
		"ffmpeg": toolPath("ffmpeg") != "", "native": hasNativeUI, "version": AppVersion,
		"grab": grab, "grabPage": grabPage, "grabTitle": grabTitle, "platform": platformName(), "update": currentUpdate()}
}

// ------------------------------------------------------------------ site grabber

var linkAttr = regexp.MustCompile(`(?i)(?:href|src|data-src|data-url)\s*=\s*["']([^"'#]+)["']`)

func grabLinks(page string) ([]map[string]string, error) {
	if !LooksLikeURL(page) {
		return nil, errors.New("That doesn't look like a link.")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", page, nil)
	req.Header.Set("User-Agent", UserAgent)
	resp, err := httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, &HTTPStatusError{Code: resp.StatusCode}
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	base := resp.Request.URL
	seen := map[string]bool{}
	var out []map[string]string
	for _, m := range linkAttr.FindAllStringSubmatch(string(body), -1) {
		ref := strings.TrimSpace(strings.ReplaceAll(m[1], "&amp;", "&"))
		if strings.HasPrefix(ref, "javascript:") || strings.HasPrefix(ref, "mailto:") || strings.HasPrefix(ref, "data:") {
			continue
		}
		u, err := base.Parse(ref)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
			continue
		}
		u.Fragment = ""
		full := u.String()
		if seen[full] {
			continue
		}
		seen[full] = true
		name, _ := url.PathUnescape(path.Base(u.Path))
		e := extOf(name)
		if !IsDownloadableExt(e) {
			continue
		}
		out = append(out, map[string]string{"url": full, "name": name, "ext": e, "category": CategoryFor(name)})
		if len(out) >= 2000 {
			break
		}
	}
	return out, nil
}
