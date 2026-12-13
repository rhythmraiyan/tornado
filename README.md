<p align="center"><img src="app/ui/icon.png" width="96" alt="Tornado"></p>

<h1 align="center">Tornado</h1>
<p align="center"><b>A fast, free, open-source download manager for Windows and macOS.</b><br>
Multi-connection downloads, pause and resume, videos from 1,800+ sites, and a browser extension. No ads, no trial, no nag screens.</p>

<p align="center"><img src="docs/screenshots/main-light.png" width="820" alt="Tornado main window"></p>

## Features

- **Up to 32 connections per file** with dynamic splitting: when one part finishes, it takes over half of the slowest remaining part.
- **Pause and resume**, even after a reboot, when the server supports it. Automatic retries when it doesn't.
- **Videos** from YouTube, Facebook, Instagram, TikTok, X, Vimeo, HLS/DASH streams and [1,800+ sites](https://github.com/yt-dlp/yt-dlp/blob/master/supportedsites.md), powered by yt-dlp with bundled Deno and FFmpeg.
- **Browser extension** (Chrome, Edge, Brave, Firefox): catches downloads, adds a floating *Download video* button on any page, detects streams, and offers right-click *Download all links*.
- **Download File Info dialog** for browser downloads: rename, pick a folder, start now or later, with duplicate warnings.
- **Progress window per download** with a live part map, plus a *Download complete* window.
- **Polite and resilient**: honours `Retry-After` on 429/503, retries dropped connections, per-download and global speed limits that add up exactly across connections.
- **Password-protected downloads**: asks for a username and password on HTTP 401.
- **Secure by default**: cookies and passwords are encrypted with Windows DPAPI and wiped when a download finishes; optional Microsoft Defender scan of every finished file.
- **Auto-updates** for Tornado (from GitHub Releases, silent reinstall, checksum-verified before it runs) and a daily video-engine update.
- **Batch downloads**: put a range in a link, like `img[001-120].jpg` or `part[a-f].rar`, to add a whole numbered series at once.
- **Basic and Digest logins**: the password is kept encrypted and never sent in plain Basic form to a server that asks for Digest.
- **Marked like browser downloads**: finished files carry the Windows Mark-of-the-Web, so SmartScreen and Office Protected View still protect you.
- **Browser control**: hold **Alt** while clicking a link to let the browser download it, turn catching off per site from the extension popup, and press **Alt+Shift+D** to download the video on the page.
- **Command line** for scripts and other apps:

  ```
  Tornado.exe https://example.com/file.zip
  Tornado.exe --add "https://example.com/ep[01-10].mp4" --folder D:\Shows --paused
  Tornado.exe --video https://youtu.be/... --quality 720p
  ```
- **Queue, scheduler, and "when done: sleep / shut down / quit".**
- **Refresh expired links** without losing progress: paste a new link, or let Tornado catch it from the browser.
- Link grabber, clipboard watcher, speed limit, proxy (system / HTTP / SOCKS5), category folders, SHA-256 checksums.
- Native Windows app (Go + WebView2), per-user install with **no admin rights**, light and dark mode.

| Progress | Complete | Video button |
|---|---|---|
| <img src="docs/screenshots/progress.png" width="260"> | <img src="docs/screenshots/complete.png" width="260"> | <img src="docs/screenshots/video-button.png" width="260"> |

## Install

Download `Tornado-Setup-x.y.z.exe` from [Releases](../../releases) and run it.

> Windows SmartScreen may warn about an unknown publisher until releases are code-signed. Click **More info → Run anyway**.

Then add the extension: open Tornado → **Browser Extension** and follow the steps (about a minute).

### macOS (11 Big Sur or later, Apple silicon and Intel)

Download `Tornado-x.y.z-mac.dmg` from [Releases](../../releases), open it and drag **Tornado** to **Applications**.

> Until releases are signed with an Apple Developer ID, macOS says it can't check Tornado for malware. The first time, **right-click Tornado → Open → Open** (on macOS 15 and later: open it once, then **System Settings → Privacy & Security → Open Anyway**). After that it opens normally.

Tornado lives in the menu bar. The extension works the same in Chrome, Edge, Brave and Firefox on a Mac (Safari is not supported yet).

## Build from source

Requirements: **Go 1.24+** on Windows.

```powershell
git clone https://github.com/rhythmraiyan/tornado
cd tornado
powershell -ExecutionPolicy Bypass -File scripts\build.ps1
# -> dist\Tornado-Setup-<version>.exe
```

Use `-SkipTools` for a fast build without yt-dlp, Deno and FFmpeg.

On a Mac (Go 1.24+ and the Xcode command line tools):

```bash
scripts/build-mac.sh 2.2.0
# -> dist/Tornado.app and dist/Tornado-2.2.0-mac.dmg (universal: Apple silicon + Intel)
```

Add `--skip-tools` after the version for a fast build without the video tools. Set `MAC_SIGN_ID` to a "Developer ID Application" identity to sign for Gatekeeper; without it the app is signed ad hoc.

Every push runs the engine test suite (Linux with the race detector, Windows and macOS), builds the Windows installer and the Mac disk image, and smoke-tests both apps. Publishing a GitHub Release builds and attaches both automatically.

```powershell
cd app; go test ./...   # 14 engine tests: multi-connection, resume after restart, 429 backoff, HTTP login, speed limits, encrypted secrets…
```

The download engine also builds on Linux for development (`cd app && go run .` serves the UI at `http://127.0.0.1:47321`).

## Project layout

| Path | What |
|---|---|
| `app/` | Tornado.exe: engine (`engine.go`), video (`video.go`), queue, scheduler and settings (`manager.go`), local API (`server.go`), Windows shell (`shell_windows.go`), Mac shell (`shell_darwin*.go`, Cocoa + WebKit) |
| `app/ui/` | The interface (HTML/CSS/JS, embedded in the exe) |
| `setup/` | Tornado-Setup.exe: per-user installer with its own WebView2 UI |
| `extension/` | Browser extension (MV3) for Chrome/Edge/Brave and Firefox |
| `third_party/go-webview2/` | Patched fork of go-webview2; see [PATCHES.md](third_party/go-webview2/PATCHES.md) |
| `scripts/build.ps1` | One-command Windows build, also used by CI |
| `scripts/build-mac.sh` | One-command Mac build (app bundle + disk image), also used by CI |

## How the pieces talk

Tornado runs a local HTTP API on `127.0.0.1:47321`. The UI authenticates with a per-launch random token. The extension sends a custom header that web pages cannot send cross-origin without a CORS preflight, which the server never approves. Host headers are checked against DNS rebinding.

## Roadmap

See [ROADMAP.md](ROADMAP.md): an honest comparison with IDM and the plan to beat it.

## License

MIT © 2026 Raiyan Rhythm. Bundled third-party tools keep their own licenses; see [NOTICES.txt](NOTICES.txt). FFmpeg is GPL; Tornado runs it as a separate program.
