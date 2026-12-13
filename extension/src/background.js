// Tornado browser extension — sends downloads and videos to the Tornado app.
const API = "http://127.0.0.1:47321";
const HDR = { "X-Tornado-Ext": "1" };
const fallback = new Map();            // URL -> expiry: downloads we deliberately leave to the browser
const media = new Map();               // tabId -> [{url, type, size, time}]

// The browser stops this service worker after ~30 s of quiet, which used to wipe the list of
// videos found on each tab. The list is mirrored to session storage (memory only, cleared when
// the browser closes) and read back when the worker wakes up.
let mediaLoaded = null;
function loadMedia() {
  if (!mediaLoaded) mediaLoaded = chrome.storage.session.get("media").then(r => {
    for (const [k, v] of Object.entries((r && r.media) || {})) if (!media.has(+k)) media.set(+k, v);
  }).catch(() => {});
  return mediaLoaded;
}
let mediaSaveTimer = null;
function saveMedia() {
  clearTimeout(mediaSaveTimer);
  mediaSaveTimer = setTimeout(() => chrome.storage.session.set({ media: Object.fromEntries(media) }).catch(() => {}), 300);
}
async function mediaFor(tabId) { await loadMedia(); return media.get(tabId) || []; }

function letBrowserHandle(url, ms = 15000) {
  const now = Date.now();
  for (const [u, t] of fallback) if (t < now) fallback.delete(u);
  fallback.set(url, now + ms);
}
function takeFallback(...urls) {
  const now = Date.now();
  for (const u of urls) {
    if (u && fallback.has(u)) { const t = fallback.get(u); fallback.delete(u); if (t >= now) return true; }
  }
  return false;
}
let appCache = { at: 0, info: null };

async function askApp(ms) {
  const ctl = new AbortController();
  const t = setTimeout(() => ctl.abort(), ms);
  try {
    const r = await fetch(API + "/ping", { headers: HDR, signal: ctl.signal, cache: "no-store" });
    return r.ok ? await r.json() : null;
  } catch (e) { return null; } finally { clearTimeout(t); }
}

async function ping(force = false) {
  // a good answer is reused for 8 s; "not running" only for 1.5 s, so one slow reply
  // (app starting, worker just woken) doesn't send the next downloads to the browser
  const ttl = appCache.info ? 8000 : 1500;
  if (!force && Date.now() - appCache.at < ttl) return appCache.info;
  let info = await askApp(800);
  if (!info) info = await askApp(2000);
  appCache = { at: Date.now(), info };
  chrome.action.setBadgeText({ text: info ? "" : "off" });
  if (!info) chrome.action.setBadgeBackgroundColor({ color: "#8e8e93" });
  return info;
}

async function prefs() {
  return chrome.storage.local.get({ catchDownloads: true, offSites: [] });
}

async function cookiesFor(url) {
  try {
    const list = await chrome.cookies.getAll({ url });
    return list.map(c => `${c.name}=${c.value}`).join("; ");
  } catch (e) { return ""; }
}

async function send(path, body) {
  const r = await fetch(API + path, {
    method: "POST",
    headers: { ...HDR, "Content-Type": "application/json" },
    body: JSON.stringify({ userAgent: navigator.userAgent, ...body }),
  });
  if (!r.ok) throw new Error("Tornado refused (" + r.status + ")");
  flash("✓", "#30d158");
  return r.json();
}

async function sendFile(url, extra = {}) {
  return send("/add", { url, cookies: await cookiesFor(url), ...extra });
}

// The browser's cookies for a video with their real domains, paths and flags: yt-dlp gets an
// exact copy of your sign-in (members-only, age-checked and private videos), not a guess.
async function cookieJarFor(...urls) {
  const seen = new Map();
  for (const u of urls) {
    if (!/^https?:/i.test(u || "")) continue;
    try {
      for (const c of await chrome.cookies.getAll({ url: u })) {
        seen.set(c.domain + "\t" + c.path + "\t" + c.name, { d: c.domain, p: c.path, s: c.secure, h: c.hostOnly, e: Math.floor(c.expirationDate || 0), n: c.name, v: c.value });
      }
    } catch (e) {}
  }
  return seen.size ? JSON.stringify([...seen.values()].slice(0, 300)) : "";
}

