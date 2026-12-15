package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	neturl "net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	chunkSize  = 64 * 1024
	minSplit   = 256 << 10 // never split a part with less than 512 KB left
	maxRetries = 30        // consecutive attempts with no progress (~7 min with backoff)
	idleLimit  = 20 * time.Second

	// connection health: checked every healthEvery by monitor()
	healthEvery      = 2 * time.Second
	stallAllAfter    = 4 // windows with zero bytes from every connection before reconnecting all
	slowAfter        = 2 // windows a connection may run far below its peers before it is replaced
	slowRatio        = 8 // "far below" = slower than median/slowRatio
	stallBytesPerSec = 4 << 10
)

type Segment struct {
	Start int64 `json:"start"`
	End   int64 `json:"end"` // inclusive
	Pos   int64 `json:"pos"` // next byte to write

	// runtime only
	cancel  context.CancelFunc
	owned   bool  // a connection is working on this part
	evicted bool  // set by monitor when it kills a stalled/slow connection on purpose
	lastPos int64 // Pos at the previous health check
	slow    int   // consecutive slow health checks
}

// Item is one download (file, or video/stream via yt-dlp).
type Item struct {
	mu sync.Mutex

	ID           string            `json:"id"`
	Kind         string            `json:"kind"` // file | video
	URL          string            `json:"url"`
	FinalURL     string            `json:"finalUrl,omitempty"`
	PageURL      string            `json:"pageUrl,omitempty"`
	Folder       string            `json:"folder"`
	CategoryBase string            `json:"categoryBase,omitempty"`
	Filename     string            `json:"filename,omitempty"`
	Path         string            `json:"path,omitempty"`
	Size         int64             `json:"size"` // -1 = unknown
	Resumable    bool              `json:"resumable"`
	Connections  int               `json:"connections"`
	Headers      map[string]string `json:"-"`                      // runtime only; persisted via SafeHeaders + Sealed
	SafeHeaders  map[string]string `json:"headers,omitempty"`      // non-secret headers (Referer, User-Agent)
	Sealed       string            `json:"sealed,omitempty"`       // Cookie/Authorization, encrypted with DPAPI
	SpeedLimitKB int               `json:"speedLimitKB,omitempty"` // per-download limit, 0 = none
	ScanResult   string            `json:"scan,omitempty"`
	Segments     []*Segment        `json:"segments,omitempty"`
	Status       string            `json:"status"`
	Error        string            `json:"error,omitempty"`
	Added        int64             `json:"added"`
	Finished     int64             `json:"finished,omitempty"`
	Quality      string            `json:"quality,omitempty"`
	DoneBytes    int64             `json:"doneBytes,omitempty"` // single stream / video
	SHA256       string            `json:"sha256,omitempty"`
	ETag         string            `json:"etag,omitempty"`         // the file's version, as the server named it
	LastModified string            `json:"lastModified,omitempty"` // when the server says the file last changed
	FromBrowser  bool              `json:"fromBrowser,omitempty"`
	Overwrite    bool              `json:"overwrite,omitempty"` // replace a file of the same name instead of numbering
	ShowWindow   bool              `json:"-"`
	itemLim      *rateLimiter

	speed        float64
	activeConns  int
	note         string // live status shown instead of speed, e.g. "Reconnecting…"
	retryAt      time.Time
	autoRetries  int // automatic restarts after network failures (reset on progress)
	startBytes   int64
	running      bool
	cancel       context.CancelFunc
	done         chan struct{}
	stopped      bool
	awaitRefresh bool
	relinked     bool             // already fetched a fresh address after this one expired
	triedSaved   bool             // the saved site login has been tried
	firstResp    *http.Response   // the probe's open answer, read by the first part
	noIfRange    bool             // the server's validators proved unreliable: don't send If-Range
	wwwAuth      string           // last login challenge from the server
	digest       *digestChallenge // set once the server asked for Digest login
	mgr          *Manager
}

// loginHost is the server that asks for the login: where the link finally led.
func (it *Item) loginHost() string {
	it.lock()
	defer it.unlock()
	return it.loginHostLocked()
}

