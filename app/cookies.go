package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
)

// cookieJarHeader holds the browser's cookies for a video download with their real
// domains, paths and flags (JSON from the extension). It is sealed like any secret and
// never sent as a header: it becomes the cookies.txt that yt-dlp reads, which is far more
// accurate than rebuilding one from a Cookie header (sign-in cookies set on
// accounts.google.com or .youtube.com, host-only cookies, Secure flags…).
const cookieJarHeader = "X-Tornado-Cookies"

// jarCookie is one cookie as the extension sends it (short keys keep the payload small).
type jarCookie struct {
	Domain   string  `json:"d"`
	Path     string  `json:"p"`
	Secure   bool    `json:"s"`
	HostOnly bool    `json:"h"`
	Expires  float64 `json:"e"` // seconds since 1970; 0 for a session cookie
	Name     string  `json:"n"`
	Value    string  `json:"v"`
}

const maxJarBytes = 256 << 10

// cleanCookieJar checks a jar from the extension and returns it in canonical form, or ""
// when it is unusable.
func cleanCookieJar(raw string) string {
	if raw == "" || len(raw) > maxJarBytes {
		return ""
	}
	var in []jarCookie
	if json.Unmarshal([]byte(raw), &in) != nil {
		return ""
	}
	var out []jarCookie
	for _, c := range in {
		c.Domain = strings.TrimSpace(c.Domain)
		if c.Domain == "" || c.Name == "" || strings.ContainsAny(c.Domain+c.Name+c.Value+c.Path, "\t\r\n") {
			continue
		}
		if c.Path == "" {
			c.Path = "/"
		}
		out = append(out, c)
		if len(out) >= 300 {
			break
		}
	}
	if len(out) == 0 {
		return ""
	}
	b, _ := json.Marshal(out)
	return string(b)
}

// netscapeCookies renders a jar as a Netscape cookies.txt.
func netscapeCookies(raw string) string {
	var jar []jarCookie
	if json.Unmarshal([]byte(raw), &jar) != nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("# Netscape HTTP Cookie File\n")
	session := time.Now().Add(24 * time.Hour).Unix()
	n := 0
	for _, c := range jar {
		if c.Domain == "" || c.Name == "" || strings.ContainsAny(c.Domain+c.Name+c.Value+c.Path, "\t\r\n") {
			continue
		}
		domain, sub := c.Domain, "TRUE"
		if c.HostOnly {
			domain, sub = strings.TrimPrefix(domain, "."), "FALSE"
		} else if !strings.HasPrefix(domain, ".") {
			domain = "." + domain
		}
		exp := int64(c.Expires)
		if exp <= 0 {
			exp = session
		}
		path := c.Path
		if path == "" {
			path = "/"
		}
		fmt.Fprintf(&b, "%s\t%s\t%s\t%s\t%d\t%s\t%s\n", domain, sub, path, strings.ToUpper(fmt.Sprint(c.Secure)), exp, c.Name, c.Value)
		n++
	}
	if n == 0 {
		return ""
	}
	return b.String()
}

// writeCookieJar writes the jar to a private temporary cookies.txt and returns its path.
func writeCookieJar(raw string) string {
	txt := netscapeCookies(raw)
	if txt == "" {
		return ""
	}
	f, err := os.CreateTemp("", "tornado-cookies-*.txt")
	if err != nil {
		return ""
	}
	defer f.Close()
	if _, err := f.WriteString(txt); err != nil {
		os.Remove(f.Name())
		return ""
	}
	return f.Name()
}
