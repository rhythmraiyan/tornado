package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type Scheduler struct {
	Enabled bool   `json:"enabled"`
	StartAt string `json:"startAt"` // "HH:MM" or ""
	StopAt  string `json:"stopAt"`
	Days    []int  `json:"days"` // 0=Sunday … 6; empty = every day
}

type Settings struct {
	Folder             string    `json:"folder"`
	Connections        int       `json:"connections"`
	MaxActive          int       `json:"max_active"`
	SpeedLimitKB       int       `json:"speed_limit_kbps"`
	Categorize         bool      `json:"categorize"`
	ClipboardMonitor   bool      `json:"clipboard_monitor"`
	BrowserIntegration bool      `json:"browser_integration"`
	VideoQuality       string    `json:"video_quality"`
	CompatibleVideo    bool      `json:"compatible_video"`
	Subtitles          string    `json:"subtitles"` // "" (off) or a language code such as "en"
	StartWithWindows   bool      `json:"start_with_windows"`
	CloseToTray        bool      `json:"close_to_tray"`
	ShowProgress       bool      `json:"show_progress"`
	ShowComplete       bool      `json:"show_complete"`
	Sounds             bool      `json:"sounds"`
	CatchTypes         string    `json:"catch_types"`
	ExcludedSites      string    `json:"excluded_sites"`
	ProxyMode          string    `json:"proxy_mode"` // system | none | manual
	ProxyURL           string    `json:"proxy_url"`
	AfterAll           string    `json:"after_all"` // nothing | exit | sleep | shutdown  (one-shot)
	Schedule           Scheduler `json:"schedule"`
	SchedulerAfter     string    `json:"scheduler_after"`      // what to do after a scheduled run
	CookiesFromBrowser string    `json:"cookies_from_browser"` // "" | firefox | edge | chrome | brave (opt-in)
	AskBeforeDownload  bool      `json:"ask_before_download"`  // show the File Info dialog for browser downloads
	ScanDownloads      bool      `json:"scan_downloads"`       // Microsoft Defender scan after download
	AutoUpdate         bool      `json:"auto_update"`          // check GitHub for new versions; update yt-dlp daily
}

func defaultSettings() Settings {
	types := []string{}
	for _, c := range Categories {
		if c.Name == "Images" {
			continue
		}
		types = append(types, c.Exts...)
	}
	return Settings{
		Folder: defaultDownloadDir(), Connections: 8, MaxActive: 3, Categorize: true,
		ClipboardMonitor: true, BrowserIntegration: true, VideoQuality: "best", CompatibleVideo: true,
		StartWithWindows: true, CloseToTray: true, ShowProgress: true, ShowComplete: true, Sounds: true,
		CatchTypes: strings.Join(types, " "), ExcludedSites: "", ProxyMode: "system", AfterAll: "nothing",
		Schedule: Scheduler{StartAt: "02:00", StopAt: "07:00"}, SchedulerAfter: "nothing",
		AskBeforeDownload: true, ScanDownloads: isWindows, AutoUpdate: true,
	}
}

var (
	settingsMu sync.RWMutex
	settingsV  Settings
)

func currentSettings() Settings {
	settingsMu.RLock()
	defer settingsMu.RUnlock()
	return settingsV
}

// ------------------------------------------------------------- HTTP client

var (
	clientMu   sync.Mutex
	clientV    *http.Client
	clientMode string
)

func proxyFunc(s Settings) func(*http.Request) (*url.URL, error) {
	switch s.ProxyMode {
	case "none":
		return nil
	case "manual":
		u, err := url.Parse(strings.TrimSpace(s.ProxyURL))
		if err != nil || u.Host == "" {
			return nil
		}
		return http.ProxyURL(u)
	default:
		if p := systemProxy(); p != "" {
			if u, err := url.Parse(p); err == nil {
				return http.ProxyURL(u)
			}
		}
		return http.ProxyFromEnvironment
	}
}

func proxyURLForTools() string {
	s := currentSettings()
	switch s.ProxyMode {
	case "manual":
		return strings.TrimSpace(s.ProxyURL)
	case "none":
		return ""
	}
	return systemProxy()
}

