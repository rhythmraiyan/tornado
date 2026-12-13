package main

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// AppVersion is set at build time: -ldflags "-X main.AppVersion=x.y.z"
var AppVersion = "2.1.0-dev"

const (
	AppName    = "Tornado"
	BridgePort = 47321
	UserAgent  = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	PartExt    = ".tornado"
)

var Categories = []struct {
	Name string
	Exts []string
}{
	{"Video", []string{"mp4", "mkv", "avi", "mov", "wmv", "flv", "webm", "m4v", "3gp", "ts", "mpeg", "mpg", "m2ts"}},
	{"Music", []string{"mp3", "wav", "flac", "aac", "ogg", "m4a", "wma", "opus", "alac", "aiff"}},
	{"Compressed", []string{"zip", "rar", "7z", "tar", "gz", "bz2", "xz", "iso", "tgz", "zst", "cab"}},
	{"Documents", []string{"pdf", "doc", "docx", "xls", "xlsx", "ppt", "pptx", "txt", "epub", "csv", "odt", "rtf", "mobi"}},
	{"Programs", []string{"exe", "msi", "apk", "dmg", "deb", "rpm", "appimage", "msix", "appx", "bat", "jar"}},
	{"Images", []string{"jpg", "jpeg", "png", "gif", "webp", "bmp", "svg", "tiff", "heic", "psd", "raw"}},
}

func extOf(name string) string {
	return strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
}

func CategoryFor(name string) string {
	e := extOf(name)
	for _, c := range Categories {
		for _, x := range c.Exts {
			if x == e {
				return c.Name
			}
		}
	}
	return "Other"
}

func IsDownloadableExt(e string) bool {
	e = strings.ToLower(strings.TrimPrefix(e, "."))
	if e == "" {
		return false
	}
	for _, c := range Categories {
		for _, x := range c.Exts {
			if x == e {
				return true
			}
		}
	}
	return false
}

var badChars = regexp.MustCompile(`[<>:"/\\|?*\x00-\x1f]`)
var reserved = regexp.MustCompile(`(?i)^(con|prn|aux|nul|com[1-9]|lpt[1-9])$`)

func SafeFilename(name string) string {
	name = badChars.ReplaceAllString(name, "_")
	name = strings.Trim(strings.TrimSpace(name), ". ")
	if name == "" {
		name = "download"
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	if reserved.MatchString(stem) {
		stem = "_" + stem
	}
	if len(ext) > 20 {
		ext = ext[:20]
	}
	r := []rune(stem)
	if len(r) > 180 {
		stem = string(r[:180])
	}
	return stem + ext
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func UniquePath(p string) string {
	if !exists(p) && !exists(p+PartExt) {
		return p
	}
	ext := filepath.Ext(p)
	stem := strings.TrimSuffix(p, ext)
	for i := 1; ; i++ {
		c := fmt.Sprintf("%s (%d)%s", stem, i, ext)
		if !exists(c) && !exists(c+PartExt) {
			return c
		}
	}
}

var cdStar = regexp.MustCompile(`(?i)filename\*\s*=\s*([^']*)'[^']*'([^;]+)`)
var cdPlain = regexp.MustCompile(`(?i)filename\s*=\s*"([^"]+)"|filename\s*=\s*([^;]+)`)

func FilenameFromResponse(resp *http.Response, rawURL string) string {
	cd := resp.Header.Get("Content-Disposition")
	if m := cdStar.FindStringSubmatch(cd); m != nil {
		if v, err := url.PathUnescape(strings.Trim(strings.TrimSpace(m[2]), `"`)); err == nil && v != "" {
			return SafeFilename(v)
		}
	}
	if cd != "" {
		if _, params, err := mime.ParseMediaType(cd); err == nil && params["filename"] != "" {
			return SafeFilename(params["filename"])
		}
		if m := cdPlain.FindStringSubmatch(cd); m != nil {
			v := m[1]
			if v == "" {
				v = strings.TrimSpace(m[2])
			}
			if v != "" {
				return SafeFilename(v)
			}
		}
	}
	u := resp.Request.URL
	if u == nil {
		u, _ = url.Parse(rawURL)
	}
	name := ""
	if u != nil {
		name, _ = url.PathUnescape(path.Base(u.Path))
		if name == "/" || name == "." {
			name = ""
		}
	}
	if name == "" && u != nil {
		name = u.Hostname()
	}
	if name == "" {
		name = "download"
	}
	if filepath.Ext(name) == "" {
		ct := strings.Split(resp.Header.Get("Content-Type"), ";")[0]
		guess := map[string]string{"application/pdf": ".pdf", "application/zip": ".zip", "video/mp4": ".mp4",
			"audio/mpeg": ".mp3", "image/jpeg": ".jpg", "image/png": ".png", "text/html": ".html",
			"application/x-msdownload": ".exe", "application/x-7z-compressed": ".7z", "application/vnd.rar": ".rar",
			"application/x-rar-compressed": ".rar", "video/webm": ".webm", "audio/mp4": ".m4a"}
		name += guess[strings.TrimSpace(ct)]
	}
	return SafeFilename(name)
}

func NameFromURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	n, _ := url.PathUnescape(path.Base(u.Path))
	if n == "" || n == "/" || n == "." {
		return u.Hostname()
	}
	return n
}

var urlRe = regexp.MustCompile(`^https?://[^\s]+$`)

func LooksLikeURL(s string) bool { return urlRe.MatchString(strings.TrimSpace(s)) }

func IsProbablyFileURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return IsDownloadableExt(path.Ext(u.Path))
}

