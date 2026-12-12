package main

import (
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"hash"
	"strings"
	"sync"
)

// HTTP Digest login (RFC 7616 / 2617). Servers that refuse Basic login ask for this;
// IDM supports it and so does Tornado now. The username and password are kept in the
// sealed (encrypted) secret headers under loginHeader, which is never sent as is.
const loginHeader = "X-Tornado-Login"

type digestChallenge struct {
	mu        sync.Mutex
	realm     string
	nonce     string
	opaque    string
	algorithm string // MD5 | SHA-256 (optionally -sess)
	qop       string // "auth" or ""
	nc        int
}

func isDigest(wwwAuth string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(wwwAuth)), "digest ")
}

// parseDigest reads a WWW-Authenticate: Digest header. nil if it isn't one we can answer.
func parseDigest(h string) *digestChallenge {
	if !isDigest(h) {
		return nil
	}
	p := map[string]string{}
	rest := strings.TrimSpace(h)[len("digest "):]
	for rest != "" {
		rest = strings.TrimLeft(rest, " ,")
		eq := strings.IndexByte(rest, '=')
		if eq < 0 {
			break
		}
		k := strings.ToLower(strings.TrimSpace(rest[:eq]))
		rest = strings.TrimSpace(rest[eq+1:])
		var v string
		if strings.HasPrefix(rest, `"`) {
			end := 1
			for end < len(rest) && rest[end] != '"' {
				if rest[end] == '\\' {
					end++
				}
				end++
			}
			v = strings.ReplaceAll(rest[1:min(end, len(rest))], `\"`, `"`)
			rest = rest[min(end+1, len(rest)):]
		} else {
			end := strings.IndexByte(rest, ',')
			if end < 0 {
				end = len(rest)
			}
			v = strings.TrimSpace(rest[:end])
			rest = rest[end:]
		}
		p[k] = v
	}
	c := &digestChallenge{realm: p["realm"], nonce: p["nonce"], opaque: p["opaque"], algorithm: p["algorithm"]}
	if c.nonce == "" {
		return nil
	}
	if c.algorithm == "" {
		c.algorithm = "MD5"
	}
	switch strings.ToUpper(strings.TrimSuffix(strings.ToUpper(c.algorithm), "-SESS")) {
	case "MD5", "SHA-256":
	default:
		return nil
	}
	for _, q := range strings.Split(p["qop"], ",") {
		if strings.TrimSpace(q) == "auth" {
			c.qop = "auth"
		}
	}
	if p["qop"] != "" && c.qop == "" {
		return nil // only auth-int offered, which needs the body
	}
	return c
}

func (c *digestChallenge) hasher() func() hash.Hash {
	if strings.HasPrefix(strings.ToUpper(c.algorithm), "SHA-256") {
		return sha256.New
	}
	return md5.New
}

func hexOf(h func() hash.Hash, s string) string {
	x := h()
	x.Write([]byte(s))
	return hex.EncodeToString(x.Sum(nil))
}

// digestResponse computes the response value. Split out so it can be checked against RFC examples.
func digestResponse(h func() hash.Hash, sess bool, user, realm, pass, method, uri, nonce, nc, cnonce, qop string) string {
	ha1 := hexOf(h, user+":"+realm+":"+pass)
	if sess {
		ha1 = hexOf(h, ha1+":"+nonce+":"+cnonce)
	}
	ha2 := hexOf(h, method+":"+uri)
	if qop == "" {
		return hexOf(h, ha1+":"+nonce+":"+ha2)
	}
	return hexOf(h, ha1+":"+nonce+":"+nc+":"+cnonce+":"+qop+":"+ha2)
}

// authorization builds the Authorization header for one request.
func (c *digestChallenge) authorization(user, pass, method, uri string) string {
	c.mu.Lock()
	c.nc++
	nc := fmt.Sprintf("%08x", c.nc)
	c.mu.Unlock()
	cnonce := randToken()[:16]
	sess := strings.HasSuffix(strings.ToUpper(c.algorithm), "-SESS")
	resp := digestResponse(c.hasher(), sess, user, c.realm, pass, method, uri, c.nonce, nc, cnonce, c.qop)
	var b strings.Builder
	fmt.Fprintf(&b, `Digest username="%s", realm="%s", nonce="%s", uri="%s", algorithm=%s, response="%s"`,
		quoteEsc(user), quoteEsc(c.realm), quoteEsc(c.nonce), quoteEsc(uri), c.algorithm, resp)
	if c.qop != "" {
		fmt.Fprintf(&b, `, qop=%s, nc=%s, cnonce="%s"`, c.qop, nc, cnonce)
	}
	if c.opaque != "" {
		fmt.Fprintf(&b, `, opaque="%s"`, quoteEsc(c.opaque))
	}
	return b.String()
}

func quoteEsc(s string) string { return strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) }

// loginFromHeaders returns the stored username and password, if any.
func loginFromHeaders(h map[string]string) (user, pass string, ok bool) {
	raw, err := base64.StdEncoding.DecodeString(h[loginHeader])
	if err != nil || len(raw) == 0 {
		return "", "", false
	}
	u, p, found := strings.Cut(string(raw), ":")
	return u, p, found
}