func httpClient() *http.Client {
	s := currentSettings()
	key := s.ProxyMode + "|" + s.ProxyURL
	clientMu.Lock()
	defer clientMu.Unlock()
	if clientV != nil && clientMode == key {
		return clientV
	}
	tr := &http.Transport{
		Proxy:                 proxyFunc(s),
		MaxIdleConnsPerHost:   32,
		DialContext:           (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 15 * time.Second}).DialContext,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 20 * time.Second,
		DisableCompression:    true,
		ForceAttemptHTTP2:     false, // separate TCP connections per part = real multi-connection speed
	}
	clientV = &http.Client{Transport: tr}
	clientMode = key
	return clientV
}

// ------------------------------------------------------------- events

type Event struct {
	Seq  int    `json:"seq"`
	Type string `json:"type"`
	Text string `json:"text"`
	ID   string `json:"id,omitempty"`
}

type Manager struct {
	mu        sync.Mutex
	items     []*Item
	stateFile string
	shell     Shell

	evMu   sync.Mutex
	events []Event
	evSeq  int

	clipLast    string
	clipSuggest map[string]any
	pendingGrab []map[string]string
	grabPage    string
	grabTitle   string            // a playlist's name
	annMu       sync.Mutex        // guards seenDone and seenErr
	seenDone    map[string]bool   // "completed" already announced
	seenErr     map[string]bool   // error/login already announced
	tickMu      sync.Mutex        // one Tick at a time, so MaxActive is never exceeded
	schedFired  map[string]string // "start"/"stop" -> date fired
	schedRun    bool
	afterArmed  bool
	dirty       bool
}

func NewManager(stateFile string, sh Shell) *Manager {
	m := &Manager{stateFile: stateFile, shell: sh, seenDone: map[string]bool{}, seenErr: map[string]bool{}, schedFired: map[string]string{}}
	settingsMu.Lock()
	settingsV = defaultSettings()
	settingsMu.Unlock()
	m.load()
	for _, it := range m.items {
		if it.Status == "Completed" {
			m.seenDone[it.ID] = true
		}
		if it.Status == "Error" {
			m.seenErr[it.ID] = true
		}
	}
	m.applySettings()
	return m
}

type stateFileT struct {
	Settings  Settings `json:"settings"`
	Downloads []*Item  `json:"downloads"`
}

func (m *Manager) load() {
	b, err := os.ReadFile(m.stateFile)
	if err != nil {
		return
	}
	st := stateFileT{Settings: defaultSettings()}
	if json.Unmarshal(b, &st) != nil {
		// keep the damaged file for recovery instead of overwriting it on the next save
		_ = os.WriteFile(m.stateFile+".corrupt", b, 0o644)
		return
	}
	if st.Settings.Connections < 1 {
		st.Settings.Connections = 8
	}
	if st.Settings.MaxActive < 1 {
		st.Settings.MaxActive = 3
	}
	st.Settings.AfterAll = "nothing"
	settingsMu.Lock()
	settingsV = st.Settings
	settingsMu.Unlock()
	for _, it := range st.Downloads {
		if it == nil {
			continue
		}
		it.mgr = m
		it.restoreAfterLoad()
		switch it.Status {
		case "Downloading", "Connecting", "Finishing", "Scanning":
			it.Status = "Paused"
		}
		m.items = append(m.items, it)
	}
}

var saveMu sync.Mutex

// Save writes the state atomically. Saves are serialised so two writers can never
// interleave and leave a torn file behind.
func (m *Manager) Save() {
	saveMu.Lock()
	defer saveMu.Unlock()
	m.mu.Lock()
	items := append([]*Item(nil), m.items...)
	m.mu.Unlock()
	st := stateFileT{Settings: currentSettings()}
	// marshal each item under its own lock
	raw := make([]json.RawMessage, 0, len(items))
	for _, it := range items {
		it.lock()
		it.prepareForSaveLocked()
		b, err := json.Marshal(it)
		it.unlock()
		if err == nil {
			raw = append(raw, b)
		}
	}
	out := struct {
		Settings  Settings          `json:"settings"`
		Downloads []json.RawMessage `json:"downloads"`
	}{st.Settings, raw}
	b, err := json.MarshalIndent(out, "", " ")
	if err != nil {
		return
	}
	f, err := os.CreateTemp(filepath.Dir(m.stateFile), "state-*.tmp")
	if err != nil {
		return
	}
	_, werr := f.Write(b)
	serr := f.Sync()
	cerr := f.Close()
	if werr != nil || serr != nil || cerr != nil {
		_ = os.Remove(f.Name())
		return
	}
	if err := os.Rename(f.Name(), m.stateFile); err != nil {
		_ = os.Remove(f.Name())
	}
}