func (it *Item) loginHostLocked() string {
	raw := it.FinalURL
	if raw == "" {
		raw = it.URL
	}
	u, err := neturl.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

// useSavedLoginLocked puts the saved login for the server on the download, once: when
// the server refuses it too, the user is asked (and may save a new one).
func (it *Item) useSavedLoginLocked() bool {
	if it.triedSaved {
		return false
	}
	tok := savedLoginFor(it.loginHostLocked())
	if tok == "" {
		return false
	}
	if it.Headers == nil {
		it.Headers = map[string]string{}
	}
	if it.Headers[loginHeader] == tok {
		return false // that's the one just refused
	}
	it.triedSaved = true
	delete(it.Headers, "Authorization")
	it.Headers[loginHeader] = tok
	it.digest = nil
	return true
}

func (it *Item) lock()   { it.mu.Lock() }
func (it *Item) unlock() { it.mu.Unlock() }

func (it *Item) DisplayName() string {
	if it.Filename != "" {
		return it.Filename
	}
	if it.Kind == "video" {
		return "Video from " + strings.TrimPrefix(hostOf(it.URL), "www.")
	}
	return NameFromURL(it.URL)
}

func hostOf(raw string) string {
	if i := strings.Index(raw, "://"); i >= 0 {
		raw = raw[i+3:]
	}
	if i := strings.IndexAny(raw, "/?#"); i >= 0 {
		raw = raw[:i]
	}
	return raw
}

// Downloaded returns bytes on disk. Caller must hold the lock.
func (it *Item) downloadedLocked() int64 {
	if it.Status == "Completed" && it.Size > 0 {
		return it.Size
	}
	if it.Kind == "file" && it.Resumable && len(it.Segments) > 0 {
		var n int64
		for _, s := range it.Segments {
			p := s.Pos
			if p > s.End+1 {
				p = s.End + 1
			}
			if p > s.Start {
				n += p - s.Start
			}
		}
		return n
	}
	return it.DoneBytes
}

func (it *Item) IsRunning() bool {
	it.lock()
	defer it.unlock()
	return it.running
}

// ------------------------------------------------------------------ control

func (it *Item) Start() {
	it.lock()
	if it.running || it.Status == "Completed" {
		it.unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	it.cancel = cancel
	it.running = true
	it.stopped = false
	it.done = make(chan struct{})
	it.Error = ""
	it.Status = "Connecting"
	it.retryAt = time.Time{}
	it.startBytes = it.downloadedLocked()
	logf("%s start %s: %s size=%d done=%d resumable=%v parts=%d conns=%d", it.logTagLocked(), it.Kind, safeURL(it.URL),
		it.Size, it.startBytes, it.Resumable, len(it.Segments), it.Connections)
	done := it.done
	it.unlock()
	go func() {
		defer close(done)
		defer func() {
			if r := recover(); r != nil {
				it.lock()
				it.Status, it.Error = "Error", fmt.Sprint("internal error: ", r)
				it.unlock()
			}
			it.lock()
			it.running = false
			it.speed = 0
			it.activeConns = 0
			it.unlock()
			if it.mgr != nil {
				it.mgr.onItemStopped(it)
			}
		}()
		var err error
		if it.Kind == "video" {
			err = it.runVideo(ctx)
		} else {
			err = it.runFile(ctx)
		}
		if err == nil && ctx.Err() == nil {
			it.markDownloaded()
			err = it.scanIfEnabled()
		}
		it.lock()
		defer it.unlock()
		switch {
		case it.stopped:
			logf("%s paused at %d of %d bytes", it.logTagLocked(), it.downloadedLocked(), it.Size)
		case err != nil:
			logf("%s stopped with error: %v (done %d of %d, resumable=%v)", it.logTagLocked(), err, it.downloadedLocked(), it.Size, it.Resumable)
		default:
			logf("%s finished: %d bytes", it.logTagLocked(), it.downloadedLocked())
		}
		switch {
		case it.stopped:
			if it.Status != "Completed" {
				it.Status = "Paused"
			}
		case err != nil && isAuthError(err) && it.useSavedLoginLocked():
			// a login saved for this server: try it before asking
			logf("%s the server asked for a login; using the one saved for %s", it.logTagLocked(), it.loginHostLocked())
			it.Status = "Queued"
			it.Error = ""
		case err != nil && isAuthError(err):
			it.Status = "NeedsLogin"
			it.Error = "This server needs a username and password."
		case err != nil:
			it.Status = "Error"
			if it.Error == "" {
				it.Error = FriendlyError(err)
			}
			if it.downloadedLocked() > it.startBytes {
				it.autoRetries = 0 // it was making progress: give it a fresh budget
				it.relinked = false
			}
			// a signed address that expired mid-download: get a fresh one from the original
			// link and carry on (once per expiry; a second 403 in a row is a real refusal)
			var he *HTTPStatusError
			if errors.As(err, &he) && (he.Code == 403 || he.Code == 410) && it.Resumable &&
				it.FinalURL != "" && it.FinalURL != it.URL && !it.relinked {
				it.relinked = true
				it.retryAt = time.Now().Add(time.Second)
				logf("%s the download address expired; fetching a fresh one from the original link", it.logTagLocked())
			}
			// Network trouble is usually temporary (Wi-Fi drop, VPN switch, server hiccup).
			// IDM gives up and waits for you; Tornado keeps the download and tries again by itself.
			// (a video carries on where it stopped too: yt-dlp keeps its .part files)
			if isNetworkError(err) && (it.Resumable || it.Kind == "video") && it.autoRetries < maxAutoRetries {
				it.autoRetries++
				it.retryAt = time.Now().Add(autoRetryDelay(it.autoRetries))
			}
		default:
			it.Status = "Completed"
			it.Finished = time.Now().Unix()
			it.Error = ""
			// secrets are only needed while downloading
			delete(it.Headers, "Cookie")
			delete(it.Headers, "Authorization")
			delete(it.Headers, loginHeader)
			delete(it.Headers, cookieJarHeader)
			it.digest = nil
		}
	}()
}

func (it *Item) Pause() {
	it.lock()
	if it.running {
		it.stopped = true
		if it.cancel != nil {
			it.cancel()
		}
	} else if it.Status == "Queued" || it.Status == "Error" {
		it.Status = "Paused"
	}
	it.unlock()
}

func (it *Item) Wait(d time.Duration) {
	it.lock()
	ch := it.done
	it.unlock()
	if ch == nil {
		return
	}
	select {
	case <-ch:
	case <-time.After(d):
	}
}

func (it *Item) Reset() {
	it.Pause()
	it.Wait(10 * time.Second)
	it.lock()
	defer it.unlock()
	if it.Path != "" {
		_ = os.Remove(it.Path + PartExt)
	}
	it.Segments = nil
	it.DoneBytes = 0
	it.Size = -1
	it.Resumable = false
	it.FinalURL = ""
	it.Status = "Queued"
	it.Error = ""
}

// ------------------------------------------------------------------ HTTP

func (it *Item) request(ctx context.Context, url string, start, end int64) (*http.Response, error) {
	resp, err := it.requestOnce(ctx, url, start, end)
	var he *HTTPStatusError
	if errors.As(err, &he) && he.Code == 401 && isDigest(he.Auth) {
		// the server wants Digest login: answer the new challenge once (a stale nonce
		// is renewed this way too); the same nonce refused twice means a wrong password
		it.lock()
		_, _, haveLogin := loginFromHeaders(it.Headers)
		c := parseDigest(he.Auth)
		retry := haveLogin && c != nil && (it.digest == nil || it.digest.nonce != c.nonce)
		if retry {
			it.digest = c
		}
		it.unlock()
		if retry {
			return it.requestOnce(ctx, url, start, end)
		}
	}
	return resp, err
}

func (it *Item) requestOnce(ctx context.Context, url string, start, end int64) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", UserAgent)
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Accept-Encoding", "identity")
	it.lock()
	for k, v := range it.Headers {
		if v != "" && !isInternalHeader(k) {
			req.Header.Set(k, v)
		}
	}
	if user, pass, ok := loginFromHeaders(it.Headers); ok {
		if it.digest == nil && isDigest(it.wwwAuth) {
			it.digest = parseDigest(it.wwwAuth)
		}
		if it.digest != nil {
			req.Header.Set("Authorization", it.digest.authorization(user, pass, "GET", req.URL.RequestURI()))
		} else {
			// never send the password in plain Basic form to a server that asked for Digest
			req.SetBasicAuth(user, pass)
		}
	}
	it.unlock()
	if start >= 0 {
		if end >= 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
		} else {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", start))
		}
		// "only if it is still the same file": a server whose file was replaced answers
		// with the whole new file (200) instead of a piece of it, so pieces of two
		// different files can never be stitched together into a corrupt download
		if v := it.ifRangeValue(); v != "" && ctx.Value(probing{}) == nil {
			req.Header.Set("If-Range", v)
		}
	}
	resp, err := httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		he := &HTTPStatusError{Code: resp.StatusCode, Auth: resp.Header.Get("WWW-Authenticate")}
		if resp.StatusCode == 401 {
			for _, a := range resp.Header.Values("WWW-Authenticate") {
				if isDigest(a) { // prefer Digest when the server offers both
					he.Auth = a
				}
			}
			it.lock()
			it.wwwAuth = he.Auth
			it.unlock()
		}
		he.RetryAfter = parseRetryAfter(resp.Header.Get("Retry-After"))
		resp.Body.Close()
		return nil, he
	}
	return resp, nil
}

