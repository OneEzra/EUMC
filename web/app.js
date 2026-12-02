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
// Search window: 10 minutes, starting a little before the chosen time (things usually start
// at the alert and run on after it). Earlier / Later on the results page move it along.
const LOOK_BEFORE = 2 * MIN, LOOK_AFTER = 8 * MIN;

const S = {
  status: null,
  incident: null,
  date: null,       // "YYYY-MM-DD"
  time: null,       // "HH:MM"
  sideMode: (() => { try { return localStorage.getItem("vsl.sideMode") || "time"; } catch { return "time"; } })(),
  win: null,        // {start, end}
  results: null,    // search response
  player: null,     // {cam, t, playing, speed, step}
  marks: { start: null, end: null },
  showQuiet: false, // also list cameras with no motion alerts in the window
};

async function api(method, path, body) {
  let res;
  try {
    res = await fetch(path, {
      method,
      headers: { "Content-Type": "application/json", "X-VSL": "1" },
      body: body === undefined ? undefined : JSON.stringify(body),
    });
  } catch {
    appDown(true); // nothing answered: the app's window was closed or the app stopped
    throw new Error("Video Security Lookup isn't running. Start it again, then refresh this page.");
  }
  appDown(false);
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error || res.statusText);
  return data;
}

// A bar across the top while the app isn't answering, so a closed app doesn't look like
// "no lookups" or a stuck export. It checks every few seconds and goes away once the app is back.
function appDown(down) {
  let el = $("#downBar");
  if (!down) { if (el) { el.remove(); clearInterval(appDown.t); appDown.t = null; } return; }
  if (!el) {
    el = document.createElement("div");
    el.id = "downBar";
    el.className = "downbar";
    el.setAttribute("role", "alert");
    el.innerHTML = `<b>Video Security Lookup isn't running.</b> Its window on this PC may have been closed, which also stops any export. Start it again from its shortcut (or the .exe), then <button class="linkbtn" onclick="location.reload()">refresh this page</button>.`;
    document.body.prepend(el);
    const b = $("#expBadge"); if (b) b.hidden = true;
  }
  if (!appDown.t) appDown.t = setInterval(() => fetch("/api/status").then((r) => r.ok && appDown(false)).catch(() => {}), 4000);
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
const momentKey = (i) => String(i + 1); // moments are numbered in capture order
// A label someone typed, or "" (older made-up labels like "Moment 3" or "Motion at 12:41 PM" count as none).
const customLabel = (l) => { l = (l || "").trim(); return /^(Moment \w+|Motion at \d{1,2}:\d{2}(:\d{2})? ?[AP]M)$/.test(l) ? "" : l; };

// ---- navigation ----
function go(name, ...args) {
  stopPlay();
  S.onExports = null; // the page being left no longer wants export updates
  S.view = name;
  $$(".top nav button").forEach((b) => b.classList.toggle("on", b.dataset.go === name));
  ({ home, start, search, results, exportView, exports, recent, settings })[name](...args);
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
  if (!st) return `<div class="chip"><span class="dot bad"></span>The app isn't running</div>`;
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
// ---- Updates ----
// A short "new version" box: used as the home page banner and in Settings.
function updateBox(u, inSettings) {
  if (!u) return "";
  if (!u.available) {
    if (!inSettings) return "";
    return `<p class="small ${u.error ? "err" : "muted"}">${u.error ? esc(u.error) : `You have the newest version (${esc(u.current)}).`}${u.checked ? ` Checked ${fmtTime(u.checked, false)}.` : ""}</p>`;
  }
  return `<div class="banner info updbox">
    <div style="flex:1;min-width:240px"><b>A new version is available: ${esc(u.latest)}</b> <span class="small">(you have ${esc(u.current)}${u.published ? `; released ${esc(u.published)}` : ""})</span>
      ${u.notes ? `<details><summary>What's new</summary><div class="updnotes">${esc(u.notes)}</div></details>` : ""}</div>
    ${u.canInstall ? `<button class="btn primary" data-update>Update now</button>` : `<span class="small">Updates install on the Windows camera PC.</span>`}
  </div>`;
}
// Installs the update, then waits for the new version to answer and reloads the page.
async function doUpdate(btn) {
  if (!confirm("Update Video Security Lookup now? The app restarts and this page reloads in a few seconds.")) return;
  btn.disabled = true; btn.innerHTML = `<span class="spin"></span> Updating…`;
  const was = S.status?.version;
  try { await api("POST", "/api/update/install"); }
  catch (e) { btn.disabled = false; btn.textContent = "Update now"; return toast(e.message); }
  toast("Installing the new version. The page will reload by itself.");
  for (let i = 0; i < 60; i++) {
    await new Promise((r) => setTimeout(r, 1000));
    try {
      const st = await fetch("/api/status", { cache: "no-store" }).then((r) => r.json());
      if (st.version && st.version !== was) return location.reload();
    } catch { /* the app is restarting */ }
  }
  toast("The new version is taking a while to start. Close this window and open the app again.");
}
document.addEventListener("click", (e) => { const b = e.target.closest("[data-update]"); if (b) doUpdate(b); });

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
    <div id="updBanner"></div>
    ${banners.join("")}
    <div class="hero">
      <div class="card">
        <h1>Find footage</h1>
        <p class="muted">Pick a day and time, look through the cameras, mark the moments that matter, and save them as video files.</p>
        <ol class="steps">
          <li>Tell us who you are and why you're looking</li>
          <li>Choose the day and about what time</li>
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
    const r = e.target.closest("[data-reopen]");
    if (r) {
      $$(".lookcard").forEach((x) => x.classList.toggle("on", x === r));
      return reopenForm(homeList.find((x) => x.id === r.dataset.reopen));
    }
    const b = e.target.closest("[data-act]");
    if (!b) return;
    if (b.dataset.act === "still") { await api("POST", `/api/incidents/${b.dataset.id}/still-needed`); toast("Kept for another 90 days"); home(); }
    if (b.dataset.act === "release") { await api("POST", `/api/incidents/${b.dataset.id}/keep`, { keep: false }); toast("Released. Normal 90-day cleanup applies"); home(); }
  };
  api("GET", "/api/update").then((u) => { const b = $("#updBanner"); if (b) b.innerHTML = updateBox(u, false); }).catch(() => {});
  try {
    const list = (homeList = (await api("GET", "/api/incidents")).slice(0, 4));
    $("#homeRecent").innerHTML = list.length ? list.map((i) => `<button class="lookcard" data-reopen="${i.id}" aria-label="Open ${esc(i.reason)}">
      <span><b>${esc(i.reason)}</b><br><span class="muted">${esc(i.name)} · ${fmtShortDate(i.created)} · ${LEVELS[i.level]?.[0] || ""}${i.moments?.length ? ` · ${i.moments.length} moment${i.moments.length > 1 ? "s" : ""}` : ""}</span></span>
      <span class="go" aria-hidden="true">Open ›</span></button>`).join("") : "No lookups yet.";
  } catch (e) { $("#homeRecent").textContent = "Couldn't load lookups. " + e.message; }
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

const momentCountText = (i) => { const n = i.moments?.length || 0; return `${n} moment${n === 1 ? "" : "s"} captured`; };

function incidentBar(right = "") {
  const i = S.incident;
  return `<div class="incbar"><span class="title">${esc(i.reason)}</span>
    <span class="badge ${i.level === "official" ? "danger" : i.level === "happened" ? "warn" : "gray"}">${LEVELS[i.level]?.[0]}</span>
    <span class="muted small">Looked up by ${esc(i.name)}</span>
    <span class="badge" id="momCount" ${i.moments?.length ? "" : "hidden"}>${momentCountText(i)}</span>${right ? `<span class="spacer"></span>${right}` : ""}</div>`;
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
  // The day before yesterday by name (e.g. "Sun"), Yesterday, Today, then the calendar for anything older
  const dayChips = [2, 1, 0].map((k) => { // oldest first, Today next to the calendar
    const d = new Date(now); d.setDate(d.getDate() - k);
    return { date: ymd(d), label: k === 0 ? "Today" : k === 1 ? "Yesterday" : d.toLocaleDateString(undefined, { weekday: "short" }), full: d.toLocaleDateString(undefined, { weekday: "long", month: "long", day: "numeric" }) };
  });
  const today = dayChips[2].date;
  const hourMarks = [0, 3, 6, 9, 12, 15, 18, 21, 24].map((h) => (h % 24 === 0 ? "12a" : h === 12 ? "12p" : h < 12 ? `${h}a` : `${h - 12}p`));
  view.innerHTML = `${incidentBar()}
    <div class="card whencard">
      <div class="whenfields">
        <h2>When did it happen?</h2>
        <div class="row" style="align-items:flex-end;gap:20px">
          <div><label class="f">Day</label>
            <div class="datechips" style="margin:0">
              ${dayChips.map((c) => `<button class="btn ${S.date === c.date ? "on" : ""}" data-date="${c.date}" title="${c.full}" aria-label="${c.full}">${c.label}</button>`).join("")}
              <input type="date" id="date" value="${S.date}" max="${today}" style="width:auto">
            </div></div>
          <div><label class="f" for="time">About what time?</label>
            <input type="time" id="time" value="${S.time}" style="width:170px"></div>
        </div>
        <div class="muted small" id="winSub" style="margin-top:10px"></div>
        <div id="ageWarn"></div>
        <div class="err" id="searchErr"></div>
      </div>
      <div class="whengo"><button class="btn primary big" id="find">Find footage</button></div>
    </div>
    <div class="card" style="margin-top:20px">
      <div class="row" style="justify-content:space-between;align-items:baseline">
        <h2 style="margin:0">Activity that day</h2>
        <span class="small muted" id="actHover"></span>
      </div>
      <p class="muted small" style="margin-top:6px">Taller bars mean more motion alerts. Tap a bar to look at that time.</p>
      <div class="activity big" id="activity" aria-label="Motion alerts by time of day"><div class="bars" id="bars"></div></div>
      <div class="hours">${hourMarks.map((h) => `<span>${h}</span>`).join("")}</div>
      <h3 style="margin-top:18px">Busiest moments</h3>
      <div id="busy" class="small muted">Loading…</div>
    </div>`;

  const win = () => { const t = parseLocal(S.date, S.time); return { start: t - LOOK_BEFORE, end: t + LOOK_AFTER }; };
  const draw = () => {
    const { start: a, end: e } = win();
    $("#winSub").textContent = `Looks through ${fmtTime(a, false)} to ${fmtTime(e, false)} on ${fmtDate(a)}. You can move earlier or later on the next page.`;
    $$("#bars div").forEach((d) => d.classList.toggle("sel", +d.dataset.t < e && +d.dataset.t + 15 * MIN > a));
    const w = $("#ageWarn"), o = S.status?.oldest;
    if (o && e < o) w.innerHTML = `<div class="banner" style="margin-top:10px">That's older than the oldest footage still kept (${fmtDate(o)}). Blue Iris has already deleted it.</div>`;
    else if (o && a < o + 7 * DAY) w.innerHTML = `<div class="banner" style="margin-top:10px">This footage is among the oldest still kept and may be deleted by Blue Iris soon. Export it to keep a copy.</div>`;
    else w.innerHTML = "";
  };
  const setTime = (t) => { S.time = hm(new Date(t)); $("#time").value = S.time; draw(); };

  let activityFor = null;
  const loadActivity = async () => {
    if (activityFor === S.date) return;
    activityFor = S.date;
    const d0 = dayStart(S.date);
    const al = await api("GET", `/api/alerts?from=${d0}&to=${d0 + DAY}`).catch(() => []);
    const buckets = Array(96).fill(0);
    al.forEach((a) => { const i = Math.floor((a.start - d0) / (15 * MIN)); if (i >= 0 && i < 96) buckets[i]++; });
    const mx = Math.max(1, ...buckets);
    $("#bars").innerHTML = buckets.map((n, i) => `<div data-t="${d0 + i * 15 * MIN}" data-n="${n}" style="height:${Math.max(3, (n / mx) * 100)}%"></div>`).join("");
    const top = buckets.map((n, i) => [n, i]).filter((x) => x[0] > 0).sort((a, b) => b[0] - a[0]).slice(0, 5).sort((a, b) => a[1] - b[1]);
    $("#busy").innerHTML = top.length ? top.map(([n, i]) => `<button class="btn sm" data-jump="${d0 + i * 15 * MIN}" style="margin:0 6px 6px 0">${fmtTime(d0 + i * 15 * MIN, false)} · ${n} alert${n > 1 ? "s" : ""}</button>`).join("") : "No motion alerts recorded that day.";
    draw();
  };

  // Tap anywhere in a bar's column (not just on the bar) to pick that time.
  const chart = $("#activity");
  const bucketAt = (ev) => {
    const r = chart.getBoundingClientRect(), d0 = dayStart(S.date);
    const i = Math.min(95, Math.max(0, Math.floor(((ev.clientX - r.left) / r.width) * 96)));
    return d0 + i * 15 * MIN;
  };
  chart.onclick = (e) => setTime(bucketAt(e));
  chart.onmousemove = (e) => {
    const t = bucketAt(e), bar = $(`#bars div[data-t="${t}"]`);
    $("#actHover").textContent = bar ? `${fmtTime(t, false)}–${fmtTime(t + 15 * MIN, false)}: ${bar.dataset.n} alert${bar.dataset.n === "1" ? "" : "s"}` : "";
  };
  chart.onmouseleave = () => ($("#actHover").textContent = "");

  const changeDay = (day) => { S.date = day; draw(); loadActivity(); };
  view.onclick = (e) => {
    const d = e.target.closest("[data-date]");
    if (d) { $("#date").value = d.dataset.date; $$("[data-date]").forEach((b) => b.classList.toggle("on", b === d)); changeDay(d.dataset.date); }
    const j = e.target.closest("[data-jump]");
    if (j) setTime(+j.dataset.jump);
  };
  $("#date").onchange = () => { if (!$("#date").value) return; $$("[data-date]").forEach((b) => b.classList.toggle("on", b.dataset.date === $("#date").value)); changeDay($("#date").value); };
  $("#time").oninput = () => { if ($("#time").value) { S.time = $("#time").value; draw(); } };
  $("#find").onclick = () => {
    const { start: a, end: e } = win();
    if (a > Date.now()) return ($("#searchErr").textContent = "That time hasn't happened yet");
    S.win = { start: a, end: Math.min(e, Date.now()) };
    S.player = null;
    go("results");
  };
  draw();
  loadActivity();
}

// ---- Results + player ----
async function results() {
  if (!S.incident || !S.win) return go("search");
  if (!S.status) await loadStatus();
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
  const hotCount = cams.filter((c) => c.alerts?.length).length;
  view.innerHTML = `${incidentBar(`<button class="btn" data-go="search">← Change search</button>`)}
    <div class="row winrow">
      <div><b style="font-size:20px">${fmtTime(w.start, false)} – ${fmtTime(w.end, false)}</b> <span class="muted">${fmtDate(w.start)}</span></div>
      <span class="spacer"></span>
      <div class="shiftgroup" role="group" aria-label="Move the time window">
        <button class="btn" data-shift="-1" title="Look at the ${fmtDur(w.end - w.start)} before this">◀ Earlier</button>
        <button class="btn" data-shift="1" title="Look at the ${fmtDur(w.end - w.start)} after this">Later ▶</button>
      </div>
    </div>
    <div class="results">
      <div>
        <div id="player"></div>
        <div class="row rowsbar">
          <span class="muted small">${withVideo.length} of ${cams.length} cameras recorded in this window</span>
          <span class="spacer"></span>
          <label class="switch"><input type="checkbox" id="onlyHot" ${S.showQuiet ? "" : "checked"}> Only cameras with motion alerts <span class="muted">(${hotCount})</span></label>
        </div>
        <div id="rows">${camRows(cams)}</div>
      </div>
      <aside class="side"><div class="card" id="side"></div></aside>
    </div>`;
  renderSide();
  if (S.player && covered(cams.find((c) => c.id === S.player.cam)?.spans || [], S.player.t)) renderPlayer();
  else if (!withVideo.length) $("#player").innerHTML = `<div class="banner">No camera recorded anything in this window. Try a wider window or a different time.</div>`;
  else $("#player").innerHTML = `<div class="banner info">Click any snapshot to open that camera and scrub through the video.</div>`;

  $("#onlyHot").onchange = (e) => { S.showQuiet = !e.target.checked; $("#rows").innerHTML = camRows(cams); };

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
      const cam = jm.dataset.jumpcam && m.cameras.includes(jm.dataset.jumpcam) ? jm.dataset.jumpcam : m.cameras[0];
      if (m.start < w.start || m.end > w.end) {
        S.win = { start: m.start - 2 * MIN, end: Math.min(m.end + 2 * MIN, Date.now()) };
        S.player = { cam, t: m.start, playing: false, speed: 1, step: 1000 };
        return go("results");
      }
      return openPlayer(cam, m.start);
    }
  };
}