func (m *Manager) applySettings() {
	s := currentSettings()
	limiter.SetRate(float64(s.SpeedLimitKB) * 1024)
}

func (m *Manager) UpdateSettings(patch map[string]json.RawMessage) {
	settingsMu.Lock()
	cur, _ := json.Marshal(settingsV)
	var mp map[string]json.RawMessage
	_ = json.Unmarshal(cur, &mp)
	for k, v := range patch {
		if _, ok := mp[k]; ok {
			mp[k] = v
		}
	}
	b, _ := json.Marshal(mp)
	ns := settingsV
	_ = json.Unmarshal(b, &ns)
	ns.Connections = clamp(ns.Connections, 1, 32)
	ns.MaxActive = clamp(ns.MaxActive, 1, 20)
	if ns.SpeedLimitKB < 0 {
		ns.SpeedLimitKB = 0
	}
	if ns.Folder == "" {
		ns.Folder = defaultDownloadDir()
	}
	old := settingsV
	settingsV = ns
	settingsMu.Unlock()
	if old.StartWithWindows != ns.StartWithWindows {
		m.shell.SetAutostart(ns.StartWithWindows)
	}
	if ns.AfterAll != "nothing" && old.AfterAll != ns.AfterAll {
		m.afterArmed = true
	}
	m.applySettings()
	m.Save()
	m.Tick()
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// announceOnce reports whether this is the first time id is announced as kind
// ("done" or "err"), and records it.
func (m *Manager) announceOnce(id, kind string) bool {
	m.annMu.Lock()
	defer m.annMu.Unlock()
	seen := m.seenErr
	if kind == "done" {
		seen = m.seenDone
	}
	if seen[id] {
		return false
	}
	seen[id] = true
	return true
}

// forgetAnnounced lets a restarted or removed download be announced again.
func (m *Manager) forgetAnnounced(id string) {
	m.annMu.Lock()
	delete(m.seenDone, id)
	delete(m.seenErr, id)
	m.annMu.Unlock()
}

func (m *Manager) clearAnnouncedError(id string) {
	m.annMu.Lock()
	delete(m.seenErr, id)
	m.annMu.Unlock()
}

func (m *Manager) push(kind, text, id string) {
	m.evMu.Lock()
	m.evSeq++
	m.events = append(m.events, Event{m.evSeq, kind, text, id})
	if len(m.events) > 40 {
		m.events = m.events[len(m.events)-40:]
	}
	m.evMu.Unlock()
}

// ------------------------------------------------------------- items

type AddOptions struct {
	URL, Folder, Filename, Quality, PageURL string
	Connections, SpeedLimitKB               int
	Headers                                 map[string]string
	Video, Paused, FromBrowser, ShowWindow  bool
	Pending                                 bool // wait for the File Info dialog
}

func (m *Manager) Add(o AddOptions) *Item {
	s := currentSettings()
	conns := o.Connections
	if conns <= 0 {
		conns = s.Connections
	}
	if o.Headers == nil {
		o.Headers = map[string]string{}
	}
	it := &Item{ID: newID(), URL: strings.TrimSpace(o.URL), Size: -1, Connections: conns, Headers: o.Headers, SpeedLimitKB: o.SpeedLimitKB,
		Added: time.Now().Unix(), Status: "Queued", mgr: m, Filename: o.Filename, PageURL: o.PageURL,
		FromBrowser: o.FromBrowser, ShowWindow: o.ShowWindow}
	base := o.Folder
	if base == "" {
		base = s.Folder
	}
	if o.Video {
		it.Kind = "video"
		it.Quality = o.Quality
		if it.Quality == "" {
			it.Quality = s.VideoQuality
		}
		cat := "Video"
		if it.Quality == "audio" {
			cat = "Music"
		}
		if s.Categorize && o.Folder == "" {
			it.Folder = filepath.Join(base, cat)
		} else {
			it.Folder = base
		}
		it.Filename = ""
	} else {
		it.Kind = "file"
		it.Folder = base
		if s.Categorize && o.Folder == "" {
			it.CategoryBase = base
		}
	}
	if o.Paused {
		it.Status = "Paused"
	}
	if o.Pending {
		it.Status = "Pending"
	}
	m.mu.Lock()
	m.items = append(m.items, it)
	m.mu.Unlock()
	m.Tick()
	m.Save()
	return it
}

func (m *Manager) Get(id string) *Item {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, it := range m.items {
		if it.ID == id {
			return it
		}
	}
	return nil
}

// findSameVideo returns a download of the same video link (and quality, when one is
// asked for) that is still in progress, or finished with its file still on disk.
func (m *Manager) findSameVideo(link, quality string) *Item {
	key := videoKey(link)
	for _, it := range m.Items() {
		it.lock()
		same := it.Kind == "video" && videoKey(it.URL) == key &&
			(quality == "" || it.Quality == "" || it.Quality == quality)
		if same && it.Status == "Completed" {
			same = it.Path != "" && exists(it.Path)
		}
		it.unlock()
		if same {
			return it
		}
	}
	return nil
}

// videoKey identifies a video by its link, ignoring what only moves the player
// (a start time, a playlist position, tracking).
func videoKey(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	q := u.Query()
	for _, k := range []string{"t", "start", "index", "pp", "si", "feature", "ab_channel", "utm_source", "utm_medium", "utm_campaign"} {
		q.Del(k)
	}
	u.RawQuery = q.Encode()
	u.Fragment = ""
	u.Host = strings.TrimPrefix(strings.ToLower(u.Host), "www.")
	if u.Host == "m.youtube.com" || u.Host == "music.youtube.com" {
		u.Host = "youtube.com"
	}
	return u.String()
}

func (m *Manager) Items() []*Item {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]*Item(nil), m.items...)
}

