//go:build !windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"syscall"
)

const isWindows = false

func platformName() string { return "other" }

type otherShell struct{ quit chan struct{} }

func newShell() Shell { return &otherShell{quit: make(chan struct{})} }

func (s *otherShell) Run(background bool) {
	u := fmt.Sprintf("http://127.0.0.1:%d/", BridgePort)
	fmt.Println("Tornado is running at", u)
	if !background && os.Getenv("TORNADO_NO_BROWSER") == "" {
		_ = exec.Command("xdg-open", u).Start()
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	select {
	case <-sig:
	case <-s.quit:
	}
}
func (s *otherShell) ShowMain(string)        {}
func (s *otherShell) OpenProgress(string)    {}
func (s *otherShell) OpenConfirm(string)     {}
func (s *otherShell) CloseProgress(string)   {}
func (s *otherShell) PickFolder(string) string { return "" }
func (s *otherShell) OpenPath(p string) bool {
	return exec.Command("xdg-open", p).Start() == nil
}
func (s *otherShell) Reveal(p, folder string) { _ = exec.Command("xdg-open", folder).Start() }
func (s *otherShell) OpenURL(u string)        { _ = exec.Command("xdg-open", u).Start() }
func (s *otherShell) Quit() {
	select {
	case <-s.quit:
	default:
		close(s.quit)
	}
}
func (s *otherShell) SetAutostart(bool)                  {}
func (s *otherShell) PlaySound(string)                   {}
func (s *otherShell) ReadClipboard() string              { return os.Getenv("TORNADO_FAKE_CLIP") }
func (s *otherShell) WriteClipboard(string)              {}
func (s *otherShell) SetTrayStatus(float64, int)         {}
func (s *otherShell) PowerAction(act string)             { fmt.Println("power action:", act) }
func (s *otherShell) DetectBrowsers() []map[string]string { return []map[string]string{{"id": "chrome", "name": "Google Chrome"}, {"id": "edge", "name": "Microsoft Edge"}} }
func (s *otherShell) OpenBrowserExtensions(string) bool   { return false }

func systemProxy() string           { return "" }
func hideWindow(cmd *exec.Cmd)      {}
func killTree(cmd *exec.Cmd) error  { if cmd.Process != nil { return cmd.Process.Kill() }; return nil }
func userDownloadsDir() string      { return "" }
func runUninstall()                 {}
func fatalBox(msg string)           { fmt.Fprintln(os.Stderr, msg) }
func scanFile(string) string        { return "" }
