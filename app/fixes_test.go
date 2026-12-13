package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// A download paused with many parts, then resumed with fewer connections, must still
// fetch every part. Parts that no connection owns used to be split in half by work
// stealing, leaving their first halves orphaned and the download stuck with an error.
func TestResumeWithMorePartsThanConnections(t *testing.T) {
	data := randData(4 << 20)
	srv := httptest.NewServer(&fileServer{data: data, ranges: true, perConnBS: 512 << 10})
	defer srv.Close()
	m, _ := newTestManager(t)
	it := m.Add(AddOptions{URL: srv.URL + "/many.bin", Connections: 8})
	time.Sleep(300 * time.Millisecond)
	it.Pause()
	it.Wait(5 * time.Second)
	it.lock()
	pending := 0
	for _, s := range it.Segments {
		if s.Pos <= s.End {
			pending++
		}
	}
	it.Connections = 1
	it.unlock()
	if pending < 3 {
		t.Fatalf("test needs several unfinished parts, got %d", pending)
	}
	m.Resume(it)
	v := waitDone(t, it, 30*time.Second)
	if v.Status != "Completed" {
		t.Fatalf("status %s: %s", v.Status, v.Error)
	}
	checkFile(t, v, data)
}

// A connection that fails for good must not strand its part: the others take it over.
func TestFailedConnectionPartIsTakenOver(t *testing.T) {
	it := &Item{Segments: []*Segment{
		{Start: 0, End: 99, Pos: 100},                                                     // done
		{Start: 100, End: 100 + 3*minSplit, Pos: 100},                                     // orphaned (its worker gave up)
		{Start: 200 + 3*minSplit, End: 10 * minSplit, Pos: 200 + 3*minSplit, owned: true}, // being fetched
	}}
	got := it.steal()
	if got != it.Segments[1] {
		t.Fatalf("steal should hand over the orphaned part whole, got %+v", got)
	}
	if !got.owned || got.Start != 100 || got.End != 100+3*minSplit {
		t.Fatalf("orphaned part changed while being handed over: %+v", got)
	}
}

func TestTimeLeftShownWhileDownloading(t *testing.T) {
	data := randData(3 << 20)
	srv := httptest.NewServer(&fileServer{data: data, ranges: true, perConnBS: 512 << 10})
	defer srv.Close()
	m, _ := newTestManager(t)
	it := m.Add(AddOptions{URL: srv.URL + "/slow.bin", Connections: 2})
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		v := it.View()
		if v.Status == "Downloading" && v.Speed > 0 {
			if v.ETA <= 0 {
				t.Fatalf("time left missing while downloading at %.0f B/s (eta %v)", v.Speed, v.ETA)
			}
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("download never reported a speed")
}

// Restart (from the UI) and the background loop both touch the "already announced"
// bookkeeping; they must not race (a concurrent map write kills the whole process).
func TestRestartAndLoopDoNotRace(t *testing.T) {
	m, _ := newTestManager(t)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				m.forgetAnnounced(fmt.Sprint(i, "-", j))
			}
		}(i)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 200; j++ {
				m.announceOnce(fmt.Sprint(i, "-", j), "done")
			}
		}(i)
	}
	wg.Wait()
}

// Tick runs from several goroutines (UI, background loop, finished downloads); it must
// never start more downloads than "max active".
func TestTickNeverExceedsMaxActive(t *testing.T) {
	data := randData(2 << 20)
	srv := httptest.NewServer(&fileServer{data: data, ranges: true, perConnBS: 256 << 10})
	defer srv.Close()
	m, _ := newTestManager(t)
	settingsMu.Lock()
	settingsV.MaxActive = 2
	settingsMu.Unlock()
	for i := 0; i < 8; i++ {
		m.Add(AddOptions{URL: fmt.Sprintf("%s/f%d.bin", srv.URL, i), Paused: true})
	}
	for _, it := range m.Items() {
		it.lock()
		it.Status = "Queued"
		it.unlock()
	}
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); m.Tick() }()
	}
	wg.Wait()
	if n := m.countActive(); n > 2 {
		t.Fatalf("%d downloads running, max is 2", n)
	}
}

