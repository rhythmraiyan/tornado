//go:build windows

package main

import (
	_ "embed"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"fyne.io/systray"
	webview2 "github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const isWindows = true

// hasNativeUI: the shell can show native dialogs such as the folder picker.
const hasNativeUI = true

func platformName() string { return "windows" }

//go:embed tornado.ico
var trayIcon []byte

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")
	ole32    = windows.NewLazySystemDLL("ole32.dll")
	dwmapi   = windows.NewLazySystemDLL("dwmapi.dll")
	winmm    = windows.NewLazySystemDLL("winmm.dll")
	powrprof = windows.NewLazySystemDLL("powrprof.dll")

	pShowWindow          = user32.NewProc("ShowWindow")
	pSetForeground       = user32.NewProc("SetForegroundWindow")
	pGetForeground       = user32.NewProc("GetForegroundWindow")
	pGetWindowPid        = user32.NewProc("GetWindowThreadProcessId")
	pIsIconic            = user32.NewProc("IsIconic")
	pMessageBoxW         = user32.NewProc("MessageBoxW")
	pOpenClipboard       = user32.NewProc("OpenClipboard")
	pCloseClipboard      = user32.NewProc("CloseClipboard")
	pGetClipboardData    = user32.NewProc("GetClipboardData")
	pSetClipboardData    = user32.NewProc("SetClipboardData")
	pEmptyClipboard      = user32.NewProc("EmptyClipboard")
	pGetClipboardSeq     = user32.NewProc("GetClipboardSequenceNumber")
	pSetWindowPos        = user32.NewProc("SetWindowPos")
	pGetSystemMetrics    = user32.NewProc("GetSystemMetrics")
	pSystemParametersInf = user32.NewProc("SystemParametersInfoW")
	pGetDpiForWindow     = user32.NewProc("GetDpiForWindow")
	pSetProcessDpiCtx    = user32.NewProc("SetProcessDpiAwarenessContext")
	pGlobalAlloc         = kernel32.NewProc("GlobalAlloc")
	pGlobalLock          = kernel32.NewProc("GlobalLock")
	pGlobalUnlock        = kernel32.NewProc("GlobalUnlock")
	pShellExecuteW       = shell32.NewProc("ShellExecuteW")
	pSHGetKnownFolder    = shell32.NewProc("SHGetKnownFolderPath")
	pCoInitializeEx      = ole32.NewProc("CoInitializeEx")
	pCoUninitialize      = ole32.NewProc("CoUninitialize")
	pCoCreateInstance    = ole32.NewProc("CoCreateInstance")
	pCoTaskMemFree       = ole32.NewProc("CoTaskMemFree")
	pDwmSetWindowAttr    = dwmapi.NewProc("DwmSetWindowAttribute")
	pPlaySoundW          = winmm.NewProc("PlaySoundW")
	pSetSuspendState     = powrprof.NewProc("SetSuspendState")
)

func utf16(s string) *uint16 { p, _ := windows.UTF16PtrFromString(s); return p }

func fatalBox(msg string) {
	pMessageBoxW.Call(0, uintptr(unsafe.Pointer(utf16(msg))), uintptr(unsafe.Pointer(utf16("Tornado"))), 0x10)
}

func msgBox(msg string, flags uintptr) int {
	r, _, _ := pMessageBoxW.Call(0, uintptr(unsafe.Pointer(utf16(msg))), uintptr(unsafe.Pointer(utf16("Tornado"))), flags)
	return int(r)
}

func systemDark() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	v, _, err := k.GetIntegerValue("AppsUseLightTheme")
	return err == nil && v == 0
}

func styleWindow(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	dark := uint32(0)
	if systemDark() {
		dark = 1
	}
	pDwmSetWindowAttr.Call(hwnd, 20, uintptr(unsafe.Pointer(&dark)), 4) // immersive dark title bar
	corner := uint32(2)
	pDwmSetWindowAttr.Call(hwnd, 33, uintptr(unsafe.Pointer(&corner)), 4) // rounded corners (Win 11)
}

