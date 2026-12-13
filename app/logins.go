package main

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
)

// Saved site logins (IDM's Site Manager): a username and password remembered for a
// server, used by itself the next time that server asks. Passwords are sealed with
// DPAPI on Windows; where sealing isn't available they live only until Tornado quits.

var (
	loginsMu     sync.Mutex
	siteLogins   map[string]string // host → base64("user:pass")
	loginsLoaded bool
)

func loginsFile() string { return filepath.Join(dataDir(), "logins.json") }

func loadLoginsLocked() {
	if loginsLoaded {
		return
	}
	loginsLoaded = true
	siteLogins = map[string]string{}
	b, err := os.ReadFile(loginsFile())
	if err != nil {
		return
	}
	var stored map[string]string // host → sealed token
	if json.Unmarshal(b, &stored) != nil {
		return
	}
	for host, sealed := range stored {
		raw, err := base64.StdEncoding.DecodeString(sealed)
		if err != nil {
			continue
		}
		if tok, ok := unsealBytes(raw); ok {
			siteLogins[host] = string(tok)
		}
	}
}

func saveLoginsLocked() {
	stored := map[string]string{}
	for host, tok := range siteLogins {
		if enc, ok := sealBytes([]byte(tok)); ok {
			stored[host] = base64.StdEncoding.EncodeToString(enc)
		}
	}
	if len(stored) == 0 {
		_ = os.Remove(loginsFile())
		return
	}
	b, _ := json.MarshalIndent(stored, "", "  ")
	_ = writeFileAtomic(loginsFile(), b)
}

func normHost(h string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), ".")
}

// rememberLogin saves a login token for a server.
func rememberLogin(host, tok string) {
	host = normHost(host)
	if host == "" || tok == "" {
		return
	}
	loginsMu.Lock()
	defer loginsMu.Unlock()
	loadLoginsLocked()
	siteLogins[host] = tok
	saveLoginsLocked()
}

func forgetLogin(host string) {
	loginsMu.Lock()
	defer loginsMu.Unlock()
	loadLoginsLocked()
	delete(siteLogins, normHost(host))
	saveLoginsLocked()
}

// savedLoginFor finds the login for a server: its own, else one saved for a parent
// domain (a login for example.com also answers files.example.com).
func savedLoginFor(host string) string {
	host = normHost(host)
	if host == "" {
		return ""
	}
	loginsMu.Lock()
	defer loginsMu.Unlock()
	loadLoginsLocked()
	for h := host; h != ""; {
		if tok := siteLogins[h]; tok != "" {
			return tok
		}
		i := strings.IndexByte(h, '.')
		if i < 0 || !strings.Contains(h[i+1:], ".") {
			break // never match a bare top-level domain like "com"
		}
		h = h[i+1:]
	}
	return ""
}

// listLogins returns saved servers and usernames (never passwords).
func listLogins() []map[string]string {
	loginsMu.Lock()
	defer loginsMu.Unlock()
	loadLoginsLocked()
	out := []map[string]string{}
	for host, tok := range siteLogins {
		user := ""
		if raw, err := base64.StdEncoding.DecodeString(tok); err == nil {
			user, _, _ = strings.Cut(string(raw), ":")
		}
		out = append(out, map[string]string{"host": host, "user": user})
	}
	sort.Slice(out, func(i, j int) bool { return out[i]["host"] < out[j]["host"] })
	return out
}

func loginToken(user, pass string) string {
	return base64.StdEncoding.EncodeToString([]byte(user + ":" + pass))
}

// writeFileAtomic replaces a file in one step, so a crash never leaves half of it.
func writeFileAtomic(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+"-*.tmp")
	if err != nil {
		return err
	}
	_, werr := f.Write(b)
	cerr := f.Close()
	if werr != nil || cerr != nil {
		os.Remove(f.Name())
		if werr != nil {
			return werr
		}
		return cerr
	}
	if err := os.Rename(f.Name(), path); err != nil {
		os.Remove(f.Name())
		return err
	}
	return nil
}
