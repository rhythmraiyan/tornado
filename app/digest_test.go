package main

import (
	"crypto/md5"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// RFC 2617 section 3.5 example.
func TestDigestRFC2617Vector(t *testing.T) {
	got := digestResponse(md5.New, false, "Mufasa", "testrealm@host.com", "Circle Of Life", "GET", "/dir/index.html",
		"dcd98b7102dd2f0e8b11d0f600bfb0c093", "00000001", "0a4f113b", "auth")
	if got != "6629fae49393a05397450978507c4ef1" {
		t.Fatalf("got %s", got)
	}
}

func TestParseDigestChallenge(t *testing.T) {
	c := parseDigest(`Digest realm="files, inc", qop="auth,auth-int", nonce="abc\"d", opaque="xyz", algorithm=SHA-256`)
	if c == nil || c.realm != "files, inc" || c.nonce != `abc"d` || c.qop != "auth" || c.opaque != "xyz" || c.algorithm != "SHA-256" {
		t.Fatalf("parsed %+v", c)
	}
	if parseDigest(`Basic realm="x"`) != nil || parseDigest(`Digest realm="x", nonce="n", qop="auth-int"`) != nil {
		t.Fatal("must refuse what it can't answer")
	}
}

// digestServer accepts only a correct Digest login, checked the way a server does.
type digestServer struct {
	fileServer
	user, pass, realm, nonce string
}

func (s *digestServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := r.Header.Get("Authorization")
	if !strings.HasPrefix(h, "Digest ") {
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Digest realm="%s", qop="auth", nonce="%s", opaque="o1"`, s.realm, s.nonce))
		w.WriteHeader(401)
		return
	}
	p := map[string]string{}
	for _, kv := range strings.Split(strings.TrimPrefix(h, "Digest "), ", ") {
		k, v, _ := strings.Cut(kv, "=")
		p[k] = strings.Trim(v, `"`)
	}
	want := digestResponse(md5.New, false, s.user, s.realm, s.pass, r.Method, p["uri"], s.nonce, p["nc"], p["cnonce"], "auth")
	if p["username"] != s.user || p["response"] != want || p["uri"] != r.URL.RequestURI() || p["opaque"] != "o1" {
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Digest realm="%s", qop="auth", nonce="%s", opaque="o1"`, s.realm, s.nonce))
		w.WriteHeader(401)
		return
	}
	s.fileServer.ServeHTTP(w, r)
}

func TestDigestLogin(t *testing.T) {
	data := randData(3 << 20)
	ds := &digestServer{fileServer: fileServer{data: data, ranges: true}, user: "ana", pass: "s3cret", realm: "vault", nonce: "n0nce"}
	srv := httptest.NewServer(ds)
	defer srv.Close()
	m, _ := newTestManager(t)
	it := m.Add(AddOptions{URL: srv.URL + "/private/report.pdf?v=2", Connections: 4})
	v := waitDone(t, it, 10*time.Second)
	if v.Status != "NeedsLogin" {
		t.Fatalf("expected a login request, got %s", v.Status)
	}
	if err := m.SetLogin(it, "ana", "wrong", false); err != nil {
		t.Fatal(err)
	}
	if v = waitDone(t, it, 10*time.Second); v.Status != "NeedsLogin" {
		t.Fatalf("wrong password must ask again, got %s %s", v.Status, v.Error)
	}
	if err := m.SetLogin(it, "ana", "s3cret", false); err != nil {
		t.Fatal(err)
	}
	v = waitDone(t, it, 20*time.Second)
	if v.Status != "Completed" {
		t.Fatalf("status %s: %s", v.Status, v.Error)
	}
	checkFile(t, v, data)
	it.lock()
	_, leftover := it.Headers[loginHeader]
	it.unlock()
	if leftover {
		t.Fatal("login must be forgotten once the download is complete")
	}
}