// probing marks requests that look at a file rather than download a piece of it.
type probing struct{}

// ifRangeValue is the validator to send in If-Range: a strong ETag, else Last-Modified.
func (it *Item) ifRangeValue() string {
	it.lock()
	defer it.unlock()
	if it.noIfRange {
		return ""
	}
	if it.ETag != "" && !strings.HasPrefix(it.ETag, "W/") {
		return it.ETag
	}
	return it.LastModified
}

// errFileChanged: the file on the server is no longer the one being downloaded.
var errFileChanged = errors.New("the file on the server changed")

// rangeRefused decides what a 200 in answer to a range request means. With If-Range
// sent it usually means the file changed; but some server farms give each machine its
// own ETag for the same file, so the answer is checked against the size and date first.
func (it *Item) rangeRefused(resp *http.Response) error {
	it.lock()
	defer it.unlock()
	if resp.Request == nil || resp.Request.Header.Get("If-Range") == "" {
		return errors.New("server ignored range request")
	}
	newLM, newTag := resp.Header.Get("Last-Modified"), resp.Header.Get("ETag")
	changed := resp.ContentLength > 0 && it.Size > 0 && resp.ContentLength != it.Size
	switch {
	case changed:
	case it.LastModified != "" && newLM != "":
		changed = !sameTime(newLM, it.LastModified)
	case it.ETag != "" && newTag != "":
		changed = newTag != it.ETag
	}
	if changed {
		logf("%s the file on the server changed (size %d→%d, ETag %q→%q, Last-Modified %q→%q)", it.logTagLocked(),
			it.Size, resp.ContentLength, it.ETag, newTag, it.LastModified, newLM)
		return &fatalErr{errFileChanged}
	}
	// same size and date: the validator itself is unreliable here; carry on without it
	logf("%s server refused If-Range for an unchanged file (ETag %q→%q); not using it again", it.logTagLocked(), it.ETag, newTag)
	it.noIfRange = true
	return errors.New("server ignored range request")
}

func sameTime(a, b string) bool {
	ta, e1 := http.ParseTime(a)
	tb, e2 := http.ParseTime(b)
	if e1 != nil || e2 != nil {
		return a == b
	}
	return ta.Equal(tb)
}

