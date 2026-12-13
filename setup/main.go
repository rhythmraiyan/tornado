//go:build windows

// Tornado-Setup.exe — installs Tornado for the current user (no admin rights needed).
package main

import (
	"archive/zip"
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	webview2 "github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// version is set at build time: -ldflags "-X main.version=x.y.z"
var version = "2.1.0-dev"

//go:embed payload.zip
var payload []byte

//go:embed setup.html
var setupHTML string

func init() { runtime.LockOSThread() }

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	ole32    = windows.NewLazySystemDLL("ole32.dll")
	dwmapi   = windows.NewLazySystemDLL("dwmapi.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")
	pMsgBox  = user32.NewProc("MessageBoxW")
	pDwmAttr = dwmapi.NewProc("DwmSetWindowAttribute")
	pDpi     = user32.NewProc("GetDpiForWindow")
	pDpiCtx  = user32.NewProc("SetProcessDpiAwarenessContext")
	pSetPos  = user32.NewProc("SetWindowPos")
	pSysMet  = user32.NewProc("GetSystemMetrics")
	pCoInit  = ole32.NewProc("CoInitializeEx")
	pCoUninit = ole32.NewProc("CoUninitialize")
	pCoCreate = ole32.NewProc("CoCreateInstance")
	pCoFree  = ole32.NewProc("CoTaskMemFree")
	pShExec  = shell32.NewProc("ShellExecuteW")
	pSHItem  = shell32.NewProc("SHCreateItemFromParsingName")
)

func u16(s string) *uint16 { p, _ := windows.UTF16PtrFromString(s); return p }

func msgBox(text string, flags uintptr) int {
	r, _, _ := pMsgBox.Call(0, uintptr(unsafe.Pointer(u16(text))), uintptr(unsafe.Pointer(u16("Tornado Setup"))), flags)
	return int(r)
}

func dark() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	v, _, err := k.GetIntegerValue("AppsUseLightTheme")
	return err == nil && v == 0
}