// Cameras with motion alerts first; quiet ones only when the switch is on.
function camRows(cams) {
  const hot = cams.filter((c) => c.alerts?.length);
  const quiet = cams.filter((c) => !c.alerts?.length);
  let html = hot.map(camRow).join("");
  if (S.showQuiet) {
    if (quiet.length && hot.length) html += `<h3 class="muted" style="margin:18px 0 8px">No motion alerts in this window</h3>`;
    html += quiet.map(camRow).join("");
  } else if (!hot.length) {
    html += `<div class="empty card">No camera had a motion alert in this window.<br>Turn off <b>Only cameras with motion alerts</b> to look through them anyway.</div>`;
  } else if (quiet.length) {
    html += `<p class="muted small" style="margin:6px 2px">${quiet.length} camera${quiet.length > 1 ? "s" : ""} with no motion alerts hidden. Turn off <b>Only cameras with motion alerts</b> to see ${quiet.length > 1 ? "them" : "it"}.</p>`;
  }
  return html;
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
    const s0 = w.start + seg * i, s1 = s0 + seg;
    let t = w.start + seg * (i + 0.5);
    // motion alerts that start in this slice: show the first one's moment instead of the slice middle
    const hits = c.alerts.filter((a) => a.start >= s0 && a.start < s1);
    if (hits.length && covered(c.spans, hits[0].start + 1000)) t = hits[0].start + 1000;
    else if (!covered(c.spans, t)) {
      // nearest recorded time inside this slice, if any
      const s = c.spans.find((s) => s.end > w.start + seg * i && s.start < w.start + seg * (i + 1));
      t = s ? Math.max(s.start, w.start + seg * i) + Math.min(5000, (s.end - s.start) / 2) : null;
    }
    thumbs.push(t === null
      ? `<div class="thumb none">no video</div>`
      : `<button class="thumb${hits.length ? " hot" : ""}" data-cam="${esc(c.id)}" data-t="${Math.round(t)}" aria-label="${esc(c.name)} at ${fmtTime(t)}${hits.length ? ", motion alert" : ""}" title="${hits.length ? `Motion at ${hits.map((a) => fmtTime(a.start)).join(", ")}` : ""}"><img loading="lazy" src="${frameURL(c.id, t, 144)}" alt="">${hits.length ? `<em>Motion${hits.length > 1 ? " ×" + hits.length : ""}</em>` : ""}<span>${fmtTime(t, false)}</span></button>`);
  }
  const bar = c.spans.map((s) => `<i style="left:${pct(s.start, w)}%;width:${pct(s.end, w) - pct(s.start, w)}%"></i>`).join("")
    + c.alerts.map((a) => `<b style="left:${pct(a.start, w)}%"></b>`).join("");
  return `<div class="camrow ${S.player?.cam === c.id ? "sel" : ""}" data-cam="${esc(c.id)}">
    <div><div class="cname">${esc(c.name)}</div><div class="small muted">${c.alerts.length ? `${c.alerts.length} motion alert${c.alerts.length > 1 ? "s" : ""}` : "No alerts"}</div><div class="minibar">${bar}</div></div>
    <div class="thumbs">${thumbs.join("")}</div></div>`;
}

