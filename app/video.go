package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Paths of bundled tools (next to Tornado.exe in bin\), falling back to PATH.
func toolPath(name string) string {
	exe := name
	if isWindows {
		exe += ".exe"
	}
	if p := filepath.Join(binDir(), exe); exists(p) {
		return p
	}
	if p, err := exec.LookPath(exe); err == nil {
		return p
	}
	return ""
}

func VideoAvailable() bool { return toolPath("yt-dlp") != "" }

func videoFormat(q string, ffmpeg, compatible bool) []string {
	if !ffmpeg {
		h := map[string]string{"1080p": "[height<=1080]", "720p": "[height<=720]", "480p": "[height<=480]"}[q]
		if q == "audio" {
			return []string{"-f", "ba[ext=m4a]/ba/b"}
		}
		return []string{"-f", "b" + h + "/b"}
	}
	var args []string
	switch q {
	case "audio":
		return []string{"-f", "ba/b", "-x", "--audio-format", "mp3", "--audio-quality", "0"}
	case "1080p":
		args = []string{"-f", "bv*[height<=1080]+ba/b[height<=1080]/b"}
	case "720p":
		args = []string{"-f", "bv*[height<=720]+ba/b[height<=720]/b"}
	case "480p":
		args = []string{"-f", "bv*[height<=480]+ba/b[height<=480]/b"}
	default:
		args = []string{"-f", "bv*+ba/b"}
	}
	if compatible {
		// prefer H.264 + AAC in MP4 so the file plays everywhere
		args = append(args, "-S", "vcodec:h264,res,acodec:m4a", "--merge-output-format", "mp4")
	} else {
		args = append(args, "--merge-output-format", "mp4/mkv")
	}
	return args
}

var progRe = regexp.MustCompile(`^TORNADO\|([^|]*)\|([^|]*)\|([^|]*)\|([^|]*)\|(.*)$`)

