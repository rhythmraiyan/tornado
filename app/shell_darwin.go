//go:build darwin && cgo

package main

import "C"

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const isWindows = false

// hasNativeUI: the shell can show native dialogs such as the folder picker.
const hasNativeUI = true

func platformName() string { return "darwin" }

type macShell struct {
	quitOnce  sync.Once
	mu        sync.Mutex
	lastClip  int64
	lastTitle string
}

var theMacShell *macShell

func newShell() Shell {
	theMacShell = &macShell{lastClip: -1}
	return theMacShell
}

func localURL(path string) string { return fmt.Sprintf("http://127.0.0.1:%d%s", BridgePort, path) }

func (s *macShell) Run(background bool) {
	icon, _ := uiFS.ReadFile("ui/icon.png")
	cRun(background, localURL(startPage), icon) // returns when Tornado quits
}

func (s *macShell) ShowMain(view string) {
	js := ""
	if view != "" {
		js = fmt.Sprintf("window.tornadoView && window.tornadoView(%q)", view)
	}
	cShowMain(js)
}

func (s *macShell) OpenProgress(id string) {
	cOpenWindow(id, localURL("/progress?id="+id), 500, 360, false)
}

func (s *macShell) OpenConfirm(id string) {
	cOpenWindow("c:"+id, localURL("/confirm?id="+id), 560, 440, true)
}

func (s *macShell) CloseProgress(id string) { cCloseWindow(id) }

func (s *macShell) PickFolder(current string) string { return cPickFolder(nearestExisting(current)) }

func (s *macShell) OpenPath(p string) bool { return exec.Command("/usr/bin/open", p).Run() == nil }

func (s *macShell) Reveal(p, folder string) {
	if p != "" && exists(p) {
		_ = exec.Command("/usr/bin/open", "-R", p).Start()
		return
	}
	_ = exec.Command("/usr/bin/open", folder).Start()
}

func (s *macShell) OpenURL(u string) { _ = exec.Command("/usr/bin/open", u).Start() }

func (s *macShell) Quit() {
	s.quitOnce.Do(func() {
		cStop()
		go func() { // never hang on exit
			time.Sleep(8 * time.Second)
			if theManager != nil {
				theManager.Save()
			}
			os.Exit(0)
		}()
	})
}

// SetAutostart starts Tornado at login with a LaunchAgent (in the background, as on Windows).
func (s *macShell) SetAutostart(on bool) {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	plist := filepath.Join(home, "Library", "LaunchAgents", "app.tornado.Tornado.plist")
	if !on {
		_ = os.Remove(plist)
		return
	}
	exe, err := os.Executable()
	if err != nil || !strings.Contains(exe, ".app/Contents/MacOS/") ||
		strings.Contains(exe, "/AppTranslocation/") || strings.HasPrefix(exe, "/Volumes/") {
		// only an installed app starts at login: not a build run from a folder, nor a copy
		// macOS runs from the disk image or a temporary place until it's moved to Applications
		return
	}
	_ = os.MkdirAll(filepath.Dir(plist), 0o755)
	_ = os.WriteFile(plist, []byte(launchAgent(exe)), 0o644)
}

func launchAgent(exe string) string {
	esc := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key><string>app.tornado.Tornado</string>
	<key>ProgramArguments</key>
	<array><string>` + esc(exe) + `</string><string>--background</string></array>
	<key>RunAtLoad</key><true/>
	<key>ProcessType</key><string>Interactive</string>
</dict>
</plist>
`
}

func (s *macShell) PlaySound(kind string) {
	if kind == "error" {
		cSound("Basso")
	} else {
		cSound("Glass")
	}
}

// ReadClipboard returns the clipboard's text when it changed since the last look.
func (s *macShell) ReadClipboard() string {
	n := cClipCount()
	s.mu.Lock()
	same := n == s.lastClip
	s.lastClip = n
	s.mu.Unlock()
	if same {
		return ""
	}
	t := cClipRead()
	if len(t) > 4000 {
		t = t[:4000]
	}
	return t
}

func (s *macShell) WriteClipboard(t string) { cClipWrite(t) }

// SetTrayStatus shows the speed next to the menu bar icon while downloads run.
func (s *macShell) SetTrayStatus(speed float64, active int) {
	line, title := "No downloads running", ""
	if active > 0 {
		line = fmt.Sprintf("%d downloading · %s/s", active, humanBytes(speed))
		title = " " + humanBytes(speed) + "/s"
	}
	s.mu.Lock()
	changed := line+title != s.lastTitle
	s.lastTitle = line + title
	s.mu.Unlock()
	if changed {
		cSetStatus(line, title)
	}
}

func humanBytes(n float64) string {
	u := []string{"B", "KB", "MB", "GB", "TB"}
	i := 0
	for n >= 1024 && i < 4 {
		n /= 1024
		i++
	}
	if i == 0 {
		return fmt.Sprintf("%.0f %s", n, u[i])
	}
	return fmt.Sprintf("%.1f %s", n, u[i])
}

func (s *macShell) PowerAction(act string) {
	switch act {
	case "exit":
		s.Quit()
	case "sleep":
		_ = exec.Command("/usr/bin/pmset", "sleepnow").Start()
	case "shutdown":
		// asks like the Apple menu does, so open documents get a chance to save
		_ = exec.Command("/usr/bin/osascript", "-e", `tell application "System Events" to shut down`).Start()
	}
}

var macBrowsers = []struct{ id, name, app, page string }{
	{"chrome", "Google Chrome", "Google Chrome", "chrome://extensions"},
	{"edge", "Microsoft Edge", "Microsoft Edge", "edge://extensions"},
	{"brave", "Brave", "Brave Browser", "brave://extensions"},
	{"firefox", "Firefox", "Firefox", "about:debugging#/runtime/this-firefox"},
}

func macAppPath(name string) string {
	home, _ := os.UserHomeDir()
	for _, d := range []string{"/Applications", filepath.Join(home, "Applications")} {
		if p := filepath.Join(d, name+".app"); exists(p) {
			return p
		}
	}
	return ""
}

func (s *macShell) DetectBrowsers() []map[string]string {
	var out []map[string]string
	for _, b := range macBrowsers {
		if macAppPath(b.app) != "" {
			out = append(out, map[string]string{"id": b.id, "name": b.name, "page": b.page})
		}
	}
	return out
}

func (s *macShell) OpenBrowserExtensions(id string) bool {
	for _, b := range macBrowsers {
		if b.id == id && macAppPath(b.app) != "" {
			return exec.Command("/usr/bin/open", "-a", b.app, b.page).Run() == nil
		}
	}
	return false
}

// ------------------------------------------------------------ called from Cocoa

//export goMenuAction
func goMenuAction(action C.int) {
	s := theMacShell
	switch action {
	case 1:
		go s.ShowMain("")
	case 2:
		go s.ShowMain("add")
	case 3:
		if theManager != nil {
			go theManager.PauseAll()
		}
	case 4:
		if theManager != nil {
			go theManager.ResumeAll()
		}
	case 5:
		go s.ShowMain("settings")
	case 9:
		s.Quit()
	}
}

//export goWindowClosed
func goWindowClosed(key *C.char) { _ = C.GoString(key) }

//export goMainShouldHide
func goMainShouldHide() C.int {
	if currentSettings().CloseToTray {
		return 1
	}
	return 0
}

//export goReopen
func goReopen() { go theMacShell.ShowMain("") }

//export goTerminate
func goTerminate() {
	if theManager != nil {
		theManager.PauseAll()
		theManager.Save()
	}
}
