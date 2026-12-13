package main

import (
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

// freshLogins gives a test its own empty login store.
func freshLogins(t *testing.T) {
	t.Setenv("APPDATA", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	loginsMu.Lock()
	siteLogins, loginsLoaded = nil, false
	loginsMu.Unlock()
	t.Cleanup(func() {
		loginsMu.Lock()
		siteLogins, loginsLoaded = nil, false
		loginsMu.Unlock()
	})
}

func TestSavedLoginIsUsedByItself(t *testing.T) {
	freshLogins(t)
	data := randData(1 << 20)
	srv := httptest.NewServer(&fileServer{data: data, ranges: true, needAuth: "ana:secret"})
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	rememberLogin(u.Hostname(), loginToken("ana", "secret"))
	m, _ := newTestManager(t)
	v := waitDone(t, m.Add(AddOptions{URL: srv.URL + "/private.pdf"}), 20*time.Second)
	if v.Status != "Completed" {
		t.Fatalf("the saved login should have been used: %s (%s)", v.Status, v.Error)
	}
	checkFile(t, v, data)
}

func TestRememberedLoginAnswersTheNextDownload(t *testing.T) {
	freshLogins(t)
	data := randData(1 << 20)
	srv := httptest.NewServer(&fileServer{data: data, ranges: true, needAuth: "ana:secret"})
	defer srv.Close()
	m, _ := newTestManager(t)
	first := m.Add(AddOptions{URL: srv.URL + "/a.pdf"})
	if v := waitDone(t, first, 20*time.Second); v.Status != "NeedsLogin" {
		t.Fatalf("first download should ask: %s", v.Status)
	}
	if err := m.SetLogin(first, "ana", "secret", true); err != nil {
		t.Fatal(err)
	}
	if v := waitDone(t, first, 20*time.Second); v.Status != "Completed" {
		t.Fatalf("%s: %s", v.Status, v.Error)
	}
	second := m.Add(AddOptions{URL: srv.URL + "/b.pdf"})
	if v := waitDone(t, second, 20*time.Second); v.Status != "Completed" {
		t.Fatalf("the second download from the same server shouldn't ask again: %s (%s)", v.Status, v.Error)
	}
	if l := listLogins(); len(l) != 1 || l[0]["user"] != "ana" || l[0]["pass"] != "" {
		t.Fatalf("list %v", l)
	}
}

func TestWrongSavedLoginAsksOnce(t *testing.T) {
	freshLogins(t)
	srv := httptest.NewServer(&fileServer{data: randData(1 << 16), ranges: true, needAuth: "ana:secret"})
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	rememberLogin(u.Hostname(), loginToken("ana", "old-password"))
	m, _ := newTestManager(t)
	v := waitDone(t, m.Add(AddOptions{URL: srv.URL + "/x.pdf"}), 20*time.Second)
	if v.Status != "NeedsLogin" {
		t.Fatalf("a refused saved login should end in asking the user, got %s", v.Status)
	}
}

func TestSavedLoginMatching(t *testing.T) {
	freshLogins(t)
	rememberLogin("Example.com", "tok")
	cases := map[string]string{"example.com": "tok", "files.example.com": "tok", "a.b.example.com": "tok",
		"example.org": "", "com": "", "notexample.com": ""}
	for host, want := range cases {
		if got := savedLoginFor(host); got != want {
			t.Errorf("%s: got %q want %q", host, got, want)
		}
	}
	rememberLogin("files.example.net", "sub")
	if savedLoginFor("example.net") != "" || savedLoginFor("www.example.net") != "" {
		t.Error("a subdomain's login must not answer its parent or siblings")
	}
	forgetLogin("example.com")
	if savedLoginFor("files.example.com") != "" {
		t.Error("forget didn't")
	}
}