func shortDur(d time.Duration) string {
	s := int(d.Round(time.Second) / time.Second)
	if s < 60 {
		return fmt.Sprintf("%d s", s)
	}
	return fmt.Sprintf("%d min %d s", s/60, s%60)
}

func (m *Manager) Resume(it *Item) {
	it.lock()
	it.autoRetries = 0
	if it.Status == "Paused" || it.Status == "Error" || it.Status == "Pending" {
		it.Status = "Queued"
	}
	it.unlock()
	m.Tick()
}

func (m *Manager) Remove(it *Item, deleteFile bool) {
	it.Pause()
	it.Wait(5 * time.Second)
	m.mu.Lock()
	for i, x := range m.items {
		if x == it {
			m.items = append(m.items[:i], m.items[i+1:]...)
			break
		}
	}
	m.mu.Unlock()
	it.lock()
	p, status := it.Path, it.Status
	it.unlock()
	if p != "" {
		if status != "Completed" {
			_ = os.Remove(p + PartExt)
		}
		if deleteFile {
			_ = os.Remove(p)
		}
	}
	m.shell.CloseProgress(it.ID)
	m.forgetAnnounced(it.ID)
	m.Save()
}

func (m *Manager) PauseAll() {
	for _, it := range m.Items() {
		it.Pause()
	}
}

func (m *Manager) ResumeAll() {
	for _, it := range m.Items() {
		it.lock()
		if it.Status == "Paused" || it.Status == "Error" {
			it.Status = "Queued"
		}
		it.unlock()
	}
	m.Tick()
}

func (m *Manager) ClearCompleted() {
	m.mu.Lock()
	out := m.items[:0]
	for _, it := range m.items {
		it.lock()
		st := it.Status
		it.unlock()
		if st != "Completed" {
			out = append(out, it)
		}
	}
	m.items = out
	m.mu.Unlock()
	m.Save()
}

// Tick starts queued downloads while there is room.
func (m *Manager) Tick() {
	m.tickMu.Lock()
	defer m.tickMu.Unlock()
	max := currentSettings().MaxActive
	items := m.Items()
	active := 0
	for _, it := range items {
		if it.IsRunning() {
			active++
		}
	}
	for _, it := range items {
		if active >= max {
			break
		}
		it.lock()
		q := it.Status == "Queued" && !it.running
		if it.Status == "Error" && !it.running && !it.retryAt.IsZero() && time.Now().After(it.retryAt) {
			q = true // automatic retry after a network failure
		}
		show := it.ShowWindow
		it.ShowWindow = false
		it.unlock()
		if q {
			it.Start()
			active++
			if show && currentSettings().ShowProgress {
				m.shell.OpenProgress(it.ID)
			}
		}
	}
}

func (m *Manager) onItemStopped(it *Item) {
	go func() {
		m.Tick()
		m.Save()
	}()
}

func (m *Manager) TotalSpeed() float64 {
	var t float64
	for _, it := range m.Items() {
		it.lock()
		if it.running {
			t += it.speed
		}
		it.unlock()
	}
	return t
}