// parseRetryAfter reads Retry-After as seconds or as an HTTP date. 0 = absent or invalid.
func parseRetryAfter(v string) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil {
		if secs < 0 {
			return 0
		}
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

var contentRangeTotal = regexp.MustCompile(`/(\d+)\s*$`)

type probeResult struct {
	finalURL  string
	size      int64
	resumable bool
	filename  string
	ctype     string
	etag      string
	modified  string
	body      *http.Response // the answer, still open (probeOpen only)
}

func (it *Item) probe(ctx context.Context, url string) (*probeResult, error) {
	r, err := it.probeOpen(ctx, url)
	if r != nil && r.body != nil {
		r.body.Body.Close()
		r.body = nil
	}
	return r, err
}

// probeOpen looks at a file and keeps the connection open: its answer is already the
// file from byte 0, so the download carries on reading it instead of opening another
// connection. That saves a connection set-up and a request (two round trips, more with
// TLS), which is most of the wait before a download starts. The caller closes r.body.
func (it *Item) probeOpen(ctx context.Context, url string) (*probeResult, error) {
	ctx = context.WithValue(ctx, probing{}, true)
	resp, err := it.request(ctx, url, 0, -1)
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if !keep {
			resp.Body.Close()
		}
	}()
	r := &probeResult{finalURL: resp.Request.URL.String(), size: -1, ctype: resp.Header.Get("Content-Type"),
		etag: resp.Header.Get("ETag"), modified: resp.Header.Get("Last-Modified")}
	defer func() {
		logf("%s probe: HTTP %d, %s, length=%d, Accept-Ranges=%q, Content-Range=%q → size=%d resumable=%v",
			it.logTag(), resp.StatusCode, trunc(r.ctype, 60), resp.ContentLength, resp.Header.Get("Accept-Ranges"),
			resp.Header.Get("Content-Range"), r.size, r.resumable)
	}()
	if resp.StatusCode == 206 {
		if m := contentRangeTotal.FindStringSubmatch(resp.Header.Get("Content-Range")); m != nil {
			r.size, _ = strconv.ParseInt(m[1], 10, 64)
			r.resumable = r.size > 0
		}
	}
	if r.size < 0 && resp.ContentLength > 0 {
		r.size = resp.ContentLength
	}
	r.filename = FilenameFromResponse(resp, url)
	// Servers may answer "bytes=0-" with a plain 200 even when they support ranges
	// (RFC 9110 allows it; several CDNs and file hosts do). Before settling for one
	// connection and no resume, ask for the last byte: a 206 means ranges work.
	if !r.resumable && resp.StatusCode == 200 && r.size > 1 && !strings.EqualFold(resp.Header.Get("Accept-Ranges"), "none") {
		if c, err := it.request(ctx, r.finalURL, r.size-1, r.size-1); err == nil {
			if c.StatusCode == 206 {
				if m := contentRangeTotal.FindStringSubmatch(c.Header.Get("Content-Range")); m != nil {
					total, _ := strconv.ParseInt(m[1], 10, 64)
					r.resumable = total == r.size
				}
			}
			c.Body.Close()
		}
	}
	if resp.StatusCode == 200 || strings.HasPrefix(strings.TrimSpace(resp.Header.Get("Content-Range")), "bytes 0-") {
		keep = true
		r.body = resp
	}
	return r, nil
}

// takeFirstResp hands the probe's open answer to the connection that starts at byte 0.
func (it *Item) takeFirstResp(start int64) *http.Response {
	it.lock()
	defer it.unlock()
	if start != 0 || it.firstResp == nil {
		return nil
	}
	r := it.firstResp
	it.firstResp = nil
	return r
}

func (it *Item) dropFirstResp() {
	it.lock()
	r := it.firstResp
	it.firstResp = nil
	it.unlock()
	if r != nil {
		r.Body.Close()
	}
}

// ------------------------------------------------------------------ file download

func (it *Item) runFile(ctx context.Context) error {
	it.lock()
	needProbe := len(it.Segments) == 0 || it.Path == ""
	url := it.URL
	it.unlock()

	if needProbe {
		p, err := it.probeWithRetry(ctx, it.resolveShareLink(ctx, url))
		if err != nil {
			return err
		}
		it.lock()
		it.firstResp = p.body
		it.unlock()
		defer it.dropFirstResp()
		// a web page instead of a file usually means the link needs the browser
		it.lock()
		it.FinalURL, it.Size, it.Resumable = p.finalURL, p.size, p.resumable
		it.ETag, it.LastModified, it.noIfRange = p.etag, p.modified, false
		if it.Filename == "" {
			it.Filename = p.filename
		}
		if it.Path == "" {
			if it.CategoryBase != "" {
				it.Folder = filepath.Join(it.CategoryBase, CategoryFor(it.Filename))
			}
			if err := os.MkdirAll(it.Folder, 0o755); err != nil {
				it.unlock()
				return err
			}
			it.Path = filepath.Join(it.Folder, SafeFilename(it.Filename))
			// replacing is allowed only for a finished file, never for another download's part
			if !it.Overwrite || exists(it.Path+PartExt) {
				it.Path = UniquePath(it.Path)
			}
			it.Filename = filepath.Base(it.Path)
		}
		it.unlock()
	}
	if !needProbe {
		if err := it.refreshAddress(ctx, url); err != nil {
			return err
		}
	}
	it.lock()
	_ = os.MkdirAll(filepath.Dir(it.Path), 0o755)
	part := it.Path + PartExt
	resumable, size := it.Resumable, it.Size
	it.unlock()

	var err error
	if resumable && size > 0 {
		err = it.runSegmented(ctx, part)
	} else {
		// no resume support: retry from the start a few times, like IDM does
		for attempt := 0; attempt < 6; attempt++ {
			err = it.runSingle(ctx, part)
			if err == nil || ctx.Err() != nil {
				break
			}
			var he *HTTPStatusError
			if errors.As(err, &he) && he.Code < 500 && he.Code != 429 {
				break
			}
			it.lock()
			it.Status = "Connecting"
			it.Error = ""
			it.unlock()
			select {
			case <-ctx.Done():
			case <-time.After(time.Duration(2+attempt*2) * time.Second):
			}
		}
	}
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return nil // paused
	}
	it.lock()
	final := it.Path
	if exists(final) && it.Overwrite {
		_ = os.Remove(final) // if the old file is open in another program, keep both instead
	}
	if exists(final) {
		final = UniquePath(final)
		it.Path, it.Filename = final, filepath.Base(final)
	}
	it.unlock()
	if err := os.Rename(part, final); err != nil {
		return err
	}
	return nil
}

