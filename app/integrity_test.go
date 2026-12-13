package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// versionedServer serves one file through http.ServeContent (real Range, ETag and
// If-Range handling) and lets a test replace the file, as when a site updates it.
type versionedServer struct {
	mu       sync.Mutex
	data     []byte
	etag     string
	modified time.Time
	ifRange  int // requests that carried If-Range
}

func (s *versionedServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	data, etag, mod := s.data, s.etag, s.modified
	if r.Header.Get("If-Range") != "" {
		s.ifRange++
	}
	s.mu.Unlock()
	if etag != "" {
		w.Header().Set("ETag", etag)
	}
	http.ServeContent(&slowWriter{ResponseWriter: w}, r, "file.bin", mod, bytes.NewReader(data))
}

func (s *versionedServer) replace(data []byte, etag string, mod time.Time) {
	s.mu.Lock()
	s.data, s.etag, s.modified = data, etag, mod
	s.mu.Unlock()
}

// slowWriter sends about 1 MB/s per connection so a download can be paused midway.
type slowWriter struct{ http.ResponseWriter }

func (w *slowWriter) Write(b []byte) (int, error) {
	n := 0
	for len(b) > 0 {
		c := min(len(b), 32<<10)
		k, err := w.ResponseWriter.Write(b[:c])
		n += k
		if err != nil {
			return n, err
		}
		b = b[c:]
		time.Sleep(30 * time.Millisecond)
	}
	return n, nil
}

func startVersioned(t *testing.T, data []byte) (*versionedServer, *httptest.Server) {
	vs := &versionedServer{data: data, etag: `"v1"`, modified: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
	srv := httptest.NewServer(vs)
	t.Cleanup(srv.Close)
	return vs, srv
}

func pauseMidway(t *testing.T, it *Item) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for it.View().Done < 512<<10 {
		if time.Now().After(deadline) {
			t.Fatalf("download didn't get going: %+v", it.View())
		}
		time.Sleep(20 * time.Millisecond)
	}
	it.Pause()
	it.Wait(5 * time.Second)
	if v := it.View(); v.Status != "Paused" || v.Done >= v.Size {
		t.Fatalf("expected a paused, unfinished download: %s %d/%d", v.Status, v.Done, v.Size)
	}
}

func TestResumeRefusesAFileThatChanged(t *testing.T) {
	data := randData(4 << 20)
	vs, srv := startVersioned(t, data)
	m, _ := newTestManager(t)
	it := m.Add(AddOptions{URL: srv.URL + "/file.bin", Connections: 4})
	pauseMidway(t, it)

	// the site publishes a new version of the same size while the download is paused
	vs.replace(randData(4<<20), `"v2"`, time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC))
	it.Start()
	v := awaitStatus(t, it, "Error", "Completed")
	if v.Status != "Error" || !strings.Contains(v.Error, "changed") {
		t.Fatalf("pieces of two different files must not be joined: %s %q", v.Status, v.Error)
	}
	it.lock()
	retry := it.retryAt
	it.unlock()
	if !retry.IsZero() {
		t.Fatal("a changed file must not be retried automatically")
	}
	if _, err := os.Stat(it.Path); err == nil {
		t.Fatal("a corrupt file was saved")
	}
}

func TestResumeWithUnreliableETagStillCompletes(t *testing.T) {
	// Load-balanced servers sometimes give the same file a different ETag on each machine.
	data := randData(4 << 20)
	vs, srv := startVersioned(t, data)
	m, _ := newTestManager(t)
	it := m.Add(AddOptions{URL: srv.URL + "/file.bin", Connections: 4})
	pauseMidway(t, it)
	vs.replace(data, `"other-machine"`, vs.modified)
	it.Start()
	v := awaitStatus(t, it, "Completed", "Error")
	if v.Status != "Completed" {
		t.Fatalf("same file, same date, different ETag should still finish: %s %q", v.Status, v.Error)
	}
	got, _ := os.ReadFile(it.Path)
	if !bytes.Equal(got, data) {
		t.Fatal("content differs")
	}
}

func TestResumeUnchangedSendsIfRange(t *testing.T) {
	data := randData(4 << 20)
	vs, srv := startVersioned(t, data)
	m, _ := newTestManager(t)
	it := m.Add(AddOptions{URL: srv.URL + "/file.bin", Connections: 4})
	pauseMidway(t, it)
	it.Start()
	if v := awaitStatus(t, it, "Completed", "Error"); v.Status != "Completed" {
		t.Fatalf("%s %q", v.Status, v.Error)
	}
	got, _ := os.ReadFile(it.Path)
	if !bytes.Equal(got, data) {
		t.Fatal("content differs")
	}
	vs.mu.Lock()
	n := vs.ifRange
	vs.mu.Unlock()
	if n == 0 {
		t.Fatal("range requests should carry If-Range")
	}
}

func TestFileChangedMessage(t *testing.T) {
	msg := FriendlyError(fmt.Errorf("x: %w", errFileChanged))
	if !strings.Contains(msg, "Restart") {
		t.Fatal(msg)
	}
}

func awaitStatus(t *testing.T, it *Item, want ...string) ItemView {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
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
