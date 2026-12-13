package main

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// ---------------------------------------------------------------- test doubles

type fakeShell struct{ progress atomic.Int32 }

func (f *fakeShell) Run(bool)                            {}
func (f *fakeShell) ShowMain(string)                     {}
func (f *fakeShell) OpenProgress(string)                 { f.progress.Add(1) }
func (f *fakeShell) OpenConfirm(string)                  {}
func (f *fakeShell) CloseProgress(string)                {}
func (f *fakeShell) PickFolder(string) string            { return "" }
func (f *fakeShell) OpenPath(string) bool                { return true }
func (f *fakeShell) Reveal(string, string)               {}
func (f *fakeShell) OpenURL(string)                      {}
func (f *fakeShell) Quit()                               {}
func (f *fakeShell) SetAutostart(bool)                   {}
func (f *fakeShell) PlaySound(string)                    {}
func (f *fakeShell) ReadClipboard() string               { return "" }
func (f *fakeShell) WriteClipboard(string)               {}
func (f *fakeShell) SetTrayStatus(float64, int)          {}
func (f *fakeShell) PowerAction(string)                  {}
func (f *fakeShell) DetectBrowsers() []map[string]string { return nil }
func (f *fakeShell) OpenBrowserExtensions(string) bool   { return false }

type fileServer struct {
	data      []byte
	ranges    bool
	perConnBS int          // bytes per second per connection (0 = unlimited)
	failFirst atomic.Int32 // drop this many connections mid-body
	status    atomic.Int32 // force a status code (e.g. 429) while > 0 ...
	statusN   atomic.Int32 // ... for this many requests
	needAuth  string       // "user:pass" for Basic auth
	fullFor0  bool         // answer "bytes=0-" with a plain 200, like some CDNs (allowed by RFC 9110)
	requests  atomic.Int32
}

func (s *fileServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.requests.Add(1)
	if s.needAuth != "" {
		u, p, ok := r.BasicAuth()
		if !ok || u+":"+p != s.needAuth {
			w.Header().Set("WWW-Authenticate", `Basic realm="files"`)
			w.WriteHeader(401)
			return
		}
	}
	if s.statusN.Load() > 0 {
		s.statusN.Add(-1)
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(int(s.status.Load()))
		return
	}
	name := filepath.Base(r.URL.Path)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, name))
	a, b := int64(0), int64(len(s.data)-1)
	if rg := r.Header.Get("Range"); s.ranges && rg != "" && !(s.fullFor0 && rg == "bytes=0-") {
		fmt.Sscanf(strings.TrimPrefix(rg, "bytes="), "%d-%d", &a, &b)
		if b <= 0 || b >= int64(len(s.data)) {
			b = int64(len(s.data) - 1)
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", a, b, len(s.data)))
		w.Header().Set("Content-Length", strconv.FormatInt(b-a+1, 10))
		w.WriteHeader(206)
	} else {
		w.Header().Set("Content-Length", strconv.Itoa(len(s.data)))
		w.WriteHeader(200)
	}
	drop := s.failFirst.Load() > 0
	if drop {
		s.failFirst.Add(-1)
	}
	chunk := int64(32 * 1024)
	sent := int64(0)
	for pos := a; pos <= b; pos += chunk {
		end := pos + chunk
		if end > b+1 {
			end = b + 1
		}
		if _, err := w.Write(s.data[pos:end]); err != nil {
			return
		}
		sent += end - pos
		if drop && sent > int64(len(s.data))/4 {
			if hj, ok := w.(http.Hijacker); ok {
				c, _, _ := hj.Hijack()
				c.Close()
			}
			return
		}
		if s.perConnBS > 0 {
			time.Sleep(time.Duration(float64(end-pos) / float64(s.perConnBS) * float64(time.Second)))
		}
	}
}

