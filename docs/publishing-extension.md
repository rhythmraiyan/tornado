# Publishing the extension to the browser stores

IDM installs its extension in one click. Tornado's needs Developer mode and "Load unpacked", which loses most people. Publishing fixes that. It needs the owner's accounts, so these are the steps.

## What to upload
Every CI build (Actions → the run → Artifacts) contains these two packages:
- `tornado-extension-chrome-<version>.zip`: Chrome Web Store, Edge Add-ons, Opera
- `tornado-extension-firefox-<version>.zip`: Firefox Add-ons (AMO)

Use a release build, such as `2.2.0`, not a dev build.

## Before you submit
- **Make the repository public, or host `PRIVACY.md` somewhere public.** Both stores require a privacy policy URL, because the extension reads cookies.
- **Firefox only:** new add-ons must declare `data_collection_permissions` under `browser_specific_settings.gecko` in `manifest.firefox.json`, or AMO refuses the upload. `"none"` may only be used when no data leaves the extension and the browser. Tornado sends download addresses and cookies to its own app on the same computer, which is outside the browser, so `"none"` probably isn't right. Check the current category list at extensionworkshop.com ("Firefox built-in consent for data collection and transmission") and pick the categories that match `PRIVACY.md`. This was left undecided on purpose, so the declaration is the owner's choice.

## Chrome Web Store
1. **Register:** https://chrome.google.com/webstore/devconsole (one-time fee of US$5).
2. **Upload:** New item → upload the Chrome zip.
3. **Single purpose:** "Sends the browser's downloads and videos to the Tornado download manager app on the same computer, for faster, resumable downloads."
4. **Permission justifications:**

| Permission | Why |
|---|---|
| `downloads` | To see a download the browser starts, hand it to Tornado, and give it back to the browser when Tornado isn't running. |
| `cookies` | To send the site's cookies with a download, so files and videos that need you signed in work. They go only to the Tornado app on 127.0.0.1. |
| `webRequest` | To notice video and audio streams a page plays (for the "Download video" button), and pages loaded from a form, whose downloads must stay in the browser. |
| `contextMenus` | For the "Download with Tornado" right-click menu. |
| `scripting` | To collect a page's links when you choose "Download all links". |
| `storage` | For the extension's own settings (on/off, sites to skip) and the list of videos found on a tab. |
| `tabs` | To know which tab a video belongs to, and the current site for the per-site switch. |
| Host access to all sites | The download button and download catching must work on any site you download from. |

5. **Remote code:** No.
6. **Data usage:** none of the categories are sold or transferred. Data goes only to the local app. Link `PRIVACY.md`.
7. **Listing:** screenshots from `docs/screenshots`, plus a 128 px icon from `extension/icons/icon128.png`.

## Edge Add-ons
1. **Register:** https://partner.microsoft.com/dashboard/microsoftedge (free).
2. **Upload** the same Chrome zip and reuse the texts above.

## Firefox Add-ons
1. **Register:** https://addons.mozilla.org/developers/ (free).
2. **Submit:** Submit a New Add-on → "On this site" → upload the Firefox zip.
3. **Source code:** AMO may ask for it. The extension isn't minified or bundled, so the zip is the source.
4. **Add-on ID:** the manifest already sets it: `tornado@raiyanrhythm`.

## After publication
Send the store links. The app's "Set Up browser extension" page and the installer can then open the store page instead of showing the Load-unpacked steps.
