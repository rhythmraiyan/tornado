// Tornado floating "Download video" button, shown over playing videos.
(() => {
  if (window.__tornadoBtn) return;
  window.__tornadoBtn = true;
  if (location.port === "47321") return;  // Tornado's own window

  const host = document.createElement("div");
  host.style.cssText = "all:initial;position:fixed;z-index:2147483647;top:0;left:0;width:0;height:0";
  const root = host.attachShadow({ mode: "closed" });
  root.innerHTML = `
  <style>
    :host{all:initial}
    .wrap{position:fixed;display:none;flex-direction:column;align-items:flex-end;gap:6px;font-family:-apple-system,BlinkMacSystemFont,"Segoe UI Variable Text","Segoe UI",Inter,sans-serif}
    .wrap.show{display:flex;animation:in .22s cubic-bezier(.2,.8,.2,1)}
    @keyframes in{from{opacity:0;transform:translateY(-4px)}to{opacity:1;transform:none}}
    .pill{display:flex;align-items:center;border-radius:999px;background:rgba(28,28,30,.72);backdrop-filter:blur(20px) saturate(180%);
      -webkit-backdrop-filter:blur(20px) saturate(180%);box-shadow:0 6px 22px rgba(0,0,0,.28),inset 0 0 0 .5px rgba(255,255,255,.14);overflow:hidden}
    .main{display:flex;align-items:center;gap:7px;padding:8px 12px 8px 10px;color:#fff;font-size:13px;font-weight:500;letter-spacing:-.01em;
      cursor:pointer;border:0;background:none;font-family:inherit}
    .main:hover,.more:hover{background:rgba(255,255,255,.1)}
    .mark{width:20px;height:20px;border-radius:6px;background:linear-gradient(160deg,#4a4a4d,#111);display:grid;place-items:center;box-shadow:inset 0 .5px 0 rgba(255,255,255,.3)}
    .mark svg{width:13px;height:13px}
    .more{border:0;background:none;color:#fff;padding:8px 10px;cursor:pointer;border-left:.5px solid rgba(255,255,255,.18);display:grid;place-items:center}
    .more svg{width:12px;height:12px}
    .menu{display:none;min-width:190px;padding:5px;border-radius:12px;background:rgba(28,28,30,.86);backdrop-filter:blur(24px) saturate(180%);
      -webkit-backdrop-filter:blur(24px) saturate(180%);box-shadow:0 12px 34px rgba(0,0,0,.35),inset 0 0 0 .5px rgba(255,255,255,.12)}
    .menu.show{display:block}
    .menu button{display:flex;justify-content:space-between;width:100%;border:0;background:none;color:#fff;font:inherit;font-size:13px;padding:8px 10px;border-radius:8px;cursor:pointer;text-align:left}
    .menu button:hover{background:rgba(10,132,255,.9)}
    .menu small{color:rgba(255,255,255,.5);font-size:11px}
    .menu button:hover small{color:rgba(255,255,255,.85)}
    .label{color:rgba(255,255,255,.45);font-size:11px;font-weight:600;padding:6px 10px 3px;letter-spacing:.02em}
    .ok{background:rgba(48,209,88,.9)!important}
  </style>
  <div class="wrap" id="w">
    <div class="pill">
      <button class="main" id="go"><span class="mark"><svg viewBox="0 0 32 32" fill="none" stroke="#fff" stroke-linecap="round" stroke-width="3.2"><path d="M5 7.5h22M8.5 12.8h15.5M12 18h10M14.6 23.2h5.6M16.4 28h1.6"/></svg></span><span id="lbl">Download video</span></button>
      <button class="more" id="more" title="Choose quality"><svg viewBox="0 0 24 24" fill="none" stroke="#fff" stroke-width="2.6" stroke-linecap="round" stroke-linejoin="round"><path d="m6 9 6 6 6-6"/></svg></button>
    </div>
    <div class="menu" id="menu">
      <div class="label">QUALITY</div>
      <button data-q="best">Best available</button>
      <button data-q="1080p">1080p <small>Full HD</small></button>
      <button data-q="720p">720p <small>HD</small></button>
      <button data-q="480p">480p <small>smaller file</small></button>
      <button data-q="audio">Audio only <small>MP3</small></button>
    </div>
  </div>`;
  const W = root.getElementById("w"), menu = root.getElementById("menu"), lbl = root.getElementById("lbl");
  let target = null, hideTimer = null, appUp = null, busy = false;

  function attach() { if (!host.isConnected) (document.body || document.documentElement).appendChild(host); }

  // Players often keep their <video> inside a shadow root, where querySelectorAll can't see it.
  // Those are found with a slower walk, done at most every 1.5 s.
  let shadowVideos = [], shadowAt = 0;
  function deepVideos() {
    const now = Date.now();
    if (now - shadowAt > 1500) {
      shadowAt = now;
      shadowVideos = [];
      const walk = (root, depth) => {
        if (depth > 6) return;
        for (const el of root.querySelectorAll("*")) {
          if (el.shadowRoot) {
            shadowVideos.push(...el.shadowRoot.querySelectorAll("video"));
            walk(el.shadowRoot, depth + 1);
          }
        }
      };
      try { walk(document, 0); } catch (e) {}
    }
    return [...document.querySelectorAll("video"), ...shadowVideos.filter(v => v.isConnected)];
  }

  function bestVideo(x, y) {
    let best = null, area = 0;
    for (const v of deepVideos()) {
      const r = v.getBoundingClientRect();
      if (r.width < 180 || r.height < 100) continue;
      if (x != null && (x < r.left || x > r.right || y < r.top || y > r.bottom)) continue;
      const a = r.width * r.height;
      if (a > area) { area = a; best = v; }
    }
    return best;
  }

  function place(v) {
    const r = v.getBoundingClientRect();
    W.style.top = Math.max(8, r.top + 12) + "px";
    W.style.left = "auto";
    W.style.right = Math.max(8, window.innerWidth - r.right + 12) + "px";
  }

  async function show(v) {
    if (appUp === null) {
      try { const r = await chrome.runtime.sendMessage({ type: "app" }); appUp = !!(r && r.app && r.app.enabled && r.app.video !== false); }
      catch (e) { appUp = false; }
      setTimeout(() => { appUp = null; }, 15000);
    }
    if (!appUp) return;
    attach(); target = v; place(v); W.classList.add("show");
    clearTimeout(hideTimer);
    hideTimer = setTimeout(hide, 2600);
  }
  function hide() { if (menu.classList.contains("show") || busy) return; W.classList.remove("show"); }

  let last = 0;
  document.addEventListener("mousemove", (e) => {
    const now = Date.now(); if (now - last < 120) return; last = now;
    const inside = e.composedPath && e.composedPath().includes(host);
    if (inside) { clearTimeout(hideTimer); return; }
    const v = bestVideo(e.clientX, e.clientY);
    if (v) show(v);
  }, { passive: true, capture: true });
  // also show it when a video starts playing (keyboard, touch, autoplay)
  document.addEventListener("playing", (e) => { const v = e.target; if (v && v.tagName === "VIDEO") { const r = v.getBoundingClientRect(); if (r.width >= 180 && r.height >= 100) show(v); } }, true);
  window.addEventListener("scroll", () => { if (target && W.classList.contains("show")) place(target); }, { passive: true });
  window.addEventListener("resize", () => { if (target && W.classList.contains("show")) place(target); });
  document.addEventListener("fullscreenchange", () => { const fs = document.fullscreenElement; (fs || document.body || document.documentElement).appendChild(host); });

  async function download(quality) {
    if (busy) return;
    busy = true; menu.classList.remove("show");
    lbl.textContent = "Sending…";
    const v = target || bestVideo();
    let src = v ? (v.currentSrc || v.src || "") : "";
    if (!/^https?:/i.test(src)) src = "";
    try {
      const r = await chrome.runtime.sendMessage({ type: "video", frameUrl: location.href, src, title: document.title, quality });
      lbl.textContent = r && r.ok ? "Sent to Tornado" : "Couldn't send";
      root.querySelector(".pill").classList.toggle("ok", !!(r && r.ok));
    } catch (e) { lbl.textContent = "Couldn't send"; }
    setTimeout(() => { busy = false; lbl.textContent = "Download video"; root.querySelector(".pill").classList.remove("ok"); hide(); }, 1800);
  }
  root.getElementById("go").addEventListener("click", (e) => { e.stopPropagation(); e.preventDefault(); download(""); });
  root.getElementById("more").addEventListener("click", (e) => { e.stopPropagation(); e.preventDefault(); menu.classList.toggle("show"); clearTimeout(hideTimer); });
  menu.addEventListener("click", (e) => { const b = e.target.closest("button"); if (b) { e.stopPropagation(); download(b.dataset.q); } });
  document.addEventListener("click", (e) => { if (!(e.composedPath && e.composedPath().includes(host))) { menu.classList.remove("show"); } }, true);

  // Alt+click a link to download it with the browser instead of Tornado (as in IDM).
  // Chrome itself downloads Alt-clicked links; this tells Tornado to leave that one alone.
  // Sent on mousedown too, so the note reaches the extension before the download starts.
  const bypass = (e) => {
    if (!e.altKey || e.button !== 0) return;
    const a = e.composedPath ? e.composedPath().find(n => n && n.tagName === "A" && n.href) : null;
    if (a && /^https?:/i.test(a.href)) { try { chrome.runtime.sendMessage({ type: "bypass", url: a.href }); } catch (err) {} }
  };
  document.addEventListener("mousedown", bypass, true);
  document.addEventListener("click", bypass, true);

  chrome.runtime.onMessage.addListener((m) => {
    if (m.type === "media-found") { const v = bestVideo(); if (v && !W.classList.contains("show")) show(v); }
  });
})();
