package main

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

// A server like a real one far away: every new connection and every request costs a
// round trip, and each connection is capped (as CDNs and file hosts do).
type wanServer struct {
	fs  *fileServer
	rtt time.Duration
}

func (s *wanServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	time.Sleep(s.rtt) // request → first response byte
	s.fs.ServeHTTP(w, r)
}

func newWAN(t testing.TB, size int, rtt time.Duration, perConn int) *httptest.Server {
	srv := httptest.NewUnstartedServer(&wanServer{fs: &fileServer{data: randData(size), ranges: true, perConnBS: perConn}, rtt: rtt})
	srv.Config.ConnState = func(c net.Conn, st http.ConnState) {
		if st == http.StateNew {
			time.Sleep(rtt) // TCP handshake (TLS would add one or two more)
		}
	}
	srv.Start()
	return srv
}

// TORNADO_BENCH=1 go test -run TestBench -v
func TestBenchStartAndSpeed(t *testing.T) {
	if os.Getenv("TORNADO_BENCH") == "" {
		t.Skip("set TORNADO_BENCH=1")
	}
	rtt := 80 * time.Millisecond
	for _, c := range []struct {
		name    string
		size    int
		perConn int
	}{{"100 KB", 100 << 10, 2 << 20}, {"5 MB", 5 << 20, 2 << 20}, {"60 MB", 60 << 20, 2 << 20}} {
		srv := newWAN(t, c.size, rtt, c.perConn)
		m, _ := newTestManager(t)
		start := time.Now()
		it := m.Add(AddOptions{URL: srv.URL + "/f.bin", Connections: 8})
		var first time.Duration
		for {
			v := it.View()
			if first == 0 && v.Done > 0 {
				first = time.Since(start)
			}
			if v.Status == "Completed" || v.Status == "Error" {
				break
			}
			time.Sleep(2 * time.Millisecond)
		}
		total := time.Since(start)
		single := 2*rtt + time.Duration(float64(c.size)/float64(c.perConn)*float64(time.Second))
		fmt.Printf("BENCH %-7s first byte %5dms  total %6dms  (one connection would take %6dms)\n",
			c.name, first.Milliseconds(), total.Milliseconds(), single.Milliseconds())
		srv.Close()
	}
}

// The probe's answer is the first part of the download: a small file takes one request,
// not a look followed by a second connection.
func TestSmallFileTakesOneRequest(t *testing.T) {
	for _, c := range []struct {
		name string
		fs   *fileServer
		max  int32
	}{
		{"ranges", &fileServer{data: randData(200 << 10), ranges: true}, 1},
		{"200 for bytes=0- (checks the last byte too)", &fileServer{data: randData(200 << 10), ranges: true, fullFor0: true}, 2},
		{"no ranges", &fileServer{data: randData(200 << 10)}, 2},
	} {
		srv := httptest.NewServer(c.fs)
		m, _ := newTestManager(t)
		v := waitDone(t, m.Add(AddOptions{URL: srv.URL + "/small.bin", Connections: 8}), 20*time.Second)
		if v.Status != "Completed" {
			t.Fatalf("%s: %s %s", c.name, v.Status, v.Error)
		}
		checkFile(t, v, c.fs.data)
		if n := c.fs.requests.Load(); n > c.max {
			t.Errorf("%s: %d requests, want at most %d", c.name, n, c.max)
		}
		srv.Close()
	}
}
