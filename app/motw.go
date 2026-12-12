package main

import (
	"net/url"
	"strings"
)

// zoneIdentifier builds the Mark-of-the-Web that browsers attach to downloaded files
// (the Zone.Identifier stream). With it, Windows SmartScreen checks programs before they
// run and Office opens documents in Protected View, exactly as for a browser download.
// Query strings and fragments are dropped: they often carry access tokens.
func zoneIdentifier(hostURL, referrer string) string {
	var b strings.Builder
	b.WriteString("[ZoneTransfer]\r\nZoneId=3\r\n")
	if u := stripQuery(referrer); u != "" {
		b.WriteString("ReferrerUrl=" + u + "\r\n")
	}
	if u := stripQuery(hostURL); u != "" {
		b.WriteString("HostUrl=" + u + "\r\n")
	}
	return b.String()
}

func stripQuery(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	u.RawQuery, u.Fragment, u.User = "", "", nil
	return u.String()
}

// markDownloaded tags a finished file as coming from the internet.
func (it *Item) markDownloaded() {
	it.lock()
	p, src, ref := it.Path, it.FinalURL, it.Headers["Referer"]
	if src == "" {
		src = it.URL
	}
	if ref == "" {
		ref = it.PageURL
	}
	it.unlock()
	if p != "" {
		writeZoneIdentifier(p, zoneIdentifier(src, ref))
	}
}
