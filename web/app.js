"use strict";
// Video Security Lookup — single-page UI. Talks only to the local app at 127.0.0.1.

const $ = (s, el = document) => el.querySelector(s);
const $$ = (s, el = document) => [...el.querySelectorAll(s)];
const view = $("#view");
const esc = (s) => String(s ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
const MIN = 60000, HOUR = 60 * MIN, DAY = 24 * HOUR;
const LEVELS = {
  checking: ["Just checking", "Routine look, curious, no incident"],
  happened: ["Something happened", "A missing item, an injury, damage"],
  official: ["Official", "Police, insurance or legal request"],
};
const HALF_OPTIONS = [2, 5, 10, 15, 30, 60]; // minutes on each side of the chosen time

const S = {
  status: null,
  incident: null,
  date: null,       // "YYYY-MM-DD"
  time: null,       // "HH:MM"
  halfIdx: 3,
  win: null,        // {start, end}
  results: null,    // search response
  player: null,     // {cam, t, playing, speed, step}
  marks: { start: null, end: null },
};

async function api(method, path, body) {
  const res = await fetch(path, {
    method,
    headers: { "Content-Type": "application/json", "X-VSL": "1" },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error || res.statusText);
  return data;
}

function toast(msg) {
  const t = $("#toast");
  t.textContent = msg;
  t.classList.add("show");
  clearTimeout(toast._t);
  toast._t = setTimeout(() => t.classList.remove("show"), 3500);
}

// ---- time helpers (the browser runs on the same PC, so local time = PC time) ----
const fmtTime = (ms, secs = true) => new Date(ms).toLocaleTimeString([], { hour: "numeric", minute: "2-digit", second: secs ? "2-digit" : undefined });
const fmtDate = (ms) => new Date(ms).toLocaleDateString([], { weekday: "short", month: "short", day: "numeric", year: "numeric" });
const fmtShortDate = (ms) => new Date(ms).toLocaleDateString([], { month: "short", day: "numeric" });
const ymd = (d) => `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, "0")}-${String(d.getDate()).padStart(2, "0")}`;
const hm = (d) => `${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}`;
const parseLocal = (date, time) => { const [y, m, d] = date.split("-").map(Number); const [hh, mm] = (time || "00:00").split(":").map(Number); return new Date(y, m - 1, d, hh, mm).getTime(); };
const dayStart = (date) => parseLocal(date, "00:00");
const fmtDur = (ms) => { const s = Math.round(ms / 1000); if (s < 60) return `${s} s`; const m = Math.floor(s / 60), r = s % 60; return r ? `${m} min ${r} s` : `${m} min`; };
const fmtBytes = (n) => { if (!n && n !== 0) return "?"; const u = ["B", "KB", "MB", "GB", "TB"]; let i = 0; while (n >= 1024 && i < u.length - 1) { n /= 1024; i++; } return `${n.toFixed(i > 2 ? 1 : 0)} ${u[i]}`; };
const pct = (t, w) => ((t - w.start) / (w.end - w.start)) * 100;
const frameURL = (cam, t, h) => `/api/frame?cam=${encodeURIComponent(cam)}&t=${Math.round(t)}&h=${h}`;
const camName = (id) => (S.results?.cameras.find((c) => c.id === id)?.name) || id;
const covered = (spans, t) => spans.some((s) => t >= s.start && t < s.end);
const momentKey = (i) => String.fromCharCode(65 + (i % 26));

// ---- navigation ----
function go(name, ...args) {
  stopPlay();
  $$(".top nav button").forEach((b) => b.classList.toggle("on", b.dataset.go === name));
  ({ home, start, search, results, exportView, recent, settings })[name](...args);
  view.focus({ preventScroll: true });
  window.scrollTo(0, 0);
}
document.addEventListener("click", (e) => {
  const g = e.target.closest("[data-go]");
  if (g) { e.preventDefault(); go(g.dataset.go === "home" ? "home" : g.dataset.go); }
});

async function loadStatus() {
  try {
    S.status = await api("GET", "/api/status");
    $("#modeBadge").hidden = S.status.mode !== "demo";
  } catch (e) { S.status = null; }
  return S.status;
}

function statusChips(st) {
  if (!st) return `<div class="chip"><span class="dot bad"></span>Can't reach the app</div>`;
  const chips = [];
  const c = st.clock || {};
  if (c.checked) {
    const off = Math.abs(c.offsetSec);
    chips.push(`<div class="chip"><span class="dot ${off > 30 ? "bad" : off > 5 ? "warn" : ""}"></span>${off > 30 ? `Clock is ${Math.round(off)} s off. Fix Windows time` : `Clock OK (off by ${Math.round(off)} s)`}</div>`);
  } else chips.push(`<div class="chip"><span class="dot gray"></span>${c.error ? "Clock not checked (no internet)" : "Checking clock…"}</div>`);
  if (st.oldest) chips.push(`<div class="chip"><span class="dot"></span>Footage available back to ${fmtShortDate(st.oldest)} (${Math.floor((Date.now() - st.oldest) / DAY)} days)</div>`);
  if (st.sourceError) chips.push(`<div class="chip"><span class="dot bad"></span>Blue Iris: ${esc(st.sourceError)}</div>`);
  if (st.free !== undefined) chips.push(`<div class="chip"><span class="dot ${st.free < 20 * 2 ** 30 ? "warn" : ""}"></span>${fmtBytes(st.free)} free for exports</div>`);
  if (st.os === "windows") chips.push(`<div class="chip"><span class="dot ${st.cleanupTask ? "" : "warn"}"></span>${st.cleanupTask ? "Weekly cleanup is set up" : "Weekly cleanup not set up (see Settings)"}</div>`);
  return chips.join("");
}

// ---- Home ----
async function home() {
  view.innerHTML = `<div class="empty"><span class="spin"></span></div>`;
  const st = await loadStatus();
  const banners = [];
  for (const r of st?.reviewDue || []) {
    banners.push(`<div class="banner"><b>Kept incident ready for review:</b> ${esc(r.reason)} (${esc(r.name)}). Are you done with this?
      <span class="spacer"></span><button class="btn sm" data-act="still" data-id="${r.id}">Still needed</button><button class="btn sm" data-act="release" data-id="${r.id}">Done, release it</button></div>`);
  }
  const soon = st?.deletingSoon || [];
  if (soon.length) banners.push(`<div class="banner info">${soon.length} exported incident${soon.length > 1 ? "s" : ""} will have video removed in the next 2 weeks (${soon.map((s) => esc(s.reason) + " on " + fmtShortDate(s.deleteAfter)).join(", ")}). Turn on Keep in Recent lookups if still needed.</div>`);
  view.innerHTML = `
    ${banners.join("")}
    <div class="hero">
      <div class="card">
        <h1>Find footage</h1>
        <p class="muted">Pick a day and time, look through the cameras, mark the moments that matter, and save them as video files.</p>
        <ol class="steps">
          <li>Tell us who you are and why you're looking</li>
          <li>Choose a day, a time and how wide to look</li>
          <li>Scrub through cameras and mark the key moments</li>
          <li>Export the moments to a folder or thumb drive</li>
        </ol>
        <div class="row" style="margin-top:20px"><button class="btn primary big" data-go="start">Start a lookup</button></div>
      </div>
      <div class="card">
        <h2>Recent lookups</h2>
        <div id="homeRecent" class="small muted">Loading…</div>
        <div class="row" style="margin-top:12px"><button class="btn" data-go="recent">See all lookups</button></div>
      </div>
    </div>
    <div class="chips">${statusChips(st)}</div>`;
  view.onclick = async (e) => {
    const b = e.target.closest("[data-act]");
    if (!b) return;
    if (b.dataset.act === "still") { await api("POST", `/api/incidents/${b.dataset.id}/still-needed`); toast("Kept for another 90 days"); home(); }
    if (b.dataset.act === "release") { await api("POST", `/api/incidents/${b.dataset.id}/keep`, { keep: false }); toast("Released. Normal 90-day cleanup applies"); home(); }
  };
  try {
    const list = (await api("GET", "/api/incidents")).slice(0, 4);
    $("#homeRecent").innerHTML = list.length ? list.map((i) => `<div style="padding:8px 0;border-bottom:1px solid var(--line)"><b style="color:var(--text)">${esc(i.reason)}</b><br>${esc(i.name)} · ${fmtShortDate(i.created)} · ${LEVELS[i.level]?.[0] || ""}</div>`).join("") : "No lookups yet.";
  } catch { $("#homeRecent").textContent = "Couldn't load lookups."; }
}

// ---- Start a lookup ----
async function start() {
  const names = await api("GET", "/api/names").catch(() => []);
  view.innerHTML = `
    <div class="card" style="max-width:720px;margin:0 auto">
      <h1>Start a lookup</h1>
      <p class="muted">This is recorded in the lookup log, along with what you search and export.</p>
      <form id="startForm" novalidate>
        <div class="field"><label class="f" for="name">Your name</label>
          <input type="text" id="name" list="names" autocomplete="off" placeholder="Pat Smith">
          <datalist id="names">${names.map((n) => `<option value="${esc(n)}">`).join("")}</datalist></div>
        <div class="field"><label class="f" for="reason">Reason for looking</label>
          <input type="text" id="reason" autocomplete="off" placeholder="Package missing from front porch"></div>
        <div class="field"><label class="f">How serious is it?</label>
          <div class="levels">${Object.entries(LEVELS).map(([k, [t, d]], i) => `<label class="level"><input type="radio" name="level" value="${k}" ${i === 0 ? "checked" : ""}><b>${t}</b><span>${d}</span></label>`).join("")}</div></div>
        <div class="err" id="startErr"></div>
        <div class="row" style="margin-top:16px"><button class="btn primary big" type="submit">Continue</button>
          <span class="spacer"></span><button class="btn ghost" type="button" data-go="recent">Add to an earlier lookup instead</button></div>
      </form>
    </div>`;
  $("#name").focus();
  $("#startForm").onsubmit = async (e) => {
    e.preventDefault();
    const body = { name: $("#name").value.trim(), reason: $("#reason").value.trim(), level: $("input[name=level]:checked").value };
    if (!body.name) return ($("#startErr").textContent = "Enter your name");
    if (!body.reason) return ($("#startErr").textContent = "Enter a reason");
    try {
      S.incident = await api("POST", "/api/incidents", body);
      S.results = null; S.win = null; S.marks = { start: null, end: null };
      go("search");
    } catch (err) { $("#startErr").textContent = err.message; }
  };
  $$("#startForm input").forEach((i) => i.addEventListener("input", () => ($("#startErr").textContent = "")));
}

function incidentBar() {
  const i = S.incident;
  return `<div class="incbar"><span class="title">${esc(i.reason)}</span>
    <span class="badge ${i.level === "official" ? "danger" : i.level === "happened" ? "warn" : "gray"}">${LEVELS[i.level]?.[0]}</span>
    <span class="muted small">Looked up by ${esc(i.name)}</span></div>`;
}

// ---- Search ----
async function search() {
  if (!S.incident) return go("start");
  if (!S.status) await loadStatus();
  const now = new Date();
  if (!S.date) {
    const first = S.incident.moments?.[0];
    const d = first ? new Date(first.start) : now;
    S.date = ymd(d); S.time = hm(first ? d : new Date(now - 30 * MIN));
  }
  const today = ymd(now), yest = ymd(new Date(now - DAY));
  view.innerHTML = `${incidentBar()}
    <div class="searchgrid">
      <div class="card">
        <h2>When did it happen?</h2>
        <label class="f">Day</label>
        <div class="datechips">
          <button class="btn ${S.date === today ? "on" : ""}" data-date="${today}">Today</button>
          <button class="btn ${S.date === yest ? "on" : ""}" data-date="${yest}">Yesterday</button>
          <input type="date" id="date" value="${S.date}" max="${today}" style="width:auto">
        </div>
        <div id="ageWarn"></div>
        <div class="field" style="margin-top:14px"><label class="f" for="time">About what time?</label>
          <input type="time" id="time" value="${S.time}" style="max-width:200px"></div>
        <label class="f" for="half">How wide to look</label>
        <div class="slider"><span class="small muted">Narrow</span><input type="range" id="half" min="0" max="${HALF_OPTIONS.length - 1}" step="1" value="${S.halfIdx}"><span class="small muted">Wide</span></div>
        <div class="windowtxt" id="winTxt"></div>
        <div class="muted small" id="winSub"></div>
        <div class="err" id="searchErr"></div>
        <div class="row" style="margin-top:18px"><button class="btn primary big" id="find">Find footage</button></div>
      </div>
      <div class="card">
        <h2>Activity that day</h2>
        <p class="muted small">Taller bars mean more motion alerts from the cameras. Click a bar to jump to that time.</p>
        <div class="activity" id="activity" aria-label="Motion alerts by time of day"></div>
        <div class="hours"><span>12a</span><span>6a</span><span>12p</span><span>6p</span><span>12a</span></div>
        <div class="small muted" id="actHover" style="margin-top:8px;min-height:22px"></div>
        <h3 style="margin-top:16px">Busiest moments</h3>
        <div id="busy" class="small muted">Loading…</div>
      </div>
    </div>`;

  const upd = () => {
    S.date = $("#date").value || S.date;
    S.time = $("#time").value || S.time;
    S.halfIdx = +$("#half").value;
    const c = parseLocal(S.date, S.time), h = HALF_OPTIONS[S.halfIdx] * MIN;
    $("#winTxt").textContent = `${fmtTime(c - h, false)} to ${fmtTime(c + h, false)}`;
    $("#winSub").textContent = `${fmtDate(c)} · ${HALF_OPTIONS[S.halfIdx]} minutes either side`;
    const w = $("#ageWarn"), o = S.status?.oldest;
    if (o && c + h < o) w.innerHTML = `<div class="banner" style="margin-top:10px">That's older than the oldest footage still kept (${fmtDate(o)}). Blue Iris has already deleted it.</div>`;
    else if (o && c - h < o + 7 * DAY) w.innerHTML = `<div class="banner" style="margin-top:10px">This footage is among the oldest still kept and may be deleted by Blue Iris soon. Export it to keep a copy.</div>`;
    else w.innerHTML = "";
    $$(".activity div").forEach((d) => d.classList.toggle("sel", Math.abs(+d.dataset.t + 7.5 * MIN - c) <= h));
  };
  let activityFor = null;
  const loadActivity = async () => {
    if (activityFor === S.date) return;
    activityFor = S.date;
    const d0 = dayStart(S.date);
    const al = await api("GET", `/api/alerts?from=${d0}&to=${d0 + DAY}`).catch(() => []);
    const buckets = Array(96).fill(0);
    al.forEach((a) => { const i = Math.floor((a.start - d0) / (15 * MIN)); if (i >= 0 && i < 96) buckets[i]++; });
    const mx = Math.max(1, ...buckets);
    $("#activity").innerHTML = buckets.map((n, i) => `<div data-t="${d0 + i * 15 * MIN}" data-n="${n}" style="height:${Math.max(3, (n / mx) * 100)}%"></div>`).join("");
    const top = buckets.map((n, i) => [n, i]).filter((x) => x[0] > 0).sort((a, b) => b[0] - a[0]).slice(0, 5).sort((a, b) => a[1] - b[1]);
    $("#busy").innerHTML = top.length ? top.map(([n, i]) => `<button class="btn sm" data-jump="${d0 + i * 15 * MIN + 7 * MIN}" style="margin:0 6px 6px 0">${fmtTime(d0 + i * 15 * MIN, false)} · ${n} alert${n > 1 ? "s" : ""}</button>`).join("") : "No motion alerts recorded that day.";
    upd();
  };
  view.onclick = (e) => {
    const d = e.target.closest("[data-date]");
    if (d) { $("#date").value = d.dataset.date; $$("[data-date]").forEach((b) => b.classList.toggle("on", b === d)); upd(); loadActivity(); }
    const j = e.target.closest("[data-jump]");
    if (j) { $("#time").value = hm(new Date(+j.dataset.jump)); upd(); }
    const bar = e.target.closest(".activity div");
    if (bar) { $("#time").value = hm(new Date(+bar.dataset.t + 7 * MIN)); upd(); }
  };
  $("#activity").onmousemove = (e) => {
    const bar = e.target.closest(".activity div");
    $("#actHover").textContent = bar ? `${fmtTime(+bar.dataset.t, false)}–${fmtTime(+bar.dataset.t + 15 * MIN, false)}: ${bar.dataset.n} alert${bar.dataset.n === "1" ? "" : "s"}` : "";
  };
  $("#date").onchange = () => { $$("[data-date]").forEach((b) => b.classList.toggle("on", b.dataset.date === $("#date").value)); upd(); loadActivity(); };
  $("#time").oninput = upd;
  $("#half").oninput = upd;
  $("#find").onclick = async () => {
    upd();
    const c = parseLocal(S.date, S.time), h = HALF_OPTIONS[S.halfIdx] * MIN;
    if (c - h > Date.now()) return ($("#searchErr").textContent = "That time hasn't happened yet");
    S.win = { start: c - h, end: Math.min(c + h, Date.now()) };
    S.player = null;
    go("results");
  };
  upd();
  loadActivity();
}

// ---- Results + player ----
async function results() {
  if (!S.incident || !S.win) return go("search");
  view.innerHTML = `${incidentBar()}<div class="empty"><span class="spin"></span><p style="margin-top:10px">Looking through the cameras…</p></div>`;
  try {
    S.results = await api("POST", `/api/incidents/${S.incident.id}/search`, S.win);
  } catch (e) {
    view.innerHTML = `${incidentBar()}<div class="banner">Couldn't search: ${esc(e.message)}</div><button class="btn" data-go="search">Back to search</button>`;
    return;
  }
  const cams = S.results.cameras;
  const withVideo = cams.filter((c) => c.hasVideo);
  const w = S.win;
  view.innerHTML = `${incidentBar()}
    <div class="row" style="margin-bottom:14px">
      <button class="btn" data-go="search">← Change search</button>
      <button class="btn ghost" data-shift="-1">◀ Earlier</button>
      <div><b style="font-size:18px">${fmtTime(w.start, false)} – ${fmtTime(w.end, false)}</b> <span class="muted">${fmtDate(w.start)}</span></div>
      <button class="btn ghost" data-shift="1">Later ▶</button>
      <span class="spacer"></span><span class="muted small">${withVideo.length} of ${cams.length} cameras recorded in this window</span>
    </div>
    <div class="results">
      <div>
        <div id="player"></div>
        <div id="rows">${cams.map(camRow).join("")}</div>
      </div>
      <aside class="side"><div class="card" id="side"></div></aside>
    </div>`;
  renderSide();
  if (S.player && covered(cams.find((c) => c.id === S.player.cam)?.spans || [], S.player.t)) renderPlayer();
  else if (!withVideo.length) $("#player").innerHTML = `<div class="banner">No camera recorded anything in this window. Try a wider window or a different time.</div>`;
  else $("#player").innerHTML = `<div class="banner info">Click any snapshot to open that camera and scrub through the video.</div>`;

  view.onclick = (e) => {
    const sh = e.target.closest("[data-shift]");
    if (sh) {
      const d = (w.end - w.start) * +sh.dataset.shift;
      if (w.start + d > Date.now()) return toast("That's in the future");
      S.win = { start: w.start + d, end: Math.min(w.end + d, Date.now()) };
      const c = new Date((S.win.start + S.win.end) / 2); S.date = ymd(c); S.time = hm(c);
      return go("results");
    }
    const th = e.target.closest(".thumb[data-t]");
    if (th) { openPlayer(th.dataset.cam, +th.dataset.t); return; }
    const del = e.target.closest("[data-delmoment]");
    if (del) return delMoment(del.dataset.delmoment);
    const dn = e.target.closest("[data-delnote]");
    if (dn) return delNote(dn.dataset.delnote);
    const jm = e.target.closest("[data-jumpmoment]");
    if (jm) {
      const m = S.incident.moments.find((x) => x.id === jm.dataset.jumpmoment);
      if (m.start < w.start || m.end > w.end) {
        S.win = { start: m.start - 2 * MIN, end: Math.min(m.end + 2 * MIN, Date.now()) };
        S.player = { cam: m.cameras[0], t: m.start, playing: false, speed: 1, step: 1000 };
        return go("results");
      }
      return openPlayer(m.cameras[0], m.start);
    }
  };
}

function camRow(c) {
  const w = S.win;
  if (!c.hasVideo) {
    return `<div class="camrow off" data-cam="${esc(c.id)}"><div><div class="cname">${esc(c.name)}</div></div>
      <div class="muted small">${c.error ? "Couldn't load: " + esc(c.error) : "Nothing recorded in this window"}</div></div>`;
  }
  const n = 6, seg = (w.end - w.start) / n;
  const thumbs = [];
  for (let i = 0; i < n; i++) {
    let t = w.start + seg * (i + 0.5);
    if (!covered(c.spans, t)) {
      // nearest recorded time inside this slice, if any
      const s = c.spans.find((s) => s.end > w.start + seg * i && s.start < w.start + seg * (i + 1));
      t = s ? Math.max(s.start, w.start + seg * i) + Math.min(5000, (s.end - s.start) / 2) : null;
    }
    thumbs.push(t === null
      ? `<div class="thumb none">no video</div>`
      : `<button class="thumb" data-cam="${esc(c.id)}" data-t="${Math.round(t)}" aria-label="${esc(c.name)} at ${fmtTime(t)}"><img loading="lazy" src="${frameURL(c.id, t, 144)}" alt=""><span>${fmtTime(t, false)}</span></button>`);
  }
  const bar = c.spans.map((s) => `<i style="left:${pct(s.start, w)}%;width:${pct(s.end, w) - pct(s.start, w)}%"></i>`).join("")
    + c.alerts.map((a) => `<b style="left:${pct(a.start, w)}%"></b>`).join("");
  return `<div class="camrow ${S.player?.cam === c.id ? "sel" : ""}" data-cam="${esc(c.id)}">
    <div><div class="cname">${esc(c.name)}</div><div class="small muted">${c.alerts.length ? `${c.alerts.length} motion alert${c.alerts.length > 1 ? "s" : ""}` : "No alerts"}</div><div class="minibar">${bar}</div></div>
    <div class="thumbs">${thumbs.join("")}</div></div>`;
}

function openPlayer(cam, t) {
  stopPlay();
  S.player = { cam, t, playing: false, speed: S.player?.speed || 1, step: S.player?.step || 1000 };
  renderPlayer();
  $$(".camrow").forEach((r) => r.classList.toggle("sel", r.dataset.cam === cam));
  $("#player").scrollIntoView({ behavior: "smooth", block: "start" });
}

function renderPlayer() {
  const p = S.player, w = S.win;
  const cams = S.results.cameras.filter((c) => c.hasVideo);
  const c = S.results.cameras.find((x) => x.id === p.cam);
  const momentBlocks = S.incident.moments.filter((m) => m.cameras.includes(p.cam) && m.end > w.start && m.start < w.end)
    .map((m) => `<div class="mo" style="left:${Math.max(0, pct(m.start, w))}%;width:${Math.min(100, pct(m.end, w)) - Math.max(0, pct(m.start, w))}%" title="${esc(m.label)}"></div>`).join("");
  $("#player").innerHTML = `<div class="card player">
    <div class="row" style="margin-bottom:10px">
      <select id="camSel" style="width:auto;font-weight:600">${cams.map((x) => `<option value="${esc(x.id)}" ${x.id === p.cam ? "selected" : ""}>${esc(x.name)}</option>`).join("")}</select>
      <span class="muted small">Switch cameras to see the same moment from another angle</span>
      <span class="spacer"></span><button class="btn ghost sm" id="closePlayer">Close</button>
    </div>
    <div class="screen"><img id="frame" alt="Video frame"><div class="nov" id="nov" hidden>No recording at this moment</div><span class="loading" id="loading" hidden>Loading…</span></div>
    <div class="scrub" id="scrub" role="slider" aria-label="Scrub through time" tabindex="0">
      ${c.spans.map((s) => `<div class="cov" style="left:${pct(s.start, w)}%;width:${pct(s.end, w) - pct(s.start, w)}%"></div>`).join("")}
      ${momentBlocks}
      <div class="mk" id="mk" hidden></div>
      ${c.alerts.map((a) => `<div class="al" style="left:${pct(a.start, w)}%" title="Motion at ${fmtTime(a.start)}"></div>`).join("")}
      <div class="head" id="head"></div>
    </div>
    <div class="scrubtimes"><span>${fmtTime(w.start, false)}</span><span>${fmtTime((w.start + w.end) / 2, false)}</span><span>${fmtTime(w.end, false)}</span></div>
    <div class="legend"><span><i style="background:var(--cover)"></i>Recorded</span><span><i style="background:var(--alert)"></i>Motion alert</span><span><i style="background:var(--moment)"></i>Saved moment</span><span><i style="background:var(--mark)"></i>Being marked</span></div>
    <div class="controls">
      <span class="clock" id="clock"></span>
      <button class="btn" data-skip="-10000" title="Back 10 seconds">−10s</button>
      <button class="btn" data-stepdir="-1" title="Step back (←)">◀ Step</button>
      <button class="btn primary" id="play" style="min-width:96px">▶ Play</button>
      <button class="btn" data-stepdir="1" title="Step forward (→)">Step ▶</button>
      <button class="btn" data-skip="10000" title="Forward 10 seconds">+10s</button>
      <select id="speed" style="width:auto" title="Playback speed">${[1, 2, 4, 8].map((s) => `<option value="${s}" ${s === p.speed ? "selected" : ""}>${s}×</option>`).join("")}</select>
      <select id="step" style="width:auto" title="Step size">${[[250, "¼ s"], [1000, "1 s"], [5000, "5 s"]].map(([v, l]) => `<option value="${v}" ${v === p.step ? "selected" : ""}>Step ${l}</option>`).join("")}</select>
      <button class="btn ghost" id="nextAlert" title="Jump to the next motion alert">Next alert ⇥</button>
    </div>
    <div class="row" style="margin-top:12px">
      <button class="btn" id="markStart">Mark start</button>
      <button class="btn" id="markEnd">Mark end</button>
      <span class="small muted" id="markTxt"></span>
      <span class="spacer"></span>
      <button class="btn ghost" id="addNote">Add a note here</button>
    </div>
    <div id="momentForm"></div>
  </div>`;

  const scrub = $("#scrub");
  const seekFromEvent = (e) => {
    const r = scrub.getBoundingClientRect();
    const x = Math.min(Math.max(0, e.clientX - r.left), r.width);
    seek(w.start + (x / r.width) * (w.end - w.start), true);
  };
  scrub.onpointerdown = (e) => { stopPlay(); scrub.setPointerCapture(e.pointerId); seekFromEvent(e); scrub.onpointermove = seekFromEvent; };
  scrub.onpointerup = () => { scrub.onpointermove = null; showFrame(); };
  scrub.onkeydown = (e) => {
    if (e.key === "ArrowLeft") { e.preventDefault(); step(-1); }
    if (e.key === "ArrowRight") { e.preventDefault(); step(1); }
    if (e.key === " ") { e.preventDefault(); togglePlay(); }
  };
  $("#camSel").onchange = (e) => openPlayer(e.target.value, S.player.t);
  $("#closePlayer").onclick = () => { stopPlay(); S.player = null; $("#player").innerHTML = ""; $$(".camrow").forEach((r) => r.classList.remove("sel")); };
  $("#play").onclick = togglePlay;
  $("#speed").onchange = (e) => (S.player.speed = +e.target.value);
  $("#step").onchange = (e) => (S.player.step = +e.target.value);
  $$("[data-skip]", $("#player")).forEach((b) => (b.onclick = () => { stopPlay(); seek(S.player.t + +b.dataset.skip); }));
  $$("[data-stepdir]", $("#player")).forEach((b) => (b.onclick = () => step(+b.dataset.stepdir)));
  $("#nextAlert").onclick = () => {
    const nx = c.alerts.find((a) => a.start > S.player.t + 500);
    if (!nx) return toast("No more alerts on this camera in this window");
    stopPlay(); seek(nx.start - 3000);
  };
  $("#markStart").onclick = () => { S.marks.start = S.player.t; if (S.marks.end !== null && S.marks.end <= S.marks.start) S.marks.end = null; updMarks(); };
  $("#markEnd").onclick = () => {
    if (S.marks.start === null) return toast("Mark the start first");
    if (S.player.t <= S.marks.start) return toast("The end needs to be after the start");
    S.marks.end = S.player.t; updMarks();
  };
  $("#addNote").onclick = addNoteForm;
  updMarks();
  seek(p.t);
}

function seek(t, quick) {
  const w = S.win;
  S.player.t = Math.min(Math.max(t, w.start), w.end - 1);
  $("#head").style.left = pct(S.player.t, w) + "%";
  $("#clock").textContent = fmtTime(S.player.t);
  if (!quick) showFrame();
  else { clearTimeout(seek._t); seek._t = setTimeout(showFrame, 120); }
}

let frameSeq = 0;
function showFrame() {
  return new Promise((resolve) => {
    const p = S.player; if (!p) return resolve(false);
    const c = S.results.cameras.find((x) => x.id === p.cam);
    const img = $("#frame"), nov = $("#nov"), ld = $("#loading");
    if (!img) return resolve(false);
    if (!covered(c.spans, p.t)) { img.removeAttribute("src"); nov.hidden = false; ld.hidden = true; return resolve(false); }
    const seq = ++frameSeq;
    const next = new Image();
    ld.hidden = false;
    next.onload = () => { if (seq === frameSeq && $("#frame")) { img.src = next.src; nov.hidden = true; ld.hidden = true; } resolve(true); };
    next.onerror = () => { if (seq === frameSeq && $("#loading")) { ld.hidden = true; } resolve(false); };
    // Preview uses a low-resolution frame to keep the camera PC light. Exports are full quality.
    next.src = frameURL(p.cam, Math.floor(p.t / 250) * 250, 360);
  });
}

function step(dir) { stopPlay(); seek(S.player.t + dir * S.player.step); }

// Playback shows about 4 frames per second, waiting for each frame before the next (never piles up).
function togglePlay() { S.player?.playing ? stopPlay() : startPlay(); }
async function startPlay() {
  const p = S.player; if (!p) return;
  p.playing = true; $("#play").textContent = "❚❚ Pause";
  const token = (startPlay.token = (startPlay.token || 0) + 1);
  while (S.player && S.player.playing && token === startPlay.token) {
    const t0 = performance.now();
    const nt = S.player.t + 250 * S.player.speed;
    if (nt >= S.win.end - 1) { stopPlay(); break; }
    seek(nt, true); clearTimeout(seek._t);
    await showFrame();
    await new Promise((r) => setTimeout(r, Math.max(0, 250 - (performance.now() - t0))));
  }
}
function stopPlay() {
  if (S.player) S.player.playing = false;
  startPlay.token = (startPlay.token || 0) + 1;
  const b = $("#play"); if (b) b.textContent = "▶ Play";
}

function updMarks() {
  const { start: s, end: e } = S.marks, w = S.win, mk = $("#mk");
  if (!mk) return;
  if (s !== null) {
    const a = Math.max(0, pct(s, w)), b = e !== null ? Math.min(100, pct(e, w)) : a + 0.4;
    mk.hidden = false; mk.style.left = a + "%"; mk.style.width = Math.max(0.4, b - a) + "%";
  } else mk.hidden = true;
  $("#markTxt").textContent = s === null ? "Mark the start and end of something important to save it as a moment."
    : e === null ? `Start ${fmtTime(s)}. Now find the end and press Mark end.` : `${fmtTime(s)} – ${fmtTime(e)} (${fmtDur(e - s)})`;
  if (s !== null && e !== null) momentForm(); else $("#momentForm").innerHTML = "";
}

function momentForm() {
  const cams = S.results.cameras.filter((c) => c.hasVideo);
  const { start: s, end: e } = S.marks;
  $("#momentForm").innerHTML = `<div class="momentform">
    <h3>Save this as moment ${momentKey(S.incident.moments.length)}</h3>
    <label class="f" for="mLabel">Label</label>
    <input type="text" id="mLabel" placeholder="Person walks to the stairs" autocomplete="off">
    <label class="f" style="margin-top:12px">Cameras to include</label>
    <div class="camchecks">${cams.map((c) => `<label><input type="checkbox" value="${esc(c.id)}" ${c.id === S.player.cam ? "checked" : ""} ${covered(c.spans, s) || covered(c.spans, e) || c.spans.some((x) => x.start < e && x.end > s) ? "" : "disabled"}>${esc(c.name)}</label>`).join("")}</div>
    ${e - s > 30 * MIN ? `<div class="banner">This moment is ${fmtDur(e - s)} long. Long exports take a while and use more disk space.</div>` : ""}
    <div class="err" id="mErr"></div>
    <div class="row"><button class="btn primary" id="mSave">Save moment</button><button class="btn ghost" id="mCancel">Cancel</button></div>
  </div>`;
  $("#mLabel").focus();
  $("#mCancel").onclick = () => { S.marks = { start: null, end: null }; updMarks(); };
  $("#mSave").onclick = async () => {
    const camsSel = $$("#momentForm .camchecks input:checked").map((i) => i.value);
    if (!camsSel.length) return ($("#mErr").textContent = "Pick at least one camera");
    try {
      S.incident = await api("POST", `/api/incidents/${S.incident.id}/moments`, { label: $("#mLabel").value, start: Math.round(s), end: Math.round(e), cameras: camsSel });
      S.marks = { start: null, end: null };
      toast("Moment saved");
      renderSide(); renderPlayer();
    } catch (err) { $("#mErr").textContent = err.message; }
  };
}

function addNoteForm() {
  const t = S.player.t, cam = S.player.cam;
  $("#momentForm").innerHTML = `<div class="momentform"><h3>Note at ${fmtTime(t)} · ${esc(camName(cam))}</h3>
    <input type="text" id="nText" placeholder="Falls on the third step" autocomplete="off">
    <div class="err" id="nErr"></div>
    <div class="row" style="margin-top:10px"><button class="btn primary" id="nSave">Save note</button><button class="btn ghost" id="nCancel">Cancel</button></div></div>`;
  $("#nText").focus();
  $("#nCancel").onclick = () => updMarks();
  const save = async () => {
    const text = $("#nText").value.trim();
    if (!text) return ($("#nErr").textContent = "Type a note first");
    try {
      S.incident = await api("POST", `/api/incidents/${S.incident.id}/notes`, { time: Math.round(t), camera: cam, text });
      toast("Note saved"); renderSide(); updMarks();
    } catch (err) { $("#nErr").textContent = err.message; }
  };
  $("#nSave").onclick = save;
  $("#nText").onkeydown = (e) => { if (e.key === "Enter") save(); };
}

async function delMoment(id) {
  try { S.incident = await api("DELETE", `/api/incidents/${S.incident.id}/moments/${id}`); renderSide(); if (S.player) renderPlayer(); }
  catch (e) { toast(e.message); }
}
async function delNote(id) {
  try { S.incident = await api("DELETE", `/api/incidents/${S.incident.id}/notes/${id}`); renderSide(); }
  catch (e) { toast(e.message); }
}

function renderSide() {
  const i = S.incident;
  const ms = i.moments, pending = ms.filter((m) => !m.exported).length;
  $("#side").innerHTML = `<h2>This incident</h2>
    <p class="small muted">Moments are the pieces of the story you want to keep. Each one becomes its own video file per camera.</p>
    ${ms.length ? `<ul class="mlist">${ms.map((m, k) => `<li><span class="mkey">${momentKey(k)}</span><b>${esc(m.label)}</b>
      <div class="muted">${fmtTime(m.start)} – ${fmtTime(m.end)} · ${fmtDur(m.end - m.start)}</div>
      <div class="muted">${m.cameras.map((c) => esc(camName(c))).join(", ")}</div>
      <div class="row" style="margin-top:4px;gap:6px"><button class="btn sm ghost" data-jumpmoment="${m.id}">View</button>
      ${m.exported ? `<span class="badge">Exported</span>` : `<button class="btn sm ghost danger" data-delmoment="${m.id}">Remove</button>`}</div></li>`).join("")}</ul>`
      : `<div class="empty small" style="padding:16px 8px">No moments yet. Open a camera, then use Mark start and Mark end.</div>`}
    ${i.notes.length ? `<h3>Notes</h3><ul class="mlist">${[...i.notes].sort((a, b) => a.time - b.time).map((n) => `<li>${fmtTime(n.time)} · <span class="muted">${esc(camName(n.camera))}</span><br>${esc(n.text)} <button class="btn sm ghost danger" data-delnote="${n.id}" aria-label="Delete note">✕</button></li>`).join("")}</ul>` : ""}
    <button class="btn primary" style="width:100%" id="toExport" ${ms.length ? "" : "disabled"}>${pending ? `Export ${pending} moment${pending > 1 ? "s" : ""}` : ms.length ? "Export again / copy" : "Export"}</button>
    ${i.folder ? `<button class="btn ghost" style="width:100%;margin-top:6px" id="openFolder">Open export folder</button>` : ""}`;
  const te = $("#toExport"); if (te) te.onclick = () => go("exportView");
  const of = $("#openFolder"); if (of) of.onclick = () => api("POST", `/api/incidents/${i.id}/open`).catch((e) => toast(e.message));
}

// ---- Export ----
async function exportView() {
  const i = S.incident;
  if (!i) return go("home");
  if (!S.status) await loadStatus();
  const dests = await api("GET", "/api/destinations").catch(() => []);
  const pending = i.moments.filter((m) => !m.exported);
  const files = pending.reduce((n, m) => n + m.cameras.length, 0);
  view.innerHTML = `${incidentBar()}
    <div class="card" style="max-width:760px;margin:0 auto">
      <h1>Export</h1>
      ${pending.length ? `<p class="muted">${pending.length} moment${pending.length > 1 ? "s" : ""} → ${files} video file${files > 1 ? "s" : ""}, plus snapshots and a summary page with the timeline.</p>
        <ul class="mlist">${pending.map((m) => `<li><span class="mkey">${momentKey(i.moments.indexOf(m))}</span><b>${esc(m.label)}</b> · ${fmtTime(m.start)} – ${fmtTime(m.end)} · ${m.cameras.map((c) => esc(camName(c))).join(", ")}</li>`).join("")}</ul>`
        : `<p class="muted">Everything in this incident is already exported. You can still copy the folder to a thumb drive.</p>`}
      <div class="field"><label class="f">Saved to</label><div class="small" style="padding:10px 12px;background:var(--card2);border:1px solid var(--line);border-radius:8px;word-break:break-all">${esc(i.folder || S.status?.exportRoot + " › (new folder for this incident)")}</div></div>
      <div class="field"><label class="f" for="copyTo">Also copy to</label>
        <div class="row"><select id="copyTo" style="flex:1"><option value="">Don't copy</option>${dests.map((d) => `<option value="${esc(d.path)}">${esc(d.label)} · ${fmtBytes(d.free)} free</option>`).join("")}</select>
        <button class="btn" id="refreshDests">Refresh</button></div>
        <div class="small muted" style="margin-top:4px">Plug in a thumb drive, then press Refresh.</div></div>
      <div class="field"><label class="switch"><input type="checkbox" id="keep" ${i.keep ? "checked" : ""}> Keep: skip automatic cleanup</label>
        <div class="small muted" style="margin-top:4px">${i.keep ? "This incident's video stays until someone turns Keep off." : `Without Keep, video in the export folder is removed ${S.status?.retentionDays || 90} days after export. The summary and snapshots stay. Copies on other drives are never touched.`}</div></div>
      <div class="err" id="exErr"></div>
      <div class="row" style="margin-top:12px"><button class="btn primary big" id="doExport">${pending.length ? "Export now" : "Copy now"}</button><button class="btn ghost" id="back">Back</button></div>
      <div id="exResult"></div>
    </div>`;
  $("#back").onclick = () => go("results");
  $("#refreshDests").onclick = () => exportView();
  $("#keep").onchange = async (e) => {
    try { S.incident = await api("POST", `/api/incidents/${i.id}/keep`, { keep: e.target.checked }); toast(e.target.checked ? "Keep is on" : "Keep is off"); }
    catch (err) { toast(err.message); e.target.checked = !e.target.checked; }
  };
  $("#doExport").onclick = async () => {
    const btn = $("#doExport");
    if (!pending.length && !$("#copyTo").value) return ($("#exErr").textContent = "Choose a drive to copy to");
    btn.disabled = true; btn.innerHTML = `<span class="spin"></span> Exporting…`;
    $("#exErr").textContent = "";
    try {
      const r = await api("POST", `/api/incidents/${i.id}/export`, { copyTo: $("#copyTo").value });
      S.incident = await api("GET", `/api/incidents/${i.id}`);
      $("#exResult").innerHTML = `<div class="banner info" style="margin-top:18px;display:block">
        <b>Export finished.</b> ${r.files?.length || 0} file${r.files?.length === 1 ? "" : "s"} saved to<br><span class="small" style="word-break:break-all">${esc(r.folder)}</span>
        ${r.copiedTo ? `<br>Copied to <span class="small">${esc(r.copiedTo)}</span>` : ""}
        ${r.warnings?.length ? `<div style="margin-top:8px;color:var(--danger)">${r.warnings.map(esc).join("<br>")}</div>` : ""}
        <div class="row" style="margin-top:12px"><button class="btn" id="openF">Open folder</button><button class="btn" id="more">Back to incident</button><button class="btn" data-go="home">Done</button></div></div>`;
      btn.innerHTML = "Exported";
      $("#openF").onclick = () => api("POST", `/api/incidents/${i.id}/open`).catch((e) => toast(e.message));
      $("#more").onclick = () => go("results");
    } catch (err) {
      $("#exErr").textContent = err.message;
      btn.disabled = false; btn.textContent = "Try again";
    }
  };
}

// ---- Recent lookups ----
async function recent() {
  view.innerHTML = `<div class="empty"><span class="spin"></span></div>`;
  const [list, st] = await Promise.all([api("GET", "/api/incidents").catch(() => []), loadStatus()]);
  const status = (i) => {
    if (i.videoRemoved) return `<span class="badge gray">Video removed</span>`;
    if (!i.folder) return `<span class="badge gray">Not exported</span>`;
    if (i.keep) return `<span class="badge">Kept</span>`;
    return `<span class="small muted">Video removed ${fmtShortDate(i.deleteAfter)}</span>`;
  };
  view.innerHTML = `<div class="row" style="margin-bottom:16px"><h1 style="margin:0">Recent lookups</h1><span class="spacer"></span>
      <button class="btn" id="openExports">Open exports folder</button><button class="btn primary" data-go="start">Start a lookup</button></div>
    ${list.length ? `<table class="list"><thead><tr><th>When</th><th>Reason</th><th>Level</th><th>Who</th><th>Moments</th><th>Status</th><th>Keep</th><th></th></tr></thead><tbody>
      ${list.map((i) => `<tr data-id="${i.id}">
        <td>${fmtShortDate(i.moments[0]?.start || i.created)}<div class="tiny muted">${i.moments[0] ? fmtTime(i.moments[0].start, false) : "looked up " + fmtTime(i.created, false)}</div></td>
        <td><b>${esc(i.reason)}</b></td>
        <td><span class="badge ${i.level === "official" ? "danger" : i.level === "happened" ? "warn" : "gray"}">${LEVELS[i.level]?.[0]}</span></td>
        <td>${esc(i.name)}</td><td>${i.moments.length}</td><td>${status(i)}</td>
        <td>${i.folder && !i.videoRemoved ? `<label class="switch" title="Skip automatic cleanup"><input type="checkbox" data-keep="${i.id}" ${i.keep ? "checked" : ""}></label>` : ""}</td>
        <td style="white-space:nowrap"><button class="btn sm" data-reopen="${i.id}">Open</button> ${i.folder ? `<button class="btn sm ghost" data-folder="${i.id}">Folder</button>` : ""}</td></tr>`).join("")}
      </tbody></table>` : `<div class="card empty">No lookups yet. <button class="btn primary" data-go="start" style="margin-left:8px">Start a lookup</button></div>`}
    <p class="small muted" style="margin-top:14px">Every lookup, search and export is written to <b>lookup-log.csv</b> in the exports folder. Video in exported folders is removed ${st?.retentionDays || 90} days after export unless Keep is on.</p>
    <div id="reopenBox"></div>`;
  $("#openExports").onclick = () => api("POST", "/api/open-exports").catch((e) => toast(e.message));
  view.onclick = async (e) => {
    const f = e.target.closest("[data-folder]");
    if (f) return api("POST", `/api/incidents/${f.dataset.folder}/open`).catch((er) => toast(er.message));
    const r = e.target.closest("[data-reopen]");
    if (r) return reopenForm(list.find((x) => x.id === r.dataset.reopen));
  };
  $$("[data-keep]").forEach((cb) => (cb.onchange = async () => {
    try { await api("POST", `/api/incidents/${cb.dataset.keep}/keep`, { keep: cb.checked }); toast(cb.checked ? "Keep is on" : "Keep is off. Normal cleanup restarts at 90 days"); recent(); }
    catch (er) { toast(er.message); cb.checked = !cb.checked; }
  }));
}

async function reopenForm(inc) {
  const names = await api("GET", "/api/names").catch(() => []);
  $("#reopenBox").innerHTML = `<div class="card" style="margin-top:16px;max-width:560px">
    <h2>Open "${esc(inc.reason)}"</h2><p class="small muted">Reopening is logged. Who's looking?</p>
    <input type="text" id="rName" list="rNames" placeholder="Your name" autocomplete="off"><datalist id="rNames">${names.map((n) => `<option value="${esc(n)}">`).join("")}</datalist>
    <div class="err" id="rErr"></div>
    <div class="row" style="margin-top:12px"><button class="btn primary" id="rGo">Continue</button></div></div>`;
  $("#reopenBox").scrollIntoView({ behavior: "smooth" });
  $("#rName").focus();
  const goOn = async () => {
    const name = $("#rName").value.trim();
    if (!name) return ($("#rErr").textContent = "Enter your name");
    try {
      S.incident = await api("POST", `/api/incidents/${inc.id}/reopen`, { name });
      S.marks = { start: null, end: null }; S.player = null; S.results = null;
      const m = S.incident.moments;
      if (m.length) {
        const s = Math.min(...m.map((x) => x.start)), en = Math.max(...m.map((x) => x.end));
        S.win = { start: s - 5 * MIN, end: Math.min(en + 5 * MIN, Date.now()) };
        const c = new Date(s); S.date = ymd(c); S.time = hm(c);
        go("results");
      } else { S.date = null; go("search"); }
    } catch (er) { $("#rErr").textContent = er.message; }
  };
  $("#rGo").onclick = goOn;
  $("#rName").onkeydown = (e) => { if (e.key === "Enter") goOn(); };
}

// ---- Settings ----
async function settings() {
  const [{ settings: s, hasPassword, configDir }, st] = await Promise.all([api("GET", "/api/settings"), loadStatus()]);
  view.innerHTML = `<div class="card" style="max-width:760px;margin:0 auto">
    <h1>Settings</h1><p class="muted small">Stored only on this computer (${esc(configDir)}).</p>
    <div class="field"><label class="f">Video source</label>
      <div class="levels" style="grid-template-columns:repeat(2,minmax(0,1fr))">
        <label class="level"><input type="radio" name="mode" value="blueiris" ${s.mode === "blueiris" ? "checked" : ""}><b>Blue Iris</b><span>The real cameras on this PC</span></label>
        <label class="level"><input type="radio" name="mode" value="demo" ${s.mode !== "blueiris" ? "checked" : ""}><b>Demo</b><span>Made-up cameras for practice</span></label>
      </div></div>
    <div id="biFields">
      <div class="field"><label class="f" for="biUrl">Blue Iris web address</label><input type="text" id="biUrl" value="${esc(s.blueIrisUrl)}" placeholder="http://127.0.0.1:81"></div>
      <div class="row" style="align-items:flex-start">
        <div class="field" style="flex:1;min-width:200px"><label class="f" for="biUser">Blue Iris user</label><input type="text" id="biUser" value="${esc(s.blueIrisUser)}" autocomplete="off"></div>
        <div class="field" style="flex:1;min-width:200px"><label class="f" for="biPass">Password</label><input type="password" id="biPass" placeholder="${hasPassword ? "Saved (leave blank to keep)" : ""}" autocomplete="new-password"></div>
      </div>
      <div class="row" style="margin-bottom:18px"><button class="btn" id="test">Test connection</button><span id="testRes" class="small"></span></div>
    </div>
    <div class="field"><label class="f" for="root">Exports folder</label><input type="text" id="root" value="${esc(s.exportRoot)}"></div>
    <div class="field"><label class="f" for="ret">Remove exported video after (days)</label><input type="number" id="ret" min="7" max="3650" value="${s.retentionDays}" style="max-width:160px"></div>
    <div class="err" id="setErr"></div>
    <div class="row"><button class="btn primary" id="save">Save settings</button></div>
    <hr style="border:0;border-top:1px solid var(--line);margin:28px 0">
    <h2>Weekly cleanup</h2>
    <p class="small muted">Removes video from exports older than the limit above, every Thursday at 2:00 AM, even if nobody opens the app. Summaries and snapshots stay. Kept incidents are skipped.</p>
    <div class="row">${st?.os === "windows" ? `<button class="btn" id="installTask">${st.cleanupTask ? "Re-create" : "Set up"} weekly cleanup</button><span class="small">${st.cleanupTask ? "✓ Set up" : "Not set up yet"}</span>` : `<span class="small muted">The scheduled task is set up on the Windows camera PC.</span>`}
      <button class="btn ghost" id="runNow">Run cleanup now</button></div>
    <p class="tiny muted" style="margin-top:28px">Video Security Lookup ${esc(st?.version || "")}</p>
  </div>`;
  const syncMode = () => ($("#biFields").style.display = $("input[name=mode]:checked").value === "blueiris" ? "" : "none");
  $$("input[name=mode]").forEach((r) => (r.onchange = syncMode)); syncMode();
  const collect = () => ({ mode: $("input[name=mode]:checked").value, blueIrisUrl: $("#biUrl").value.trim(), blueIrisUser: $("#biUser").value.trim(), blueIrisPass: $("#biPass").value, exportRoot: $("#root").value.trim(), retentionDays: +$("#ret").value || 90 });
  $("#test").onclick = async () => {
    $("#testRes").textContent = "Testing…";
    try { const r = await api("POST", "/api/settings/test", collect()); $("#testRes").innerHTML = `<span style="color:var(--accent)">Connected. ${r.cameras} cameras found.</span>`; }
    catch (e) { $("#testRes").innerHTML = `<span style="color:var(--danger)">${esc(e.message)}</span>`; }
  };
  $("#save").onclick = async () => {
    try { await api("POST", "/api/settings", collect()); toast("Settings saved"); S.results = null; settings(); }
    catch (e) { $("#setErr").textContent = e.message; }
  };
  const it = $("#installTask");
  if (it) it.onclick = async () => { try { await api("POST", "/api/cleanup/install"); toast("Weekly cleanup set up"); settings(); } catch (e) { toast(e.message); } };
  $("#runNow").onclick = async () => { const r = await api("POST", "/api/cleanup/run"); toast(r.error ? r.error : `Cleanup done: ${r.cleaned} incident${r.cleaned === 1 ? "" : "s"} cleaned`); };
}

go("home");