func dpiScale(hwnd uintptr) float64 {
	if pGetDpiForWindow.Find() == nil && hwnd != 0 {
		if d, _, _ := pGetDpiForWindow.Call(hwnd); d > 0 {
			return float64(d) / 96
		}
	}
	return 1
}

// ------------------------------------------------------------------ shell

type popup struct {
	wv   webview2.WebView
	hwnd uintptr
}

type winShell struct {
	main     webview2.WebView
	mainHwnd uintptr
	mu       sync.Mutex
	popups   map[string]*popup
	quitOnce sync.Once
	lastSeq  uintptr
	trayTip  string
}

func newShell() Shell {
	if pSetProcessDpiCtx.Find() == nil {
		pSetProcessDpiCtx.Call(^uintptr(3)) // PER_MONITOR_AWARE_V2 (-4)
	}
	bg := "FFF5F5F7"
	if systemDark() {
		bg = "FF000000"
	}
	os.Setenv("WEBVIEW2_DEFAULT_BACKGROUND_COLOR", bg)
	return &winShell{popups: map[string]*popup{}}
}

func webviewDataDir() string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		base = dataDir()
	}
	return filepath.Join(base, AppName, "WebView")
}

func (s *winShell) Run(background bool) {
	go s.runTray()
	w := webview2.NewWithOptions(webview2.WebViewOptions{
		DataPath:  webviewDataDir(),
		AutoFocus: true,
		WindowOptions: webview2.WindowOptions{
			Title: "Tornado", Width: 1180, Height: 760, IconId: 1, Center: true, Hidden: true,
		},
	})
	if w == nil {
		if msgBox("Tornado needs Microsoft Edge WebView2, which is missing on this PC.\n\nOpen the download page now?", 0x34) == 6 {
			s.OpenURL("https://go.microsoft.com/fwlink/p/?LinkId=2124703")
		}
		s.Quit()
		return
	}
	s.main = w
	s.mainHwnd = uintptr(w.Window())
	styleWindow(s.mainHwnd)
	sc := dpiScale(s.mainHwnd)
	// never larger than the screen's work area: on a small or zoomed screen a too-tall
	// window gets its title bar pushed off the top, and then it can't be moved
	var wa rect
	pSystemParametersInf.Call(0x0030, 0, uintptr(unsafe.Pointer(&wa)), 0) // SPI_GETWORKAREA
	fitW, fitH := fitSize(int(1180*sc), int(760*sc), int(wa.R-wa.L), int(wa.B-wa.T))
	minW, minH := fitSize(int(860*sc), int(560*sc), fitW, fitH)
	w.SetSize(fitW, fitH, webview2.HintNone)
	w.SetSize(minW, minH, webview2.HintMin)
	webview2.SetCloseHandler(w, func() bool {
		if currentSettings().CloseToTray {
			pShowWindow.Call(s.mainHwnd, 0) // SW_HIDE
			return false
		}
		s.Quit()
		return false
	})
	w.Navigate(fmt.Sprintf("http://127.0.0.1:%d%s", BridgePort, startPage))
	s.center(s.mainHwnd) // also when starting in the tray: the size changed above
	if !background {
		pShowWindow.Call(s.mainHwnd, 5)
		pSetForeground.Call(s.mainHwnd)
	}
	w.Run()
}

func (s *winShell) center(hwnd uintptr) {
	var rc rect
	pSystemParametersInf.Call(0x0030, 0, uintptr(unsafe.Pointer(&rc)), 0) // SPI_GETWORKAREA
	var wr rect
	pGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&wr)))
	w, h := wr.R-wr.L, wr.B-wr.T
	x := rc.L + (rc.R-rc.L-w)/2
	y := rc.T + (rc.B-rc.T-h)/2
	pSetWindowPos.Call(hwnd, 0, uintptr(x), uintptr(y), 0, 0, 0x0001|0x0004) // NOSIZE|NOZORDER
}

var pGetWindowRect = user32.NewProc("GetWindowRect")

type rect struct{ L, T, R, B int32 }