function openPlayer(cam, t, stay) {
  stopPlay();
  S.player = { cam, t, playing: false, speed: S.player?.speed || 1, step: S.player?.step || 1000, view: S.player?.view || null };
  renderPlayer();
  $$(".camrow").forEach((r) => r.classList.toggle("sel", r.dataset.cam === cam));
  if (!stay) $("#player").scrollIntoView({ behavior: "smooth", block: "start" });
}

function renderPlayer() {
  const p = S.player, w = S.win, v = p.view || w;
  const cams = S.results.cameras.filter((c) => c.hasVideo);
  const c = S.results.cameras.find((x) => x.id === p.cam);
  const keepLabel = $("#mLabel") && !$("#mLabel").dataset.auto ? $("#mLabel").value : ""; // typed labels survive a redraw
  // left/width style for a stretch of time, clipped to what the timeline shows; "" if not visible
  const box = (a, b) => { const l = Math.max(0, pct(a, v)), r = Math.min(100, pct(b, v)); return r > l ? `left:${l}%;width:${r - l}%` : ""; };
  const momentBlocks = S.incident.moments.filter((m) => m.cameras.includes(p.cam) && box(m.start, m.end))
    .map((m) => `<div class="mo" style="${box(m.start, m.end)}" title="Moment ${momentKey(S.incident.moments.indexOf(m))}${customLabel(m.label) ? " · " + esc(customLabel(m.label)) : ""}"></div>`).join("");
  const tfmt = (t) => fmtTime(t, v.end - v.start < 10 * MIN);
  $("#player").innerHTML = `<div class="card player">
    <div class="row" style="margin-bottom:10px">
      <select id="camSel" style="width:auto;font-weight:600">${cams.map((x) => `<option value="${esc(x.id)}" ${x.id === p.cam ? "selected" : ""}>${esc(x.name)}</option>`).join("")}</select>
      <span class="muted small">Switch cameras to see the same moment from another angle</span>
      <span class="spacer"></span><button class="btn ghost sm" id="closePlayer">Close</button>
    </div>
    <div class="screen"><img id="frame" alt="Video frame"><div class="nov" id="nov" hidden>No recording at this moment</div><span class="loading" id="loading" hidden>Loading…</span></div>
    <div class="scrub" id="scrub" role="slider" aria-label="Scrub through time" tabindex="0">
      ${c.spans.map((s) => box(s.start, s.end) && `<div class="cov" style="${box(s.start, s.end)}"></div>`).join("")}
      ${momentBlocks}
      <div class="mk" id="mk" hidden></div>
      ${c.alerts.map((a, i) => a.start >= v.start && a.start <= v.end ? `<div class="al" data-alert="${i}" style="left:${pct(a.start, v)}%" title="Motion at ${fmtTime(a.start)} (tap to mark it)"></div>` : "").join("")}
      <div class="head" id="head"></div>
    </div>
    <div class="marklane" id="marklane" title="Drag across the time you want to keep">
      <span class="hint">Drag here to mark a moment${c.alerts.length ? ", or tap a Motion tick to mark it" : ""}</span>
      <div class="mk" id="mk2" hidden title="Drag to slide it; drag an edge to change it"><i class="h" data-edge="start"></i><i class="h" data-edge="end"></i></div>
    </div>
    <div class="scrubtimes"><span>${tfmt(v.start)}</span><span>${p.view ? "Timeline stretched · " : ""}${tfmt((v.start + v.end) / 2)}</span><span>${tfmt(v.end)}</span></div>
    <div class="legendrow">
      <div class="legend"><span><i style="background:var(--cover)"></i>Recorded</span><span><i style="background:var(--alert)"></i>Motion alert</span><span><i style="background:var(--moment)"></i>Saved moment</span><span><i style="background:var(--mark)"></i>Being marked</span></div>
      <span class="spacer"></span>
      <span class="tools">
      <span class="zoom" role="group" aria-label="Timeline scale">
        <button class="btn sm" data-zoom="-1" title="Show more time on the timeline" aria-label="Show more of the timeline" ${p.view ? "" : "disabled"}>−</button>
        <span class="small muted zpct" title="Timeline scale: 100% shows the whole search window, 200% shows half of it">${Math.round(((w.end - w.start) / (v.end - v.start)) * 100)}%</span>
        <button class="btn sm" data-zoom="1" title="Stretch the timeline for finer control" aria-label="Stretch the timeline" ${v.end - v.start <= 20000 ? "disabled" : ""}>+</button>
      </span>
      </span>
    </div>
    <div class="controls">
      <span class="clock" id="clock"></span>
      <button class="btn" data-stepdir="-1" title="Step back (←)">◀ Step</button>
      <button class="btn primary" id="play" style="min-width:96px">${p.playing ? "❚❚ Pause" : "▶ Play"}</button>
      <button class="btn" data-stepdir="1" title="Step forward (→)">Step ▶</button>
      <select id="speed" style="width:auto" title="Playback speed">${[1, 2, 4, 8].map((s) => `<option value="${s}" ${s === p.speed ? "selected" : ""}>${s}×</option>`).join("")}</select>
      <select id="step" style="width:auto" title="Step size">${[[250, "¼ s"], [1000, "1 s"], [5000, "5 s"]].map(([v, l]) => `<option value="${v}" ${v === p.step ? "selected" : ""}>Step ${l}</option>`).join("")}</select>
    </div>
    <div id="captureBar"></div>
    <div class="row" style="margin-top:12px">
      <span class="small muted" id="markTxt"></span>
    </div>
  </div>`;

  const scrub = $("#scrub");
  const seekFromEvent = (e) => {
    const r = scrub.getBoundingClientRect();
    const x = Math.min(Math.max(0, e.clientX - r.left), r.width);
    seek(v.start + (x / r.width) * (v.end - v.start), true);
  };
  scrub.onpointerdown = (e) => {
    stopPlay();
    const al = e.target.closest("[data-alert]");
    if (al) return markAlert(c.alerts[+al.dataset.alert]);
    S.dragging = true; scrub.setPointerCapture(e.pointerId); seekFromEvent(e); scrub.onpointermove = seekFromEvent;
  };
  // Drag across the mark lane to mark a moment; the picture follows the end being dragged.
  const lane = $("#marklane");
  const timeAt = (e) => {
    const r = lane.getBoundingClientRect();
    return v.start + (Math.min(Math.max(0, e.clientX - r.left), r.width) / r.width) * (v.end - v.start);
  };
  // Three ways to use the lane: drag empty space to mark a new moment, drag the marked
  // block to slide it, or drag one of its edges to change that end.
  lane.onpointerdown = (e) => {
    stopPlay(); S.dragging = true; lane.setPointerCapture(e.pointerId);
    const a = timeAt(e), m = { ...S.marks };
    const edge = e.target.closest("[data-edge]")?.dataset.edge;
    const inBlock = !edge && e.target.closest("#mk2") && m.start !== null && m.end !== null;
    lane.onpointermove = (ev) => {
      const b = timeAt(ev);
      if (edge) {
        const other = edge === "start" ? m.end : m.start;
        S.marks = { ...m, start: Math.min(b, other), end: Math.max(b, other) };
        seek(b, true);
      } else if (inBlock) {
        const len = m.end - m.start;
        const st = Math.min(Math.max(w.start, m.start + (b - a)), w.end - 1 - len);
        S.marks = { ...m, start: st, end: st + len };
        seek(st, true);
      } else {
        S.marks = { start: Math.min(a, b), end: Math.max(a, b) };
        seek(b, true);
      }
      updMarks(true);
    };
  };
  lane.onpointerup = lane.onpointercancel = () => {
    if (!lane.onpointermove) return;
    lane.onpointermove = null; S.dragging = false;
    const { start: ms, end: me } = S.marks;
    if (ms === null || me === null || me - ms < 1000) { S.marks = { start: null, end: null }; updMarks(); return; }
    S.marks = { ...S.marks, start: Math.round(ms), end: Math.round(me) };
    updMarks(); showFrame();
  };
  // Zoom halves or doubles the time shown, centred on the marked moment (or the playhead).
  $$("[data-zoom]", $("#player")).forEach((btn) => (btn.onclick = () => {
    const span = v.end - v.start, full = w.end - w.start;
    const ns = +btn.dataset.zoom > 0 ? Math.max(20000, span / 2) : span * 2;
    if (ns >= full) { S.player.view = null; return renderPlayer(); }
    const { start: ms, end: me } = S.marks;
    const mid = ms !== null && me !== null ? (ms + me) / 2 : S.player.t;
    S.player.view = viewAround(mid, ns);
    renderPlayer();
  }));
  scrub.onpointerup = () => { scrub.onpointermove = null; S.dragging = false; showFrame(); };
  scrub.onkeydown = (e) => {
    if (e.key === "ArrowLeft") { e.preventDefault(); step(-1); }
    if (e.key === "ArrowRight") { e.preventDefault(); step(1); }
    if (e.key === " ") { e.preventDefault(); togglePlay(); }
  };
  // switching cameras keeps the page where it is and focus on the picker (arrow keys flip cameras)
  $("#camSel").onchange = (e) => { openPlayer(e.target.value, S.player.t, true); $("#camSel").focus({ preventScroll: true }); };
  $("#closePlayer").onclick = () => { stopPlay(); S.player = null; $("#player").innerHTML = ""; $$(".camrow").forEach((r) => r.classList.remove("sel")); };
  $("#play").onclick = togglePlay;
  $("#speed").onchange = (e) => (S.player.speed = +e.target.value);
  $("#step").onchange = (e) => (S.player.step = +e.target.value);
  $$("[data-stepdir]", $("#player")).forEach((b) => (b.onclick = () => step(+b.dataset.stepdir)));
  updMarks();
  if (keepLabel && $("#mLabel")) $("#mLabel").value = keepLabel;
  seek(p.t);
}

