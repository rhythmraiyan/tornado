package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fakeYtDlp puts a stand-in yt-dlp on PATH. FAKE_MODE picks how it behaves:
//
//	ok       downloads a small file
//	engine   fails like an outdated yt-dlp until "yt-dlp -U" has run
//	network  fails like a dropped connection, every time
//
// It leaves its arguments in args.txt and a copy of any cookies file in cookies.txt.
func fakeYtDlp(t *testing.T, mode string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in yt-dlp is a shell script")
	}
	dir := t.TempDir()
	script := `#!/bin/sh
D="` + dir + `"
if [ "$1" = "-U" ]; then touch "$D/updated"; echo "Updated yt-dlp to stable@2026.12.01"; exit 0; fi
printf '%s\n' "$@" > "$D/args.txt"
echo run >> "$D/runs.txt"
out=""; cookies=""
all="$*"
case "$all" in *--flat-playlist*)
  if [ -f "$D/playlist.json" ]; then cat "$D/playlist.json"; else echo '{"_type":"video","id":"abc","title":"One"}'; fi
  exit 0 ;;
esac
while [ $# -gt 0 ]; do
  case "$1" in
    -o) out="$2"; shift ;;
    --cookies) cookies="$2"; shift ;;
  esac
  shift
done
[ -n "$cookies" ] && cp "$cookies" "$D/cookies.txt"
case "$FAKE_MODE" in
  fail)
    echo "ERROR: [generic] Unsupported URL: $all" >&2
    exit 1 ;;
  stream403)
    case "$all" in *.m3u8*)
      echo "ERROR: [generic] Unable to download webpage: HTTP Error 403: Forbidden (caused by <HTTPError 403: Forbidden>)" >&2
      exit 1 ;;
    esac ;;
  network)
    echo "ERROR: [generic] Unable to download webpage: <urlopen error [Errno 11001] getaddrinfo failed> (caused by URLError)" >&2
    exit 1 ;;
  engine)
    if [ ! -f "$D/updated" ]; then
      echo "WARNING: [youtube] abc: nsig extraction failed: Some formats may be missing" >&2
      echo "ERROR: [youtube] abc: Unable to extract nsig function code; please report this issue on https://github.com/yt-dlp/yt-dlp/issues . Confirm you are on the latest version using  yt-dlp -U" >&2
      exit 1
    fi ;;
esac
f=$(echo "$out" | sed 's/%(title).150B/Test clip/; s/%(id)s/abc/; s/%(ext)s/mp4/')
mkdir -p "$(dirname "$f")"
printf 'videodata' > "$f"
echo "TORNADO|9|9|NA|1000|$f|Test clip"
echo "TORNADOFILE|$f"
if [ "$FAKE_MODE" = subsfail ]; then
  echo "ERROR: Unable to download video subtitles for 'en': HTTP Error 429: Too Many Requests" >&2
  exit 1
fi
`
	if err := os.WriteFile(filepath.Join(dir, "yt-dlp"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_MODE", mode)
	t.Setenv("APPDATA", t.TempDir()) // a Mac keeps its updated yt-dlp copy here: one per test
	repairMu.Lock()
	lastRepair = time.Time{}
	repairMu.Unlock()
	return dir
}

func waitStatus(t *testing.T, it *Item, want ...string) ItemView {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		v := it.View()
		for _, w := range want {
			if v.Status == w {
				return v
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	v := it.View()
	t.Fatalf("status %q (error %q), want one of %v", v.Status, v.Error, want)
	return v
}

func TestVideoEngineRepairsItself(t *testing.T) {
	dir := fakeYtDlp(t, "engine")
	m, _ := newTestManager(t)
	it := m.Add(AddOptions{URL: "https://www.youtube.com/watch?v=abc", Video: true})
	v := waitStatus(t, it, "Completed", "Error")
	if v.Status != "Completed" {
		t.Fatalf("an outdated video engine should be updated and the download retried; got %q: %s", v.Status, v.Error)
	}
	if _, err := os.Stat(filepath.Join(dir, "updated")); err != nil {
		t.Fatal("yt-dlp -U never ran")
	}
	runs, _ := os.ReadFile(filepath.Join(dir, "runs.txt"))
	if n := strings.Count(string(runs), "run"); n != 2 {
		t.Fatalf("yt-dlp ran %d times, want 2 (fail, update, succeed)", n)
	}
	if !strings.HasSuffix(v.Name, ".mp4") {
		t.Fatalf("filename %q", v.Name)
	}
}

func TestVideoNetworkFailureRetriesByItself(t *testing.T) {
	fakeYtDlp(t, "network")
	m, _ := newTestManager(t)
	it := m.Add(AddOptions{URL: "https://example.com/watch/1", Video: true})
	v := waitStatus(t, it, "Error", "Completed")
	if v.Status != "Error" {
		t.Fatalf("status %q", v.Status)
	}
	if !strings.Contains(v.Error, "internet connection") {
		t.Fatalf("error %q should say it's the connection", v.Error)
	}
	it.lock()
	retry := it.retryAt
	it.unlock()
	if retry.IsZero() {
		t.Fatal("a video that failed on the network should be retried automatically")
	}
	if !strings.Contains(it.View().Note, "Trying again") {
		t.Fatalf("note %q", it.View().Note)
	}
}

func TestVideoUsesBrowserCookieJar(t *testing.T) {
	dir := fakeYtDlp(t, "ok")
	m, _ := newTestManager(t)
	jar := cleanCookieJar(`[{"d":".youtube.com","p":"/","s":true,"e":2000000000,"n":"SID","v":"abc"},` +
		`{"d":"www.youtube.com","p":"/","s":false,"h":true,"n":"PREF","v":"f6=8"},` +
		`{"d":"bad\tdomain","n":"x","v":"y"}]`)
	if jar == "" {
		t.Fatal("jar rejected")
	}
	it := m.Add(AddOptions{URL: "https://www.youtube.com/watch?v=abc", Video: true,
		Headers: map[string]string{cookieJarHeader: jar, "Cookie": "SID=abc; PREF=f6=8"}})
	waitStatus(t, it, "Completed")
	got, err := os.ReadFile(filepath.Join(dir, "cookies.txt"))
	if err != nil {
		t.Fatal("no cookies file was given to yt-dlp")
	}
	s := string(got)
	for _, want := range []string{".youtube.com\tTRUE\t/\tTRUE\t2000000000\tSID\tabc", "www.youtube.com\tFALSE\t/\tFALSE\t"} {
		if !strings.Contains(s, want) {
			t.Fatalf("cookies.txt lacks %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "bad") {
		t.Fatal("a cookie with a tab in it got through")
	}
	it.lock()
	_, left := it.Headers[cookieJarHeader]
	it.unlock()
	if left {
		t.Fatal("cookies should be forgotten once the download is done")
	}
}

func TestStreamGetsOriginOfThePage(t *testing.T) {
	dir := fakeYtDlp(t, "ok")
	m, _ := newTestManager(t)
	it := m.Add(AddOptions{URL: "https://cdn.example.net/v/master.m3u8", Video: true,
		Headers: map[string]string{"Referer": "https://site.example.com/watch/1"}})
	waitStatus(t, it, "Completed")
	args, _ := os.ReadFile(filepath.Join(dir, "args.txt"))
	if !strings.Contains(string(args), "Origin:https://site.example.com") {
		t.Fatalf("no Origin header for the stream:\n%s", args)
	}
}

func TestInternalHeadersAreNeverSent(t *testing.T) {
	for _, h := range []string{cookieJarHeader, loginHeader} {
		if !isInternalHeader(h) || !isSecretHeader(h) {
			t.Fatalf("%s must be internal and secret", h)
		}
	}
}

func TestClassifyVideoFailure(t *testing.T) {
	cases := map[string]string{
		"ERROR: [youtube] x: Unable to extract nsig function code; please report this issue": "engine",
		"ERROR: unable to download video data: HTTP Error 403: Forbidden":                    "engine",
		"ERROR: [generic] Unable to download webpage: The read operation timed out":          "network",
		"ERROR: [download] Got error: 10054: connection reset; Giving up after 10 retries":   "network",
		"ERROR: [youtube] x: Private video. Sign in if you've been granted access":           "",
		"ERROR: [generic] Unsupported URL: https://example.com/page":                         "",
	}
	for line, want := range cases {
		if got := classifyVideoFailure(line); got != want {
			t.Errorf("%q: got %q, want %q", line, got, want)
		}
	}
	// "page", "message" and "storage" contain "age": not an age gate
	if e := friendlyVideoError("ERROR: [generic] Unsupported URL: https://example.com/page"); strings.Contains(e, "signed-in") {
		t.Fatalf("an unsupported page was blamed on sign-in: %q", e)
	}
	if e := friendlyVideoError("ERROR: [youtube] x: Sign in to confirm your age. This video may be inappropriate for some users."); !strings.Contains(e, "signed-in") {
		t.Fatalf("age gate not recognised: %q", e)
	}
}

func TestVideoProgressDoesNotCountTwice(t *testing.T) {
	var p videoProgress
	// video file: 100 MB, fetched in pieces whose count steps back now and then
	steps := []int64{10, 40, 38, 70, 69, 100}
	var all, size int64
	for _, d := range steps {
		all, size = p.update("clip.f137.mp4", d<<20, 100<<20)
	}
	if all != 100<<20 || size != 100<<20 {
		t.Fatalf("after the video: %d of %d, want 100 MB of 100 MB", all>>20, size>>20)
	}
	// then the audio file
	all, size = p.update("clip.f140.m4a", 1<<20, 10<<20)
	if all != 101<<20 || size != 110<<20 {
		t.Fatalf("audio start: %d of %d MB", all>>20, size>>20)
	}
	all, size = p.update("clip.f140.m4a", 10<<20, 10<<20)
	if all != 110<<20 || size != 110<<20 {
		t.Fatalf("done: %d of %d MB", all>>20, size>>20)
	}
}

func TestVideoKey(t *testing.T) {
	same := []string{"https://www.youtube.com/watch?v=abc", "https://youtube.com/watch?v=abc&t=42s",
		"https://m.youtube.com/watch?v=abc&feature=share", "https://www.youtube.com/watch?v=abc#comments"}
	for _, u := range same[1:] {
		if videoKey(u) != videoKey(same[0]) {
			t.Errorf("%s should be the same video as %s", u, same[0])
		}
	}
	if videoKey("https://www.youtube.com/watch?v=abd") == videoKey(same[0]) {
		t.Error("different videos matched")
	}
}

func TestSameVideoTwiceIsNotDownloadedTwice(t *testing.T) {
	fakeYtDlp(t, "network") // keeps failing, so the first one stays unfinished
	m, _ := newTestManager(t)
	first := m.Add(AddOptions{URL: "https://www.youtube.com/watch?v=abc", Video: true, Quality: "1080p"})
	waitStatus(t, first, "Error")
	if it := m.findSameVideo("https://youtube.com/watch?v=abc&t=10s", ""); it != first {
		t.Fatal("the same video should be found")
	}
	if it := m.findSameVideo("https://www.youtube.com/watch?v=abc", "720p"); it != nil {
		t.Fatal("another quality is another download")
	}
}

func TestFinishedVideoCountsAsDuplicateWhileItsFileExists(t *testing.T) {
	fakeYtDlp(t, "ok")
	m, _ := newTestManager(t)
	it := m.Add(AddOptions{URL: "https://www.youtube.com/watch?v=abc", Video: true})
	waitStatus(t, it, "Completed")
	if m.findSameVideo("https://www.youtube.com/watch?v=abc", "") != it {
		t.Fatal("a downloaded video whose file is there should count as a duplicate")
	}
	os.Remove(it.View().Path)
	if m.findSameVideo("https://www.youtube.com/watch?v=abc", "") != nil {
		t.Fatal("once its file is deleted, downloading it again is fine")
	}
}

func TestExpiredStreamFallsBackToThePage(t *testing.T) {
	dir := fakeYtDlp(t, "stream403")
	m, _ := newTestManager(t)
	it := m.Add(AddOptions{URL: "https://cdn.example.net/hls/master.m3u8?token=old", Video: true,
		PageURL: "https://site.example.com/watch/42"})
	v := waitStatus(t, it, "Completed", "Error")
	if v.Status != "Completed" {
		t.Fatalf("an expired stream should fall back to its page: %s %q", v.Status, v.Error)
	}
	args, _ := os.ReadFile(filepath.Join(dir, "args.txt"))
	if !strings.Contains(string(args), "https://site.example.com/watch/42") {
		t.Fatalf("the page wasn't tried:\n%s", args)
	}
}

func TestStreamAndPageBothFailingKeepsTheStreamError(t *testing.T) {
	fakeYtDlp(t, "fail")
	m, _ := newTestManager(t)
	it := m.Add(AddOptions{URL: "https://cdn.example.net/v.m3u8", Video: true, PageURL: "https://site.example.com/w"})
	v := waitStatus(t, it, "Error", "Completed")
	if v.Status != "Error" {
		t.Fatalf("status %s", v.Status)
	}
	if !strings.Contains(v.Error, "No downloadable video") {
		t.Fatalf("error %q", v.Error)
	}
}