func (s *winShell) ShowMain(view string) {
	if s.main == nil {
		return
	}
	s.main.Dispatch(func() {
		if r, _, _ := pIsIconic.Call(s.mainHwnd); r != 0 {
			pShowWindow.Call(s.mainHwnd, 9) // SW_RESTORE
		} else {
			pShowWindow.Call(s.mainHwnd, 5)
		}
		pSetForeground.Call(s.mainHwnd)
		if view != "" {
			s.main.Eval(fmt.Sprintf("window.tornadoView && window.tornadoView(%q)", view))
		}
	})
}

func (s *winShell) OpenProgress(id string) {
	s.openPopup(id, "/progress?id="+id, 500, 360, false)
}

// OpenConfirm shows the "Download File Info" dialog for a download caught from the browser.
func (s *winShell) OpenConfirm(id string) {
	s.openPopup("c:"+id, "/confirm?id="+id, 560, 440, true)
}

// openPopup opens (or focuses) a small WebView window on its own UI thread.
// center=false places it in the bottom-right corner like IDM's progress dialogs.
func (s *winShell) openPopup(key, path string, W, H int, center bool) {
	s.mu.Lock()
	if p, ok := s.popups[key]; ok {
		s.mu.Unlock()
		if p != nil {
			p.wv.Dispatch(func() {
				pShowWindow.Call(p.hwnd, 5)
				pSetForeground.Call(p.hwnd)
				p.wv.Eval("window.tornadoRefresh && tornadoRefresh()")
			})
		}
		return
	}
	s.popups[key] = nil // reserve
	n := len(s.popups)
	s.mu.Unlock()
	go func() {
		// The popup owns this OS thread for its whole life and never unlocks it: when the
		// goroutine returns, Go ends the thread, which tears down its COM apartment and
		// any window state cleanly instead of handing a half-dead GUI thread to the pool.
		runtime.LockOSThread()
		defer func() {
			if r := recover(); r != nil {
				fmt.Fprintln(os.Stderr, "popup window panic:", r)
				s.mu.Lock()
				delete(s.popups, key)
				s.mu.Unlock()
			}
		}()
		pCoInitializeEx.Call(0, 0x2) // WebView2 needs COM on this thread
		var rc rect
		pSystemParametersInf.Call(0x0030, 0, uintptr(unsafe.Pointer(&rc)), 0)
		off := int32((n - 1) % 6 * 28)
		exStyle := uintptr(0)
		if center {
			exStyle = 0x00000008 // WS_EX_TOPMOST: appear above the browser like IDM
		}
		wv := webview2.NewWithOptions(webview2.WebViewOptions{
			DataPath: webviewDataDir(),
			WindowOptions: webview2.WindowOptions{
				Title: "Tornado", Width: uint(W), Height: uint(H), IconId: 1, Hidden: true,
				Style:   0x00C00000 | 0x00080000 | 0x00020000, // caption | sysmenu | minimize
				ExStyle: exStyle,
				UsePos:  true, X: int(rc.R) - W - 24 - int(off), Y: int(rc.B) - H - 24 - int(off),
			},
		})
		if wv == nil {
			s.mu.Lock()
			delete(s.popups, key)
			s.mu.Unlock()
			return
		}
		hwnd := uintptr(wv.Window())
		styleWindow(hwnd)
		sc := dpiScale(hwnd)
		w, h := int32(float64(W)*sc), int32(float64(H)*sc)
		x, y := rc.R-w-24-off, rc.B-h-24-off
		if center {
			x, y = rc.L+(rc.R-rc.L-w)/2, rc.T+(rc.B-rc.T-h)/2
		}
		pSetWindowPos.Call(hwnd, 0, uintptr(x), uintptr(y), uintptr(w), uintptr(h), 0x0004)
		s.mu.Lock()
		s.popups[key] = &popup{wv: wv, hwnd: hwnd}
		s.mu.Unlock()
		webview2.SetCloseHandler(wv, func() bool {
			s.mu.Lock()
			delete(s.popups, key)
			s.mu.Unlock()
			return true
		})
		wv.Navigate(fmt.Sprintf("http://127.0.0.1:%d%s", BridgePort, path))
		pShowWindow.Call(hwnd, 5)
		pSetForeground.Call(hwnd)
		wv.Run()
	}()
}

