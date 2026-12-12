module github.com/rhythmraiyan/tornado/app

go 1.24

require (
	fyne.io/systray v1.12.2
	github.com/jchv/go-webview2 v0.0.0-20250406165304-0bcfea011047
	golang.org/x/sys v0.31.0
)

require (
	github.com/godbus/dbus/v5 v5.1.0 // indirect
	github.com/jchv/go-winloader v0.0.0-20250406163304-c1995be93bd1 // indirect
)

// Patched fork: COM init per UI thread, no log.Fatal, WebView2 visibility fix,
// hide-to-tray close handler, popup window styles. See third_party/go-webview2/PATCHES.md
replace github.com/jchv/go-webview2 => ../third_party/go-webview2