// refreshAddress gets a fresh download address before resuming. Many links (Google Drive,
// file hosts, CDNs) redirect to a signed address that expires within minutes or hours;
// resuming with that saved address failed with 403 even though the original link still
// worked. The original link is asked again and its new address used, provided it still
// leads to the same file (same size). If it can't be reached, the saved address is kept.
func (it *Item) refreshAddress(ctx context.Context, original string) error {
	it.lock()
	final, size := it.FinalURL, it.Size
	it.unlock()
	if final == "" || final == original {
		return nil // no redirect: the address is the link itself
	}
	p, err := it.probe(ctx, it.resolveShareLink(ctx, original))
	if err != nil {
		logf("%s couldn't refresh the address (%v); trying the saved one", it.logTag(), err)
		return nil
	}
	if size > 0 && p.size > 0 && p.size != size {
		logf("%s the link now leads to a different file (%d bytes, was %d)", it.logTag(), p.size, size)
		return errSizeChanged
	}
	it.lock()
	lm := it.LastModified
	it.unlock()
	if lm != "" && p.modified != "" && !sameTime(lm, p.modified) {
		logf("%s the file behind the link changed (Last-Modified %q, was %q)", it.logTag(), p.modified, lm)
		return errFileChanged
	}
	it.lock()
	it.FinalURL = p.finalURL
	it.unlock()
	return nil
}

func (it *Item) allDoneLocked() bool {
	if len(it.Segments) == 0 {
		return false
	}
	for _, s := range it.Segments {
		if s.Pos <= s.End {
			return false
		}
	}
	return true
}

