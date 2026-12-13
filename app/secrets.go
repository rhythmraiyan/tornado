package main

import (
	"encoding/base64"
	"encoding/json"
	"strings"
)

// Headers that carry credentials. They are never written to disk in plain text:
// on Windows they are encrypted with DPAPI (tied to the user's Windows account);
// elsewhere they are simply not persisted.
var secretHeaders = map[string]bool{"cookie": true, "authorization": true, "proxy-authorization": true,
	strings.ToLower(loginHeader): true, strings.ToLower(cookieJarHeader): true}

func isSecretHeader(k string) bool { return secretHeaders[strings.ToLower(k)] }

// isInternalHeader reports headers that only carry data for Tornado itself and must
// never be sent to a server as they are.
func isInternalHeader(k string) bool { return k == loginHeader || k == cookieJarHeader }

// prepareForSaveLocked splits Headers into SafeHeaders + Sealed. Caller holds it.mu.
func (it *Item) prepareForSaveLocked() {
	it.SafeHeaders = map[string]string{}
	secret := map[string]string{}
	for k, v := range it.Headers {
		if v == "" {
			continue
		}
		if isSecretHeader(k) {
			secret[k] = v
		} else {
			it.SafeHeaders[k] = v
		}
	}
	it.Sealed = ""
	if len(secret) > 0 && it.Status != "Completed" {
		b, _ := json.Marshal(secret)
		if enc, ok := sealBytes(b); ok {
			it.Sealed = base64.StdEncoding.EncodeToString(enc)
		}
	}
	if len(it.SafeHeaders) == 0 {
		it.SafeHeaders = nil
	}
}

// restoreAfterLoad rebuilds Headers from SafeHeaders + Sealed.
func (it *Item) restoreAfterLoad() {
	it.Headers = map[string]string{}
	for k, v := range it.SafeHeaders {
		if !isSecretHeader(k) { // older versions stored cookies here in plain text: drop them
			it.Headers[k] = v
		}
	}
	if it.Sealed != "" {
		if raw, err := base64.StdEncoding.DecodeString(it.Sealed); err == nil {
			if dec, ok := unsealBytes(raw); ok {
				var secret map[string]string
				if json.Unmarshal(dec, &secret) == nil {
					for k, v := range secret {
						it.Headers[k] = v
					}
				}
			}
		}
	}
}
