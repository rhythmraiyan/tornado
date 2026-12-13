package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const releasesAPI = "https://api.github.com/repos/rhythmraiyan/tornado/releases/latest"

type UpdateInfo struct {
	Version  string  `json:"version"`
	URL      string  `json:"url"`
	SumsURL  string  `json:"-"` // SHA256SUMS.txt published with the release
	Notes    string  `json:"notes"`
	Page     string  `json:"page"`
	Progress float64 `json:"progress"` // 0..100 while downloading
	State    string  `json:"state"`    // available | downloading | installing | error
	Error    string  `json:"error,omitempty"`
}

var (
	updMu        sync.Mutex
	updAvailable *UpdateInfo
	updLastCheck time.Time
	toolLastUpd  time.Time
)

// versionNewer reports whether a is newer than b ("2.0.3" > "2.0.2" > "2.0.2-dev.7").
func versionNewer(a, b string) bool {
	pa, preA := splitVersion(a)
	pb, preB := splitVersion(b)
	for i := 0; i < 3; i++ {
		if pa[i] != pb[i] {
			return pa[i] > pb[i]
		}
	}
	if preA == "" && preB != "" {
		return true
	}
	return false
}

func splitVersion(v string) ([3]int, string) {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	pre := ""
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v, pre = v[:i], v[i+1:]
	}
	var out [3]int
	for i, part := range strings.SplitN(v, ".", 3) {
		out[i], _ = strconv.Atoi(part)
	}
	return out, pre
}

func (m *Manager) maybeCheckUpdates(s Settings) {
	if !s.AutoUpdate {
		return
	}
	updMu.Lock()
	due := time.Since(updLastCheck) > 12*time.Hour
	if due {
		updLastCheck = time.Now()
	}
	toolDue := time.Since(toolLastUpd) > 24*time.Hour
	if toolDue {
		toolLastUpd = time.Now()
	}
	updMu.Unlock()
	if due {
		go func() {
			time.Sleep(20 * time.Second) // don't compete with startup
			if u, err := CheckForUpdate(); err == nil && u != nil {
				m.push("update", u.Version, "")
			}
		}()
	}
	// (skipped only in a local build: CI dev builds are what testers run every day)
	if toolDue && VideoAvailable() && !strings.HasSuffix(AppVersion, "-dev") {
		go func() {
			time.Sleep(2 * time.Minute)
			if out, err := UpdateVideoEngine(); err == nil {
				fmt.Fprintln(os.Stderr, "video engine:", out)
			}
		}()
	}
}

// CheckForUpdate asks GitHub for the latest release. Returns nil when up to date.
func CheckForUpdate() (*UpdateInfo, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", releasesAPI, nil)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "Tornado/"+AppVersion)
	resp, err := httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("release check: HTTP %d", resp.StatusCode)
	}
	var rel struct {
		Tag     string `json:"tag_name"`
		Body    string `json:"body"`
		HTMLURL string `json:"html_url"`
		Draft   bool   `json:"draft"`
		Pre     bool   `json:"prerelease"`
		Assets  []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&rel); err != nil {
		return nil, err
	}
	if rel.Draft || rel.Pre || !versionNewer(rel.Tag, AppVersion) {
		return nil, nil
	}
	u := &UpdateInfo{Version: strings.TrimPrefix(rel.Tag, "v"), Notes: rel.Body, Page: rel.HTMLURL, State: "available"}
	for _, a := range rel.Assets {
		if isUpdateAsset(a.Name, runtime.GOOS) {
			u.URL = a.URL
		}
		if a.Name == "SHA256SUMS.txt" {
			u.SumsURL = a.URL
		}
	}
	if u.URL == "" {
		return nil, errors.New("release has no installer")
	}
	updMu.Lock()
	updAvailable = u
	updMu.Unlock()
	return u, nil
}

func currentUpdate() *UpdateInfo {
	updMu.Lock()
	defer updMu.Unlock()
	if updAvailable == nil {
		return nil
	}
	c := *updAvailable
	return &c
}