func (s *winShell) CloseProgress(id string) {
	s.mu.Lock()
	p := s.popups[id]
	s.mu.Unlock()
	if p != nil {
		p.wv.Destroy() // posts WM_CLOSE
	}
}

func (s *winShell) runTray() {
	runtime.LockOSThread()
	systray.Run(func() {
		systray.SetIcon(trayIcon)
		systray.SetTitle("Tornado")
		systray.SetTooltip("Tornado")
		systray.SetOnTapped(func() { s.ShowMain("") })
		mOpen := systray.AddMenuItem("Open Tornado", "")
		mAdd := systray.AddMenuItem("Add download…", "")
		systray.AddSeparator()
		mPause := systray.AddMenuItem("Pause all", "")
		mResume := systray.AddMenuItem("Resume all", "")
		systray.AddSeparator()
		mQuit := systray.AddMenuItem("Quit Tornado", "")
		go func() {
			for {
				select {
				case <-mOpen.ClickedCh:
					s.ShowMain("")
				case <-mAdd.ClickedCh:
					s.ShowMain("add")
				case <-mPause.ClickedCh:
					theManager.PauseAll()
				case <-mResume.ClickedCh:
					theManager.ResumeAll()
				case <-mQuit.ClickedCh:
					s.Quit()
				}
			}
		}()
	}, func() {})
}

