//go:build darwin && cgo

package main

/*
#cgo LDFLAGS: -framework Security -framework CoreFoundation
#include <Security/Security.h>

static CFMutableDictionaryRef tq(void) {
	CFMutableDictionaryRef q = CFDictionaryCreateMutable(NULL, 0, &kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
	CFDictionarySetValue(q, kSecClass, kSecClassGenericPassword);
	CFDictionarySetValue(q, kSecAttrService, CFSTR("Tornado"));
	CFDictionarySetValue(q, kSecAttrAccount, CFSTR("secrets-key"));
	return q;
}

// 0..n: the key's length; -1: no key yet; -2: the Keychain refused
static int tornado_key_get(unsigned char *out, int max) {
	CFMutableDictionaryRef q = tq();
	CFDictionarySetValue(q, kSecReturnData, kCFBooleanTrue);
	CFDictionarySetValue(q, kSecMatchLimit, kSecMatchLimitOne);
	CFTypeRef res = NULL;
	OSStatus st = SecItemCopyMatching(q, &res);
	CFRelease(q);
	if (st == errSecItemNotFound) return -1;
	if (st != errSecSuccess || res == NULL) return -2;
	CFIndex n = CFDataGetLength((CFDataRef)res);
	if (n > max) { CFRelease(res); return -2; }
	CFDataGetBytes((CFDataRef)res, CFRangeMake(0, n), out);
	CFRelease(res);
	return (int)n;
}

static int tornado_key_put(const unsigned char *key, int n) {
	CFMutableDictionaryRef q = tq();
	CFDataRef d = CFDataCreate(NULL, key, n);
	CFDictionarySetValue(q, kSecValueData, d);
	CFDictionarySetValue(q, kSecAttrLabel, CFSTR("Tornado download manager"));
	CFDictionarySetValue(q, kSecAttrAccessible, kSecAttrAccessibleAfterFirstUnlock);
	OSStatus st = SecItemAdd(q, NULL);
	CFRelease(d);
	CFRelease(q);
	return st == errSecSuccess ? 0 : (int)st;
}
*/
import "C"

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"sync"
	"unsafe"
)

// Secrets (cookies, passwords) are sealed with AES-256-GCM under a key kept in the
// user's Keychain, the macOS counterpart of DPAPI: only this user, logged in, can read them.
var (
	keyOnce sync.Once
	keyAEAD cipher.AEAD
)

func secretsAEAD() cipher.AEAD {
	keyOnce.Do(func() {
		buf := make([]byte, 64)
		n := C.tornado_key_get((*C.uchar)(unsafe.Pointer(&buf[0])), C.int(len(buf)))
		var key []byte
		switch {
		case n == 32:
			key = buf[:32]
		case n == -1:
			key = make([]byte, 32)
			if _, err := rand.Read(key); err != nil {
				return
			}
			if C.tornado_key_put((*C.uchar)(unsafe.Pointer(&key[0])), 32) != 0 {
				return
			}
		default:
			return // the Keychain refused: secrets stay in memory only
		}
		if b, err := aes.NewCipher(key); err == nil {
			keyAEAD, _ = cipher.NewGCM(b)
		}
	})
	return keyAEAD
}

func sealBytes(plain []byte) ([]byte, bool) {
	a := secretsAEAD()
	if a == nil {
		return nil, false
	}
	nonce := make([]byte, a.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, false
	}
	return a.Seal(nonce, nonce, plain, []byte("Tornado download manager v2")), true
}

func unsealBytes(enc []byte) ([]byte, bool) {
	a := secretsAEAD()
	if a == nil || len(enc) < a.NonceSize() {
		return nil, false
	}
	out, err := a.Open(nil, enc[:a.NonceSize()], enc[a.NonceSize():], []byte("Tornado download manager v2"))
	return out, err == nil
}