// InstallUpdate downloads the new installer and runs it silently; the installer
// closes this copy of Tornado, replaces the files and starts the new version.
// isUpdateAsset tells this platform's installer apart in a release's files.
func isUpdateAsset(name, goos string) bool {
	low := strings.ToLower(name)
	if goos == "darwin" {
		return strings.HasPrefix(name, "Tornado-") && strings.HasSuffix(low, "-mac.dmg")
	}
	return strings.HasPrefix(name, "Tornado-Setup") && strings.HasSuffix(low, ".exe")
}

func InstallUpdate(sh Shell) {
	if runtime.GOOS == "darwin" {
		// a Mac app is replaced by dragging it from the disk image: open the download
		updMu.Lock()
		u := updAvailable
		updMu.Unlock()
		if u != nil {
			sh.OpenURL(u.URL)
		}
		return
	}
	updMu.Lock()
	u := updAvailable
	if u == nil || u.State == "downloading" || u.State == "installing" {
		updMu.Unlock()
		return
	}
	u.State, u.Progress, u.Error = "downloading", 0, ""
	url := u.URL
	sumsURL := u.SumsURL
	ver := u.Version
	updMu.Unlock()
	go func() {
		fail := func(err error) {
			updMu.Lock()
			u.State, u.Error = "error", FriendlyError(err)
			updMu.Unlock()
		}
		dir := filepath.Join(dataDir(), "updates")
		_ = os.MkdirAll(dir, 0o755)
		dst := filepath.Join(dir, "Tornado-Setup-"+ver+".exe")
		req, _ := http.NewRequest("GET", url, nil)
		req.Header.Set("User-Agent", "Tornado/"+AppVersion)
		resp, err := httpClient().Do(req)
		if err != nil {
			fail(err)
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			fail(&HTTPStatusError{Code: resp.StatusCode})
			return
		}
		f, err := os.Create(dst + ".part")
		if err != nil {
			fail(err)
			return
		}
		total := resp.ContentLength
		var done int64
		buf := make([]byte, 256*1024)
		for {
			n, rerr := resp.Body.Read(buf)
			if n > 0 {
				if _, werr := f.Write(buf[:n]); werr != nil {
					f.Close()
					fail(werr)
					return
				}
				done += int64(n)
				if total > 0 {
					updMu.Lock()
					u.Progress = float64(done) * 100 / float64(total)
					updMu.Unlock()
				}
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				f.Close()
				fail(rerr)
				return
			}
		}
		f.Close()
		if total > 0 && done != total {
			fail(errors.New("update download was incomplete"))
			return
		}
		// never run an installer that doesn't match the checksum published with the release
		if err := verifyInstaller(dst+".part", filepath.Base(url), sumsURL); err != nil {
			_ = os.Remove(dst + ".part")
			fail(err)
			return
		}
		_ = os.Remove(dst)
		if err := os.Rename(dst+".part", dst); err != nil {
			fail(err)
			return
		}
		updMu.Lock()
		u.State, u.Progress = "installing", 100
		updMu.Unlock()
		if theManager != nil {
			theManager.PauseAll()
			theManager.Save()
		}
		cmd := exec.Command(dst, "--silent")
		if err := cmd.Start(); err != nil {
			fail(err)
			return
		}
		// the installer asks this process to quit; this is the safety net
		time.Sleep(15 * time.Second)
		sh.Quit()
	}()
}

// verifyInstaller checks a downloaded installer against the release's SHA256SUMS.txt.
func verifyInstaller(file, name, sumsURL string) error {
	bad := errors.New("the update failed its safety check (checksum mismatch), so it wasn't installed")
	if sumsURL == "" {
		return errors.New("the update has no published checksum, so it wasn't installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", sumsURL, nil)
	req.Header.Set("User-Agent", "Tornado/"+AppVersion)
	resp, err := httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return &HTTPStatusError{Code: resp.StatusCode}
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	want := ""
	for _, line := range strings.Split(string(body), "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == name {
			want = strings.ToLower(f[0])
		}
	}
	if want == "" {
		return bad
	}
	got, err := fileSHA256(file)
	if err != nil {
		return err
	}
	if got != want {
		return bad
	}
	return nil
}

func fileSHA256(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