func (it *Item) runVideo(ctx context.Context) error {
	ytdlp := toolPath("yt-dlp")
	if ytdlp == "" {
		it.lock()
		it.Error = "Video support files are missing. Reinstall Tornado."
		it.unlock()
		return errors.New("yt-dlp missing")
	}
	ffmpeg := toolPath("ffmpeg")
	it.lock()
	folder := it.Folder
	q := it.Quality
	conns := it.Connections
	headers := map[string]string{}
	for k, v := range it.Headers {
		headers[k] = v
	}
	target := it.URL
	it.Status = "Connecting"
	// yt-dlp reports progress from the start of each file again on resume: start counting afresh
	it.phaseBase = 0
	it.unlock()
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return err
	}
	settings := currentSettings()
	args := []string{"--ignore-config", "--newline", "--no-colors", "--no-playlist", "--progress",
		"--windows-filenames", "--no-mtime", "--continue",
		"-N", strconv.Itoa(max(1, conns)),
		"-o", filepath.Join(folder, "%(title).150B [%(id)s].%(ext)s"),
		"--progress-template", "download:TORNADO|%(progress.downloaded_bytes)s|%(progress.total_bytes)s|%(progress.total_bytes_estimate)s|%(progress.speed)s|%(info.title)s",
		"--print", "after_move:TORNADOFILE|%(filepath)s",
	}
	if ffmpeg != "" {
		args = append(args, "--ffmpeg-location", ffmpeg)
	}
	args = append(args, videoFormat(q, ffmpeg != "", settings.CompatibleVideo)...)
	if ua := headers["User-Agent"]; ua != "" {
		args = append(args, "--user-agent", ua)
	}
	if ref := headers["Referer"]; ref != "" {
		args = append(args, "--referer", ref)
	}
	if p := proxyURLForTools(); p != "" {
		args = append(args, "--proxy", p)
	}
	// the tighter of the global and this download's own limit
	lim := settings.SpeedLimitKB
	it.lock()
	if own := it.SpeedLimitKB; own > 0 && (lim == 0 || own < lim) {
		lim = own
	}
	it.unlock()
	if lim > 0 {
		args = append(args, "-r", fmt.Sprintf("%dK", lim))
	}
	var cookieFile string
	if headers["Cookie"] == "" && settings.CookiesFromBrowser != "" {
		args = append(args, "--cookies-from-browser", settings.CookiesFromBrowser)
	} else if c := headers["Cookie"]; c != "" {
		cookieFile = writeCookieFile(target, c)
		if cookieFile != "" {
			args = append(args, "--cookies", cookieFile)
			defer os.Remove(cookieFile)
		}
	}
	args = append(args, "--", target)

	cmd := exec.CommandContext(ctx, ytdlp, args...)
	cmd.Env = append(os.Environ(), "PATH="+binDir()+string(os.PathListSeparator)+os.Getenv("PATH"), "PYTHONIOENCODING=utf-8")
	hideWindow(cmd)
	stdout, _ := cmd.StdoutPipe()
	stderr, _ := cmd.StderrPipe()
	cmd.Cancel = func() error { return killTree(cmd) }
	cmd.WaitDelay = 3 * time.Second
	if err := cmd.Start(); err != nil {
		return err
	}
	logf("%s yt-dlp: %s quality=%s ffmpeg=%v cookies=%v", it.logTag(), safeURL(target), q, ffmpeg != "",
		cookieFile != "" || settings.CookiesFromBrowser != "")
	var lastErr string
	var tail []string // last lines yt-dlp printed on stderr, for the log when it fails
	errDone := make(chan struct{})
	go func() {
		defer close(errDone)
		sc := bufio.NewScanner(stderr)
		sc.Buffer(make([]byte, 64*1024), 1<<20)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if strings.HasPrefix(line, "ERROR:") {
				lastErr = line
			}
			if line != "" {
				tail = append(tail, trunc(line, 400))
				if len(tail) > 25 {
					tail = tail[1:]
				}
			}
		}
	}()
	var lastDone int64
	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if m := progRe.FindStringSubmatch(line); m != nil {
			done := atoi64(m[1])
			total := atoi64(m[2])
			if total <= 0 {
				total = atoi64(m[3])
			}
			sp, _ := strconv.ParseFloat(m[4], 64)
			it.lock()
			if done < lastDone && lastDone > 0 { // next phase (e.g. audio after video)
				it.phaseBase += lastDone
			}
			lastDone = done
			it.Status = "Downloading"
			it.DoneBytes = it.phaseBase + done
			if total > 0 {
				it.Size = it.phaseBase + total
			}
			it.speed = sp
			it.activeConns = max(1, conns)
			if t := strings.TrimSpace(m[5]); t != "" && t != "NA" && it.Filename == "" {
				it.Filename = SafeFilename(t)
			}
			it.unlock()
		} else if strings.HasPrefix(line, "TORNADOFILE|") {
			p := strings.TrimPrefix(line, "TORNADOFILE|")
			it.lock()
			it.Path = p
			it.Filename = filepath.Base(p)
			it.unlock()
		} else if strings.HasPrefix(line, "[Merger]") || strings.HasPrefix(line, "[ExtractAudio]") || strings.HasPrefix(line, "[VideoConvertor]") || strings.HasPrefix(line, "[FixupM3u8]") {
			it.lock()
			it.Status = "Finishing"
			it.speed = 0
			it.unlock()
		}
	}
	<-errDone
	err := cmd.Wait()
	if ctx.Err() != nil {
		return nil
	}
	if err != nil {
		logf("%s yt-dlp failed (%v); its last messages:\n    %s", it.logTag(), err, strings.Join(tail, "\n    "))
		it.lock()
		it.Error = friendlyVideoError(lastErr)
		it.unlock()
		return errors.New(it.Error)
	}
	it.lock()
	if it.Path != "" {
		if fi, e := os.Stat(it.Path); e == nil {
			it.Size = fi.Size()
			it.DoneBytes = it.Size
		}
	}
	it.unlock()
	return nil
}