func webview2Installed() bool {
	const guid = `{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}`
	for _, p := range []struct {
		root registry.Key
		path string
	}{
		{registry.LOCAL_MACHINE, `SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\` + guid},
		{registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\EdgeUpdate\Clients\` + guid},
		{registry.CURRENT_USER, `Software\Microsoft\EdgeUpdate\Clients\` + guid},
	} {
		if k, err := registry.OpenKey(p.root, p.path, registry.QUERY_VALUE); err == nil {
			v, _, err := k.GetStringValue("pv")
			k.Close()
			if err == nil && v != "" && v != "0.0.0.0" {
				return true
			}
		}
	}
	return false
}

func defaultDir() string {
	return filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", "Tornado")
}

func existingDir() string {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Uninstall\Tornado`, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	v, _, _ := k.GetStringValue("InstallLocation")
	if v != "" {
		if _, err := os.Stat(filepath.Join(v, "Tornado.exe")); err == nil {
			return v
		}
	}
	return ""
}

func dataDir() string { return filepath.Join(os.Getenv("APPDATA"), "Tornado") }

// ------------------------------------------------------------------ install

type options struct {
	Dir       string `json:"dir"`
	Desktop   bool   `json:"desktop"`
	Autostart bool   `json:"autostart"`
}

var progress atomic.Value // string json

func stopRunning() {
	c := &http.Client{Timeout: 1500 * time.Millisecond}
	req, _ := http.NewRequest("POST", "http://127.0.0.1:47321/quit", nil)
	req.Header.Set("X-Tornado-Ext", "1")
	if resp, err := c.Do(req); err == nil {
		resp.Body.Close()
		time.Sleep(2500 * time.Millisecond)
	}
	k := exec.Command("taskkill.exe", "/IM", "Tornado.exe", "/F")
	k.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
	_ = k.Run()
	time.Sleep(500 * time.Millisecond)
}

func install(o options, report func(pct float64, text string)) error {
	if o.Dir == "" {
		o.Dir = defaultDir()
	}
	report(1, "Preparing…")
	stopRunning()
	zr, err := zip.NewReader(bytes.NewReader(payload), int64(len(payload)))
	if err != nil {
		return fmt.Errorf("the installer is damaged (%v). Download it again", err)
	}
	var total, done int64
	for _, f := range zr.File {
		total += int64(f.UncompressedSize64)
	}
	if err := os.MkdirAll(o.Dir, 0o755); err != nil {
		return fmt.Errorf("can't create %s: %v", o.Dir, err)
	}
	for _, f := range zr.File {
		dst := filepath.Join(o.Dir, filepath.FromSlash(f.Name))
		if !strings.HasPrefix(filepath.Clean(dst), filepath.Clean(o.Dir)+string(os.PathSeparator)) {
			continue
		}
		if f.FileInfo().IsDir() {
			_ = os.MkdirAll(dst, 0o755)
			continue
		}
		label := "Installing Tornado…"
		switch {
		case strings.Contains(f.Name, "ffmpeg"):
			label = "Installing video converter (FFmpeg)…"
		case strings.Contains(f.Name, "deno"):
			label = "Installing YouTube support (Deno)…"
		case strings.Contains(f.Name, "yt-dlp"):
			label = "Installing video engine…"
		case strings.HasPrefix(f.Name, "extension/"):
			label = "Installing browser extension…"
		}
		_ = os.MkdirAll(filepath.Dir(dst), 0o755)
		var werr error
		for attempt := 0; attempt < 5; attempt++ {
			werr = extractOne(f, dst, func(n int64) {
				done += n
				report(2+float64(done)/float64(total)*90, label)
			})
			if werr == nil {
				break
			}
			time.Sleep(800 * time.Millisecond) // file may still be locked by an old copy
		}
		if werr != nil {
			return fmt.Errorf("couldn't write %s: %v", f.Name, werr)
		}
	}
	exe := filepath.Join(o.Dir, "Tornado.exe")
	report(94, "Creating shortcuts…")
	startMenu := filepath.Join(os.Getenv("APPDATA"), `Microsoft\Windows\Start Menu\Programs`)
	_ = makeShortcut(filepath.Join(startMenu, "Tornado.lnk"), exe, "", o.Dir, "Tornado download manager")
	desk := filepath.Join(os.Getenv("USERPROFILE"), "Desktop")
	if o.Desktop {
		_ = makeShortcut(filepath.Join(desk, "Tornado.lnk"), exe, "", o.Dir, "Tornado download manager")
	} else {
		_ = os.Remove(filepath.Join(desk, "Tornado.lnk"))
	}
	report(97, "Registering…")
	if k, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Uninstall\Tornado`, registry.ALL_ACCESS); err == nil {
		_ = k.SetStringValue("DisplayName", "Tornado")
		_ = k.SetStringValue("DisplayVersion", version)
		_ = k.SetStringValue("Publisher", "Raiyan Rhythm")
		_ = k.SetStringValue("DisplayIcon", exe+",0")
		_ = k.SetStringValue("InstallLocation", o.Dir)
		_ = k.SetStringValue("UninstallString", fmt.Sprintf(`"%s" --uninstall`, exe))
		_ = k.SetStringValue("QuietUninstallString", fmt.Sprintf(`"%s" --uninstall`, exe))
		_ = k.SetDWordValue("EstimatedSize", uint32(total/1024))
		_ = k.SetDWordValue("NoModify", 1)
		_ = k.SetDWordValue("NoRepair", 1)
		_ = k.SetStringValue("InstallDate", time.Now().Format("20060102"))
		k.Close()
	}
	if k, _, err := registry.CreateKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Run`, registry.SET_VALUE); err == nil {
		if o.Autostart {
			_ = k.SetStringValue("Tornado", fmt.Sprintf(`"%s" --background`, exe))
		} else {
			_ = k.DeleteValue("Tornado")
		}
		k.Close()
	}
	seedSettings(o.Autostart)
	report(100, "Done")
	return nil
}

func extractOne(f *zip.File, dst string, add func(int64)) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	tmp := dst + ".new"
	out, err := os.Create(tmp)
	if err != nil {
		return err
	}
	buf := make([]byte, 1<<20)
	for {
		n, rerr := rc.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				out.Close()
				os.Remove(tmp)
				return werr
			}
			add(int64(n))
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			out.Close()
			os.Remove(tmp)
			return rerr
		}
	}
	out.Close()
	_ = os.Remove(dst)
	return os.Rename(tmp, dst)
}