async function sendVideo(url, extra = {}) {
  return send("/video", { url, cookies: await cookiesFor(extra.pageUrl || url), cookieJar: await cookieJarFor(extra.pageUrl, url), ...extra });
}

function flash(text, color) {
  chrome.action.setBadgeBackgroundColor({ color });
  chrome.action.setBadgeText({ text });
  setTimeout(() => chrome.action.setBadgeText({ text: "" }), 2500);
}

const baseName = p => (p || "").split(/[\\/]/).pop();
// Links like download.php?id=7 or get.aspx name the script, not the file. Their real type comes
// from the server (MIME type or Content-Disposition), so they must not be judged by "php".
// What the browser should keep showing itself even when Tornado is on: pages, text and pictures.
const BROWSER_NATIVE = new Set(["html", "htm", "xhtml", "shtml", "php", "asp", "aspx", "jsp", "txt", "json", "xml", "css", "js", "mjs",
  "map", "webmanifest", "ics", "vcf", "eml", "svg", "ico", "png", "jpg", "jpeg", "gif", "webp", "bmp", "avif", "heic", "tif", "tiff"]);

// Should a browser download of this type go to Tornado?
//  - a type Tornado knows: follow the user's list in Settings (they may have turned it off)
//  - any other type (bin, img, torrent, ipa, ova, …): yes, unless the browser shows it itself
function wantsType(ext, mime, app) {
  if (!ext) return !/^text\/|^image\//i.test(mime || "");
  const catchList = app.catchTypes || [];
  if (!app.knownTypes) return !catchList.length || catchList.includes(ext);   // older app
  if (app.knownTypes.includes(ext)) return catchList.includes(ext);
  return !BROWSER_NATIVE.has(ext);
}