func randData(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

func newTestManager(t *testing.T) (*Manager, *fakeShell) {
	t.Helper()
	dir := t.TempDir()
	sh := &fakeShell{}
	m := NewManager(filepath.Join(dir, "state.json"), sh)
	settingsMu.Lock()
	settingsV.Folder = filepath.Join(dir, "dl")
	settingsV.MaxActive = 5
	settingsV.SpeedLimitKB = 0
	settingsV.ProxyMode = "none"
	settingsV.ScanDownloads = false
	settingsMu.Unlock()
	m.applySettings()
	t.Cleanup(func() { // stop workers before TempDir is removed
		m.PauseAll()
		for _, it := range m.Items() {
			for i := 0; i < 100 && it.View().Status == "Downloading"; i++ {
				time.Sleep(20 * time.Millisecond)
			}
		}
		time.Sleep(100 * time.Millisecond)
	})
	return m, sh
}

func waitDone(t *testing.T, it *Item, d time.Duration) ItemView {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		v := it.View()
		if v.Status == "Completed" || v.Status == "Error" || v.Status == "NeedsLogin" {
			return v
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("download did not finish in %v (status %s)", d, it.View().Status)
	return ItemView{}
}

func checkFile(t *testing.T, v ItemView, want []byte) {
	t.Helper()
	got, err := os.ReadFile(v.Path)
	if err != nil {
		t.Fatalf("read %s: %v", v.Path, err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("file content differs (%d vs %d bytes)", len(got), len(want))
	}
}

// ---------------------------------------------------------------- tests

func TestSegmentedDownload(t *testing.T) {
	data := randData(9 << 20)
	srv := httptest.NewServer(&fileServer{data: data, ranges: true})
	defer srv.Close()
	m, _ := newTestManager(t)
	it := m.Add(AddOptions{URL: srv.URL + "/files/big.zip", Connections: 6})
	v := waitDone(t, it, 30*time.Second)
	if v.Status != "Completed" {
		t.Fatalf("status %s: %s", v.Status, v.Error)
	}
	checkFile(t, v, data)
	if !v.Resumable || len(v.Segments) < 2 {
		t.Fatalf("expected a multi-part download, got resumable=%v parts=%d", v.Resumable, len(v.Segments))
	}
	if filepath.Base(filepath.Dir(v.Path)) != "Compressed" {
		t.Fatalf("expected Compressed category folder, got %s", v.Path)
	}
}

func TestDynamicSplittingIsFaster(t *testing.T) {
	data := randData(3 << 20)
	srv := httptest.NewServer(&fileServer{data: data, ranges: true, perConnBS: 1 << 20})
	defer srv.Close()
	m, _ := newTestManager(t)
	t0 := time.Now()
	v := waitDone(t, m.Add(AddOptions{URL: srv.URL + "/a.bin", Connections: 1}), 30*time.Second)
	one := time.Since(t0)
	t0 = time.Now()
	v8 := waitDone(t, m.Add(AddOptions{URL: srv.URL + "/b.bin", Connections: 8}), 30*time.Second)
	eight := time.Since(t0)
	checkFile(t, v, data)
	checkFile(t, v8, data)
	if eight*2 > one {
		t.Fatalf("8 connections (%v) should be well over 2x faster than 1 (%v)", eight, one)
	}
}

func TestNoRangeServerAndRetry(t *testing.T) {
	data := randData(2 << 20)
	fs := &fileServer{data: data, ranges: false}
	fs.failFirst.Store(2) // first two connections die mid-file
	srv := httptest.NewServer(fs)
	defer srv.Close()
	m, _ := newTestManager(t)
	v := waitDone(t, m.Add(AddOptions{URL: srv.URL + "/plain.pdf"}), 60*time.Second)
	if v.Status != "Completed" {
		t.Fatalf("status %s: %s", v.Status, v.Error)
	}
	checkFile(t, v, data)
	if v.Resumable {
		t.Fatal("server without ranges must not be marked resumable")
	}
}

func TestPauseAndResume(t *testing.T) {
	data := randData(4 << 20)
	srv := httptest.NewServer(&fileServer{data: data, ranges: true, perConnBS: 1 << 20})
	defer srv.Close()
	m, _ := newTestManager(t)
	it := m.Add(AddOptions{URL: srv.URL + "/movie.mp4", Connections: 2})
	time.Sleep(800 * time.Millisecond)
	it.Pause()
	it.Wait(5 * time.Second)
	v := it.View()
	if v.Status != "Paused" || v.Done == 0 || v.Done >= int64(len(data)) {
		t.Fatalf("expected partial paused download, got %s %d/%d", v.Status, v.Done, len(data))
	}
	m.Save()
	// reload from disk, as after a restart
	m2 := NewManager(m.stateFile, &fakeShell{})
	it2 := m2.Get(it.ID)
	if it2 == nil || it2.View().Done != v.Done {
		t.Fatal("paused progress was not restored from disk")
	}
	m2.Resume(it2)
	v2 := waitDone(t, it2, 30*time.Second)
	if v2.Status != "Completed" {
		t.Fatalf("status %s: %s", v2.Status, v2.Error)
	}
	checkFile(t, v2, data)
}

func TestBackoffOn429(t *testing.T) {
	data := randData(3 << 20)
	fs := &fileServer{data: data, ranges: true}
	fs.status.Store(429)
	fs.statusN.Store(3)
	srv := httptest.NewServer(fs)
	defer srv.Close()
	m, _ := newTestManager(t)
	v := waitDone(t, m.Add(AddOptions{URL: srv.URL + "/busy.zip", Connections: 4}), 60*time.Second)
	if v.Status != "Completed" {
		t.Fatalf("429s should be retried, got %s: %s", v.Status, v.Error)
	}
	checkFile(t, v, data)
}

func TestHTTPLogin(t *testing.T) {
	data := randData(1 << 20)
	srv := httptest.NewServer(&fileServer{data: data, ranges: true, needAuth: "ana:secret"})
	defer srv.Close()
	m, _ := newTestManager(t)
	it := m.Add(AddOptions{URL: srv.URL + "/private.pdf"})
	v := waitDone(t, it, 20*time.Second)
	if v.Status != "NeedsLogin" {
		t.Fatalf("expected NeedsLogin, got %s (%s)", v.Status, v.Error)
	}
	if err := m.SetLogin(it, "ana", "wrong", false); err != nil {
		t.Fatal(err)
	}
	if v = waitDone(t, it, 20*time.Second); v.Status != "NeedsLogin" {
		t.Fatalf("wrong password should ask again, got %s", v.Status)
	}
	if err := m.SetLogin(it, "ana", "secret", false); err != nil {
		t.Fatal(err)
	}
	v = waitDone(t, it, 20*time.Second)
	if v.Status != "Completed" {
		t.Fatalf("status %s: %s", v.Status, v.Error)
	}
	checkFile(t, v, data)
}

func TestPerDownloadSpeedLimit(t *testing.T) {
	data := randData(1 << 20)
	srv := httptest.NewServer(&fileServer{data: data, ranges: true})
	defer srv.Close()
	m, _ := newTestManager(t)
	it := m.Add(AddOptions{URL: srv.URL + "/limited.bin", Connections: 4, SpeedLimitKB: 400})
	t0 := time.Now()
	v := waitDone(t, it, 30*time.Second)
	if v.Status != "Completed" {
		t.Fatalf("status %s", v.Status)
	}
	if d := time.Since(t0); d < 2000*time.Millisecond || d > 3600*time.Millisecond {
		t.Fatalf("1 MB at 400 KB/s should take ~2.5 s, took %v", d)
	}
}

func TestRefreshRejectsDifferentFile(t *testing.T) {
	data := randData(2 << 20)
	srv := httptest.NewServer(&fileServer{data: data, ranges: true, perConnBS: 512 << 10})
	other := httptest.NewServer(&fileServer{data: randData(1 << 20), ranges: true})
	defer srv.Close()
	defer other.Close()
	m, _ := newTestManager(t)
	it := m.Add(AddOptions{URL: srv.URL + "/setup.exe", Connections: 2})
	time.Sleep(600 * time.Millisecond)
	it.Pause()
	it.Wait(5 * time.Second)
	if err := m.Refresh(it, other.URL+"/setup.exe", nil); err != errSizeChanged {
		t.Fatalf("expected errSizeChanged, got %v", err)
	}
	if err := m.Refresh(it, srv.URL+"/mirror/setup.exe", nil); err != nil {
		t.Fatalf("refresh to same file failed: %v", err)
	}
	v := waitDone(t, it, 30*time.Second)
	checkFile(t, v, data)
}

func TestPendingDownloadWaitsForConfirm(t *testing.T) {
	data := randData(1 << 20)
	srv := httptest.NewServer(&fileServer{data: data, ranges: true})
	defer srv.Close()
	m, _ := newTestManager(t)
	it := m.Add(AddOptions{URL: srv.URL + "/report.pdf", Pending: true})
	time.Sleep(700 * time.Millisecond)
	if st := it.View().Status; st != "Pending" {
		t.Fatalf("pending download must not start, status %s", st)
	}
	info := m.PreviewInfo(it)
	if info["size"].(int64) != int64(len(data)) || info["name"] != "report.pdf" {
		t.Fatalf("unexpected preview %v", info)
	}
	m.Confirm(it, ConfirmOptions{Filename: "renamed.pdf", Start: true})
	v := waitDone(t, it, 20*time.Second)
	if filepath.Base(v.Path) != "renamed.pdf" {
		t.Fatalf("rename ignored: %s", v.Path)
	}
	checkFile(t, v, data)
}

func TestSensitiveHeadersNotStoredInPlainText(t *testing.T) {
	m, _ := newTestManager(t)
	m.Add(AddOptions{URL: "http://127.0.0.1:1/x.zip", Paused: true,
		Headers: map[string]string{"Cookie": "session=TOPSECRET123", "Referer": "https://example.com/"}})
	m.Save()
	b, _ := os.ReadFile(m.stateFile)
	if bytes.Contains(b, []byte("TOPSECRET123")) {
		t.Fatal("cookie stored in plain text")
	}
	m2 := NewManager(m.stateFile, &fakeShell{})
	it := m2.Items()[0]
	it.lock()
	c := it.Headers["Cookie"]
	it.unlock()
	_, canSeal := sealBytes([]byte("x")) // Windows (DPAPI) and Mac (Keychain)
	if canSeal && c != "session=TOPSECRET123" {
		t.Fatalf("cookie not restored: %q", c)
	}
	if !canSeal && c != "" {
		t.Fatalf("cookie must be dropped where it can't be encrypted, got %q", c)
	}
}

func TestSafeFilenameAndCategories(t *testing.T) {
	cases := map[string]string{`a<b>c:d.zip`: "a_b_c_d.zip", "CON.txt": "_CON.txt", "  ..": "download"}
	for in, want := range cases {
		if got := SafeFilename(in); got != want {
			t.Errorf("SafeFilename(%q) = %q, want %q", in, got, want)
		}
	}
	if CategoryFor("x.MKV") != "Video" || CategoryFor("y.7z") != "Compressed" || CategoryFor("z.unknown") != "Other" {
		t.Error("CategoryFor is wrong")
	}
}

func TestExtensionAuthRules(t *testing.T) {
	s := &Server{}
	ok := httptest.NewRequest("POST", "http://127.0.0.1:47321/add", nil)
	ok.Header.Set("X-Tornado-Ext", "1")
	ok.Header.Set("Origin", "chrome-extension://abc")
	if !s.extOK(ok) {
		t.Error("extension request rejected")
	}
	web := httptest.NewRequest("POST", "http://127.0.0.1:47321/add", nil)
	web.Header.Set("X-Tornado-Ext", "1")
	web.Header.Set("Origin", "https://evil.example")
	if s.extOK(web) {
		t.Error("web page request accepted")
	}
	rebind := httptest.NewRequest("POST", "http://evil.example:47321/add", nil)
	rebind.Header.Set("X-Tornado-Ext", "1")
	if s.extOK(rebind) {
		t.Error("DNS-rebinding host accepted")
	}
	noHeader := httptest.NewRequest("POST", "http://127.0.0.1:47321/add", nil)
	if s.extOK(noHeader) {
		t.Error("request without extension header accepted")
	}
}

func TestVersionCompare(t *testing.T) {
	for _, c := range []struct {
		a, b  string
		newer bool
	}{{"2.0.3", "2.0.2", true}, {"2.1.0", "2.0.9", true}, {"2.0.2", "2.0.2", false}, {"2.0.2", "2.0.2-dev.5", true}, {"10.0.0", "9.9.9", true}} {
		if got := versionNewer(c.a, c.b); got != c.newer {
			t.Errorf("versionNewer(%s, %s) = %v", c.a, c.b, got)
		}
	}
}

func TestGlobalSpeedLimitAcrossConnections(t *testing.T) {
	data := randData(1 << 20)
	srv := httptest.NewServer(&fileServer{data: data, ranges: true})
	defer srv.Close()
	m, _ := newTestManager(t)
	settingsMu.Lock()
	settingsV.SpeedLimitKB = 400
	settingsMu.Unlock()
	m.applySettings()
	defer func() { limiter.SetRate(0) }()
	t0 := time.Now()
	v := waitDone(t, m.Add(AddOptions{URL: srv.URL + "/global.bin", Connections: 8}), 30*time.Second)
	if d := time.Since(t0); d < 2000*time.Millisecond || d > 3600*time.Millisecond {
		t.Fatalf("1 MB at 400 KB/s over 8 connections should take ~2.5 s, took %v", d)
	}
	checkFile(t, v, data)
}

// stallServer serves ranges; the first `stalls` range responses starting past the middle
// of the file send a little data and then hang forever, like a dead route or a throttled
// connection. Everything else streams at full speed.
type stallServer struct {
	data   []byte
	stalls atomic.Int32
}

func (s *stallServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	n := int64(len(s.data))
	var a, b int64 = 0, n - 1
	if rg := r.Header.Get("Range"); rg != "" {
		fmt.Sscanf(rg, "bytes=%d-%d", &a, &b)
		if b <= 0 || b >= n {
			b = n - 1
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", a, b, n))
		w.Header().Set("Content-Length", fmt.Sprint(b-a+1))
		w.WriteHeader(206)
	} else {
		w.Header().Set("Content-Length", fmt.Sprint(n))
	}
	if a > n/2 && s.stalls.Add(-1) >= 0 {
		w.Write(s.data[a : a+512])
		w.(http.Flusher).Flush()
		<-r.Context().Done() // hang until the client gives up
		return
	}
	w.Write(s.data[a : b+1])
}

func TestStalledConnectionsAreReplaced(t *testing.T) {
	data := randData(24 << 20)
	ss := &stallServer{data: data}
	ss.stalls.Store(3)
	srv := httptest.NewServer(ss)
	defer srv.Close()
	m, _ := newTestManager(t)
	t0 := time.Now()
	v := waitDone(t, m.Add(AddOptions{URL: srv.URL + "/big.bin", Connections: 8}), 60*time.Second)
	if v.Status != "Completed" {
		t.Fatalf("got %s: %s", v.Status, v.Error)
	}
	checkFile(t, v, data)
	// the old engine waited out a 40 s read timeout; healthy peers + stealing should finish far sooner
	if el := time.Since(t0); el > 15*time.Second {
		t.Fatalf("stalled connections held the download up for %v", el)
	}
}

func TestAllConnectionsStallThenRecover(t *testing.T) {
	data := randData(8 << 20)
	ss := &stallServer{data: data}
	ss.stalls.Store(100) // every connection past the middle hangs for a while…
	srv := httptest.NewServer(ss)
	defer srv.Close()
	m, _ := newTestManager(t)
	it := m.Add(AddOptions{URL: srv.URL + "/flaky.bin", Connections: 4})
	sawNote := false
	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) && !sawNote {
		sawNote = it.View().Note != ""
		time.Sleep(100 * time.Millisecond)
	}
	if !sawNote {
		t.Fatal("a fully stalled download should say Reconnecting… instead of showing 0 B/s")
	}
	ss.stalls.Store(0) // …then the route comes back
	v := waitDone(t, it, 40*time.Second)
	if v.Status != "Completed" {
		t.Fatalf("got %s: %s", v.Status, v.Error)
	}
	checkFile(t, v, data)
}

func TestNetworkFailuresRetryByThemselves(t *testing.T) {
	if !isNetworkError(errors.New(`dial tcp 1.2.3.4:443: connectex: A connection attempt failed because the connected party did not properly respond`)) {
		t.Fatal("connect timeout must count as a network error")
	}
	if isNetworkError(&HTTPStatusError{Code: 404}) || !isNetworkError(&HTTPStatusError{Code: 503}) {
		t.Fatal("404 is final, 503 is temporary")
	}
	if autoRetryDelay(1) != 15*time.Second || autoRetryDelay(20) != 5*time.Minute {
		t.Fatal("unexpected retry schedule")
	}
	msg := FriendlyError(&url.Error{Op: "Get", URL: "https://proof.ovh.net/files/100Mb.dat",
		Err: errors.New("dial tcp: connectex: A connection attempt failed because the connected party did not properly respond")})
	if !strings.Contains(msg, "proof.ovh.net") || strings.Contains(msg, "connectex") {
		t.Fatalf("error should be readable and name the server, got %q", msg)
	}

	// a download that failed on the network is restarted by the manager on schedule
	data := randData(1 << 20)
	srv := httptest.NewServer(&fileServer{data: data, ranges: true})
	defer srv.Close()
	m, _ := newTestManager(t)
	it := m.Add(AddOptions{URL: srv.URL + "/later.bin", Paused: true})
	it.lock()
	it.Status, it.Resumable, it.retryAt, it.autoRetries = "Error", true, time.Now().Add(-time.Second), 1
	it.unlock()
	if n := it.View().Note; n != "Trying again…" {
		t.Fatalf("note = %q", n)
	}
	m.Tick()
	v := waitDone(t, it, 20*time.Second)
	if v.Status != "Completed" {
		t.Fatalf("auto-retry did not finish the download: %s %s", v.Status, v.Error)
	}
	checkFile(t, v, data)
}