// seedSettings records the "start with Windows" choice for the app.
func seedSettings(autostart bool) {
	_ = os.MkdirAll(dataDir(), 0o755)
	p := filepath.Join(dataDir(), "state.json")
	var st map[string]any
	if b, err := os.ReadFile(p); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	if st == nil {
		st = map[string]any{}
	}
	s, _ := st["settings"].(map[string]any)
	if s == nil {
		s = map[string]any{}
	}
	s["start_with_windows"] = autostart
	st["settings"] = s
	if b, err := json.MarshalIndent(st, "", " "); err == nil {
		_ = os.WriteFile(p, b, 0o644)
	}
}

// ------------------------------------------------------------------ COM helpers

func comCall(obj uintptr, idx int, args ...uintptr) uintptr {
	vtbl := *(*uintptr)(unsafe.Pointer(obj))
	fn := *(*uintptr)(unsafe.Pointer(vtbl + uintptr(idx)*unsafe.Sizeof(uintptr(0))))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{obj}, args...)...)
	return r
}

var (
	clsidShellLink = windows.GUID{Data1: 0x00021401, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidShellLinkW  = windows.GUID{Data1: 0x000214F9, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	iidPersistFile = windows.GUID{Data1: 0x0000010b, Data4: [8]byte{0xC0, 0, 0, 0, 0, 0, 0, 0x46}}
	clsidFileOpen  = windows.GUID{Data1: 0xDC1C5A9C, Data2: 0xE88A, Data3: 0x4DDE, Data4: [8]byte{0xA5, 0xA1, 0x60, 0xF8, 0x2A, 0x20, 0xAE, 0xF7}}
	iidFileOpen    = windows.GUID{Data1: 0xD57C7288, Data2: 0xD4AD, Data3: 0x4768, Data4: [8]byte{0xBE, 0x02, 0x9D, 0x96, 0x95, 0x32, 0xD9, 0x60}}
	iidShellItem   = windows.GUID{Data1: 0x43826D1E, Data2: 0xE718, Data3: 0x42EE, Data4: [8]byte{0xBC, 0x55, 0xA1, 0xE2, 0x61, 0xC3, 0x7B, 0xFE}}
)

func onComThread(f func()) {
	done := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		pCoInit.Call(0, 0x2)
		defer pCoUninit.Call()
		f()
		close(done)
	}()
	<-done
}

func makeShortcut(lnk, target, args, workdir, desc string) error {
	var err error = fmt.Errorf("shortcut failed")
	onComThread(func() {
		var sl uintptr
		if r, _, _ := pCoCreate.Call(uintptr(unsafe.Pointer(&clsidShellLink)), 0, 1,
			uintptr(unsafe.Pointer(&iidShellLinkW)), uintptr(unsafe.Pointer(&sl))); r != 0 || sl == 0 {
			return
		}
		defer comCall(sl, 2)
		comCall(sl, 20, uintptr(unsafe.Pointer(u16(target))))   // SetPath
		comCall(sl, 9, uintptr(unsafe.Pointer(u16(workdir))))   // SetWorkingDirectory
		comCall(sl, 7, uintptr(unsafe.Pointer(u16(desc))))      // SetDescription
		comCall(sl, 17, uintptr(unsafe.Pointer(u16(target))), 0) // SetIconLocation
		if args != "" {
			comCall(sl, 11, uintptr(unsafe.Pointer(u16(args)))) // SetArguments
		}
		var pf uintptr
		if comCall(sl, 0, uintptr(unsafe.Pointer(&iidPersistFile)), uintptr(unsafe.Pointer(&pf))) != 0 || pf == 0 {
			return
		}
		defer comCall(pf, 2)
		_ = os.MkdirAll(filepath.Dir(lnk), 0o755)
		if comCall(pf, 6, uintptr(unsafe.Pointer(u16(lnk))), 1) == 0 { // Save
			err = nil
		}
	})
	return err
}

func pickFolder(owner uintptr, current string) string {
	out := ""
	onComThread(func() {
		var dlg uintptr
		if r, _, _ := pCoCreate.Call(uintptr(unsafe.Pointer(&clsidFileOpen)), 0, 1|4,
			uintptr(unsafe.Pointer(&iidFileOpen)), uintptr(unsafe.Pointer(&dlg))); r != 0 || dlg == 0 {
			return
		}
		defer comCall(dlg, 2)
		var opts uint32
		comCall(dlg, 10, uintptr(unsafe.Pointer(&opts)))
		comCall(dlg, 9, uintptr(opts|0x20|0x40))
		comCall(dlg, 17, uintptr(unsafe.Pointer(u16("Choose where to install Tornado"))))
		parent := filepath.Dir(current)
		if _, err := os.Stat(parent); err == nil {
			var item uintptr
			if r, _, _ := pSHItem.Call(uintptr(unsafe.Pointer(u16(parent))), 0, uintptr(unsafe.Pointer(&iidShellItem)), uintptr(unsafe.Pointer(&item))); r == 0 && item != 0 {
				comCall(dlg, 12, item)
				comCall(item, 2)
			}
		}
		if comCall(dlg, 3, owner) != 0 {
			return
		}
		var item uintptr
		if comCall(dlg, 20, uintptr(unsafe.Pointer(&item))) != 0 || item == 0 {
			return
		}
		defer comCall(item, 2)
		var p *uint16
		if comCall(item, 5, 0x80058000, uintptr(unsafe.Pointer(&p))) != 0 || p == nil {
			return
		}
		out = windows.UTF16PtrToString(p)
		pCoFree.Call(uintptr(unsafe.Pointer(p)))
	})
	return out
}

// silentInstall is used by Tornado's auto-updater: same location and choices as before, no UI.
func silentInstall() {
	dir := existingDir()
	if dir == "" {
		dir = defaultDir()
	}
	_, deskErr := os.Stat(filepath.Join(os.Getenv("USERPROFILE"), "Desktop", "Tornado.lnk"))
	autostart := false
	if k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Run`, registry.QUERY_VALUE); err == nil {
		_, _, e := k.GetStringValue("Tornado")
		autostart = e == nil
		k.Close()
	}
	err := install(options{Dir: dir, Desktop: deskErr == nil, Autostart: autostart}, func(float64, string) {})
	logln("silent install result:", err)
	if err != nil {
		msgBox("Tornado couldn't update: "+err.Error()+"\n\nDownload the latest version from github.com/rhythmraiyan/tornado/releases.", 0x10)
		return
	}
	launch(dir)
}

func launch(dir string, args ...string) {
	exe := filepath.Join(dir, "Tornado.exe")
	cmd := exec.Command(exe, args...)
	cmd.Dir = dir
	_ = cmd.Start()
}

// ------------------------------------------------------------------ main

var logf *os.File

func logln(a ...any) {
	if logf != nil {
		fmt.Fprintln(logf, append([]any{time.Now().Format("15:04:05.000")}, a...)...)
	}
}

var pShowWin = user32.NewProc("ShowWindow")

func main() {
	logf, _ = os.Create(filepath.Join(os.TempDir(), "TornadoSetup.log"))
	if logf != nil {
		_ = debug.SetCrashOutput(logf, debug.CrashOptions{})
	}
	defer func() {
		if r := recover(); r != nil {
			logln("PANIC:", r)
			msgBox(fmt.Sprint("Tornado Setup hit an unexpected error:\n\n", r), 0x10)
		}
	}()
	logln("setup", version, "starting", os.Args[1:])
	for _, a := range os.Args[1:] {
		if a == "--silent" {
			silentInstall()
			return
		}
	}
	if pDpiCtx.Find() == nil {
		pDpiCtx.Call(^uintptr(3))
	}
	if !webview2Installed() {
		if msgBox("Tornado needs Microsoft Edge WebView2 (it's built into Windows 11 and most Windows 10 PCs).\n\nOpen Microsoft's download page now? Install it, then run this setup again.", 0x34) == 6 {
			pShExec.Call(0, uintptr(unsafe.Pointer(u16("open"))), uintptr(unsafe.Pointer(u16("https://go.microsoft.com/fwlink/p/?LinkId=2124703"))), 0, 0, 1)
		}
		return
	}
	bg := "FFFFFFFF"
	if dark() {
		bg = "FF1C1C1E"
	}
	os.Setenv("WEBVIEW2_DEFAULT_BACKGROUND_COLOR", bg)
	tmpData := filepath.Join(os.TempDir(), "TornadoSetupWebView")
	defer os.RemoveAll(tmpData)
	const W, H = 720, 500
	w := webview2.NewWithOptions(webview2.WebViewOptions{
		DataPath: tmpData,
		WindowOptions: webview2.WindowOptions{
			Title: "Tornado Setup", Width: W, Height: H, IconId: 1, Center: true, Hidden: true,
			Style: 0x00C00000 | 0x00080000 | 0x00020000,
		},
	})
	logln("webview created:", w != nil, "webview2 data:", tmpData)
	if w == nil {
		msgBox("Setup couldn't open its window. Please make sure Microsoft Edge WebView2 is installed.", 0x10)
		return
	}
	hwnd := uintptr(w.Window())
	d := uint32(0)
	if dark() {
		d = 1
	}
	pDwmAttr.Call(hwnd, 20, uintptr(unsafe.Pointer(&d)), 4)
	corner := uint32(2)
	pDwmAttr.Call(hwnd, 33, uintptr(unsafe.Pointer(&corner)), 4)
	scale := 1.0
	if pDpi.Find() == nil {
		if v, _, _ := pDpi.Call(hwnd); v > 0 {
			scale = float64(v) / 96
		}
	}
	sw, _, _ := pSysMet.Call(0)
	sh, _, _ := pSysMet.Call(1)
	ww, hh := int(W*scale), int(H*scale)
	pSetPos.Call(hwnd, 0, uintptr((int(sw)-ww)/2), uintptr((int(sh)-hh)/2), uintptr(ww), uintptr(hh), 0x0004) // NOZORDER
	pShowWin.Call(hwnd, 5) // SW_SHOW -> WM_SHOWWINDOW wakes WebView2
	logln("window shown", ww, hh, "scale", scale)

	existing := existingDir()
	dir := existing
	if dir == "" {
		dir = defaultDir()
	}
	installed := false
	finalDir := dir
	_ = w.Bind("tornadoInfo", func() map[string]any {
		return map[string]any{"version": version, "dir": dir, "update": existing != "", "size": installedSize()}
	})
	_ = w.Bind("tornadoPick", func(cur string) bool {
		go func() {
			f := pickFolder(hwnd, cur)
			if f != "" && !strings.EqualFold(filepath.Base(f), "Tornado") {
				f = filepath.Join(f, "Tornado")
			}
			w.Dispatch(func() { w.Eval(fmt.Sprintf("window.onPicked && onPicked(%q)", f)) })
		}()
		return true
	})
	_ = w.Bind("tornadoInstall", func(o options) bool {
		finalDir = o.Dir
		go func() {
			last := time.Time{}
			logln("install start", o.Dir, o.Desktop, o.Autostart)
			err := install(o, func(p float64, t string) {
				if time.Since(last) < 60*time.Millisecond && p < 100 {
					return
				}
				last = time.Now()
				js := fmt.Sprintf("window.onProgress && onProgress(%.1f, %q)", p, t)
				w.Dispatch(func() { w.Eval(js) })
			})
			logln("install result:", err)
			if err != nil {
				msg := err.Error()
				w.Dispatch(func() { w.Eval(fmt.Sprintf("window.onFailed && onFailed(%q)", msg)) })
				return
			}
			installed = true
			w.Dispatch(func() { w.Eval("window.onDone && onDone()") })
		}()
		return true
	})
	_ = w.Bind("tornadoFinish", func(action string) {
		switch action {
		case "open":
			launch(finalDir)
		case "browser":
			launch(finalDir, "--setup-browser")
		}
		w.Dispatch(func() { w.Terminate() })
	})
	_ = w.Bind("tornadoReady", func() { logln("page rendered OK") })
	_ = w.Bind("tornadoLog", func(m string) { logln("page:", m) })
	_ = w.Bind("tornadoClose", func() { w.Dispatch(func() { w.Terminate() }) })
	webview2.SetCloseHandler(w, func() bool {
		return true
	})
	_ = installed
	w.SetHtml(setupHTML)
	w.Run()
}

// installedSize is the disk space Tornado takes once installed, as the setup page shows it.
func installedSize() string {
	zr, err := zip.NewReader(bytes.NewReader(payload), int64(len(payload)))
	if err != nil {
		return ""
	}
	var total int64
	for _, f := range zr.File {
		total += int64(f.UncompressedSize64)
	}
	mb := (total + 5<<20) / (10 << 20) * 10 // to the nearest 10 MB
	if mb < 10 {
		mb = 10
	}
	return fmt.Sprintf("about %d MB", mb)
}