var videoSites = []string{"youtube.com", "youtu.be", "facebook.com", "fb.watch", "instagram.com", "tiktok.com",
	"x.com", "twitter.com", "vimeo.com", "dailymotion.com", "twitch.tv", "reddit.com", "bilibili.com",
	"soundcloud.com", "pinterest.com", "linkedin.com", "streamable.com", "rumble.com", "ok.ru", "vk.com"}

func IsVideoSite(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	for _, s := range videoSites {
		if h == s || strings.HasSuffix(h, "."+s) {
			return true
		}
	}
	return false
}

func IsStreamURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	p := strings.ToLower(u.Path)
	return strings.HasSuffix(p, ".m3u8") || strings.HasSuffix(p, ".mpd")
}

func newID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func randToken() string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// FriendlyError turns Go errors into short messages a person can act on.
// hostHint returns " (example.com)" for errors that carry a URL.
func hostHint(err error) string {
	var ue *url.Error
	if errors.As(err, &ue) {
		if u, perr := url.Parse(ue.URL); perr == nil && u.Host != "" {
			return " (" + u.Hostname() + ")"
		}
	}
	return ""
}

func FriendlyError(err error) string {
	if err == nil {
		return ""
	}
	var he *HTTPStatusError
	if errors.As(err, &he) {
		switch he.Code {
		case 401:
			return "Sign-in required (401). Start it from the browser so your login is used."
		case 403:
			return "Access denied by the server (403). The link may have expired — try Refresh link."
		case 404:
			return "File not found on the server (404)."
		case 410:
			return "This link has expired (410). Use Refresh link to continue."
		case 416:
			return "The server rejected the resume position (416). Try Restart."
		case 429:
			return "The server is limiting requests (429). Try again in a few minutes."
		}
		if he.Code >= 500 {
			return fmt.Sprintf("The server had a problem (HTTP %d). Try again later.", he.Code)
		}
		return fmt.Sprintf("The server returned an error (HTTP %d).", he.Code)
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "The connection timed out. Check your internet and press Resume."
	}
	var nr *errNoRoom
	if errors.As(err, &nr) {
		return nr.msg
	}
	if errors.Is(err, errFileChanged) || errors.Is(err, errSizeChanged) {
		return "The file on the server changed since this download started, so the parts don't belong together. Use Restart to download the new version."
	}
	t := strings.ToLower(err.Error())
	switch {
	case strings.Contains(t, "file too large") || strings.Contains(t, "file size limit"):
		return "This file is too big for that drive (FAT32 drives can't hold files over 4 GB). Pick a folder on another drive."
	case strings.Contains(t, "no such host") || strings.Contains(t, "dns"):
		return "Couldn't find the server. Check the link or your internet connection."
	case strings.Contains(t, "refused"):
		return "Couldn't connect to the server (connection refused)."
	case strings.Contains(t, "certificate") || strings.Contains(t, "tls"):
		return "Secure connection failed (certificate problem)."
	case strings.Contains(t, "proxy"):
		return "Couldn't connect through the proxy. Check proxy settings."
	case strings.Contains(t, "reset") || strings.Contains(t, "eof") || strings.Contains(t, "closed") || strings.Contains(t, "broken pipe"):
		return "The connection was interrupted. Press Resume to continue."
	case strings.Contains(t, "connectex") || strings.Contains(t, "did not properly respond") || strings.Contains(t, "timed out"):
		return "The server isn't answering from your network" + hostHint(err) + ". It may be blocked by your ISP or limiting connections."
	case strings.Contains(t, "unreachable"):
		return "No internet connection. Tornado will continue when you're back online."
	case strings.Contains(t, "timeout"):
		return "The connection timed out. Check your internet and press Resume."
	case errors.Is(err, syscall.ENOSPC) || strings.Contains(t, "not enough space") || strings.Contains(t, "no space"):
		return "Your disk is full."
	case errors.Is(err, os.ErrPermission) || strings.Contains(t, "access is denied") || strings.Contains(t, "permission"):
		return "Tornado isn't allowed to write to that folder."
	case strings.Contains(t, "ignored range"):
		return "The server stopped supporting resume. Try Restart."
	case strings.Contains(t, "size changed"):
		return "The file on the server changed. Use Restart to download it again."
	}
	s := err.Error()
	if len(s) > 200 {
		s = s[:200]
	}
	return s
}

type HTTPStatusError struct {
	Code       int
	Auth       string        // WWW-Authenticate value on 401
	RetryAfter time.Duration // from Retry-After on 429/503
}

func (e *HTTPStatusError) Error() string { return fmt.Sprintf("HTTP %d", e.Code) }