// SetLogin stores HTTP credentials (encrypted at rest) and retries the download.
// With remember, the login is also saved for the server, for its later downloads.
func (m *Manager) SetLogin(it *Item, user, pass string, remember bool) error {
	if user == "" {
		return errors.New("Enter a username.")
	}
	// kept sealed (DPAPI) with the other secrets; sent as Basic or Digest as the server asks
	tok := loginToken(user, pass)
	if remember {
		rememberLogin(it.loginHost(), tok)
	}
	it.lock()
	if it.Headers == nil {
		it.Headers = map[string]string{}
	}
	delete(it.Headers, "Authorization")
	it.Headers[loginHeader] = tok
	it.digest = nil
	it.Status = "Queued"
	it.Error = ""
	it.unlock()
	m.Tick()
	m.Save()
	return nil
}

type ConfirmOptions struct {
	Filename, Folder string
	Start            bool
	Replace          bool // a file of the same name in the folder is replaced, not kept
}

// PreviewInfo probes a pending download for the File Info dialog.
func (m *Manager) PreviewInfo(it *Item) map[string]any {
	it.lock()
	url, kind, probed := it.URL, it.Kind, it.Size >= 0 || it.FinalURL != ""
	it.unlock()
	var probeErr string
	if kind == "file" && !probed {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		p, err := it.probe(ctx, it.resolveShareLink(ctx, url))
		cancel()
		if err == nil {
			it.lock()
			it.FinalURL, it.Size, it.Resumable = p.finalURL, p.size, p.resumable
			if it.Filename == "" {
				it.Filename = p.filename
			}
			it.unlock()
		} else if isAuthError(err) {
			probeErr = "This server needs a username and password. You can add them after starting."
		} else {
			probeErr = FriendlyError(err)
		}
	}
	it.lock()
	name := it.DisplayName()
	folder := it.Folder
	if it.CategoryBase != "" {
		folder = filepath.Join(it.CategoryBase, CategoryFor(name))
	}
	size, resumable, added := it.Size, it.Resumable, it.Added
	it.unlock()
	notice, dupID, dupDone := "", "", false
	for _, o := range m.Items() {
		if o == it {
			continue
		}
		o.lock()
		same := o.URL == url || (o.Filename == name && o.Size == size && size > 0)
		st, fin := o.Status, o.Finished
		o.unlock()
		if same {
			dupID, dupDone = o.ID, st == "Completed"
			if st == "Completed" {
				notice = "You already downloaded this file " + time.Unix(fin, 0).Format("Jan 2, 15:04") + "."
			} else {
				notice = "This file is already in your download list."
			}
			break
		}
	}
	fileExists := exists(filepath.Join(folder, name))
	if notice == "" && fileExists {
		notice = "A file with this name already exists in that folder."
	}
	_ = added
	return map[string]any{"name": name, "size": size, "resumable": resumable, "folder": folder,
		"category": CategoryFor(name), "url": url, "notice": notice, "error": probeErr, "kind": kind,
		"dupId": dupID, "dupDone": dupDone, "fileExists": fileExists}
}

// Confirm applies the File Info dialog's choices and starts or parks the download.
func (m *Manager) Confirm(it *Item, o ConfirmOptions) {
	it.lock()
	if fn := strings.TrimSpace(o.Filename); fn != "" {
		it.Filename = SafeFilename(fn)
	}
	if o.Folder != "" {
		it.Folder = o.Folder
		it.CategoryBase = ""
	}
	it.Overwrite = o.Replace
	if o.Start {
		it.Status = "Queued"
		it.ShowWindow = true
	} else {
		it.Status = "Paused"
	}
	it.unlock()
	m.Tick()
	m.Save()
}

// Refresh replaces the address of a download whose link expired.
// The new link is checked first; nothing changes if it points to a different file.
func (m *Manager) Refresh(it *Item, newURL string, headers map[string]string) error {
	it.lock()
	if it.Status == "Completed" {
		it.unlock()
		return errors.New("This download is already complete.")
	}
	oldHeaders := it.Headers
	knownSize := it.Size
	kind := it.Kind
	it.unlock()
	finalURL := ""
	if kind == "file" {
		h := headers
		if h == nil {
			h = oldHeaders
		}
		probe := &Item{Headers: h, Size: -1}
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		p, err := probe.probe(ctx, probe.resolveShareLink(ctx, newURL))
		cancel()
		if err != nil {
			return err
		}
		if knownSize > 0 && p.size > 0 && p.size != knownSize {
			return errSizeChanged
		}
		finalURL = p.finalURL
	}
	it.Pause()
	it.Wait(10 * time.Second)
	it.lock()
	it.URL = newURL
	it.FinalURL = finalURL
	if headers != nil {
		it.Headers = headers
	}
	it.awaitRefresh = false
	it.Status = "Queued"
	it.Error = ""
	it.unlock()
	m.Tick()
	m.Save()
	return nil
}

