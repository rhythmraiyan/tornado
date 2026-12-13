package main

import (
	"bytes"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"time"
)

// Shell is everything that differs per operating system.
type Shell interface {
	Run(background bool)
	ShowMain(view string)
	OpenProgress(id string)
	OpenConfirm(id string)
	CloseProgress(id string)
	PickFolder(current string) string
	OpenPath(p string) bool
	Reveal(path, folder string)
	OpenURL(u string)
	Quit()
	SetAutostart(on bool)
	PlaySound(kind string)
	ReadClipboard() string
	WriteClipboard(s string)
	SetTrayStatus(speed float64, active int)
	PowerAction(act string)
	DetectBrowsers() []map[string]string
	OpenBrowserExtensions(id string) bool
}

func init() { runtime.LockOSThread() } // the UI must run on the main OS thread

func exeDir() string {
	p, err := os.Executable()
	if err != nil {
		return "."
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return filepath.Dir(p)
}

// resourceDir holds the bundled tools and extension: next to Tornado.exe on Windows,
// in Contents/Resources inside a macOS app bundle.
func resourceDir() string {
	d := exeDir()
	if r := filepath.Join(d, "..", "Resources"); runtime.GOOS == "darwin" && exists(filepath.Join(r, "bin")) {
		return filepath.Clean(r)
	}
	return d
}

func binDir() string { return filepath.Join(resourceDir(), "bin") }

func extensionDir(browser string) string {
	name := "chrome-edge"
	if browser == "firefox" {
		name = "firefox"
	}
	src := filepath.Join(resourceDir(), "extension", name)
	if runtime.GOOS == "darwin" && strings.Contains(src, ".app/") {
		// A browser's folder picker shows Tornado.app as one file, so "Load unpacked" can't
		// reach inside it: browsers load a copy kept with the user's data, refreshed at
		// every start so an updated app updates the extension too.
		dst := filepath.Join(dataDir(), "extension", name)
		if err := syncDir(src, dst); err == nil {
			return dst
		}
	}
	return src
}

// syncDir copies the files of src into dst, writing only those that differ.
func syncDir(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		out := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(out, 0o755)
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if old, err := os.ReadFile(out); err == nil && bytes.Equal(old, b) {
			return nil
		}
		return os.WriteFile(out, b, 0o644)
	})
}

func dataDir() string {
	base := os.Getenv("APPDATA")
	if base == "" {
		h, _ := os.UserHomeDir()
		base = filepath.Join(h, ".config")
		if runtime.GOOS == "darwin" {
			base = filepath.Join(h, "Library", "Application Support")
		}
	}
	d := filepath.Join(base, AppName)
	_ = os.MkdirAll(d, 0o755)
	return d
}

func defaultDownloadDir() string {
	if d := userDownloadsDir(); d != "" {
		return filepath.Join(d, AppName)
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, "Downloads", AppName)
}

func alreadyRunning() bool {
	c := &http.Client{Timeout: 1500 * time.Millisecond}
	req, _ := http.NewRequest("POST", fmt.Sprintf("http://127.0.0.1:%d/show", BridgePort), bytes.NewReader(nil))
	req.Header.Set("X-Tornado-Ext", "1")
	resp, err := c.Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == 200
}

func askRunningToQuit() {
	c := &http.Client{Timeout: 1500 * time.Millisecond}
	req, _ := http.NewRequest("POST", fmt.Sprintf("http://127.0.0.1:%d/quit", BridgePort), bytes.NewReader(nil))
	req.Header.Set("X-Tornado-Ext", "1")
	if resp, err := c.Do(req); err == nil {
		resp.Body.Close()
	}
}

var theManager *Manager

var startPage = "/"

func main() {
	args := os.Args[1:]
	has := func(f string) bool {
		for _, a := range args {
			if a == f {
				return true
			}
		}
		return false
	}
	if has("--uninstall") {
		runUninstall()
		return
	}
	background := has("--background")
	if has("--setup-browser") {
		startPage = "/setup-browser"
	}
	cli := parseCLI(args)
	if len(cli.URLs) > 0 {
		if sendToRunning(cli) {
			return // the running copy took the links
		}
		background = true // start in the tray; the links are added below
	} else if alreadyRunning() {
		return // the running copy was asked to show itself
	}
	// keep the previous session's log: problems often show up right after a restart
	logPath := filepath.Join(dataDir(), "tornado.log")
	_ = os.Rename(logPath, filepath.Join(dataDir(), "tornado-previous.log"))
	logFile, _ := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if logFile != nil {
		os.Stderr = logFile
		log.SetOutput(logFile)
		_ = debug.SetCrashOutput(logFile, debug.CrashOptions{}) // Go panics/fatal errors land in tornado.log
	}
	logf("Tornado %s started (%s)", AppVersion, platformName())
	sh := newShell()
	m := NewManager(filepath.Join(dataDir(), "state.json"), sh)
	theManager = m
	srv := &Server{m: m, shell: sh}
	if err := srv.Start(); err != nil {
		fmt.Fprintln(os.Stderr, "server:", err)
		fatalBox("Tornado couldn't start because another program is using its port (47321).")
		return
	}
	if len(cli.URLs) > 0 {
		if _, err := m.addFromCLI(cli); err != nil {
			fmt.Fprintln(os.Stderr, "command line:", err)
		}
	}
	// keep "start with Windows" in sync with the setting
	sh.SetAutostart(currentSettings().StartWithWindows)
	if runtime.GOOS == "darwin" {
		go func() { extensionDir("chrome"); extensionDir("firefox") }()
	}
	go m.Loop()
	sh.Run(background)
	m.PauseAll()
	for _, it := range m.Items() {
		it.Wait(3 * time.Second)
	}
	m.Save()
}

// fitSize shrinks a window size to fit an area (the screen's work area), keeping a margin.
func fitSize(w, h, areaW, areaH int) (int, int) {
	if areaW > 0 && w > areaW-16 {
		w = areaW - 16
	}
	if areaH > 0 && h > areaH-16 {
		h = areaH - 16
	}
	return w, h
}

// nearestExisting is the folder itself or its closest parent that exists, so a folder
// picker opens near a download folder that hasn't been created yet.
func nearestExisting(dir string) string {
	for dir != "" {
		if exists(dir) {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
	return ""
}
