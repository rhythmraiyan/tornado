package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDirectShareURL(t *testing.T) {
	cases := []struct{ in, want string }{
		{"https://drive.google.com/file/d/1AbCdEfGhIjKlMnOp/view?usp=sharing", "https://drive.usercontent.google.com/download?id=1AbCdEfGhIjKlMnOp&export=download&confirm=t"},
		{"https://drive.google.com/open?id=1AbCdEfGhIjKlMnOp", "https://drive.usercontent.google.com/download?id=1AbCdEfGhIjKlMnOp&export=download&confirm=t"},
		{"https://drive.google.com/uc?id=1AbCdEfGhIjKlMnOp&export=download", "https://drive.usercontent.google.com/download?id=1AbCdEfGhIjKlMnOp&export=download&confirm=t"},
		{"https://drive.google.com/drive/folders/1AbCdEfGhIjKlMnOp", ""},
		{"https://docs.google.com/document/d/1AbCdEfGhIjKlMnOp/edit", ""},
		{"https://www.dropbox.com/s/abc123/report.pdf?dl=0", "https://www.dropbox.com/s/abc123/report.pdf?dl=1"},
		{"https://www.dropbox.com/scl/fi/xyz/setup.exe?rlkey=k9&dl=0", "https://www.dropbox.com/scl/fi/xyz/setup.exe?dl=1&rlkey=k9"},
		{"https://www.dropbox.com/s/abc123/report.pdf?dl=1", ""},
		{"https://github.com/owner/repo/blob/main/docs/guide.pdf", "https://raw.githubusercontent.com/owner/repo/main/docs/guide.pdf"},
		{"https://github.com/owner/repo/releases/download/v1/app.zip", ""},
		{"https://www.mediafire.com/file/abc123/game.zip/file", "https://www.mediafire.com/file/abc123/game.zip/file"},
		{"https://example.com/file/d/1AbCdEfGhIjKlMnOp/view", ""},
	}
	for _, c := range cases {
		got, _ := directShareURL(c.in)
		if got != c.want {
			t.Errorf("%s\n got  %s\n want %s", c.in, got, c.want)
		}
	}
}

func TestDriveVirusScanPage(t *testing.T) {
	page := `<html><body><div class="uc-warning-caption">Google Drive can't scan this file for viruses.</div>
<form id="download-form" action="https://drive.usercontent.google.com/download" method="get"><input type="submit" id="uc-download-link" class="goog-inline-block jfk-button jfk-button-action" value="Download anyway"/><input type="hidden" name="id" value="1AbCdEfGhIjKlMnOp"><input type="hidden" name="export" value="download"><input type="hidden" name="confirm" value="t"><input type="hidden" name="uuid" value="5c4f-&amp;-9"></form></body></html>`
	got := driveFormURL(page)
	want := "https://drive.usercontent.google.com/download?confirm=t&export=download&id=1AbCdEfGhIjKlMnOp&uuid=5c4f-%26-9"
	if got != want {
		t.Fatalf("got %s\nwant %s", got, want)
	}
	if driveFormURL(`<form id="download-form" action="javascript:alert(1)"><input type="hidden" name="id" value="x"></form>`) != "" {
		t.Fatal("a non-https form action must be ignored")
	}
}

func TestMediafirePage(t *testing.T) {
	page := `<a class="input popsok" aria-label="Download file" href="https://download2391.mediafire.com/abc/xyz/game.zip" id="downloadButton">Download (1.2GB)</a>`
	if got := mediafireLink(page); got != "https://download2391.mediafire.com/abc/xyz/game.zip" {
		t.Fatal(got)
	}
}

func TestUnknownLinkIsLeftAlone(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("an ordinary link must not be fetched while resolving")
	}))
	defer srv.Close()
	it := &Item{Headers: map[string]string{}}
	if got := it.resolveShareLink(context.Background(), srv.URL+"/file.zip"); !strings.HasSuffix(got, "/file.zip") {
		t.Fatal(got)
	}
}