func (it *Item) runSegmented(ctx context.Context, part string) error {
	it.lock()
	fresh := len(it.Segments) == 0 || !exists(part)
	size := it.Size
	conns := it.Connections
	if conns < 1 {
		conns = 1
	}
	it.unlock()
	if fresh {
		if err := preparePartFile(part, size); err != nil {
			return err
		}
		n := int64(conns)
		if max := size / minSplit; max < n {
			n = max
		}
		if n < 1 {
			n = 1
		}
		step := size / n
		segs := make([]*Segment, 0, n)
		for i := int64(0); i < n; i++ {
			a := i * step
			b := (i+1)*step - 1
			if i == n-1 {
				b = size - 1
			}
			segs = append(segs, &Segment{Start: a, End: b, Pos: a})
		}
		it.lock()
		it.Segments = segs
		it.unlock()
	}
	f, err := os.OpenFile(part, os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()

	it.lock()
	it.Status = "Downloading"
	url := it.FinalURL
	if url == "" {
		url = it.URL
	}
	var pending []*Segment
	for _, s := range it.Segments {
		if s.Pos <= s.End {
			pending = append(pending, s)
		}
	}
	it.unlock()

	var wg sync.WaitGroup
	var firstErr error
	var errMu sync.Mutex
	failures := 0
	release := func(seg *Segment) {
		if seg != nil {
			it.lock()
			seg.owned = false
			it.unlock()
		}
	}
	start := func(seg *Segment) {
		it.lock()
		seg.owned = true
		it.unlock()
		wg.Add(1)
		go func() {
			defer wg.Done()
			// a part this connection gives up on goes back to the pool for the others
			defer func() { release(seg) }()
			for seg != nil && ctx.Err() == nil {
				if err := it.fetchSegment(ctx, url, f, seg); err != nil {
					if ctx.Err() == nil {
						errMu.Lock()
						failures++
						if firstErr == nil {
							firstErr = err
						}
						errMu.Unlock()
					}
					return
				}
				if ctx.Err() != nil {
					return
				}
				release(seg)
				seg = it.steal()
			}
		}()
	}
	launched := 0
	for _, s := range pending {
		if launched >= conns {
			break
		}
		start(s)
		launched++
	}
	for ; launched < conns; launched++ {
		s := it.steal()
		if s == nil {
			break
		}
		start(s)
	}
	it.monitor(ctx, &wg)
	if ctx.Err() != nil {
		return nil
	}
	it.lock()
	done := it.allDoneLocked()
	it.unlock()
	if !done {
		if firstErr == nil {
			firstErr = errors.New("download stopped before completion")
		}
		return firstErr
	}
	_ = f.Sync()
	return nil
}

// steal finds work for an idle connection. A part no connection is working on (left over
// from a pause with more connections, or given up by a failed one) is taken whole;
// otherwise the largest part in progress is split in half and the new half returned.
func (it *Item) steal() *Segment {
	it.lock()
	defer it.unlock()
	var orphan *Segment
	for _, s := range it.Segments {
		if !s.owned && s.Pos <= s.End && (orphan == nil || s.Pos < orphan.Pos) {
			orphan = s
		}
	}
	if orphan != nil {
		orphan.owned = true
		return orphan
	}
	var best *Segment
	var bestRem int64
	for _, s := range it.Segments {
		if rem := s.End - s.Pos + 1; rem > bestRem {
			best, bestRem = s, rem
		}
	}
	if best == nil || bestRem < 2*minSplit {
		return nil
	}
	mid := best.Pos + bestRem/2
	ns := &Segment{Start: mid, End: best.End, Pos: mid, owned: true}
	best.End = mid - 1
	it.Segments = append(it.Segments, ns)
	return ns
}

func (it *Item) fetchSegment(ctx context.Context, url string, f *os.File, seg *Segment) error {
	retries := 0
	buf := make([]byte, chunkSize)
	for ctx.Err() == nil {
		it.lock()
		start, end := seg.Pos, seg.End
		it.unlock()
		if start > end {
			return nil
		}
		err := func() error {
			rctx, rcancel := context.WithCancel(ctx)
			defer rcancel()
			it.lock()
			seg.cancel, seg.evicted, seg.slow = rcancel, false, 0
			seg.lastPos = seg.Pos
			it.unlock()
			defer func() { it.lock(); seg.cancel = nil; it.unlock() }()
			resp := it.takeFirstResp(start)
			if resp != nil {
				// already open from the probe: stop reading it the way a fresh one is stopped
				stop := context.AfterFunc(rctx, func() { resp.Body.Close() })
				defer stop()
			} else {
				var err error
				if resp, err = it.request(rctx, url, start, end); err != nil {
					return err
				}
			}
			defer resp.Body.Close()
			if resp.StatusCode != 206 && resp.StatusCode != 200 || resp.StatusCode == 200 && resp.Request.Header.Get("Range") != "bytes=0-" {
				logf("%s part %d-%d: server answered HTTP %d instead of 206 to a range request", it.logTag(), start, end, resp.StatusCode)
				return it.rangeRefused(resp)
			}
			watchdog := time.AfterFunc(idleLimit, rcancel)
			defer watchdog.Stop()
			for {
				n, rerr := resp.Body.Read(buf)
				if n > 0 {
					watchdog.Reset(idleLimit)
					it.lock()
					remaining := seg.End - seg.Pos + 1
					if remaining <= 0 {
						it.unlock()
						return nil
					}
					if int64(n) > remaining {
						n = int(remaining)
					}
					wpos := seg.Pos
					it.unlock()
					// Write first, then record progress: the saved position must never get ahead
					// of the bytes on disk, or a resume after a crash leaves a hole of zeros.
					// (Only this connection moves seg.Pos; a split always lands past this write.)
					if _, werr := f.WriteAt(buf[:n], wpos); werr != nil {
						return &fatalErr{werr}
					}
					it.lock()
					seg.Pos = wpos + int64(n)
					it.unlock()
					retries = 0
					limiter.Take(ctx, n)
					it.itemLimiter().Take(ctx, n)
				}
				if rerr == io.EOF {
					return nil
				}
				if rerr != nil {
					return rerr
				}
			}
		}()
		if err == nil {
			continue // loop re-checks remaining bytes (server may close early)
		}
		var fe *fatalErr
		if errors.As(err, &fe) {
			return fe.err
		}
		var he *HTTPStatusError
		if errors.As(err, &he) && (he.Code == 403 || he.Code == 404 || he.Code == 410 || he.Code == 401) {
			logf("%s part %d-%d: %v, giving up on this part", it.logTag(), start, end, err)
			return err
		}
		if ctx.Err() != nil {
			return nil
		}
		it.lock()
		evicted := seg.evicted
		seg.evicted = false
		it.unlock()
		if evicted && retries == 0 {
			continue // we cut a slow connection on purpose: open a fresh one right away
		}
		retries++
		if retries <= 3 || retries%10 == 0 || retries > maxRetries {
			logf("%s part %d-%d: %v (attempt %d)", it.logTag(), start, end, err, retries)
		}
		if retries > maxRetries {
			return err
		}
		// quick first reconnects (IDM waits a fixed 5 s; dropped connections usually come back at once)
		wait := []time.Duration{0, 500 * time.Millisecond, time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second}[min(retries-1, 5)]
		if retries > 6 {
			wait = 15 * time.Second
		}
		if he != nil && (he.Code == 429 || he.Code == 503) {
			// the server asked us to slow down: honour Retry-After
			wait = backoffFor(he, retries)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
	}
	return nil
}

type fatalErr struct{ err error }

func (e *fatalErr) Error() string { return e.err.Error() }

func (it *Item) runSingle(ctx context.Context, part string) error {
	it.lock()
	it.Status = "Downloading"
	it.Segments = nil
	it.DoneBytes = 0
	url := it.FinalURL
	if url == "" {
		url = it.URL
	}
	size := it.Size
	it.unlock()
	var wg sync.WaitGroup
	var runErr error
	wg.Add(1)
	go func() {
		defer wg.Done()
		rctx, rcancel := context.WithCancel(ctx)
		defer rcancel()
		resp := it.takeFirstResp(0)
		if resp != nil && resp.StatusCode == 200 {
			stop := context.AfterFunc(rctx, func() { resp.Body.Close() })
			defer stop()
		} else {
			if resp != nil {
				resp.Body.Close() // a piece, not the whole file: ask for all of it
			}
			var err error
			if resp, err = it.request(rctx, url, -1, -1); err != nil {
				runErr = err
				return
			}
		}
		defer resp.Body.Close()
		if err := checkRoom(filepath.Dir(part), max(size, resp.ContentLength)); err != nil {
			runErr = err
			return
		}
		f, err := os.Create(part)
		if err != nil {
			runErr = err
			return
		}
		defer f.Close()
		watchdog := time.AfterFunc(idleLimit, rcancel)
		defer watchdog.Stop()
		buf := make([]byte, chunkSize)
		for {
			n, rerr := resp.Body.Read(buf)
			if n > 0 {
				watchdog.Reset(idleLimit)
				if _, werr := f.Write(buf[:n]); werr != nil {
					runErr = werr
					return
				}
				it.lock()
				it.DoneBytes += int64(n)
				it.unlock()
				limiter.Take(ctx, n)
				it.itemLimiter().Take(ctx, n)
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				if ctx.Err() == nil {
					runErr = rerr
				}
				return
			}
		}
		it.lock()
		got := it.DoneBytes
		if size > 0 && got < size {
			runErr = errors.New("connection closed before the file was complete")
		} else {
			it.Size = got
		}
		it.unlock()
	}()
	it.lock()
	it.activeConns = 1
	it.unlock()
	it.monitor(ctx, &wg)
	if ctx.Err() != nil {
		return nil
	}
	return runErr
}

// monitor waits for workers while updating speed.
func (it *Item) monitor(ctx context.Context, wg *sync.WaitGroup) {
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	t := time.NewTicker(500 * time.Millisecond)
	defer t.Stop()
	it.lock()
	last := it.downloadedLocked()
	it.unlock()
	lastT := time.Now()
	lastHealth := lastT
	stallWindows := 0
	defer func() { it.lock(); it.note = ""; it.unlock() }()
	for {
		select {
		case <-done:
			return
		case now := <-t.C:
			it.lock()
			cur := it.downloadedLocked()
			inst := float64(cur-last) / now.Sub(lastT).Seconds()
			if it.speed == 0 {
				it.speed = inst
			} else {
				it.speed = 0.65*it.speed + 0.35*inst
			}
			if it.Kind == "file" && it.Resumable {
				act := 0
				for _, s := range it.Segments {
					if s.Pos <= s.End {
						act++
					}
				}
				if act > it.Connections {
					act = it.Connections
				}
				it.activeConns = act
			}
			if now.Sub(lastHealth) >= healthEvery {
				it.checkHealthLocked(&stallWindows)
				lastHealth = now
			}
			it.unlock()
			last, lastT = cur, now
		}
	}
}

// checkHealthLocked keeps every connection pulling its weight, which is where IDM is weakest:
//   - if no connection has delivered a byte for a while, all of them are reconnected at once
//     (instead of each waiting out a long read timeout), and the user sees "Reconnecting…";
//   - a connection running far slower than its peers is dropped and reopened; a new TCP
//     connection usually lands on a healthier route or server, and work-stealing gives the
//     idle worker a share of the remaining bytes meanwhile.
//
// Called with it.mu held.
func (it *Item) checkHealthLocked(stallWindows *int) {
	if it.Kind != "file" || !it.Resumable {
		return
	}
	type live struct {
		s    *Segment
		rate float64
	}
	var ls []live
	var total int64
	for _, s := range it.Segments {
		if s.cancel == nil || s.Pos > s.End {
			s.lastPos = s.Pos
			continue
		}
		d := s.Pos - s.lastPos
		s.lastPos = s.Pos
		total += d
		ls = append(ls, live{s, float64(d) / healthEvery.Seconds()})
	}
	if len(ls) == 0 {
		return
	}
	// a trickle (a few bytes a second) is as bad as nothing: treat it as a stall
	if float64(total) < stallBytesPerSec*healthEvery.Seconds() {
		*stallWindows++
		if *stallWindows >= 2 {
			it.note = "Reconnecting…"
		}
		if *stallWindows >= stallAllAfter {
			for _, l := range ls {
				l.s.evicted = true
				l.s.cancel()
			}
			*stallWindows = 0
		}
		return
	}
	*stallWindows = 0
	it.note = ""
	if len(ls) < 3 || it.SpeedLimitKB > 0 || limiter.Rate() > 0 {
		return // too few peers to compare, or the user is limiting speed on purpose
	}
	rates := make([]float64, len(ls))
	for i, l := range ls {
		rates[i] = l.rate
	}
	sort.Float64s(rates)
	median := rates[len(rates)/2]
	if median < 64*1024 {
		return // the whole link is slow; replacing connections would not help
	}
	evicted := 0
	for _, l := range ls {
		if l.rate < median/slowRatio && l.s.End-l.s.Pos > 2*minSplit {
			l.s.slow++
			if l.s.slow >= slowAfter && evicted < 2 {
				l.s.slow = 0
				l.s.evicted = true
				l.s.cancel()
				evicted++
			}
		} else {
			l.s.slow = 0
		}
	}
}

// scanIfEnabled runs Microsoft Defender on a finished file (Windows only).
func (it *Item) scanIfEnabled() error {
	if !currentSettings().ScanDownloads {
		return nil
	}
	it.lock()
	p := it.Path
	it.Status = "Scanning"
	it.speed = 0
	it.unlock()
	if p == "" || !exists(p) {
		return nil
	}
	res := scanFile(p)
	it.lock()
	it.ScanResult = res
	it.unlock()
	if res == "threat" {
		it.lock()
		it.Error = "Microsoft Defender found a threat in this file and blocked it."
		it.unlock()
		return errors.New(it.Error)
	}
	return nil
}

// probeWithRetry retries the first request on busy/unavailable servers and dropped connections.
func (it *Item) probeWithRetry(ctx context.Context, url string) (*probeResult, error) {
	var last error
	for attempt := 1; attempt <= 6; attempt++ {
		p, err := it.probeOpen(ctx, url)
		if err == nil {
			return p, nil
		}
		last = err
		var he *HTTPStatusError
		if errors.As(err, &he) && he.Code < 500 && he.Code != 429 && he.Code != 408 {
			return nil, err // 401/403/404…: retrying won't help
		}
		wait := time.Duration(attempt) * 2 * time.Second
		if he != nil {
			wait = backoffFor(he, attempt)
		}
		it.lock()
		it.Status = "Connecting"
		it.unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(wait):
		}
	}
	return nil, last
}

func backoffFor(he *HTTPStatusError, attempt int) time.Duration {
	if he.RetryAfter > 0 && he.RetryAfter <= 2*time.Minute {
		return he.RetryAfter
	}
	return time.Duration(min(attempt*3, 30)) * time.Second
}

const maxAutoRetries = 12

// 15 s, 30 s, 1 min, 2 min, then every 5 min (≈ 45 min in total)
func autoRetryDelay(n int) time.Duration {
	d := 15 * time.Second << uint(min(n-1, 5))
	if d > 5*time.Minute {
		d = 5 * time.Minute
	}
	return d
}

// isNetworkError reports errors that a later retry can fix: timeouts, refused/reset
// connections, DNS failures, dropped transfers and 5xx/429 from the server.
func isNetworkError(err error) bool {
	if err == nil {
		return false
	}
	var ve *videoError
	if errors.As(err, &ve) {
		return ve.network
	}
	var he *HTTPStatusError
	if errors.As(err, &he) {
		return he.Code >= 500 || he.Code == 429 || he.Code == 408
	}
	var ne net.Error
	if errors.As(err, &ne) {
		return true
	}
	t := strings.ToLower(err.Error())
	for _, k := range []string{"timeout", "timed out", "connectex", "did not properly respond", "refused", "reset",
		"eof", "broken pipe", "unreachable", "no such host", "closed before", "stopped before"} {
		if strings.Contains(t, k) {
			return true
		}
	}
	return false
}

func isAuthError(err error) bool {
	var he *HTTPStatusError
	return errors.As(err, &he) && he.Code == 401
}

func (it *Item) itemLimiter() *rateLimiter {
	it.lock()
	defer it.unlock()
	if it.itemLim == nil {
		it.itemLim = &rateLimiter{last: time.Now()}
	}
	want := float64(it.SpeedLimitKB) * 1024
	it.itemLim.mu.Lock()
	if it.itemLim.rate != want {
		it.itemLim.rate, it.itemLim.next = want, time.Time{}
	}
	it.itemLim.mu.Unlock()
	return it.itemLim
}

// ------------------------------------------------------------------ limiter

type rateLimiter struct {
	mu   sync.Mutex
	rate float64   // bytes per second, 0 = unlimited
	next time.Time // when the next byte may be sent
	// kept for compatibility with older callers
	allow float64
	last  time.Time
}

var limiter = &rateLimiter{last: time.Now()}

func (l *rateLimiter) Rate() float64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.rate
}

func (l *rateLimiter) SetRate(bps float64) {
	l.mu.Lock()
	l.rate = bps
	l.next = time.Time{}
	l.mu.Unlock()
}

// Take reserves a time slot for n bytes and sleeps until it starts. Every caller gets
// its own slot, so many connections sharing one limiter add up to exactly the rate.
// A quarter-second of burst is allowed so short pauses don't waste bandwidth.
func (l *rateLimiter) Take(ctx context.Context, n int) {
	l.mu.Lock()
	if l.rate <= 0 {
		l.mu.Unlock()
		return
	}
	now := time.Now()
	start := l.next
	if floor := now.Add(-250 * time.Millisecond); start.Before(floor) {
		start = floor
	}
	l.next = start.Add(time.Duration(float64(n) / l.rate * float64(time.Second)))
	wait := l.next.Sub(now)
	l.mu.Unlock()
	if wait > 0 {
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
		case <-t.C:
		}
		t.Stop()
	}
}
