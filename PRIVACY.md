# Tornado privacy policy

Tornado is a download manager that runs on your own computer. Its browser extension exists only to hand downloads and videos from your browser to the Tornado app on the same computer.

## What the extension reads
- **The address of a download, its file name, the page it came from, and your browser's user-agent**, when the browser starts a download, so Tornado can download it instead.
- **The cookies for that download's site**, so files and videos that need you signed in still work.
- **The addresses of video and audio streams a page plays**, to offer the "Download video" button.
- **The links on a page**, only when you choose "Download all links".

## Where it goes
Only to the Tornado app on your own computer, at `http://127.0.0.1:47321`. Nothing is sent to the developers or to any other server. There are no analytics, no tracking and no ads.

## What the app keeps
- **Your download list**, in `%APPDATA%\Tornado\state.json`.
- **Cookies and passwords**, only while a download needs them. They are encrypted with your Windows account (DPAPI) and deleted when the download finishes.
- **Saved site logins**, only if you choose "Remember for this site", encrypted the same way. Remove them in Settings → Network.

## Network requests the app makes
- **The downloads you ask for.**
- **Update checks:** Tornado asks GitHub Releases for new versions, and yt-dlp updates itself from GitHub.

## Contact
Open an issue on the project's GitHub repository.
