// Tornado browser extension — sends downloads and videos to the Tornado app.
const API = "http://127.0.0.1:47321";
const HDR = { "X-Tornado-Ext": "1" };
const fallback = new Set();            // URLs we deliberately hand back to the browser
const media = new Map();               // tabId -> [{url, type, size, time}]
let appCache = { at: 0, info: null };

async function ping(force = false) {
  if (!force && Date.now() - appCache.at < 8000) return appCache.info;
  const ctl = new AbortController();
  const t = setTimeout(() => ctl.abort(), 800);
  let info = null;
  try {
    const r = await fetch(API + "/ping", { headers: HDR, signal: ctl.signal, cache: "no-store" });
    if (r.ok) info = await r.json();
  } catch (e) {}
  clearTimeout(t);
  appCache = { at: Date.now(), info };
  chrome.action.setBadgeText({ text: info ? "" : "off" });
  if (!info) chrome.action.setBadgeBackgroundColor({ color: "#8e8e93" });
  return info;
}

async function prefs() {
  return chrome.storage.local.get({ catchDownloads: true });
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

async function sendVideo(url, extra = {}) {
  return send("/video", { url, cookies: await cookiesFor(extra.pageUrl || url), ...extra });
}

function flash(text, color) {
  chrome.action.setBadgeBackgroundColor({ color });
  chrome.action.setBadgeText({ text });
  setTimeout(() => chrome.action.setBadgeText({ text: "" }), 2500);
}

const baseName = p => (p || "").split(/[\\/]/).pop();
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
chrome.downloads.onCreated.addListener(async (item) => {
  const url = item.finalUrl || item.url || "";
  if (!/^https?:\/\//i.test(url)) return;              // blob:, data:, file: stay in the browser
  if (fallback.has(url)) { fallback.delete(url); return; }
  if (item.byExtensionId && item.byExtensionId === chrome.runtime.id) return;
  if (!(await prefs()).catchDownloads) return;
  const app = await ping();
  if (!app || !app.enabled) return;                    // app closed: the browser downloads it normally
  if (siteExcluded(url, app.excludedSites) || siteExcluded(item.referrer || "", app.excludedSites)) return;
  const ext = extOf(item.filename) || extOf(url) || MIME_EXT[(item.mime || "").split(";")[0]] || "";
  if (ext && app.catchTypes && app.catchTypes.length && !app.catchTypes.includes(ext)) return;
  if (!ext && /^text\/|^image\//.test(item.mime || "")) return;
  try {
    await chrome.downloads.cancel(item.id);
    chrome.downloads.erase({ id: item.id }).catch(() => {});
  } catch (e) { return; }
  try {
    await sendFile(url, { referrer: item.referrer || "", filename: baseName(item.filename) });
  } catch (e) {
    fallback.add(url);
    chrome.downloads.download({ url });
  }
});

// ---------------------------------------------------------------- detect video streams per tab
const STREAM_CT = /mpegurl|dash\+xml|^video\/|^audio\/(mp4|mpeg|aac)/i;
chrome.webRequest.onHeadersReceived.addListener((d) => {
  if (d.tabId < 0 || d.statusCode >= 400) return;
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
  list.unshift({ url: u, type, size: len, time: Date.now() });
  media.set(d.tabId, list.slice(0, 15));
  chrome.tabs.sendMessage(d.tabId, { type: "media-found", count: media.get(d.tabId).length }).catch(() => {});
}, { urls: ["<all_urls>"], types: ["media", "xmlhttprequest", "other", "object"] }, ["responseHeaders"]);

chrome.tabs.onUpdated.addListener((tabId, info) => { if (info.url) media.delete(tabId); });
chrome.tabs.onRemoved.addListener(tabId => media.delete(tabId));

const VIDEO_SITES = /(^|\.)(youtube\.com|youtu\.be|youtube-nocookie\.com|facebook\.com|fb\.watch|instagram\.com|tiktok\.com|x\.com|twitter\.com|vimeo\.com|dailymotion\.com|twitch\.tv|reddit\.com|bilibili\.com|soundcloud\.com|streamable\.com|rumble\.com|vk\.com|ok\.ru|linkedin\.com|pinterest\.com)$/i;

// Decide what to send for a "Download video" click.
async function downloadVideo({ pageUrl, frameUrl, src, title, quality }, tabId) {
  const app = await ping(true);
  if (!app) throw new Error("Tornado isn't running");
  let host = ""; try { host = new URL(frameUrl || pageUrl).hostname; } catch (e) {}
  const ref = pageUrl;
  if (VIDEO_SITES.test(host)) return sendVideo(frameUrl || pageUrl, { referrer: ref, pageUrl, quality });
  if (src && /^https?:/i.test(src) && !/\.m3u8|\.mpd/i.test(src)) return sendFile(src, { referrer: ref, filename: title ? title.replace(/[\\/:*?"<>|]/g, "_").slice(0, 120) + "." + (extOf(src) || "mp4") : "" , pageUrl });
  const found = media.get(tabId) || [];
  const stream = found.find(x => x.type === "HLS stream" || x.type === "DASH stream") || found.find(x => x.type === "Video file");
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
    if (info.menuItemId === "t-link") await sendFile(info.linkUrl, { referrer: ref, pageUrl: ref });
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
        reply({ app: await ping(true), prefs: await prefs(), media: media.get(msg.tabId) || [] });
      } else if (msg.type === "app") {
        reply({ app: await ping() });
      } else if (msg.type === "video") {
        await downloadVideo({ ...msg, pageUrl: sender.tab ? sender.tab.url : msg.pageUrl }, tabId);
        reply({ ok: true });
      } else if (msg.type === "media") {
        const m = (media.get(msg.tabId) || []).find(x => x.url === msg.url);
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
