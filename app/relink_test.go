package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// signedServer works like Google Drive or a file host: /get redirects to a signed address
// that stops working once a newer one has been handed out (as when a signature expires).
type signedServer struct {
	files *fileServer
	gen   atomic.Int32
}

func (s *signedServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/get" {
		http.Redirect(w, r, fmt.Sprintf("/cdn/big.bin?sig=%d", s.gen.Load()), http.StatusFound)
		return
	}
	if strings.HasPrefix(r.URL.Path, "/cdn/") {
		if r.URL.Query().Get("sig") != fmt.Sprint(s.gen.Load()) {
			http.Error(w, "expired", http.StatusForbidden)
			return
		}
		s.files.ServeHTTP(&expiringWriter{ResponseWriter: w, s: s, gen: s.gen.Load()}, r)
		return
	}
	http.NotFound(w, r)
}

// expiringWriter cuts a transfer off once its signed address has expired.
type expiringWriter struct {
	http.ResponseWriter
	s   *signedServer
	gen int32
}

func (e *expiringWriter) Write(b []byte) (int, error) {
	if e.s.gen.Load() != e.gen {
		panic(http.ErrAbortHandler)
	}
	return e.ResponseWriter.Write(b)
}

func TestResumeAfterSignedAddressExpired(t *testing.T) {
	data := randData(4 << 20)
	ss := &signedServer{files: &fileServer{data: data, ranges: true, perConnBS: 1 << 20}}
	srv := httptest.NewServer(ss)
	defer srv.Close()
	m, _ := newTestManager(t)
	it := m.Add(AddOptions{URL: srv.URL + "/get", Connections: 4})
	time.Sleep(500 * time.Millisecond)
	it.Pause()
	it.Wait(5 * time.Second)
	ss.gen.Add(1) // the address Tornado was given has expired while paused
	m.Resume(it)
	v := waitDone(t, it, 30*time.Second)
	if v.Status != "Completed" {
		t.Fatalf("resume after the signed address expired: %s: %s", v.Status, v.Error)
	}
	checkFile(t, v, data)
}

func TestSignedAddressExpiresWhileDownloading(t *testing.T) {
	data := randData(4 << 20)
	ss := &signedServer{files: &fileServer{data: data, ranges: true, perConnBS: 512 << 10}}
	srv := httptest.NewServer(ss)
	defer srv.Close()
	m, _ := newTestManager(t)
	it := m.Add(AddOptions{URL: srv.URL + "/get", Connections: 4})
	time.Sleep(700 * time.Millisecond)
	ss.gen.Add(1) // expires mid-download: transfers are cut off and new ones get 403
	// the app's background loop starts scheduled retries; tick the way it does
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(200 * time.Millisecond):
				m.Tick()
			}
		}
	}()
	deadline := time.Now().Add(40 * time.Second)
	v := it.View()
	for time.Now().Before(deadline) && v.Status != "Completed" && !(v.Status == "Error" && v.Note == "") {
		time.Sleep(100 * time.Millisecond)
		v = it.View()
	}
	if v.Status != "Completed" {
		t.Fatalf("%s: %s", v.Status, v.Error)
	}
	checkFile(t, v, data)
}