func (s *winShell) SetTrayStatus(speed float64, active int) {
	tip := "Tornado"
	if active > 0 {
		tip = fmt.Sprintf("Tornado — %d downloading · %s/s", active, humanBytes(speed))
	}
	if tip != s.trayTip {
		s.trayTip = tip
		systray.SetTooltip(tip)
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

func (s *winShell) Quit() {
	s.quitOnce.Do(func() {
		go func() {
			systray.Quit()
			s.mu.Lock()
			for _, p := range s.popups {
				if p != nil {
					p.wv.Destroy()
				}
			}
			s.mu.Unlock()
			if s.main != nil {
				s.main.Dispatch(func() { s.main.Terminate() })
			}
			// safety net: never hang on exit
			time.Sleep(6 * time.Second)
			if theManager != nil {
				theManager.Save()
			}
			os.Exit(0)
		}()
	})
}

// ------------------------------------------------------------------ OS helpers

func shellExec(verb, file, params string) bool {
	var v *uint16
	if verb != "" {
		v = utf16(verb)
	}
	var p *uint16
	if params != "" {
		p = utf16(params)
	}
	r, _, _ := pShellExecuteW.Call(0, uintptr(unsafe.Pointer(v)), uintptr(unsafe.Pointer(utf16(file))), uintptr(unsafe.Pointer(p)), 0, 1)
	return r > 32
}

func (s *winShell) OpenPath(p string) bool {
	if p == "" || !exists(p) {
		return false
	}
	return shellExec("open", p, "")
}

func (s *winShell) Reveal(p, folder string) {
	if p != "" && exists(p) {
		cmd := exec.Command("explorer.exe", "/select,"+filepath.Clean(p))
		_ = cmd.Start()
		return
	}
	if folder != "" {
		_ = os.MkdirAll(folder, 0o755)
		shellExec("open", folder, "")
	}
}

func (s *winShell) OpenURL(u string) { shellExec("open", u, "") }

const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`

func (s *winShell) SetAutostart(on bool) {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return
	}
	defer k.Close()
	if on {
		exe, _ := os.Executable()
		_ = k.SetStringValue(AppName, fmt.Sprintf(`"%s" --background`, exe))
	} else {
		_ = k.DeleteValue(AppName)
	}
}

func (s *winShell) PlaySound(kind string) {
	alias := "SystemAsterisk"
	if kind == "error" {
		alias = "SystemHand"
	}
	pPlaySoundW.Call(uintptr(unsafe.Pointer(utf16(alias))), 0, 0x00010000|0x0001|0x0002) // SND_ALIAS|ASYNC|NODEFAULT
}

func (s *winShell) ReadClipboard() string {
	seq, _, _ := pGetClipboardSeq.Call()
	if seq == s.lastSeq && seq != 0 {
		return ""
	}
	s.lastSeq = seq
	// Open, read and close must happen on one OS thread: Go may move a goroutine between
	// threads, and a CloseClipboard from another thread fails and leaves the clipboard
	// locked, so copy and paste stop working in other programs.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if r, _, _ := pOpenClipboard.Call(0); r == 0 {
		return ""
	}
	defer pCloseClipboard.Call()
	h, _, _ := pGetClipboardData.Call(13) // CF_UNICODETEXT
	if h == 0 {
		return ""
	}
	p, _, _ := pGlobalLock.Call(h)
	if p == 0 {
		return ""
	}
	defer pGlobalUnlock.Call(h)
	txt := windows.UTF16PtrToString((*uint16)(unsafe.Pointer(p)))
	if len(txt) > 4000 {
		txt = txt[:4000]
	}
	return txt
}

func (s *winShell) WriteClipboard(text string) {
	runtime.LockOSThread() // see ReadClipboard
	defer runtime.UnlockOSThread()
	if r, _, _ := pOpenClipboard.Call(0); r == 0 {
		return
	}
	defer pCloseClipboard.Call()
	pEmptyClipboard.Call()
	u, _ := windows.UTF16FromString(text)
	size := uintptr(len(u) * 2)
	h, _, _ := pGlobalAlloc.Call(0x0002, size) // GMEM_MOVEABLE
	if h == 0 {
		return
	}
	p, _, _ := pGlobalLock.Call(h)
	if p == 0 {
		return
	}
	copy(unsafe.Slice((*uint16)(unsafe.Pointer(p)), len(u)), u)
	pGlobalUnlock.Call(h)
	pSetClipboardData.Call(13, h)
}

func (s *winShell) PowerAction(act string) {
	switch act {
	case "exit":
		s.Quit()
	case "sleep":
		pSetSuspendState.Call(0, 0, 0)
	case "shutdown":
		cmd := exec.Command("shutdown.exe", "/s", "/t", "60", "/c", "Tornado finished your downloads. Windows will shut down in 1 minute. Run 'shutdown /a' to cancel.")
		hideWindow(cmd)
		_ = cmd.Start()
	}
}

var browserList = []struct{ id, name, exe, page string }{
	{"chrome", "Google Chrome", "chrome.exe", "chrome://extensions"},
	{"edge", "Microsoft Edge", "msedge.exe", "edge://extensions"},
	{"brave", "Brave", "brave.exe", "brave://extensions"},
	{"firefox", "Firefox", "firefox.exe", "about:debugging#/runtime/this-firefox"},
}

func browserPath(exe string) string {
	for _, root := range []registry.Key{registry.CURRENT_USER, registry.LOCAL_MACHINE} {
		k, err := registry.OpenKey(root, `Software\Microsoft\Windows\CurrentVersion\App Paths\`+exe, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		v, _, err := k.GetStringValue("")
		k.Close()
		if err == nil && v != "" && exists(strings.Trim(v, `"`)) {
			return strings.Trim(v, `"`)
		}
	}
	return ""
}

func (s *winShell) DetectBrowsers() []map[string]string {
	var out []map[string]string
	for _, b := range browserList {
		if p := browserPath(b.exe); p != "" {
			out = append(out, map[string]string{"id": b.id, "name": b.name, "page": b.page})
		}
	}
	return out
}

func (s *winShell) OpenBrowserExtensions(id string) bool {
	for _, b := range browserList {
		if b.id == id {
			p := browserPath(b.exe)
			if p == "" {
				return false
			}
			return exec.Command(p, b.page).Start() == nil
		}
	}
	return false
}

