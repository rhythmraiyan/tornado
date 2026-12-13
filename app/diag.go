package main

import (
	"fmt"
	"os"
	"sync"
	"time"
)

// Download diagnostics for tornado.log. Enough to tell why a download stopped, failed or
// couldn't resume (what the server answered, each dropped connection, the real error),
// without secrets: links are logged without their query string, never cookies or logins.
var logMu sync.Mutex

func logf(format string, a ...any) {
	logMu.Lock()
	defer logMu.Unlock()
	fmt.Fprintf(os.Stderr, time.Now().Format("2006-01-02 15:04:05 ")+format+"\n", a...)
}

// logTagLocked names a download in the log. Caller holds it.mu.
func (it *Item) logTagLocked() string {
	return fmt.Sprintf("[%s %q]", it.ID, trunc(it.DisplayName(), 60))
}

func (it *Item) logTag() string {
	it.lock()
	defer it.unlock()
	return it.logTagLocked()
}

func safeURL(raw string) string {
	if u := stripQuery(raw); u != "" {
		return trunc(u, 200)
	}
	return "(not a web link)"
}