func (m *Manager) Hash(it *Item) {
	it.lock()
	p, st := it.Path, it.Status
	it.unlock()
	if st != "Completed" || p == "" {
		return
	}
	go func() {
		f, err := os.Open(p)
		if err != nil {
			return
		}
		defer f.Close()
		h := sha256.New()
		if _, err := io.Copy(h, f); err != nil {
			return
		}
		it.lock()
		it.SHA256 = hex.EncodeToString(h.Sum(nil))
		it.unlock()
		m.Save()
	}()
}

// ------------------------------------------------------------- background loop

func (m *Manager) Loop() {
	lastSave := time.Now()
	t := time.NewTicker(800 * time.Millisecond)
	for range t.C {
		func() {
			defer func() { recover() }()
			m.Tick()
			s := currentSettings()
			anyActive := false
			for _, it := range m.Items() {
				it.lock()
				st, id, name, running, fromB := it.Status, it.ID, it.DisplayName(), it.running, it.FromBrowser
				if running || st == "Queued" {
					anyActive = true
				}
				it.unlock()
				_ = fromB
				if st == "Completed" && m.announceOnce(id, "done") {
					m.push("done", name, id)
					if s.Sounds {
						m.shell.PlaySound("done")
					}
					if s.ShowComplete {
						m.shell.OpenProgress(id)
					}
				}
				if st == "NeedsLogin" && m.announceOnce(id, "err") {
					m.push("login", name, id)
				}
				it.lock()
				willRetry := !it.retryAt.IsZero() && it.autoRetries < maxAutoRetries
				it.unlock()
				if st == "Error" && !willRetry && m.announceOnce(id, "err") {
					m.push("error", name, id)
					if s.Sounds {
						m.shell.PlaySound("error")
					}
				}
				if st != "Error" && st != "NeedsLogin" {
					m.clearAnnouncedError(id)
				}
			}
			m.shell.SetTrayStatus(m.TotalSpeed(), m.countActive())
			// "when all downloads finish" one-shot action
			if m.afterArmed && !anyActive {
				m.afterArmed = false
				act := s.AfterAll
				settingsMu.Lock()
				settingsV.AfterAll = "nothing"
				settingsMu.Unlock()
				m.runAfter(act)
			}
			if m.schedRun && !anyActive {
				m.schedRun = false
				m.runAfter(s.SchedulerAfter)
			}
			m.scheduler(s)
			m.maybeCheckUpdates(s)
			if s.ClipboardMonitor {
				m.watchClipboard()
			}
			if time.Since(lastSave) > 3*time.Second {
				m.Save()
				lastSave = time.Now()
			}
		}()
	}
}

func (m *Manager) countActive() int {
	n := 0
	for _, it := range m.Items() {
		if it.IsRunning() {
			n++
		}
	}
	return n
}

func (m *Manager) runAfter(act string) {
	switch act {
	case "exit", "sleep", "shutdown":
		m.push("after", act, "")
		go func() {
			time.Sleep(3 * time.Second)
			m.Save()
			m.shell.PowerAction(act)
		}()
	}
}

func (m *Manager) scheduler(s Settings) {
	if !s.Schedule.Enabled {
		return
	}
	now := time.Now()
	if len(s.Schedule.Days) > 0 {
		ok := false
		for _, d := range s.Schedule.Days {
			if d == int(now.Weekday()) {
				ok = true
			}
		}
		if !ok {
			return
		}
	}
	hm := now.Format("15:04")
	day := now.Format("2006-01-02")
	if s.Schedule.StartAt != "" && hm == s.Schedule.StartAt && m.schedFired["start"] != day {
		m.schedFired["start"] = day
		m.ResumeAll()
		m.schedRun = true
		m.push("sched", "Scheduled downloads started", "")
	}
	if s.Schedule.StopAt != "" && hm == s.Schedule.StopAt && m.schedFired["stop"] != day {
		m.schedFired["stop"] = day
		m.PauseAll()
		m.schedRun = false
		m.push("sched", "Scheduled downloads paused", "")
	}
}

