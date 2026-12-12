# Contributing to Tornado

1. Fork, create a branch, keep pull requests focused on one change.
2. Build with `scripts\build.ps1 -SkipTools` and test the installer and the app on Windows.
3. Engine changes: run the app on any OS (`cd app && go run .`) and exercise it against a local range server.
4. UI lives in `app/ui/` (plain HTML/CSS/JS, no build step). Keep it fast, accessible and consistent in light and dark mode.
5. Changes to `third_party/go-webview2` must be listed in its `PATCHES.md`.
6. Never commit downloaded binaries (yt-dlp, Deno, FFmpeg); the build script fetches them.

Bug reports: include Windows version, Tornado version (Settings, bottom) and `%APPDATA%\Tornado\tornado.log`.
