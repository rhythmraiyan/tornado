//go:build windows

package main

import "os"

// writeZoneIdentifier stores the Mark-of-the-Web in the file's NTFS alternate data stream.
// It silently does nothing on file systems without streams (FAT32, exFAT, network shares).
func writeZoneIdentifier(path, content string) {
	_ = os.WriteFile(path+":Zone.Identifier", []byte(content), 0o644)
}
