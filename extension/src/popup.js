const $ = s => document.querySelector(s);
const VIDEO_SITES = /(^|\.)(youtube\.com|youtu\.be|facebook\.com|fb\.watch|instagram\.com|tiktok\.com|x\.com|twitter\.com|vimeo\.com|dailymotion\.com|twitch\.tv|reddit\.com)$/i;
let tab = null;

function say(text, ok = true) { $("#msg").style.color = ok ? "var(--green)" : "#ff453a"; $("#msg").textContent = text; }
const fmt = n => !n ? "" : n > 1e9 ? (n / 1e9).toFixed(1) + " GB" : n > 1e6 ? (n / 1e6).toFixed(1) + " MB" : (n / 1e3).toFixed(0) + " KB";

async function init() {
  [tab] = await chrome.tabs.query({ active: true, currentWindow: true });
  const st = await chrome.runtime.sendMessage({ type: "status", tabId: tab && tab.id });
  const up = !!st.app;
  $("#dot").classList.toggle("on", up && st.app.enabled);
  $("#stateText").textContent = !up ? "App not running" : (st.app.enabled ? "Connected" : "Browser integration is off in the app");
  $("#off").style.display = up ? "none" : "block";
  $("#openApp").style.display = up ? "" : "none";
  $("#swCatch").classList.toggle("on", st.prefs.catchDownloads);
  const url = (tab && tab.url) || "";
  let host = ""; try { host = new URL(url).hostname; } catch (e) {}
  const web = /^https?:/i.test(url);
  if (web && host) {
    const site = host.replace(/^www\./, "");
    const off = (st.prefs.offSites || []).some(s => site === s || site.endsWith("." + s));
    $("#siteRow").style.display = "";
    $("#siteName").textContent = off ? `Not catching downloads on ${site}` : `Catching downloads on ${site}`;
    $("#swSite").classList.toggle("on", !off);
    $("#swSite").onclick = async () => {
      const on = !$("#swSite").classList.contains("on");
      $("#swSite").classList.toggle("on", on);
      $("#siteName").textContent = on ? `Catching downloads on ${site}` : `Not catching downloads on ${site}`;
      await chrome.runtime.sendMessage({ type: "site", host: site, off: !on });
    };
  }
  $("#btnVideo").disabled = !up || !web;
  $("#btnGrab").disabled = !up || !web;
  $("#videoLabel").textContent = VIDEO_SITES.test(host) ? "Download this video" : "Find video on this page";
  const list = st.media || [];
  if (list.length && up) {
    $("#mediaBox").style.display = "";
    const box = $("#media"); box.innerHTML = "";
    list.slice(0, 6).forEach(m => {
      const r = document.createElement("div"); r.className = "m";
      const name = decodeURIComponent(m.url.split(/[?#]/)[0].split("/").pop() || m.type);
      r.innerHTML = `<div class="t"><div></div><small></small></div><button class="dl">Download</button>`;
      r.querySelector(".t div").textContent = name;
      r.querySelector("small").textContent = [m.type, fmt(m.size)].filter(Boolean).join(" · ");
      r.querySelector(".dl").onclick = async () => {
        const res = await chrome.runtime.sendMessage({ type: "media", tabId: tab.id, url: m.url, pageUrl: tab.url });
        say(res.ok ? "Sent to Tornado" : (res.error || "Couldn't send"), res.ok);
      };
      box.append(r);
    });
  }
}

$("#swCatch").onclick = async () => {
  const on = !$("#swCatch").classList.contains("on");
  $("#swCatch").classList.toggle("on", on);
  await chrome.runtime.sendMessage({ type: "prefs", prefs: { catchDownloads: on } });
};
$("#btnVideo").onclick = async () => {
  $("#btnVideo").disabled = true;
  const r = await chrome.runtime.sendMessage({ type: "page-video", tabId: tab.id, url: tab.url });
  say(r.ok ? "Sent to Tornado" : (r.error || "Couldn't send"), r.ok);
  if (r.ok) setTimeout(() => window.close(), 900); else $("#btnVideo").disabled = false;
};
$("#btnGrab").onclick = async () => {
  const r = await chrome.runtime.sendMessage({ type: "grab", tabId: tab.id, pageUrl: tab.url });
  say(r.ok ? `Opened ${r.count} links in Tornado` : (r.error || "Couldn't read this page"), r.ok);
  if (r.ok) setTimeout(() => window.close(), 900);
};
$("#openApp").onclick = () => chrome.runtime.sendMessage({ type: "open-app" }).then(() => window.close());
init();