// A view of `span` ms centred on t, kept inside the search window.
function viewAround(t, span) {
  const w = S.win;
  const st = Math.min(Math.max(w.start, t - span / 2), w.end - span);
  return { start: st, end: st + span };
}

function seek(t, quick) {
  const w = S.win, p = S.player;
  p.t = Math.min(Math.max(t, w.start), w.end - 1);
  // when zoomed in, slide the view along if the playhead leaves it (not mid-drag)
  if (p.view && !S.dragging && (p.t < p.view.start || p.t > p.view.end)) {
    p.view = viewAround(p.t, p.view.end - p.view.start);
    return renderPlayer();
  }
  const v = p.view || w, hp = pct(p.t, v);
  $("#head").style.left = hp + "%";
  $("#head").hidden = hp < 0 || hp > 100;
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

// Marks a motion alert as the moment: a little before the motion starts, more after it stops
// (both set in Settings).
function markAlert(a) {
  const w = S.win;
  const before = (S.status?.padBeforeSec || 5) * 1000, after = (S.status?.padAfterSec || 10) * 1000;
  const s = Math.max(w.start, a.start - before);
  const e = Math.min(w.end - 1, Math.max(a.end, a.start + 1000) + after);
  S.marks = { start: s, end: e };
  seek(a.start);
  updMarks();
}

function updMarks(dragging) {
  const { start: s, end: e } = S.marks, w = S.player?.view || S.win;
  if (!$("#mk")) return;
  for (const mk of [$("#mk"), $("#mk2")]) {
    if (s !== null) {
      const a = Math.max(0, pct(s, w)), b = e !== null ? Math.min(100, pct(e, w)) : a + 0.4;
      mk.hidden = a >= 100 || b <= 0; mk.style.left = a + "%"; mk.style.width = Math.max(0.4, b - a) + "%";
    } else mk.hidden = true;
  }
  $("#marklane").classList.toggle("has", s !== null);
  if (dragging) { $("#markTxt").textContent = `${fmtTime(s)} – ${fmtTime(e)} (${fmtDur(e - s)})`; return; }
  $("#markTxt").textContent = s === null ? "To keep something, drag along the strip under the timeline or tap a Motion tick."
    : e === null ? `Start ${fmtTime(s)}.` : `${fmtTime(s)} – ${fmtTime(e)} (${fmtDur(e - s)})`;
  $("#markTxt").hidden = s !== null && e !== null;
  if (s !== null && e !== null) momentForm(); else $("#captureBar").innerHTML = "";
}

const longWarn = (d) => d > 30 * MIN ? `<div class="banner">This moment is ${fmtDur(d)} long. Long exports take a while and use more disk space.</div>` : "";

function momentForm() {
  const cams = S.results.cameras.filter((c) => c.hasVideo);
  const { start: s, end: e } = S.marks;
  // the automatic "Motion at…" label only applies while the mark still covers that alert
  const autoLabel = S.marks.label && S.marks.at >= s && S.marks.at <= e ? S.marks.label : "";
  if ($("#mLabel")) {
    $("#mTimes").textContent = `${fmtTime(s)} – ${fmtTime(e)} · ${fmtDur(e - s)}`;
    $("#mLong").innerHTML = longWarn(e - s);
    if ($("#mLabel").dataset.auto) $("#mLabel").value = autoLabel;
    return;
  }
  const key = momentKey(S.incident.moments.length);
  $("#captureBar").innerHTML = `<div class="capture">
    <div class="caprow">
      <span class="captimes" id="mTimes">${fmtTime(s)} – ${fmtTime(e)} · ${fmtDur(e - s)}</span>
      <span class="spacer"></span>
      <button class="linkbtn" id="mCancel">Clear</button>
      <button class="btn primary" id="mSave">Capture moment ${key}</button>
    </div>
    <input type="text" id="mLabel" placeholder="Label (optional), e.g. Walks to the stairs" autocomplete="off" aria-label="Label for moment ${key}">
    <div class="camline" id="mCamLine"><span class="small muted">Camera:</span> <b>${esc(camName(S.player.cam))}</b>
      <button class="linkbtn" id="mMore">Add other cameras</button></div>
    <div class="camchecks" id="mCams" hidden><span class="small muted">Cameras:</span>${cams.map((c) => `<label><input type="checkbox" value="${esc(c.id)}" ${c.id === S.player.cam ? "checked" : ""} ${covered(c.spans, s) || covered(c.spans, e) || c.spans.some((x) => x.start < e && x.end > s) ? "" : "disabled"}>${esc(c.name)}</label>`).join("")}</div>
    <div id="mLong">${longWarn(e - s)}</div>
    <div class="err" id="mErr"></div>
  </div>`;
  $("#mLabel").value = autoLabel; $("#mLabel").dataset.auto = "1";
  $("#mLabel").oninput = (ev) => delete ev.target.dataset.auto;
  $("#mCancel").onclick = () => { S.marks = { start: null, end: null }; updMarks(); };
  $("#mMore").onclick = () => { $("#mCamLine").hidden = true; $("#mCams").hidden = false; };
  const save = async () => {
    const camsSel = $$("#captureBar .camchecks input:checked").map((i) => i.value);
    if (!camsSel.length) return ($("#mErr").textContent = "Pick at least one camera");
    try {
      const { start: s, end: e } = S.marks;
      S.incident = await api("POST", `/api/incidents/${S.incident.id}/moments`, { label: $("#mLabel").value, start: Math.round(s), end: Math.round(e), cameras: camsSel });
      S.marks = { start: null, end: null };
      toast(`Moment ${momentKey(S.incident.moments.length - 1)} captured. Mark the next one, or Export when you're done.`);
      renderSide(); renderPlayer();
    } catch (err) { $("#mErr").textContent = err.message; }
  };
  $("#mSave").onclick = save;
  $("#mLabel").onkeydown = (ev) => { if (ev.key === "Enter") save(); };
}


async function delMoment(id) {
  try { S.incident = await api("DELETE", `/api/incidents/${S.incident.id}/moments/${id}`); renderSide(); if (S.player) renderPlayer(); }
  catch (e) { toast(e.message); }
}
async function delNote(id) {
  try { S.incident = await api("DELETE", `/api/incidents/${S.incident.id}/notes/${id}`); renderSide(); }
  catch (e) { toast(e.message); }
}

// One moment in the side panel. `cam` picks which camera's snapshot to show (and open).
function momentItem(m, cam) {
  const k = S.incident.moments.indexOf(m), key = momentKey(k);
  const others = m.cameras.filter((c) => c !== cam);
  // "12:31:15 – 12:32:55 PM": drop the first AM/PM when both ends share it
  const a = fmtTime(m.start), b = fmtTime(m.end), same = a.slice(-2) === b.slice(-2);
  return `<li class="mitem">
      <div class="mside">
        <button class="mthumb" data-jumpmoment="${m.id}" data-jumpcam="${esc(cam)}" aria-label="View moment ${key}"><img loading="lazy" alt="" src="${frameURL(cam, momentFrameTime(m), 144)}"><span class="mkey">${key}</span></button>
        <div class="mcam">${esc(camName(cam))}${others.length ? `<span class="muted" title="${others.map((c) => esc(camName(c))).join(", ")}"> +${others.length} more</span>` : ""}</div>
      </div>
      <div class="mbody"><b>Moment ${key}</b>${customLabel(m.label) ? `<div class="mlabel">${esc(customLabel(m.label))}</div>` : ""}
      <div class="muted" style="white-space:nowrap">${same ? a.slice(0, -3) : a} – ${b}</div>
      <div class="muted">${fmtShortDate(m.start)} · ${fmtDur(m.end - m.start)}</div>
      <div class="row" style="margin-top:4px;gap:6px"><button class="btn sm ghost" data-jumpmoment="${m.id}" data-jumpcam="${esc(cam)}">View</button>
      ${m.exported ? `<span class="badge">Exported</span>` : `<button class="btn sm ghost danger" data-delmoment="${m.id}">Remove</button>`}</div></div></li>`;
}

// "In order": earliest first. "By camera": one shaded group per camera, earliest first inside it
// (a moment with several cameras shows in each of their groups).
function momentList(ms) {
  const byTime = [...ms].sort((a, b) => a.start - b.start);
  if (S.sideMode !== "camera") return `<ul class="mlist">${byTime.map((m) => momentItem(m, m.cameras[0])).join("")}</ul>`;
  const groups = new Map();
  for (const m of byTime) for (const c of m.cameras) (groups.get(c) || groups.set(c, []).get(c)).push(m);
  return [...groups].map(([c, list]) => `<div class="mgroup"><div class="mgroup-h"><b>${esc(camName(c))}</b><span class="muted small">${list.length} moment${list.length > 1 ? "s" : ""}</span></div>
    <ul class="mlist">${list.map((m) => momentItem(m, c)).join("")}</ul></div>`).join("");
}

// A frame a few seconds in, so moments marked from a motion alert show the motion.
const momentFrameTime = (m) => Math.round(m.start + Math.min(3000, (m.end - m.start) / 2));

function renderSide() {
  const i = S.incident;
  const mc = $("#momCount"); if (mc) { mc.textContent = momentCountText(i); mc.hidden = !i.moments.length; }
  const ms = i.moments, pending = ms.filter((m) => !m.exported).length;
  $("#side").innerHTML = `<h2>This incident</h2>
    <p class="small muted">Moments are the pieces of the story you want to keep. Each one becomes its own video file per camera.</p>
    ${ms.length > 1 ? `<div class="seg" role="group" aria-label="Arrange moments">
      <button class="${S.sideMode !== "camera" ? "on" : ""}" data-sidemode="time">In order</button>
      <button class="${S.sideMode === "camera" ? "on" : ""}" data-sidemode="camera">By camera</button></div>` : ""}
    ${ms.length ? momentList(ms)
      : `<div class="empty small" style="padding:16px 8px">No moments yet. Open a camera, then drag along the strip under the timeline, or tap an orange Motion tick.</div>`}
    ${i.notes.length ? `<h3>Notes</h3><ul class="mlist">${[...i.notes].sort((a, b) => a.time - b.time).map((n) => `<li>${fmtTime(n.time)} · <span class="muted">${esc(camName(n.camera))}</span><br>${esc(n.text)} <button class="btn sm ghost danger" data-delnote="${n.id}" aria-label="Delete note">✕</button></li>`).join("")}</ul>` : ""}
    <button class="btn primary" style="width:100%" id="toExport" ${ms.length ? "" : "disabled"}>${pending ? `Export ${pending} moment${pending > 1 ? "s" : ""}` : ms.length ? "Export again / copy" : "Export"}</button>
    ${i.folder ? `<button class="btn ghost" style="width:100%;margin-top:6px" id="openFolder">Open export folder</button>` : ""}`;
  const te = $("#toExport"); if (te) te.onclick = () => go("exportView");
  $$("[data-sidemode]", $("#side")).forEach((b) => (b.onclick = () => {
    S.sideMode = b.dataset.sidemode;
    try { localStorage.setItem("vsl.sideMode", S.sideMode); } catch {}
    renderSide();
  }));
  const of = $("#openFolder"); if (of) of.onclick = () => api("POST", `/api/incidents/${i.id}/open`).catch((e) => toast(e.message));
}

// ---- Export ----
// ---- Export progress (shared by the export page and the Exports page) ----

// Keeps an eye on exports running in the background: updates the badge in the top bar and
// tells the current page (S.onExports) so it can redraw progress. Polls only while one runs.
async function watchExports() {
  clearTimeout(watchExports.t);
  try { S.exports = await api("GET", "/api/exports"); } catch { S.exports = []; } // app not answering: nothing known to be running
  const running = S.exports.filter((r) => r.job && !r.job.done).length;
  const badge = $("#expBadge");
  if (badge) { badge.hidden = !running; badge.textContent = running ? `${running} running` : ""; }
  S.onExports?.(S.exports);
  if (running) watchExports.t = setTimeout(watchExports, 1200);
}

// Seconds of work per second of footage, learned from the clips finished so far
// (or guessed from the clip in progress). null until there is something to go on.
function jobRate(job) {
  const done = job.items.filter((it) => it.state === "done" && it.videoSec > 0 && it.ended > it.started);
  const vs = done.reduce((n, it) => n + it.videoSec, 0);
  if (vs > 0) return done.reduce((n, it) => n + (it.ended - it.started) / 1000, 0) / vs;
  const cur = job.items.find((it) => it.state === "working" && it.videoSec > 0 && it.pct > 5);
  return cur ? (Date.now() - cur.started) / 1000 / (cur.pct / 100) / cur.videoSec : null;
}
function itemPct(it, rate) {
  if (it.state === "done" || it.state === "failed") return 100;
  if (it.state === "waiting") return 0;
  if (it.pct >= 0) return it.pct;
  if (rate && it.videoSec > 0) return Math.min(95, ((Date.now() - it.started) / 1000) / (rate * it.videoSec) * 100);
  return null; // working, no idea how far: animated bar
}
// Overall percent and a plain-English time left.
function jobSummary(job) {
  const rate = jobRate(job), now = Date.now();
  const weight = (it) => (it.videoSec > 0 ? it.videoSec : 2);
  let tot = 0, got = 0, left = 0;
  for (const it of job.items) {
    const w = weight(it), pct = itemPct(it, rate) ?? 0;
    tot += w; got += (w * pct) / 100;
    if (rate && it.state !== "done" && it.state !== "failed") left += rate * (it.videoSec || 1) * (1 - pct / 100);
  }
  const pct = job.done ? 100 : tot ? (got / tot) * 100 : 0;
  let text;
  if (job.done) text = job.error ? "Export stopped" : `Finished in ${fmtDur(Math.max(1000, (job.items.reduce((m, it) => Math.max(m, it.ended || 0), 0) || now) - job.started))}`;
  else if (!rate) text = `Running ${clockTime(now - job.started)} · the first clip sets the time estimate`;
  else if (left < 60) text = "Less than a minute left";
  else text = `About ${Math.round(left / 60)} min left`;
  return { pct, text };
}
const bar = (pct, state) => `<div class="pbar ${state || ""} ${pct === null ? "busy" : ""}"><i style="width:${pct === null ? 100 : pct.toFixed(1)}%"></i></div>`;
const clockTime = (ms) => { const s = Math.max(0, Math.round(ms / 1000)); return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`; };
// "Working… 0:42" when there's no percentage, so a slow step still visibly moves.
const stateWord = (st, pct, since) => st === "done" ? "Done" : st === "failed" ? "Didn't work" : st === "working" ? (pct === null ? `Working… ${since ? clockTime(Date.now() - since) : ""}` : `${Math.round(pct)}%`) : "Waiting";

// Rows for an export: summary page, each moment (its cameras rolled together), copy to a drive.
// Without a job it lists what will be exported; with one, each row gets its progress bar.
function exportRows(inc, job, pendingMoments, copyLabel) {
  const rate = job ? jobRate(job) : null;
  const itemsFor = (pred) => (job ? job.items.filter(pred) : []);
  const rowState = (items) => {
    if (!items.length) return null;
    if (items.some((it) => it.state === "failed")) return "failed";
    if (items.every((it) => it.state === "done")) return "done";
    if (items.some((it) => it.state === "working" || it.state === "done")) return "working";
    return "waiting";
  };
  const progress = (items) => {
    if (!job) return "";
    const st = rowState(items) || "waiting";
    const ps = items.map((it) => itemPct(it, rate));
    const pct = ps.some((x) => x === null) ? null : ps.length ? ps.reduce((n, x) => n + x, 0) / ps.length : 0;
    const err = items.find((it) => it.error)?.error;
    const since = Math.min(...items.filter((it) => it.state === "working" && it.started).map((it) => it.started));
    return `<div class="exprog">${bar(pct, st)}<span class="small ${st === "failed" ? "err" : "muted"}">${stateWord(st, pct, isFinite(since) ? since : 0)}</span></div>${err ? `<div class="small err">${esc(err)}</div>` : ""}`;
  };
  const moments = job ? inc.moments.filter((m) => job.items.some((it) => it.moment === m.id)) : pendingMoments;
  const rows = [`<li class="exrow"><div class="exicon" aria-hidden="true">▤</div><div class="exbody"><b>Summary page</b>
      <div class="muted small">Timeline, times, snapshots and the log, in one page you can open in any browser</div>${progress(itemsFor((it) => it.key === "summary"))}</div></li>`];
  for (const m of moments) {
    const k = inc.moments.indexOf(m), key = momentKey(k), a = fmtTime(m.start), b = fmtTime(m.end), same = a.slice(-2) === b.slice(-2);
    rows.push(`<li class="exrow"><div class="exthumb"><img loading="lazy" alt="" src="${frameURL(m.cameras[0], momentFrameTime(m), 144)}"><span class="mkey">${key}</span></div>
      <div class="exbody"><div class="row" style="gap:8px;justify-content:space-between"><b>Moment ${key}${customLabel(m.label) ? ` · ${esc(customLabel(m.label))}` : ""}</b><b class="exdur">${fmtDur(m.end - m.start)}</b></div>
      <div class="muted small">${fmtShortDate(m.start)} · ${same ? a.slice(0, -3) : a} – ${b} · ${m.cameras.map((c) => esc(camName(c))).join(", ")}${m.cameras.length > 1 ? ` (${m.cameras.length} files)` : ""}</div>
      ${progress(itemsFor((it) => it.moment === m.id))}</div></li>`);
  }
  const copyItems = itemsFor((it) => it.key === "copy");
  if (copyItems.length || copyLabel) rows.push(`<li class="exrow"><div class="exicon" aria-hidden="true">⇢</div><div class="exbody"><b>Copy to ${esc(copyLabel || "the other drive")}</b>
      <div class="muted small">The whole folder, after everything above is saved</div>${progress(copyItems)}</div></li>`);
  return `<ul class="exlist">${rows.join("")}</ul>`;
}
function exportOverall(job) {
  const { pct, text } = jobSummary(job);
  return `<div class="exoverall"><div class="row" style="justify-content:space-between"><b>${job.done ? (job.error ? "Export stopped" : "Export finished") : "Exporting…"}</b><span class="small muted">${text}</span></div>${bar(pct, job.done ? (job.error ? "failed" : "done") : "working")}</div>`;
}
// The folder name the server will make (shown before the first export so people know what to look for).
function folderPreview(inc) {
  const clean = (t, n) => (t || "").replace(/[<>:"/\\|?*\x00-\x1f]+/g, " ").replace(/\s+/g, " ").trim().slice(0, n).replace(/[. ]+$/, "") || "untitled";
  const t = new Date(inc.moments.length ? Math.min(...inc.moments.map((m) => m.start)) : inc.created);
  const p2 = (n) => String(n).padStart(2, "0");
  return `${t.getFullYear()}-${p2(t.getMonth() + 1)}-${p2(t.getDate())} ${p2(t.getHours())}${p2(t.getMinutes())} ${clean(inc.reason, 50)} - ${clean(inc.name, 30)}`;
}

async function exportView() {
  const i = S.incident;
  if (!i) return go("home");
  if (!S.status) await loadStatus();
  let dests = await api("GET", "/api/destinations").catch(() => []);
  let job = await api("GET", `/api/incidents/${i.id}/export`).catch(() => null);
  const pending = i.moments.filter((m) => !m.exported);
  const files = pending.reduce((n, m) => n + m.cameras.length, 0);
  const destLabel = (path) => dests.find((d) => d.path === path)?.label || path;
  const root = S.status?.exportRoot || "";
  view.innerHTML = `${incidentBar()}
    <div class="card" style="max-width:820px;margin:0 auto">
      <h1>Export</h1>
      <p class="muted" id="exIntro">${pending.length ? `${pending.length} moment${pending.length > 1 ? "s" : ""} → ${files} video file${files > 1 ? "s" : ""}, plus a summary page with the timeline.` : "Everything in this incident is already exported. You can still copy the folder to a thumb drive."}</p>
      <div id="exOverall"></div>
      <div id="exRows">${exportRows(i, null, pending)}</div>
      <div id="exSetup">
        <div class="field"><label class="f">Saved to</label>
          <div class="savedto">
            <div class="small"><span class="muted">${i.folder ? "This lookup's folder" : "A new folder for this lookup"}</span><br><b style="word-break:break-all">${esc(i.folder ? i.folder.split(/[\\/]/).pop() : folderPreview(i))}</b><br><span class="muted">inside</span> <span style="word-break:break-all">${esc(root)}</span></div>
            <button class="btn sm" id="openWhere">Open</button>
          </div>
          <div class="small muted" style="margin-top:4px">Set in Settings. Every export goes here.</div></div>
        <div class="field"><label class="f" for="copyTo">Also copy to</label>
          <select id="copyTo"></select>
          <div class="small muted" style="margin-top:4px">Plug in a thumb drive and it shows up here.</div></div>
        <div class="field"><label class="switch"><input type="checkbox" id="keep" ${i.keep ? "checked" : ""}> Keep: skip automatic cleanup</label>
          <div class="small muted" style="margin-top:4px">${i.keep ? "This incident's video stays until someone turns Keep off." : `Without Keep, video in the export folder is removed ${S.status?.retentionDays || 90} days after export. The summary and snapshots stay. Copies on other drives are never touched.`}</div></div>
        <div class="err" id="exErr"></div>
        <div class="row" style="margin-top:12px"><button class="btn primary big" id="doExport">${pending.length ? "Export now" : "Copy now"}</button><button class="btn ghost" id="back">Back</button></div>
      </div>
      <div id="exResult"></div>
    </div>`;

  // drive list keeps itself up to date (no Refresh button): checks every few seconds
  const fillDests = () => {
    const sel = $("#copyTo"); if (!sel) return;
    const cur = sel.value;
    sel.innerHTML = `<option value="">Don't copy</option>${dests.map((d) => `<option value="${esc(d.path)}">${esc(d.label)} · ${fmtBytes(d.free)} free</option>`).join("")}`;
    if (dests.some((d) => d.path === cur)) sel.value = cur;
  };
  fillDests();
  const pollDests = async () => {
    if (!$("#copyTo") || S.view !== "exportView") return;
    dests = await api("GET", "/api/destinations").catch(() => dests); fillDests();
    pollDests.t = setTimeout(pollDests, 3000);
  };
  clearTimeout(pollDests.t); pollDests.t = setTimeout(pollDests, 3000);
  S.view = "exportView";

  $("#back").onclick = () => go("results");
  $("#openWhere").onclick = () => api("POST", i.folder ? `/api/incidents/${i.id}/open` : "/api/open-exports").catch((e) => toast(e.message));
  $("#keep").onchange = async (e) => {
    try { S.incident = await api("POST", `/api/incidents/${i.id}/keep`, { keep: e.target.checked }); toast(e.target.checked ? "Keep is on" : "Keep is off"); }
    catch (err) { toast(err.message); e.target.checked = !e.target.checked; }
  };

  // show progress for a running (or just finished) export of this incident
  let copyLabel = "";
  const showJob = (j) => {
    job = j;
    $("#exSetup").hidden = true;
    $("#exIntro").innerHTML = j.done ? "" : `This keeps running in the background. You can go back to the lookup or open another one and check on it anytime under <b>Exports</b> at the top.`;
    $("#exOverall").innerHTML = exportOverall(j);
    $("#exRows").innerHTML = exportRows(S.incident, j, null, copyLabel || (j.items.some((it) => it.key === "copy") ? "the other drive" : ""));
    if (!j.done) {
      $("#exResult").innerHTML = `<div class="row" style="margin-top:16px"><button class="btn" id="bgBack">Back to the lookup</button><button class="btn ghost" data-go="exports">See all exports</button></div>`;
      $("#bgBack").onclick = () => go("results");
      return;
    }
    const r = j.result || {};
    $("#exResult").innerHTML = `<div class="banner ${j.error ? "" : "info"}" style="margin-top:18px;display:block">
      ${j.error ? `<b>The export stopped:</b> ${esc(j.error)}` : `<b>Export finished.</b> ${r.files?.length || 0} file${r.files?.length === 1 ? "" : "s"} saved to<br><span class="small" style="word-break:break-all">${esc(r.folder || "")}</span>
      ${r.copiedTo ? `<br>Copied to <span class="small">${esc(r.copiedTo)}</span>` : ""}
      ${r.warnings?.length ? `<div style="margin-top:8px;color:var(--danger)">${r.warnings.map(esc).join("<br>")}</div>` : ""}`}
      <div class="row" style="margin-top:12px">${j.error ? "" : `<button class="btn" id="openF">Open folder</button>`}<button class="btn" id="more">Back to the lookup</button><button class="btn" data-go="home">Done</button></div></div>`;
    $("#openF")?.addEventListener("click", () => api("POST", `/api/incidents/${i.id}/open`).catch((e) => toast(e.message)));
    $("#more").onclick = () => go("results");
  };
  S.onExports = async (rows) => {
    const row = rows.find((r) => r.incident.id === i.id);
    if (!row?.job) return;
    if (row.job.done && !job?.done) S.incident = row.incident; // pick up exported state / folder
    showJob(row.job);
  };
  // a running export of this incident: show it straight away
  if (job && !job.done) { showJob(job); watchExports(); }

  $("#doExport").onclick = async () => {
    const btn = $("#doExport");
    if (!pending.length && !$("#copyTo").value) return ($("#exErr").textContent = "Choose a drive to copy to");
    btn.disabled = true; $("#exErr").textContent = "";
    copyLabel = $("#copyTo").value ? destLabel($("#copyTo").value) : "";
    try {
      showJob(await api("POST", `/api/incidents/${i.id}/export`, { copyTo: $("#copyTo").value }));
      watchExports();
    } catch (err) {
      $("#exErr").textContent = err.message;
      btn.disabled = false; btn.textContent = "Try again";
    }
  };
}

