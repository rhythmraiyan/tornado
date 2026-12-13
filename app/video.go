package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Paths of bundled tools (next to Tornado.exe in bin\), falling back to PATH.
// On a Mac a self-updated yt-dlp copy kept with the user's data comes first.
func toolPath(name string) string {
	exe := name
	if isWindows {
		exe += ".exe"
	}
	if runtime.GOOS == "darwin" && name == "yt-dlp" && exists(ownedYtdlp()) {
		return ownedYtdlp()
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

// TORNADO|done|total|estimate|speed|file being written|title (the title may contain "|")
var progRe = regexp.MustCompile(`^TORNADO\|([^|]*)\|([^|]*)\|([^|]*)\|([^|]*)\|([^|]*)\|(.*)$`)

// videoProgress adds up yt-dlp's progress over the files it writes one after another
// (video, then audio). A new file is recognised by its name. yt-dlp's count may step
// back a little while fetching several pieces at once; that is not a new file, and
// taking it for one used to add the video's size again and again ("100 MB of 400 MB").
type videoProgress struct {
	file        string
	base        int64 // bytes of the files finished before this one
	done, total int64 // this file
}

func (p *videoProgress) update(file string, done, total int64) (all, size int64) {
	if file != "" && p.file != "" && file != p.file {
		p.base += max(p.done, p.total)
		p.done, p.total = 0, 0
	}
	if file != "" {
		p.file = file
	}
	p.done = max(p.done, done) // never backwards
	if total > 0 {
		p.total = total
	}
	size = 0
	if p.total > 0 {
		size = p.base + max(p.total, p.done)
	}
	return p.base + p.done, size
}

// videoError is a failed video download, with what kind of failure it was.
type videoError struct {
	msg     string
	network bool // the connection failed: worth trying again by itself later
	engine  bool // the video engine couldn't read the site: usually fixed by updating it
}

func (e *videoError) Error() string { return e.msg }

// runVideo downloads with yt-dlp. Video sites change their pages often, and an outdated
// yt-dlp then fails with "Unable to extract …". When that happens Tornado updates yt-dlp
// and tries once more, so the user never has to know what yt-dlp is.
func (it *Item) runVideo(ctx context.Context) error {
	it.lock()
	target, page := it.URL, it.PageURL
	it.unlock()
	err := it.runVideoFrom(ctx, target)
	var ve *videoError
	if err == nil || ctx.Err() != nil || errors.As(err, &ve) && ve.network {
		return err // a network failure is retried later from the same address
	}
	// The browser button sends the stream a page played (on sites yt-dlp doesn't know).
	// Such addresses often carry a token that expires, and some need the page's
	// player to work. The page itself is the fallback: yt-dlp reads a fresh stream from it.
	if page == "" || page == target || !LooksLikeURL(page) {
		return err
	}
	logf("%s the stream failed (%v); trying the page it came from", it.logTag(), err)
	it.lock()
	it.Error = ""
	it.Status = "Connecting"
	it.unlock()
	if err2 := it.runVideoFrom(ctx, page); err2 == nil || ctx.Err() != nil {
		return err2
	}
	it.lock()
	it.Error = ve.msgOr(err) // the stream's error says more than the page's
	it.unlock()
	return err
}

func (e *videoError) msgOr(err error) string {
	if e != nil {
		return e.msg
	}
	return FriendlyError(err)
}

// runVideoFrom downloads from one address, updating the video engine once if it is
// too old for the site.
func (it *Item) runVideoFrom(ctx context.Context, target string) error {
	err := it.runVideoOnce(ctx, target)
	var ve *videoError
	if err == nil || ctx.Err() != nil || !errors.As(err, &ve) || !ve.engine {
		return err
	}
	it.lock()
	it.Status = "Connecting"
	it.note = "Updating the video engine…"
	it.speed = 0
	it.unlock()
	ok := repairVideoEngine(ctx, it.logTag())
	it.lock()
	it.note = ""
	if ok {
		it.Error = ""
	}
	it.unlock()
	if !ok {
		return err
	}
	logf("%s retrying with the updated video engine", it.logTag())
	return it.runVideoOnce(ctx, target)
}

var (
	repairMu   sync.Mutex
	lastRepair time.Time
)

// repairVideoEngine updates yt-dlp, at most once in 15 minutes however many videos ask.
// It reports whether trying again is worthwhile.
func repairVideoEngine(ctx context.Context, tag string) bool {
	repairMu.Lock()
	defer repairMu.Unlock()
	if ctx.Err() != nil {
		return false
	}
	if !lastRepair.IsZero() && time.Since(lastRepair) < 15*time.Minute {
		return true // another download just updated it
	}
	lastRepair = time.Now()
	out, err := updateVideoEngine(ctx)
	logf("%s video engine update: %s (err=%v)", tag, out, err)
	return err == nil
}

func (it *Item) runVideoOnce(ctx context.Context, target string) error {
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
	it.Status = "Connecting"
	it.unlock()
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return err
	}
	settings := currentSettings()
	args := []string{"--ignore-config", "--newline", "--no-colors", "--no-playlist", "--progress",
		"--windows-filenames", "--no-mtime", "--continue",
		// ride out flaky connections instead of failing (the defaults give up quickly on
		// a stalled socket and retry without waiting)
		"--socket-timeout", "30", "--extractor-retries", "3",
		"--retry-sleep", "http:exp=1:30", "--retry-sleep", "fragment:exp=1:30",
		"-N", strconv.Itoa(max(1, conns)),
		"-o", filepath.Join(folder, "%(title).150B [%(id)s].%(ext)s"),
		"--progress-template", "download:TORNADO|%(progress.downloaded_bytes)s|%(progress.total_bytes)s|%(progress.total_bytes_estimate)s|%(progress.speed)s|%(progress.filename)s|%(info.title)s",
		// --print makes yt-dlp quiet, so its "[Merger]" lines never came: ask for these instead
		"--progress-template", "postprocess:TORNADOPP|%(progress.postprocessor)s|%(progress.status)s",
		"--print", "after_move:TORNADOFILE|%(filepath)s",
	}
	if ffmpeg != "" {
		args = append(args, "--ffmpeg-location", ffmpeg)
	}
	args = append(args, videoFormat(q, ffmpeg != "", settings.CompatibleVideo)...)
	wantSubs := settings.Subtitles != "" && q != "audio"
	if wantSubs {
		args = append(args, subtitleArgs(settings.Subtitles, ffmpeg != "")...)
	}
	if ua := headers["User-Agent"]; ua != "" {
		args = append(args, "--user-agent", ua)
	}
	if ref := headers["Referer"]; ref != "" {
		args = append(args, "--referer", ref)
		// a web player fetches a stream with Origin set, and some CDNs insist on it
		if IsStreamURL(target) {
			if o := originOf(ref); o != "" && o != originOf(target) {
				args = append(args, "--add-header", "Origin:"+o)
			}
		}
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
	if jar := headers[cookieJarHeader]; jar != "" {
		cookieFile = writeCookieJar(jar)
		if cookieFile != "" {
			args = append(args, "--cookies", cookieFile)
			defer os.Remove(cookieFile)
		}
	}
	if cookieFile != "" {
		// the browser's own cookies, exact domains and all
	} else if headers["Cookie"] == "" && settings.CookiesFromBrowser != "" {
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
	var prog videoProgress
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
			all, size := prog.update(strings.TrimSpace(m[5]), done, total)
			it.lock()
			it.Status = "Downloading"
			it.DoneBytes = all
			if size > 0 {
				it.Size = size
			}
			it.speed = sp
			it.activeConns = max(1, conns)
			if t := strings.TrimSpace(m[6]); t != "" && t != "NA" && it.Filename == "" {
				it.Filename = SafeFilename(t)
			}
			it.unlock()
		} else if strings.HasPrefix(line, "TORNADOFILE|") {
			p := strings.TrimPrefix(line, "TORNADOFILE|")
			it.lock()
			it.Path = p
			it.Filename = filepath.Base(p)
			it.unlock()
		} else if strings.HasPrefix(line, "TORNADOPP|") || strings.HasPrefix(line, "[Merger]") || strings.HasPrefix(line, "[ExtractAudio]") || strings.HasPrefix(line, "[VideoConvertor]") || strings.HasPrefix(line, "[FixupM3u8]") {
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
	if err != nil && wantSubs && videoSaved(it) {
		// the video is there; only its subtitles failed (YouTube often refuses them)
		logf("%s finished without subtitles: %s", it.logTag(), lastErr)
		err = nil
	}
	if err != nil {
		logf("%s yt-dlp failed (%v); its last messages:\n    %s", it.logTag(), err, strings.Join(tail, "\n    "))
		if lastErr == "" && len(tail) > 0 {
			lastErr = tail[len(tail)-1]
		}
		ve := &videoError{msg: friendlyVideoError(lastErr)}
		switch classifyVideoFailure(lastErr) {
		case "network":
			ve.network = true
		case "engine":
			ve.engine = true
		}
		it.lock()
		it.Error = ve.msg
		it.unlock()
		return ve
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
	case classifyVideoFailure(line) == "network":
		return "Couldn't reach the video site. Check your internet connection. Tornado will try again by itself."
	case classifyVideoFailure(line) == "engine":
		return "The video site changed and the video engine couldn't read it. Tornado tried updating it; try again later."
	case strings.Contains(low, "private video") || strings.Contains(low, "members-only") || ageRe.MatchString(low):
		return "This video needs a signed-in account (" + firstSentence(msg) + "). Use the browser button while signed in."
	case strings.Contains(low, "logged-in") || strings.Contains(low, "login required") ||
		strings.Contains(low, "requires authentication") || strings.Contains(low, "use --cookies"):
		return "This site wants you signed in for this video. Use the browser button while signed in to the site, or set Settings → Video → Use my browser's login."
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

var ageRe = regexp.MustCompile(`\bage[- ]restricted|confirm your age|\bage\b.{0,20}\b(verif|limit|gate)|inappropriate for some users`)

// classifyVideoFailure sorts yt-dlp's error into "network" (the connection failed),
// "engine" (yt-dlp couldn't understand the site: an update usually fixes it) or "".
func classifyVideoFailure(line string) string {
	low := strings.ToLower(line)
	if low == "" {
		return ""
	}
	for _, k := range []string{"unable to extract", "nsig extraction failed", "signature extraction failed",
		"failed to extract any player response", "latest version", "unable to download video data: http error 403", "unable to decrypt", "unable to decode n-parameter",
		"precondition check failed", "player response"} {
		if strings.Contains(low, k) {
			return "engine"
		}
	}
	for _, k := range []string{"timed out", "getaddrinfo", "unable to connect", "connection reset", "connection aborted",
		"connection refused", "temporary failure in name resolution", "name or service not known", "network is unreachable",
		"remote end closed", "incomplete read", "incompleteread", "bytes read", "giving up after", "10054", "10060", "11001",
		"failed to resolve", "ssl: unexpected_eof", "eof occurred in violation", "http error 5", "http error 429"} {
		if strings.Contains(low, k) {
			return "network"
		}
	}
	return ""
}

func originOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	return u.Scheme + "://" + u.Host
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
func UpdateVideoEngine() (string, error) { return updateVideoEngine(context.Background()) }

func updateVideoEngine(ctx context.Context) (string, error) {
	y := toolPath("yt-dlp")
	if y == "" {
		return "", errors.New("video engine not installed")
	}
	if runtime.GOOS == "darwin" && y != ownedYtdlp() {
		// The app bundle is sealed by its code signature, and rewriting a file inside it
		// can stop macOS from opening Tornado: update a copy kept with the user's data.
		if err := copyExecutable(y, ownedYtdlp()); err != nil {
			return "", err
		}
		y = ownedYtdlp()
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, y, "-U")
	if p := proxyURLForTools(); p != "" {
		cmd.Args = append(cmd.Args, "--proxy", p)
	}
	hideWindow(cmd)
	out, err := cmd.CombinedOutput()
	s := strings.TrimSpace(string(out))
	lines := strings.Split(s, "\n")
	return strings.TrimSpace(lines[len(lines)-1]), err
}

func ownedYtdlp() string { return filepath.Join(dataDir(), "bin", "yt-dlp") }

// copyExecutable copies an executable file, replacing dst in one step.
func copyExecutable(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := dst + ".part"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

// subtitleArgs asks yt-dlp for subtitles in one language (its regional variants too,
// and the automatic captions when there are no real ones). With FFmpeg they're built
// into the video file; without it they're saved next to it. --ignore-errors keeps a
// refused subtitle from stopping the video itself.
func subtitleArgs(lang string, ffmpeg bool) []string {
	lang = strings.ToLower(strings.TrimSpace(lang))
	if !regexp.MustCompile(`^[a-z]{2,3}$`).MatchString(lang) {
		lang = "en"
	}
	args := []string{"--write-subs", "--write-auto-subs", "--sub-langs", lang + "," + lang + "-.*,-live_chat", "--ignore-errors"}
	if ffmpeg {
		args = append(args, "--embed-subs")
	} else {
		args = append(args, "--sub-format", "srt/vtt/best")
	}
	return args
}

// videoSaved: yt-dlp reported the finished file and it's on disk.
func videoSaved(it *Item) bool {
	it.lock()
	p := it.Path
	it.unlock()
	if p == "" {
		return false
	}
	fi, err := os.Stat(p)
	return err == nil && fi.Size() > 0
}
