package main

import (
	"context"
	"html"
	"io"
	neturl "net/url"
	"regexp"
	"strings"
)

// Share links from cloud drives open a web page, not the file. IDM only gets these
// files through the browser; Tornado turns the link into the file's direct address,
// so pasting a Google Drive, Dropbox, MediaFire or GitHub link just works.

var (
	driveFileRe = regexp.MustCompile(`^/file/d/([\w-]{10,})`)
	githubBlob  = regexp.MustCompile(`^/([^/]+)/([^/]+)/blob/(.+)$`)
	driveFormRe = regexp.MustCompile(`(?s)<form[^>]*id="download-form"[^>]*action="([^"]+)"[^>]*>(.*?)</form>`)
	hiddenRe    = regexp.MustCompile(`<input[^>]*type="hidden"[^>]*>`)
	attrRe      = regexp.MustCompile(`\b(name|value)="([^"]*)"`)
	mediafireRe = regexp.MustCompile(`href="(https?://download\d*\.mediafire\.com/[^"]+)"`)
)

// directShareURL rewrites a share link whose direct address follows from the link alone.
// It returns "" for links it doesn't know, and needsPage when the address has to be read
// from the share page.
func directShareURL(raw string) (direct string, needsPage bool) {
	u, err := neturl.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return "", false
	}
	host := strings.ToLower(u.Hostname())
	switch {
	case host == "drive.google.com" || host == "docs.google.com":
		id := ""
		if m := driveFileRe.FindStringSubmatch(u.Path); m != nil {
			id = m[1]
		} else if u.Path == "/open" || u.Path == "/uc" {
			id = u.Query().Get("id")
		}
		if id == "" {
			return "", false // a folder, a Doc or something else: leave it alone
		}
		return "https://drive.usercontent.google.com/download?id=" + neturl.QueryEscape(id) + "&export=download&confirm=t", false
	case host == "www.dropbox.com" || host == "dropbox.com":
		if !strings.HasPrefix(u.Path, "/s/") && !strings.HasPrefix(u.Path, "/scl/fi/") {
			return "", false
		}
		q := u.Query()
		if q.Get("dl") == "1" {
			return "", false
		}
		q.Set("dl", "1")
		u.RawQuery = q.Encode()
		return u.String(), false
	case host == "github.com":
		if m := githubBlob.FindStringSubmatch(u.Path); m != nil {
			return "https://raw.githubusercontent.com/" + m[1] + "/" + m[2] + "/" + m[3], false
		}
	case host == "www.mediafire.com" || host == "mediafire.com":
		if strings.HasPrefix(u.Path, "/file/") || strings.HasPrefix(u.Path, "/file_premium/") || u.Path == "/" && u.RawQuery != "" {
			return raw, true
		}
	}
	return "", false
}

// driveFormURL reads the "Download anyway" form Google Drive shows for files too large
// to scan for viruses.
func driveFormURL(page string) string {
	m := driveFormRe.FindStringSubmatch(page)
	if m == nil {
		return ""
	}
	action, err := neturl.Parse(html.UnescapeString(m[1]))
	if err != nil || action.Scheme != "https" {
		return ""
	}
	q := neturl.Values{}
	for _, in := range hiddenRe.FindAllString(m[2], -1) {
		var name, value string
		for _, a := range attrRe.FindAllStringSubmatch(in, -1) {
			if a[1] == "name" {
				name = html.UnescapeString(a[2])
			} else {
				value = html.UnescapeString(a[2])
			}
		}
		if name != "" {
			q.Set(name, value)
		}
	}
	if q.Get("id") == "" {
		return ""
	}
	action.RawQuery = q.Encode()
	return action.String()
}

func mediafireLink(page string) string {
	if m := mediafireRe.FindStringSubmatch(page); m != nil {
		return html.UnescapeString(m[1])
	}
	return ""
}

// resolveShareLink returns the address to download for a link: the direct address for
// a known share link, else the link itself.
func (it *Item) resolveShareLink(ctx context.Context, raw string) string {
	direct, needsPage := directShareURL(raw)
	if direct == "" {
		return raw
	}
	page := direct
	if !needsPage {
		// Google Drive may still answer with its "can't scan for viruses" page: read it
		if !strings.Contains(direct, "drive.usercontent.google.com") {
			logf("%s share link → %s", it.logTag(), safeURL(direct))
			return direct
		}
	}
	body, ctype := it.fetchPage(ctx, page)
	if !strings.Contains(ctype, "html") {
		logf("%s share link → %s", it.logTag(), safeURL(direct))
		return direct // the file itself
	}
	var found string
	if needsPage {
		found = mediafireLink(body)
	} else {
		found = driveFormURL(body)
	}
	if found == "" {
		logf("%s couldn't find the file on the share page; using %s", it.logTag(), safeURL(direct))
		if needsPage {
			return raw
		}
		return direct
	}
	logf("%s share page → %s", it.logTag(), safeURL(found))
	return found
}

// fetchPage reads up to 2 MB of a page, with the download's own headers.
func (it *Item) fetchPage(ctx context.Context, raw string) (body, ctype string) {
	ctx = context.WithValue(ctx, probing{}, true)
	resp, err := it.request(ctx, raw, -1, -1)
	if err != nil {
		return "", ""
	}
	defer resp.Body.Close()
	ctype = strings.ToLower(resp.Header.Get("Content-Type"))
	if !strings.Contains(ctype, "html") {
		return "", ctype
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	return string(b), ctype
}