// ---- Exports page: running exports with progress, then earlier ones ----
async function exports() {
  S.view = "exports";
  view.innerHTML = `<h1>Exports</h1><p class="muted">Exports keep running in the background while you use the rest of the app.</p><div id="exList"><div class="empty"><span class="spin"></span></div></div>`;
  const draw = (rows) => {
    const box = $("#exList"); if (!box) return;
    if (!rows.length) { box.innerHTML = `<div class="card empty">${$("#downBar") ? "Can't show exports while the app isn't running." : "Nothing exported yet."}</div>`; return; }
    box.innerHTML = rows.map(({ incident: inc, job }) => {
      const running = job && !job.done;
      const files = inc.moments.reduce((n, m) => n + (m.files?.length || 0), 0);
      return `<div class="card exportcard">
        <div class="row" style="justify-content:space-between;gap:10px">
          <div><b style="font-size:17px">${esc(inc.reason)}</b> <span class="badge ${inc.level === "official" ? "danger" : inc.level === "happened" ? "warn" : "gray"}">${LEVELS[inc.level]?.[0] || ""}</span>
            <div class="small muted">Looked up by ${esc(inc.name)} · ${running ? "started " + fmtTime(job.started, false) : inc.lastExport ? "exported " + fmtShortDate(inc.lastExport) + ", " + fmtTime(inc.lastExport, false) : ""} · ${inc.moments.length} moment${inc.moments.length === 1 ? "" : "s"}${files ? ` · ${files} file${files === 1 ? "" : "s"}` : ""}${inc.keep ? " · Keep on" : ""}${inc.videoRemoved ? " · video cleaned up" : ""}</div></div>
          <div class="row" style="gap:6px">${inc.folder ? `<button class="btn sm" data-openfolder="${inc.id}">Open folder</button>` : ""}<button class="btn sm ghost" data-reopen="${inc.id}">Open lookup</button></div>
        </div>
        ${job ? `<div style="margin-top:12px">${exportOverall(job)}</div>` : ""}
        ${running ? exportRows(inc, job, null) : ""}
      </div>`;
    }).join("");
  };
  S.onExports = draw;
  view.onclick = (e) => {
    const f = e.target.closest("[data-openfolder]");
    if (f) return api("POST", `/api/incidents/${f.dataset.openfolder}/open`).catch((er) => toast(er.message));
    const r = e.target.closest("[data-reopen]");
    if (r) return reopenForm(S.exports.find((x) => x.incident.id === r.dataset.reopen).incident);
  };
  watchExports();
}