func (m *Manager) watchClipboard() {
	txt := strings.TrimSpace(m.shell.ReadClipboard())
	if txt == "" || txt == m.clipLast {
		return
	}
	first := m.clipLast == ""
	m.clipLast = txt
	if first {
		return // ignore whatever was on the clipboard at startup
	}
	if !LooksLikeURL(txt) || !(IsProbablyFileURL(txt) || IsVideoSite(txt) || IsStreamURL(txt)) {
		return
	}
	for _, it := range m.Items() {
		it.lock()
		same := it.URL == txt
		it.unlock()
		if same {
			return
		}
	}
	m.mu.Lock()
	m.clipSuggest = map[string]any{"url": txt, "video": IsVideoSite(txt) || IsStreamURL(txt)}
	m.mu.Unlock()
}

// ------------------------------------------------------------- serialisation

type ItemView struct {
	ID        string      `json:"id"`
	Kind      string      `json:"kind"`
	Name      string      `json:"name"`
	URL       string      `json:"url"`
	Status    string      `json:"status"`
	Size      int64       `json:"size"`
	Done      int64       `json:"done"`
	Progress  float64     `json:"progress"`
	Speed     float64     `json:"speed"`
	ETA       float64     `json:"eta"`
	Error     string      `json:"error"`
	Category  string      `json:"category"`
	Conns     int         `json:"conns"`
	MaxConns  int         `json:"maxConns"`
	Resumable bool        `json:"resumable"`
	Segments  [][]float64 `json:"segments"`
	Path      string      `json:"path"`
	Folder    string      `json:"folder"`
	Added     int64       `json:"added"`
	Finished  int64       `json:"finished"`
	SHA256    string      `json:"sha256"`
	Quality   string      `json:"quality"`
	Waiting   bool        `json:"awaitRefresh"`
	SpeedKB   int         `json:"speedLimitKB"`
	Scan      string      `json:"scan"`
	Note      string      `json:"note"`
}

func (it *Item) View() ItemView {
	it.lock()
	defer it.unlock()
	v := ItemView{ID: it.ID, Kind: it.Kind, Name: it.DisplayName(), URL: it.URL, Status: it.Status, Size: it.Size,
		Done: it.downloadedLocked(), Error: it.Error, MaxConns: it.Connections, Resumable: it.Resumable || it.Kind == "video",
		Path: it.Path, Folder: it.Folder, Added: it.Added, Finished: it.Finished, SHA256: it.SHA256, Quality: it.Quality,
		Waiting: it.awaitRefresh, ETA: -1, SpeedKB: it.SpeedLimitKB, Scan: it.ScanResult}
	if it.running {
		v.Speed = it.speed
		v.Conns = it.activeConns
		v.Note = it.note
		if it.Size > 0 && it.speed > 1 && v.Done < it.Size {
			v.ETA = float64(it.Size-v.Done) / it.speed
		}
	} else if it.Status == "Error" && !it.retryAt.IsZero() {
		if left := time.Until(it.retryAt); left > 0 {
			v.Note = fmt.Sprintf("Trying again in %s", shortDur(left))
		} else {
			v.Note = "Trying again…"
		}
	}
	if it.Status == "Completed" {
		v.Progress = 100
	} else if it.Size > 0 {
		v.Progress = float64(v.Done) * 100 / float64(it.Size)
		if v.Progress > 100 {
			v.Progress = 100
		}
	}
	switch {
	case it.Kind == "video" && it.Quality == "audio":
		v.Category = "Music"
	case it.Kind == "video":
		v.Category = "Video"
	case it.Filename != "":
		v.Category = CategoryFor(it.Filename)
	default:
		v.Category = CategoryFor(NameFromURL(it.URL))
	}
	if it.Size > 0 {
		segs := append([]*Segment(nil), it.Segments...)
		sort.Slice(segs, func(i, j int) bool { return segs[i].Start < segs[j].Start })
		for _, s := range segs {
			p := s.Pos
			if p > s.End+1 {
				p = s.End + 1
			}
			sz := float64(it.Size)
			v.Segments = append(v.Segments, []float64{float64(s.Start) / sz, float64(s.End+1) / sz, float64(p) / sz})
		}
	}
	return v
}
