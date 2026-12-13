//go:build darwin

package main

import (
	"crypto/rand"
	"fmt"
	"time"

	"golang.org/x/sys/unix"
)

// writeZoneIdentifier marks a finished download as coming from the internet, the macOS
// way: the com.apple.quarantine attribute that browsers set. Gatekeeper then checks an
// app before it first runs, as for any browser download.
func writeZoneIdentifier(path, _ string) {
	_ = unix.Setxattr(path, "com.apple.quarantine", []byte(quarantineValue(time.Now())), 0)
}

func quarantineValue(t time.Time) string {
	var u [16]byte
	_, _ = rand.Read(u[:])
	u[6] = u[6]&0x0f | 0x40
	u[8] = u[8]&0x3f | 0x80
	return fmt.Sprintf("0081;%08x;Tornado;%X-%X-%X-%X-%X", t.Unix(), u[0:4], u[4:6], u[6:8], u[8:10], u[10:16])
}