// ---- Recent lookups ----
async function recent() {
  view.innerHTML = `<div class="empty"><span class="spin"></span></div>`;
  let loadErr = "";
  const [list, st] = await Promise.all([api("GET", "/api/incidents").catch((e) => { loadErr = e.message; return []; }), loadStatus()]);
  const status = (i) => {
    if (i.videoRemoved) return `<span class="badge gray">Video removed</span>`;
    if (!i.folder) return `<span class="badge gray">Not exported</span>`;
    if (i.keep) return `<span class="badge">Kept</span>`;
    return `<span class="small muted">Exported · video kept until ${fmtShortDate(i.deleteAfter)}</span>`;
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
      </tbody></table>` : loadErr ? `<div class="card empty">Couldn't load lookups. ${esc(loadErr)}</div>` : `<div class="card empty">No lookups yet. <button class="btn primary" data-go="start" style="margin-left:8px">Start a lookup</button></div>`}
    <p class="small muted" style="margin-top:14px">Every lookup, search and export is written to <b>lookup-log.csv</b> in the exports folder. Video in exported folders is removed ${st?.retentionDays || 90} days after export unless Keep is on.</p>`;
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

let homeList = [];
// Pop-up asking who is reopening a lookup (always on top, needs a name to continue).
async function reopenForm(inc) {
  const names = await api("GET", "/api/names").catch(() => []);
  $("#reopenDlg")?.remove();
  const dlg = document.createElement("dialog");
  dlg.id = "reopenDlg"; dlg.className = "modal";
  dlg.setAttribute("aria-labelledby", "rTitle");
  dlg.innerHTML = `<h2 id="rTitle">Open "${esc(inc.reason)}"</h2>
    <p class="small muted">${esc(inc.name)} · ${fmtShortDate(inc.created)} · ${LEVELS[inc.level]?.[0] || ""}</p>
    <label class="f" for="rName">Reopening is logged. Who's looking?</label>
    <input type="text" id="rName" list="rNames" placeholder="Your name" autocomplete="off"><datalist id="rNames">${names.map((n) => `<option value="${esc(n)}">`).join("")}</datalist>
    <div class="err" id="rErr"></div>
    <div class="row" style="margin-top:14px"><button class="btn primary" id="rGo" disabled>Continue</button><button class="btn ghost" id="rCancel">Cancel</button></div>`;
  document.body.appendChild(dlg);
  const close = () => { dlg.close(); dlg.remove(); $$(".lookcard").forEach((x) => x.classList.remove("on")); };
  dlg.addEventListener("cancel", (e) => { e.preventDefault(); close(); }); // Esc
  dlg.onclick = (e) => { if (e.target === dlg) close(); };                // click outside the box
  dlg.showModal();
  $("#rName").focus();
  $("#rName").oninput = () => { $("#rGo").disabled = !$("#rName").value.trim(); $("#rErr").textContent = ""; };
  $("#rCancel").onclick = close;
  const goOn = async () => {
    const name = $("#rName").value.trim();
    if (!name) return ($("#rErr").textContent = "Enter your name");
    try {
      S.incident = await api("POST", `/api/incidents/${inc.id}/reopen`, { name });
      close();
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
      <details class="bihelp" ${s.mode === "blueiris" ? "" : "open"}>
        <summary>How to set this up in Blue Iris (one time)</summary>
        <ol>
          <li>Open Blue Iris and click the <b>gear</b> (Settings).</li>
          <li><b>Web server</b> tab: turn it on, and note the port (often 81). Remote access isn't needed; this app runs on this PC.</li>
          <li><b>Users</b> tab: add a new user, for example <b>vsl</b> (short for Video Security Lookup).
            <ul>
              <li>A password is optional. If you leave it empty, tick <b>No password</b> below.</li>
              <li>Don't make it an administrator; it only needs to view cameras and clips.</li>
              <li>Let it see all cameras.</li>
            </ul></li>
          <li>Come back here, fill in the boxes below, press <b>Test connection</b>, then <b>Save settings</b>.</li>
        </ol>
      </details>
      <div class="field"><label class="f" for="biUrl">Blue Iris web address</label><input type="text" id="biUrl" value="${esc(s.blueIrisUrl)}" placeholder="http://127.0.0.1:81"></div>
      <div class="row" style="align-items:flex-start">
        <div class="field" style="flex:1;min-width:200px"><label class="f" for="biUser">Blue Iris user</label><input type="text" id="biUser" value="${esc(s.blueIrisUser)}" placeholder="vsl" autocomplete="off"></div>
        <div class="field" style="flex:1;min-width:200px"><label class="f" for="biPass">Password <span class="muted">(optional)</span></label><input type="password" id="biPass" placeholder="${hasPassword ? "Saved (leave blank to keep)" : "Leave empty if the user has none"}" autocomplete="new-password">
          <label class="checkline"><input type="checkbox" id="biNoPass" ${s.mode === "blueiris" && !hasPassword ? "checked" : ""}> No password</label></div>
      </div>
      <div class="row" style="margin-bottom:18px"><button class="btn" id="test">Test connection</button><span id="testRes" class="small"></span></div>
    </div>
    <div class="field"><label class="f" for="root">Exports folder</label><input type="text" id="root" value="${esc(s.exportRoot)}"></div>
    <div class="field"><label class="f" for="ret">Remove exported video after (days)</label><input type="number" id="ret" min="7" max="3650" value="${s.retentionDays}" style="max-width:160px"></div>
    <div class="field"><label class="f">When someone taps a motion alert to capture it, also keep</label>
      <div class="row">
        <select id="padB" style="width:auto" aria-label="Seconds before the motion starts">${[2, 5, 10].map((n) => `<option value="${n}" ${n === s.padBeforeSec ? "selected" : ""}>${n} seconds before</option>`).join("")}</select>
        <select id="padA" style="width:auto" aria-label="Seconds after the motion stops">${[5, 10, 30].map((n) => `<option value="${n}" ${n === s.padAfterSec ? "selected" : ""}>${n} seconds after</option>`).join("")}</select>
      </div>
      <div class="small muted" style="margin-top:6px">Before counts from when the motion starts; after counts from when it stops. The mark can still be adjusted by hand.</div></div>
    <div class="err" id="setErr"></div>
    <div class="row"><button class="btn primary" id="save">Save settings</button></div>
    <hr style="border:0;border-top:1px solid var(--line);margin:28px 0">
    <h2>Weekly cleanup</h2>
    <p class="small muted">Removes video from exports older than the limit above, every Thursday at 2:00 AM, even if nobody opens the app. Summaries and snapshots stay. Kept incidents are skipped.</p>
    <div class="row">${st?.os === "windows" ? `<button class="btn" id="installTask">${st.cleanupTask ? "Re-create" : "Set up"} weekly cleanup</button><span class="small">${st.cleanupTask ? "✓ Set up" : "Not set up yet"}</span>` : `<span class="small muted">The scheduled task is set up on the Windows camera PC.</span>`}
      <button class="btn ghost" id="runNow">Run cleanup now</button></div>
    <hr style="border:0;border-top:1px solid var(--line);margin:28px 0">
    <h2>Updates</h2>
    <p class="small muted">The app checks GitHub for a newer version when it starts and once a week, or right away with the button below. Updating keeps your settings, lookups and exports.</p>
    <div id="updArea"><p class="small muted">Checking…</p></div>
    <div class="row"><button class="btn" id="updCheck">Check for updates</button></div>
    <hr style="border:0;border-top:1px solid var(--line);margin:28px 0">
    <h2>If something goes wrong</h2>
    <p class="small muted">The app keeps a log of what it did, including exports step by step and Blue Iris's replies (no passwords). If something misbehaves, send <b>app.log</b> from this folder (and <b>crash.log</b> if it's there).</p>
    <div class="row"><button class="btn" id="openLog">Open log folder</button></div>
    <p class="tiny muted" style="margin-top:28px">Video Security Lookup ${esc(st?.version || "")}</p>
  </div>`;
  const syncMode = () => ($("#biFields").style.display = $("input[name=mode]:checked").value === "blueiris" ? "" : "none");
  $$("input[name=mode]").forEach((r) => (r.onchange = syncMode)); syncMode();
  const syncPass = () => { $("#biPass").disabled = $("#biNoPass").checked; if ($("#biNoPass").checked) $("#biPass").value = ""; };
  $("#biNoPass").onchange = syncPass; syncPass();
  const collect = () => ({ mode: $("input[name=mode]:checked").value, blueIrisUrl: $("#biUrl").value.trim(), blueIrisUser: $("#biUser").value.trim(), blueIrisPass: $("#biNoPass").checked ? "" : $("#biPass").value, noPass: $("#biNoPass").checked, exportRoot: $("#root").value.trim(), retentionDays: +$("#ret").value || 90, padBeforeSec: +$("#padB").value, padAfterSec: +$("#padA").value });
  $("#openLog").onclick = () => api("POST", "/api/open-log").catch((e) => toast(e.message));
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
  const showUpd = (u) => { if ($("#updArea")) $("#updArea").innerHTML = updateBox(u, true); };
  api("GET", "/api/update").then(showUpd).catch((e) => showUpd({ error: e.message }));
  $("#updCheck").onclick = async () => {
    $("#updCheck").disabled = true; $("#updArea").innerHTML = `<p class="small muted"><span class="spin"></span> Checking…</p>`;
    try { showUpd(await api("GET", "/api/update?force=1")); } catch (e) { showUpd({ error: e.message }); }
    $("#updCheck").disabled = false;
  };
  $("#runNow").onclick = async () => { const r = await api("POST", "/api/cleanup/run"); toast(r.error ? r.error : `Cleanup done: ${r.cleaned} incident${r.cleaned === 1 ? "" : "s"} cleaned`); };
}

go("home");

watchExports(); // show the Exports badge if something is already running