const SCRIPT_EXT = new Set(["php", "asp", "aspx", "jsp", "jspx", "cgi", "pl", "py", "do", "action", "ashx", "axd", "cfm", "htm", "html", "shtml", "xhtml"]);
const extOf = s => { const m = /\.([a-z0-9]{1,6})$/i.exec((s || "").split(/[?#]/)[0]); return m ? m[1].toLowerCase() : ""; };
const MIME_EXT = { "application/pdf": "pdf", "application/zip": "zip", "application/x-zip-compressed": "zip", "video/mp4": "mp4",
  "audio/mpeg": "mp3", "application/x-msdownload": "exe", "application/x-msi": "msi", "application/vnd.rar": "rar",
  "application/x-rar-compressed": "rar", "application/x-7z-compressed": "7z", "application/vnd.android.package-archive": "apk",
  "application/x-iso9660-image": "iso", "video/x-matroska": "mkv", "video/webm": "webm", "audio/mp4": "m4a" };

function siteExcluded(url, list) {
  let host = "";
  try { host = new URL(url).hostname.toLowerCase(); } catch (e) { return false; }
  return (list || []).some(s => s && (host === s || host.endsWith("." + s)));
}

// ---------------------------------------------------------------- catch browser downloads
// Pages that answered a submitted form (POST): "Export", "Download statement", report
// generators. Asking for them again with a plain GET gives an error page or another file,
// so their downloads stay in the browser.
const posted = new Map();   // url -> time it expires from this list
chrome.webRequest.onBeforeRequest.addListener((d) => {
  if (d.method !== "POST") return;
  const now = Date.now();
  for (const [u, t] of posted) if (t < now) posted.delete(u);
  posted.set(d.url, now + 120000);
}, { urls: ["<all_urls>"], types: ["main_frame", "sub_frame"] });
const wasPosted = (...urls) => urls.some(u => u && (posted.get(u) || 0) >= Date.now());

chrome.downloads.onCreated.addListener(async (item) => {
  const url = item.finalUrl || item.url || "";
  if (!/^https?:\/\//i.test(url)) return;              // blob:, data:, file: stay in the browser
  if (takeFallback(url, item.url)) return;            // Alt+click, or handed back after an error
  if (wasPosted(url, item.url)) return;               // the answer to a form: only the browser can repeat it
  if (item.byExtensionId && item.byExtensionId === chrome.runtime.id) return;
  const pr = await prefs();
  if (!pr.catchDownloads) return;
  if (siteExcluded(url, pr.offSites) || siteExcluded(item.referrer || "", pr.offSites)) return;
  const app = await ping();
  if (!app || !app.enabled) return;                    // app closed: the browser downloads it normally
  if (siteExcluded(url, app.excludedSites) || siteExcluded(item.referrer || "", app.excludedSites)) return;
  let urlExt = extOf(url);
  if (SCRIPT_EXT.has(urlExt)) urlExt = "";
  const ext = extOf(item.filename) || MIME_EXT[(item.mime || "").split(";")[0].trim().toLowerCase()] || urlExt || "";
  if (!wantsType(ext, item.mime, app)) return;
  try {
    await chrome.downloads.cancel(item.id);
    chrome.downloads.erase({ id: item.id }).catch(() => {});
  } catch (e) { return; }
  try {
    await sendFile(url, { referrer: item.referrer || "", filename: baseName(item.filename) });
  } catch (e) {
    letBrowserHandle(url);
    chrome.downloads.download({ url });
  }
});

// ---------------------------------------------------------------- detect video streams per tab
const STREAM_CT = /mpegurl|dash\+xml|^video\/|^audio\/(mp4|mpeg|aac)/i;
chrome.webRequest.onHeadersReceived.addListener((d) => {
  if (d.tabId < 0 || d.statusCode >= 400) return;
  loadMedia().then(() => noteMedia(d));
}, { urls: ["<all_urls>"], types: ["media", "xmlhttprequest", "other", "object"] }, ["responseHeaders"]);

function noteMedia(d) {
  const u = d.url;
  const ct = ((d.responseHeaders || []).find(h => h.name.toLowerCase() === "content-type") || {}).value || "";
  const len = +(((d.responseHeaders || []).find(h => h.name.toLowerCase() === "content-length") || {}).value || 0);
  const e = extOf(u);
  let type = "";
  if (e === "m3u8" || /mpegurl/i.test(ct)) type = "HLS stream";
  else if (e === "mpd" || /dash\+xml/i.test(ct)) type = "DASH stream";
  else if (["mp4", "webm", "mkv", "mov", "m4v"].includes(e) || /^video\//i.test(ct)) type = "Video file";
  else if (["mp3", "m4a", "aac"].includes(e) || /^audio\//i.test(ct)) type = "Audio file";
  if (!type) return;
  if (/\.(ts|m4s|aac)(\?|$)/i.test(u) || /[?&](range|bytestart)=/i.test(u)) return;   // fragments, not whole media
  if ((type === "Video file" || type === "Audio file") && len && len < 300 * 1024) return;
  const list = media.get(d.tabId) || [];
  if (list.some(x => x.url === u)) return;
  // HLS sub-playlists are skipped when the master was already seen
  if (type === "HLS stream" && list.some(x => x.type === "HLS stream") && /chunklist|index_\d|_\d+p\.m3u8|\/\d+\/[^/]*\.m3u8/i.test(u)) return;
  list.unshift({ url: u, type, size: len, time: Date.now(), frameId: d.frameId });
  media.set(d.tabId, list.slice(0, 15));
  saveMedia();
  chrome.tabs.sendMessage(d.tabId, { type: "media-found", count: media.get(d.tabId).length }).catch(() => {});
}

chrome.tabs.onUpdated.addListener((tabId, info) => { if (info.url) loadMedia().then(() => { media.delete(tabId); saveMedia(); }); });
chrome.tabs.onRemoved.addListener(tabId => loadMedia().then(() => { media.delete(tabId); saveMedia(); }));

const VIDEO_SITES = /(^|\.)(youtube\.com|youtu\.be|youtube-nocookie\.com|facebook\.com|fb\.watch|instagram\.com|tiktok\.com|x\.com|twitter\.com|vimeo\.com|dailymotion\.com|twitch\.tv|reddit\.com|bilibili\.com|soundcloud\.com|streamable\.com|rumble\.com|vk\.com|ok\.ru|linkedin\.com|pinterest\.com)$/i;

// Decide what to send for a "Download video" click.
// ad servers whose streams must never be mistaken for the video you're watching
const AD_HOSTS = /(doubleclick|googlesyndication|googleads|g\.doubleclick|imasdk|adservice|adnxs|moatads|springserve|spotx|teads|freewheel|innovid|serving-sys|adsrvr|pubmatic|smartadserver|criteo|taboola|outbrain)\./i;

// Picks the stream for a "Download video" click: from the clicked video's frame when
// possible, never from an ad server; for plain files the biggest one.
function pickStream(found, frameId) {
  let c = found.filter(x => { try { return !AD_HOSTS.test(new URL(x.url).hostname + ".") && !/[/_.-](ads?|preroll|vast)[/_.-]/i.test(x.url); } catch (e) { return false; } });
  if (frameId != null) { const same = c.filter(x => x.frameId === frameId); if (same.length) c = same; }
  const stream = c.find(x => x.type === "HLS stream" || x.type === "DASH stream");   // newest first
  if (stream) return stream;
  return c.filter(x => x.type === "Video file").sort((a, b) => (b.size || 0) - (a.size || 0))[0];
}

async function downloadVideo({ pageUrl, frameUrl, src, title, quality, frameId }, tabId) {
  const app = await ping(true);
  if (!app) throw new Error("Tornado isn't running");
  let host = ""; try { host = new URL(frameUrl || pageUrl).hostname; } catch (e) {}
  const ref = pageUrl;
  if (VIDEO_SITES.test(host)) return sendVideo(frameUrl || pageUrl, { referrer: ref, pageUrl, quality });
  if (src && /^https?:/i.test(src) && !/\.m3u8|\.mpd/i.test(src)) return sendFile(src, { referrer: ref, filename: title ? title.replace(/[\\/:*?"<>|]/g, "_").slice(0, 120) + "." + (extOf(src) || "mp4") : "" , pageUrl });
  const found = await mediaFor(tabId);
  const stream = pickStream(found, frameId);
  if (stream) {
    if (stream.type === "Video file") return sendFile(stream.url, { referrer: ref, pageUrl });
    return sendVideo(stream.url, { referrer: ref, pageUrl, quality });
  }
  return sendVideo(frameUrl || pageUrl, { referrer: ref, pageUrl, quality });   // let yt-dlp look for it
}

// ---------------------------------------------------------------- right-click menu
function setupMenus() {
  chrome.contextMenus.removeAll(() => {
    chrome.contextMenus.create({ id: "t-link", title: "Download with Tornado", contexts: ["link"] });
    chrome.contextMenus.create({ id: "t-media", title: "Download this with Tornado", contexts: ["image", "audio", "video"] });
    chrome.contextMenus.create({ id: "t-video-page", title: "Download video on this page", contexts: ["page", "video", "frame"] });
    chrome.contextMenus.create({ id: "t-grab", title: "Download all links with Tornado…", contexts: ["page", "selection"] });
  });
}
chrome.runtime.onInstalled.addListener(setupMenus);
if (chrome.runtime.onStartup) chrome.runtime.onStartup.addListener(setupMenus);

async function collectLinks(tabId, selectionOnly) {
  const [res] = await chrome.scripting.executeScript({
    target: { tabId },
    func: (sel) => {
      let root = document;
      if (sel) {
        const s = window.getSelection();
        if (s && s.rangeCount) { const d = document.createElement("div"); d.append(s.getRangeAt(0).cloneContents()); root = d; }
      }
      const out = new Set();
      root.querySelectorAll("a[href],img[src],video[src],audio[src],source[src]").forEach(e => {
        const u = e.href || e.src; if (/^https?:/i.test(u)) out.add(u);
      });
      return [...out];
    },
    args: [!!selectionOnly],
  });
  return (res && res.result) || [];
}

chrome.contextMenus.onClicked.addListener(async (info, tab) => {
  const ref = (tab && tab.url) || info.pageUrl || "";
  try {
    if (!(await ping(true))) { flash("off", "#8e8e93"); return; }
    if (info.menuItemId === "t-link") {
      // a link to a YouTube/TikTok/… page is a video, not a file: saving it as a file gives you HTML
      let lh = ""; try { lh = new URL(info.linkUrl).hostname; } catch (e) {}
      if (VIDEO_SITES.test(lh) || /\.(m3u8|mpd)(\?|$)/i.test(info.linkUrl)) await sendVideo(info.linkUrl, { referrer: ref, pageUrl: ref });
      else await sendFile(info.linkUrl, { referrer: ref, pageUrl: ref });
    }
    else if (info.menuItemId === "t-media") {
      if (/^https?:/i.test(info.srcUrl || "")) await sendFile(info.srcUrl, { referrer: ref, pageUrl: ref });
      else await downloadVideo({ pageUrl: ref, frameUrl: info.frameUrl }, tab.id);
    }
    else if (info.menuItemId === "t-video-page") await downloadVideo({ pageUrl: ref, frameUrl: info.frameUrl }, tab.id);
    else if (info.menuItemId === "t-grab") {
      const links = await collectLinks(tab.id, !!info.selectionText);
      await send("/grab", { links, pageUrl: ref });
    }
  } catch (e) { flash("!", "#ff453a"); }
});

// ---------------------------------------------------------------- messages (popup + floating button)
chrome.runtime.onMessage.addListener((msg, sender, reply) => {
  (async () => {
    const tabId = sender.tab ? sender.tab.id : msg.tabId;
    try {
      if (msg.type === "status") {
        reply({ app: await ping(true), prefs: await prefs(), media: await mediaFor(msg.tabId) });
      } else if (msg.type === "bypass") {
        // Alt+click on a link: this one download stays in the browser
        if (/^https?:/i.test(msg.url || "")) letBrowserHandle(msg.url);
        reply({ ok: true });
      } else if (msg.type === "site") {
        const pr = await prefs();
        let list = (pr.offSites || []).filter(Boolean);
        if (msg.off) list.push(msg.host);
        else list = list.filter(s => !(msg.host === s || msg.host.endsWith("." + s)));   // also a parent domain
        await chrome.storage.local.set({ offSites: [...new Set(list)] });
        reply({ ok: true });
      } else if (msg.type === "app") {
        reply({ app: await ping() });
      } else if (msg.type === "video") {
        await downloadVideo({ ...msg, pageUrl: sender.tab ? sender.tab.url : msg.pageUrl, frameId: sender.frameId }, tabId);
        reply({ ok: true });
      } else if (msg.type === "media") {
        const m = (await mediaFor(msg.tabId)).find(x => x.url === msg.url);
        if (m && m.type.endsWith("file")) await sendFile(m.url, { referrer: msg.pageUrl, pageUrl: msg.pageUrl });
        else await sendVideo(msg.url, { referrer: msg.pageUrl, pageUrl: msg.pageUrl, quality: msg.quality });
        reply({ ok: true });
      } else if (msg.type === "page-video") {
        await downloadVideo({ pageUrl: msg.url, quality: msg.quality }, msg.tabId);
        reply({ ok: true });
      } else if (msg.type === "grab") {
        const links = await collectLinks(msg.tabId, false);
        await send("/grab", { links, pageUrl: msg.pageUrl });
        reply({ ok: true, count: links.length });
      } else if (msg.type === "open-app") {
        await fetch(API + "/show", { method: "POST", headers: HDR }).catch(() => {});
        reply({ ok: true });
      } else if (msg.type === "prefs") {
        await chrome.storage.local.set(msg.prefs); reply({ ok: true });
      }
    } catch (e) { reply({ ok: false, error: String(e.message || e) }); }
  })();
  return true;
});

// ---------------------------------------------------------------- keyboard shortcut (Alt+Shift+D by default)
if (chrome.commands) chrome.commands.onCommand.addListener(async (cmd, tab) => {
  if (cmd !== "download-video") return;
  if (!tab) [tab] = await chrome.tabs.query({ active: true, currentWindow: true });
  if (!tab || !/^https?:/i.test(tab.url || "")) return;
  try { await downloadVideo({ pageUrl: tab.url }, tab.id); } catch (e) { flash("!", "#ff453a"); }
});
