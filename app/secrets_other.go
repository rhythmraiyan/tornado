//go:build !windows && !(darwin && cgo)

package main

// No OS keychain integration on other platforms yet: secrets are not persisted.
func sealBytes([]byte) ([]byte, bool)   { return nil, false }
func unsealBytes([]byte) ([]byte, bool) { return nil, false }
