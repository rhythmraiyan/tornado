package main

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestExpandBatch(t *testing.T) {
	cases := []struct {
		in    string
		n     int
		first string
		last  string
	}{
		{"https://s.com/img[001-120].jpg", 120, "https://s.com/img001.jpg", "https://s.com/img120.jpg"},
		{"https://s.com/img[1-12].jpg", 12, "https://s.com/img1.jpg", "https://s.com/img12.jpg"},
		{"https://s.com/part[a-f].rar", 6, "https://s.com/parta.rar", "https://s.com/partf.rar"},
		{"https://s.com/s[1-3]/e[01-10].mp4", 30, "https://s.com/s1/e01.mp4", "https://s.com/s3/e10.mp4"},
		{"https://s.com/x[5-3].bin", 3, "https://s.com/x5.bin", "https://s.com/x3.bin"},
		{"https://s.com/a?filter[0]=x", 1, "https://s.com/a?filter[0]=x", "https://s.com/a?filter[0]=x"},
		{"http://[::1]:8080/file.zip", 1, "http://[::1]:8080/file.zip", "http://[::1]:8080/file.zip"},
	}
	for _, c := range cases {
		got, err := ExpandBatch(c.in)
		if err != nil {
			t.Fatalf("%s: %v", c.in, err)
		}
		if len(got) != c.n || got[0] != c.first || got[len(got)-1] != c.last {
			t.Fatalf("%s: got %d links %q … %q", c.in, len(got), got[0], got[len(got)-1])
		}
	}
	if _, err := ExpandBatch("https://s.com/[1-99999].jpg"); err == nil || !strings.Contains(err.Error(), "more than") {
		t.Fatalf("huge range must be refused, got %v", err)
	}
	if _, err := ExpandBatch("https://s.com/[a-Z].jpg"); err == nil {
		t.Fatal("mixed-case letter range must be refused")
	}
}

func TestBatchAddThroughAPI(t *testing.T) {
	m, _ := newTestManager(t)
	srv := &Server{m: m, shell: &fakeShell{}}
	got := callAPI(t, srv, "add", `{"urls":"https://example.com/ep[01-05].mp4","paused":true}`)
	if got["added"] != float64(5) {
		t.Fatalf("expected 5 downloads, got %v", got)
	}
	if n := len(m.Items()); n != 5 {
		t.Fatalf("%d items in the list", n)
	}
	if m.Items()[4].URL != "https://example.com/ep05.mp4" {
		t.Fatalf("last link %s", m.Items()[4].URL)
	}
}

// callAPI posts to the UI API the way the app's own window does.
func callAPI(t *testing.T, srv *Server, name, body string) map[string]any {
	t.Helper()
	req := httptest.NewRequest("POST", "http://127.0.0.1:47321/api/"+name, strings.NewReader(body))
	req.Host = "127.0.0.1:47321"
	req.Header.Set("X-Tornado-Token", uiToken)
	rec := httptest.NewRecorder()
	srv.handleAPI(rec, req)
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s: bad reply %q", name, rec.Body.String())
	}
	return out
}

func TestCommandLine(t *testing.T) {
	c := parseCLI([]string{"--add", "https://a.com/x[1-3].zip", "--folder", "/tmp/dl", "--paused", "https://b.com/y.iso", "not-a-link"})
	if len(c.URLs) != 2 || c.Folder != "/tmp/dl" || !c.Paused {
		t.Fatalf("parsed %+v", c)
	}
	m, _ := newTestManager(t)
	n, err := m.addFromCLI(c)
	if err != nil || n != 4 {
		t.Fatalf("added %d (%v), want 4", n, err)
	}
	for _, it := range m.Items() {
		if it.Folder != "/tmp/dl" || it.View().Status != "Paused" {
			t.Fatalf("item %s: folder %s status %s", it.URL, it.Folder, it.View().Status)
		}
	}
	if v := parseCLI([]string{"https://youtu.be/abc"}); len(v.URLs) != 1 {
		t.Fatal("bare link")
	}
}
