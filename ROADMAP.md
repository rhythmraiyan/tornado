# Tornado vs IDM: an honest review, and the plan to beat it

IDM has shipped for 20+ years. Its engine is battle-tested, its browser integration is one click, and it is tiny and instant. Tornado already wins on price, openness, design and video coverage (yt-dlp handles far more sites than IDM's grabber). Below is where it still loses, ranked by how much it matters to a real user.

## Done in 2.1
- ✅ **Download File Info dialog** (#3), with duplicate detection (#12)
- ✅ **Cookies and passwords encrypted at rest** with DPAPI, wiped on completion (#4)
- ✅ **Auto-updater** for Tornado + daily yt-dlp update (#6)
- ✅ **429/503 backoff with Retry-After** and retrying first requests (#10, partial: connection count is still fixed)
- ✅ **Per-download speed limits**; speed limiter rewritten so limits are exact across many connections (#11, partial)
- ✅ **HTTP Basic login prompt** (#9, partial: no FTP/NTLM yet)
- ✅ **Microsoft Defender scan** after download
- ✅ **Automated tests** in CI (#15)
- 🐛 Fixed: concurrent saves could tear `state.json` and lose the download list (found by the race detector)

## Done in 2.2
- ✅ **Playlists and channels**: a playlist link lists its videos in Grab Links to pick from, one download each (IDM can't pick); **subtitles** in your language, built into the video
- ✅ **Tornado for Mac**: one universal app (Apple silicon and Intel, macOS 11+), menu bar item, Keychain-sealed logins, disk image built and smoke-tested in CI. Needs an Apple Developer ID (owner action) to open without the right-click step
- ✅ **Batch downloads** with `[001-120]` / `[a-f]` ranges (IDM's "Add batch download")
- ✅ **Command line**: `Tornado.exe <url>`, `--add`, `--folder`, `--video`, `--quality`, `--paused` (IDM's `/d /p /a`)
- ✅ **HTTP Digest login** (#9, partial: no FTP/NTLM yet)
- ✅ **Extension**: catches files served by `download.php?id=…`-style links; Alt+click bypass; per-site switch; video links from the right-click menu download as video; Alt+Shift+D shortcut; found videos survive the service worker sleeping
- ✅ **Updates verified** against the release's SHA256SUMS before they run
- ✅ **Mark-of-the-Web** on finished files (SmartScreen / Protected View, as with browser downloads)
- 🐛 Fixed: a download resumed with fewer connections than it had parts could end with "download stopped before completion"
- 🐛 Fixed: "Time left" never showed while downloading
- 🐛 Fixed: Restart racing the background loop could crash the app; "max active downloads" could be exceeded
- ✅ **Big files**: sparse pre-allocation (no multi-minute zero-fill on NTFS), free-space and FAT32 4 GB checks, resume detection for servers that answer the first request with 200
- ✅ **Resume survives expired links**: a signed address (Google Drive, CDNs) is fetched afresh from the original link
- ✅ **Integrity**: If-Range on every piece; a file replaced on the server is never stitched together with the old one
- ✅ **Saved site logins** (IDM's Site Manager), sealed with DPAPI; Settings → Network
- ✅ **Cloud share links**: Google Drive (including the large-file virus-scan page), Dropbox, MediaFire, GitHub
- ✅ **Self-repairing videos**: an outdated yt-dlp is updated and the download retried; network failures retry by themselves; exact browser cookies for yt-dlp; Origin on HLS/DASH
- ✅ **Duplicate videos**: sending the same video again points to the existing download
- ✅ **Warning before pausing** a download the server can't resume
- ✅ **Diagnostics**: `tornado.log` with per-download events, previous session kept
- 🐛 Fixed: video progress could count the same bytes several times ("100 MB of 400 MB"), so videos looked like they downloaded again and again
- 🐛 Fixed: any video error mentioning "page" was reported as needing a signed-in account

## Where Tornado loses today

### P0: blocks adoption
| # | Gap | IDM | Tornado today | Fix |
|---|---|---|---|---|
| 1 | Browser setup | One click from the Chrome Web Store | Developer mode + "Load unpacked" | Publish to Chrome Web Store, Edge Add-ons, Firefox AMO; installer registers it via `ExtensionInstallForcelist`-style external-extension registry keys |
| 2 | Trust | Signed EXE, no SmartScreen | Unsigned: "Windows protected your PC" | Free OSS signing via SignPath.io; reputation builds over releases |
| 3 | Pre-download dialog | "Download File Info": rename, choose folder, start now/later, category | Browser downloads start silently | Native-feeling dialog on catch, with "always do this" option |
| 4 | Cookie safety | Not persisted | **Cookie headers saved in plain text in `state.json`** | Keep cookies in memory only, or encrypt with Windows DPAPI; wipe on completion |
| 5 | Memory | ~20 MB, popups instant | Each progress popup starts its own WebView2 (≈80–150 MB, ~1 s to open) | Share one WebView2 environment, reuse a pooled popup, or make popups native Win32 |
| 6 | Updates | Built-in updater | None; YouTube breaks yt-dlp every few weeks | Self-updater from GitHub Releases + silent daily `yt-dlp -U` |

### P1: engine and video quality
| # | Gap | Fix |
|---|---|---|
| 7 | YouTube "confirm you're not a bot" on flagged IPs (VPNs, CGNAT ISPs) | Extension always sends the signed-in session for video sites; PO-token provider plugin; clear guidance in the error |
| 8 | Some servers drop non-browser TLS handshakes | Optional browser-identical TLS fingerprint (uTLS, Chrome profile) as an automatic fallback |
| 9 | Protocols: HTTP(S) only | FTP/FTPS, NTLM (Basic/Digest and saved site logins are done) |
| 10 | Connections are a fixed number | Adaptive: start at 4, add parts while throughput rises, back off on 429/503, per-host limits to avoid bans |
| 11 | One queue, one global speed limit | Multiple named queues with their own schedules; per-download speed limits |
| 12 | Duplicates silently renamed | Ask: overwrite / rename / resume existing / skip |
| 13 | Popup windows aren't remembered | Remember size/position; "always on top"; compact mode |
| 14 | English only | Localisation (Bengali, Hindi, Spanish, Arabic, … via JSON strings) |
| 15 | No automated tests in repo | Go unit tests for engine (range server, failures, resume), Playwright UI tests, Windows E2E in CI |

### P2: where Tornado can be much better than IDM
| Idea | Why it beats IDM |
|---|---|
| **Multi-network bonding**: split parts across Wi-Fi + Ethernet + phone hotspot | Real speed gains IDM can't offer; ideal for slow broadband + mobile data |
| **Mirrors**: same file from several URLs at once | Faster and survives a dead mirror |
| **Cloud link resolvers**: Mega, OneDrive (Google Drive, Dropbox, MediaFire and GitHub are done) | Paste the share link, get the file |
| **Torrent / magnet** support | IDM has none |
| **Cross-platform**: macOS is done (2.2); Linux next. Engine is portable Go, UI is web | IDM is Windows-only |
| **Phone remote**: queue downloads on the PC from your phone (QR pairing) | Start the 10 GB file from bed |
| **After-download actions**: auto-extract archives, Microsoft Defender scan, auto-verify checksums found on the page | Fewer manual steps, safer |
| **Smart scheduling**: pause on metered connections or battery, off-peak windows | Respects data caps |
| **Command line + local API docs** (`tornado add <url>`) | Scriptable; power users and other apps can integrate |
| **Smaller install**: FFmpeg "essentials" build, tools downloaded on first video | 137 MB setup → ~25 MB |

## Against Mister Download Manager (MDM)
MDM ([anefzaoui/misterdownloadmanager](https://github.com/anefzaoui/misterdownloadmanager), Rust, GPL, ~24k stars) is the strongest open-source IDM alternative, yet it doesn't beat IDM either. The goal stays beating IDM, so its list is a source of ideas, not a target: core speed, start-up time, catching every download and video reliability come first. What it has that Tornado doesn't, ranked by what users feel:

| Priority | Gap | Notes |
|---|---|---|
| P0 | **Extension in the Chrome Web Store and Firefox Add-ons** | Tornado still needs "Load unpacked". Needs a store account (owner action); the packaging is ready |
| P0 | **Signed builds / SmartScreen** | Neither is signed yet; MDM documents a code-signing policy |
| P0 | **Torrents and magnet links** | Large: a Go torrent library (anacrolix/torrent) |
| P1 | Real quality list in the popup, video-only | **Playlists, channels and subtitles are done (2.2)**; audio-only (MP3) was already there |
| P1 | **Preview while downloading** (play a video from the start as it arrives) | Sequential first parts, open with the player |
| P1 | **Site rules**: User-Agent, headers, connections, proxy per site; **mirrors** | |
| P1 | **Auto-extract archives** after download; GitHub release / "Index of" / FTP folder listing in Grab Links | |
| P1 | **Several queues**, scheduler that wakes the PC; **mini mode** window | Tornado has one queue and one schedule |
| P2 | Translations (MDM: 87 languages), keyboard and screen-reader support, themes | |
| P2 | Finished downloads whose file is gone greyed out, **Delete Missing**, delete to Recycle Bin | |
| P2 | Download list backup / import; export an unfinished download to another PC | |
| P2 | Statistics; "why can't it connect" diagnosis (firewall, antivirus, VPN) | |
| P2 | Phone remote, headless/Docker, aria2 RPC, MCP server for AI assistants | |
| P2 | Portable zip, ARM64 and 32-bit builds, Linux packages | macOS app is done (2.2); Linux needs a GTK/WebKit shell |

Where Tornado is ahead of MDM: self-repairing video engine (updates yt-dlp and retries by itself), If-Range integrity on every piece, Google Drive / Dropbox / MediaFire share links, Microsoft Defender scan and Mark-of-the-Web, a much smaller codebase to maintain.

## Already better than IDM
- Free and open source (MIT); no trial, no fake-serial nag.
- Videos from 1,800+ sites, including streams (HLS/DASH), with quality choice and MP3.
- Refresh an expired link by catching it from the browser automatically.
- Modern UI with light and dark mode, live part map, link grabber with category filters.
- Per-user install with no admin rights; clean uninstall.