func atoi64(s string) int64 {
	s = strings.TrimSpace(s)
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return int64(f)
	}
	return 0
}

func friendlyVideoError(line string) string {
	msg := strings.TrimSpace(strings.TrimPrefix(line, "ERROR:"))
	msg = regexp.MustCompile(`^\[[^\]]+\]\s*([\w-]+:\s*)?`).ReplaceAllString(msg, "")
	if line != "" {
		fmt.Fprintln(os.Stderr, "yt-dlp:", line) // full detail for tornado.log
	}
	low := strings.ToLower(msg)
	switch {
	case msg == "":
		return "The video couldn't be downloaded."
	case strings.Contains(low, "not a bot") || strings.Contains(low, "429") || strings.Contains(low, "too many requests"):
		return "YouTube is blocking requests from your internet connection (bot check). Fixes: turn off your VPN, use the browser button while signed in, or set Settings → Video → Use my browser's login."
	case strings.Contains(low, "unable to connect") || strings.Contains(low, "getaddrinfo") || strings.Contains(low, "timed out"):
		return "Couldn't reach the video site. Check your internet connection."
	case strings.Contains(low, "private video") || strings.Contains(low, "members-only") || strings.Contains(low, "age"):
		return "This video needs a signed-in account (" + firstSentence(msg) + "). Use the browser button while signed in."
	case strings.Contains(low, "could not copy") && strings.Contains(low, "cookie"):
		return "Couldn't read your browser's login: close that browser completely, or pick Firefox in Settings → Video."
	case strings.Contains(low, "unsupported url"):
		return "No downloadable video was found on this page."
	case strings.Contains(low, "drm"):
		return "This video is DRM-protected and can't be downloaded."
	case strings.Contains(low, "is not a valid url"):
		return "That link isn't valid."
	case strings.Contains(low, "requested format is not available"):
		return "That quality isn't available. Try Best."
	case strings.Contains(low, "live event") || strings.Contains(low, "is live"):
		return "Live streams can't be downloaded until they end."
	}
	if len(msg) > 260 {
		msg = msg[:260]
	}
	return msg
}

func firstSentence(s string) string {
	if i := strings.IndexAny(s, ".!"); i > 0 && i < 120 {
		return s[:i]
	}
	if len(s) > 120 {
		return s[:120]
	}
	return s
}

// writeCookieFile converts a Cookie header into a Netscape cookies.txt for yt-dlp.
func writeCookieFile(raw, cookie string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	host := u.Hostname()
	parts := strings.Split(host, ".")
	if len(parts) > 2 {
		host = strings.Join(parts[len(parts)-2:], ".")
	}
	var b strings.Builder
	b.WriteString("# Netscape HTTP Cookie File\n")
	exp := time.Now().Add(24 * time.Hour).Unix()
	for _, kv := range strings.Split(cookie, ";") {
		kv = strings.TrimSpace(kv)
		i := strings.Index(kv, "=")
		if i <= 0 {
			continue
		}
		fmt.Fprintf(&b, ".%s\tTRUE\t/\tTRUE\t%d\t%s\t%s\n", host, exp, kv[:i], kv[i+1:])
	}
	f, err := os.CreateTemp("", "tornado-cookies-*.txt")
	if err != nil {
		return ""
	}
	defer f.Close()
	_, _ = f.WriteString(b.String())
	return f.Name()
}

// UpdateVideoEngine runs yt-dlp's self-updater.
func UpdateVideoEngine() (string, error) {
	y := toolPath("yt-dlp")
	if y == "" {
		return "", errors.New("video engine not installed")
	}
	cmd := exec.Command(y, "-U")
	hideWindow(cmd)
	out, err := cmd.CombinedOutput()
	s := strings.TrimSpace(string(out))
	lines := strings.Split(s, "\n")
	return strings.TrimSpace(lines[len(lines)-1]), err
}
