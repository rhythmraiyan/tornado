//go:build !windows

package main

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

// systemProxy reads the proxy set in macOS's network settings (empty elsewhere).
func systemProxy() string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	out, err := exec.Command("/usr/sbin/scutil", "--proxy").Output()
	if err != nil {
		return ""
	}
	return parseScutilProxy(out)
}

// parseScutilProxy picks the HTTPS proxy, else the HTTP one, from `scutil --proxy`.
func parseScutilProxy(out []byte) string {
	kv := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), " : ")
		if ok {
			kv[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	for _, p := range []string{"HTTPS", "HTTP"} {
		if kv[p+"Enable"] == "1" && kv[p+"Proxy"] != "" {
			port := kv[p+"Port"]
			if port == "" {
				port = "80"
			}
			return "http://" + kv[p+"Proxy"] + ":" + port
		}
	}
	return ""
}

// hideWindow puts a tool (yt-dlp) in a process group of its own, so stopping it also
// stops what it started (ffmpeg merging, Deno).
func hideWindow(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

func killTree(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	if cmd.SysProcAttr != nil && cmd.SysProcAttr.Setpgid {
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err == nil {
			return nil
		}
	}
	return cmd.Process.Kill()
}

func userDownloadsDir() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	d := filepath.Join(h, "Downloads")
	if fi, err := os.Stat(d); err == nil && fi.IsDir() {
		return d
	}
	return ""
}

func runUninstall()          {}
func fatalBox(msg string)    { fmt.Fprintln(os.Stderr, msg) }
func scanFile(string) string { return "" } // Microsoft Defender exists only on Windows