func systemProxy() string {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Internet Settings`, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	en, _, err := k.GetIntegerValue("ProxyEnable")
	if err != nil || en == 0 {
		return ""
	}
	srv, _, err := k.GetStringValue("ProxyServer")
	if err != nil || srv == "" {
		return ""
	}
	if strings.Contains(srv, "=") {
		parts := map[string]string{}
		for _, p := range strings.Split(srv, ";") {
			kv := strings.SplitN(p, "=", 2)
			if len(kv) == 2 {
				parts[strings.ToLower(kv[0])] = kv[1]
			}
		}
		if v := parts["https"]; v != "" {
			srv = v
		} else if v := parts["http"]; v != "" {
			srv = v
		} else if v := parts["socks"]; v != "" {
			return "socks5://" + v
		}
	}
	if !strings.Contains(srv, "://") {
		srv = "http://" + srv
	}
	return srv
}

// scanFile asks Microsoft Defender to scan one file. Returns "clean", "threat" or "" (not available).
func scanFile(path string) string {
	exe := filepath.Join(os.Getenv("ProgramFiles"), "Windows Defender", "MpCmdRun.exe")
	if !exists(exe) {
		return ""
	}
	cmd := exec.Command(exe, "-Scan", "-ScanType", "3", "-File", path, "-DisableRemediation")
	hideWindow(cmd)
	done := make(chan error, 1)
	if err := cmd.Start(); err != nil {
		return ""
	}
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err == nil {
			return "clean"
		}
		if ee, ok := err.(*exec.ExitError); ok && ee.ExitCode() == 2 {
			// threat found: let Defender remove it, then report
			rm := exec.Command(exe, "-Scan", "-ScanType", "3", "-File", path)
			hideWindow(rm)
			_ = rm.Run()
			return "threat"
		}
		return ""
	case <-time.After(3 * time.Minute):
		_ = cmd.Process.Kill()
		return ""
	}
}

func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}

func killTree(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	k := exec.Command("taskkill.exe", "/PID", fmt.Sprint(cmd.Process.Pid), "/T", "/F")
	hideWindow(k)
	if err := k.Run(); err != nil {
		return cmd.Process.Kill()
	}
	return nil
}

var folderDownloads = windows.GUID{Data1: 0x374DE290, Data2: 0x123F, Data3: 0x4565, Data4: [8]byte{0x91, 0x64, 0x39, 0xC4, 0x92, 0x5E, 0x46, 0x7B}}

func userDownloadsDir() string {
	var p *uint16
	r, _, _ := pSHGetKnownFolder.Call(uintptr(unsafe.Pointer(&folderDownloads)), 0, 0, uintptr(unsafe.Pointer(&p)))
	if r != 0 || p == nil {
		return ""
	}
	defer pCoTaskMemFree.Call(uintptr(unsafe.Pointer(p)))
	return windows.UTF16PtrToString(p)
}

// ------------------------------------------------------------------ folder picker (IFileOpenDialog)

var (
	clsidFileOpenDialog          = windows.GUID{Data1: 0xDC1C5A9C, Data2: 0xE88A, Data3: 0x4DDE, Data4: [8]byte{0xA5, 0xA1, 0x60, 0xF8, 0x2A, 0x20, 0xAE, 0xF7}}
	iidIFileOpenDialog           = windows.GUID{Data1: 0xD57C7288, Data2: 0xD4AD, Data3: 0x4768, Data4: [8]byte{0xBE, 0x02, 0x9D, 0x96, 0x95, 0x32, 0xD9, 0x60}}
	iidIShellItem                = windows.GUID{Data1: 0x43826D1E, Data2: 0xE718, Data3: 0x42EE, Data4: [8]byte{0xBC, 0x55, 0xA1, 0xE2, 0x61, 0xC3, 0x7B, 0xFE}}
	pSHCreateItemFromParsingName = shell32.NewProc("SHCreateItemFromParsingName")
)

func comCall(obj uintptr, idx int, args ...uintptr) uintptr {
	vtbl := *(*uintptr)(unsafe.Pointer(obj))
	fn := *(*uintptr)(unsafe.Pointer(vtbl + uintptr(idx)*unsafe.Sizeof(uintptr(0))))
	all := append([]uintptr{obj}, args...)
	r, _, _ := syscall.SyscallN(fn, all...)
	return r
}

// pickerOwner is the Tornado window the user is in (the always-on-top "Download File
// Info" dialog, say), so the folder picker opens in front of it, not hidden behind it.
func (s *winShell) pickerOwner() uintptr {
	if fg, _, _ := pGetForeground.Call(); fg != 0 {
		var pid uint32
		pGetWindowPid.Call(fg, uintptr(unsafe.Pointer(&pid)))
		if int(pid) == os.Getpid() {
			return fg
		}
	}
	return s.mainHwnd
}

func (s *winShell) PickFolder(current string) string {
	owner := s.pickerOwner()
	res := make(chan string, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		pCoInitializeEx.Call(0, 0x2) // apartment threaded
		defer pCoUninitialize.Call()
		var dlg uintptr
		if r, _, _ := pCoCreateInstance.Call(uintptr(unsafe.Pointer(&clsidFileOpenDialog)), 0, 1|4,
			uintptr(unsafe.Pointer(&iidIFileOpenDialog)), uintptr(unsafe.Pointer(&dlg))); r != 0 || dlg == 0 {
			res <- ""
			return
		}
		defer comCall(dlg, 2) // Release
		var opts uint32
		comCall(dlg, 10, uintptr(unsafe.Pointer(&opts)))                             // GetOptions
		comCall(dlg, 9, uintptr(opts|0x20|0x40|0x800))                               // SetOptions: PICKFOLDERS|FORCEFILESYSTEM|PATHMUSTEXIST
		comCall(dlg, 17, uintptr(unsafe.Pointer(utf16("Choose a download folder")))) // SetTitle
		current = nearestExisting(current)
		if current != "" {
			var item uintptr
			if r, _, _ := pSHCreateItemFromParsingName.Call(uintptr(unsafe.Pointer(utf16(current))), 0,
				uintptr(unsafe.Pointer(&iidIShellItem)), uintptr(unsafe.Pointer(&item))); r == 0 && item != 0 {
				comCall(dlg, 12, item) // SetFolder
				comCall(item, 2)
			}
		}
		if hr := comCall(dlg, 3, owner); hr != 0 { // Show
			res <- ""
			return
		}
		var item uintptr
		if hr := comCall(dlg, 20, uintptr(unsafe.Pointer(&item))); hr != 0 || item == 0 { // GetResult
			res <- ""
			return
		}
		defer comCall(item, 2)
		var p *uint16
		if hr := comCall(item, 5, 0x80058000, uintptr(unsafe.Pointer(&p))); hr != 0 || p == nil { // GetDisplayName(FILESYSPATH)
			res <- ""
			return
		}
		out := windows.UTF16PtrToString(p)
		pCoTaskMemFree.Call(uintptr(unsafe.Pointer(p)))
		res <- out
	}()
	return <-res
}

// ------------------------------------------------------------------ uninstall

const uninstallKey = `Software\Microsoft\Windows\CurrentVersion\Uninstall\Tornado`

func startMenuDir() string {
	return filepath.Join(os.Getenv("APPDATA"), `Microsoft\Windows\Start Menu\Programs`)
}

func desktopDir() string {
	h, _ := os.UserHomeDir()
	return filepath.Join(h, "Desktop")
}

func runUninstall() {
	if msgBox("Uninstall Tornado?\n\nYour downloaded files will not be touched.", 0x24|0x100) != 6 { // YESNO|QUESTION|DEFBUTTON2
		return
	}
	askRunningToQuit()
	time.Sleep(1500 * time.Millisecond)
	keepData := msgBox("Keep your download list and settings, in case you install Tornado again?", 0x24) == 6
	if k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE); err == nil {
		_ = k.DeleteValue(AppName)
		k.Close()
	}
	_ = registry.DeleteKey(registry.CURRENT_USER, uninstallKey)
	_ = os.Remove(filepath.Join(startMenuDir(), "Tornado.lnk"))
	_ = os.Remove(filepath.Join(desktopDir(), "Tornado.lnk"))
	if !keepData {
		_ = os.RemoveAll(dataDir())
	}
	if la := os.Getenv("LOCALAPPDATA"); la != "" {
		go os.RemoveAll(filepath.Join(la, AppName)) // WebView cache
	}
	dir := exeDir()
	msgBox("Tornado has been removed.", 0x40)
	// delete the install folder after this process exits
	cmd := exec.Command("cmd.exe", "/C", fmt.Sprintf(`ping 127.0.0.1 -n 3 > nul & rmdir /s /q "%s"`, dir))
	hideWindow(cmd)
	_ = cmd.Start()
}
