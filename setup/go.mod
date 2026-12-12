module github.com/rhythmraiyan/tornado/setup

go 1.24

require (
	github.com/jchv/go-webview2 v0.0.0-20250406165304-0bcfea011047
	golang.org/x/sys v0.31.0
)

require github.com/jchv/go-winloader v0.0.0-20250406163304-c1995be93bd1 // indirect

replace github.com/jchv/go-webview2 => ../third_party/go-webview2