func TestRetryAfterAsDate(t *testing.T) {
	when := time.Now().Add(7 * time.Second).UTC().Format(http.TimeFormat)
	d := parseRetryAfter(when)
	if d < 5*time.Second || d > 8*time.Second {
		t.Fatalf("Retry-After date parsed as %v", d)
	}
	if parseRetryAfter("12") != 12*time.Second {
		t.Fatal("Retry-After seconds")
	}
	if parseRetryAfter("soon") != 0 {
		t.Fatal("bad Retry-After must be ignored")
	}
}

// The updater must never run an installer whose checksum doesn't match the release.
func TestUpdateChecksumVerified(t *testing.T) {
	good := []byte("installer bytes")
	sum := sha256.Sum256(good)
	sums := hex.EncodeToString(sum[:]) + "  Tornado-Setup-9.9.9.exe\n"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, sums)
	}))
	defer srv.Close()
	settingsMu.Lock()
	settingsV.ProxyMode = "none"
	settingsMu.Unlock()

	dir := t.TempDir()
	f := filepath.Join(dir, "Tornado-Setup-9.9.9.exe")
	_ = os.WriteFile(f, good, 0o644)
	if err := verifyInstaller(f, "Tornado-Setup-9.9.9.exe", srv.URL); err != nil {
		t.Fatalf("good installer rejected: %v", err)
	}
	_ = os.WriteFile(f, []byte("tampered"), 0o644)
	if err := verifyInstaller(f, "Tornado-Setup-9.9.9.exe", srv.URL); err == nil {
		t.Fatal("tampered installer accepted")
	}
	if err := verifyInstaller(f, "Tornado-Setup-9.9.9.exe", ""); err == nil {
		t.Fatal("installer without a published checksum accepted")
	}
}

func TestMarkOfTheWebContent(t *testing.T) {
	z := zoneIdentifier("https://files.example.com/a.exe?token=secret", "https://example.com/page")
	for _, want := range []string{"[ZoneTransfer]", "ZoneId=3", "HostUrl=https://files.example.com/a.exe", "ReferrerUrl=https://example.com/page"} {
		if !strings.Contains(z, want) {
			t.Fatalf("missing %q in:\n%s", want, z)
		}
	}
	if strings.Contains(z, "secret") {
		t.Fatal("query strings (often tokens) must not be written to disk")
	}
}

func TestUpdateAssetPerPlatform(t *testing.T) {
	cases := []struct {
		name, goos string
		want       bool
	}{
		{"Tornado-Setup-2.2.0.exe", "windows", true},
		{"Tornado-2.2.0-mac.dmg", "windows", false},
		{"Tornado-2.2.0-mac.dmg", "darwin", true},
		{"Tornado-Setup-2.2.0.exe", "darwin", false},
		{"tornado-extension-chrome-2.2.0.zip", "darwin", false},
	}
	for _, c := range cases {
		if got := isUpdateAsset(c.name, c.goos); got != c.want {
			t.Errorf("%s on %s: %v", c.name, c.goos, got)
		}
	}
}

func TestWindowFitsSmallScreens(t *testing.T) {
	if w, h := fitSize(1180, 760, 1024, 728); w != 1008 || h != 712 {
		t.Fatalf("1024x768 screen: %dx%d", w, h)
	}
	if w, h := fitSize(1180, 760, 2560, 1400); w != 1180 || h != 760 {
		t.Fatalf("big screen changed the size: %dx%d", w, h)
	}
}

func TestPickerStartsAtNearestExistingFolder(t *testing.T) {
	d := t.TempDir()
	if got := nearestExisting(filepath.Join(d, "Tornado", "Programs")); got != d {
		t.Fatalf("got %q, want %q", got, d)
	}
	if nearestExisting("") != "" {
		t.Fatal("empty path")
	}
}

func TestSignInVideoErrorIsReadable(t *testing.T) {
	m := friendlyVideoError("ERROR: [vimeo] 76979871: The web client only works when logged-in. Use --cookies, --cookies-from-browser, --username and --password, --netrc-cmd, or --netrc (vimeo) to provide account credentials.")
	if !strings.Contains(m, "signed in") || strings.Contains(m, "--cookies") {
		t.Fatal(m)
	}
}
