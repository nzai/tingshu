const $ = (s) => document.querySelector(s);
const state = { book: null, num: 0, cues: [], paras: [], ranges: [], audio: new Audio(), activePara: -1, follow: true };

const audio = state.audio;
audio.preload = "auto";

function fmt(sec) {
  sec = Math.max(0, Math.floor(sec || 0));
  const h = Math.floor(sec / 3600), m = Math.floor((sec % 3600) / 60), s = sec % 60;
  const mm = String(m).padStart(2, "0"), ss = String(s).padStart(2, "0");
  return h ? `${h}:${mm}:${ss}` : `${mm}:${ss}`;
}

async function loadLibrary() {
  const tree = $("#tree");
  tree.innerHTML = `<p class="hint">正在扫描书库…</p>`;
  try {
    const lib = await (await fetch("/api/library")).json();
    if (!lib.authors || !lib.authors.length) {
      tree.innerHTML = `<p class="hint">书库是空的。用 tingshu add 导入一本 PDF。</p>`;
      return;
    }
    tree.innerHTML = "";
    for (const a of lib.authors) {
      const ad = document.createElement("details");
      ad.open = true;
      ad.innerHTML = `<summary>${a.name}</summary>`;
      for (const b of a.books) {
        const bd = document.createElement("details");
        bd.className = "book";
        bd.open = a.books.length === 1;
        bd.innerHTML = `<summary>${b.title}${b.broken ? "（数据损坏）" : ""}</summary>`;
        for (const ch of b.chapters) {
          const btn = document.createElement("button");
          btn.className = "ch" + (ch.ready ? "" : " pending");
          btn.dataset.book = b.id;
          btn.dataset.num = ch.num;
          btn.innerHTML = `${ch.num}. ${ch.title}<span class="dur">${ch.seconds ? fmt(ch.seconds) : ""}</span>`;
          btn.onclick = () => (ch.ready ? openChapter(b.id, ch.num, btn) : startBuild(b.id, ch.num, btn));
          bd.appendChild(btn);
        }
        ad.appendChild(bd);
      }
      tree.appendChild(ad);
    }
  } catch (e) {
    tree.innerHTML = `<p class="hint">扫描失败：${e}</p>`;
  }
}

async function startBuild(book, num, btn) {
  btn.classList.add("active");
  btn.innerHTML = `${num}. 排队中…`;
  const res = await fetch("/api/build", { method: "POST", headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ book, n: num }) });
  if (!res.ok) { btn.innerHTML = `${num}. 启动失败`; return; }
  const job = await res.json();
  const poll = async () => {
    const st = await (await fetch(`/api/job?id=${job.id}`)).json();
    const title = btn.querySelector(".t")?.textContent || `${num}.`;
    btn.innerHTML = `${num}. ${st.done ? (st.err ? "失败" : "好了") : st.phase} <span class="dur build"></span>`;
    if (!st.done) { setTimeout(poll, 2000); return; }
    if (st.err) { btn.innerHTML = `${num}. 生成失败`; btn.title = st.err; return; }
    await loadLibrary();
  };
  setTimeout(poll, 1200);
}

async function openChapter(book, num, btn) {
  document.querySelectorAll("#tree .ch.active").forEach((n) => n.classList.remove("active"));
  if (btn) btn.classList.add("active");
  state.book = book; state.num = num; state.activePara = -1; state.follow = true;

  const q = `book=${encodeURIComponent(book)}&n=${num}`;
  const data = await (await fetch(`/api/chapter?${q}`)).json();
  const meta = data.meta || {};
  state.cues = data.cues || [];
  state.paras = data.source || [];

  $("#chapter-title").textContent = `${meta.num}. ${meta.title}`;
  $("#chapter-meta").textContent = [meta.pages ? `原书 ${meta.pages[0]}–${meta.pages[1]} 页` : "", meta.duration_seconds ? fmt(meta.duration_seconds) : "", meta.sync && meta.sync !== "ok" ? "对齐降级" : ""].filter(Boolean).join(" · ");

  renderReader();
  state.ranges = buildRanges(data.align || [], state.cues);
  audio.src = `/api/audio?${q}`;
  audio.load();
  const saved = Number(localStorage.getItem(`pos:${book}:${num}`) || 0);
  $("#subtitle").textContent = "—";
  updateClock();
  state.resumeAt = saved;
}

function savePosition() {
  if (state.book && state.num && audio.currentTime > 3) {
    localStorage.setItem(`pos:${state.book}:${state.num}`, String(Math.floor(audio.currentTime)));
  }
}

function renderReader() {
  const reader = $("#reader");
  reader.innerHTML = "";
  state.paras.forEach((p, i) => {
    const el = document.createElement("p");
    el.dataset.para = i;
    el.innerHTML = `<span class="page">${p.page}</span>${escapeHTML(p.text)}`;
    reader.appendChild(el);
    for (const f of p.figs || []) {
      const fig = document.createElement("figure");
      fig.innerHTML = `<img loading="lazy" src="/api/fig?book=${encodeURIComponent(state.book)}&n=${state.num}&f=${encodeURIComponent(f.file)}" alt="">
        <figcaption>${escapeHTML(f.caption || "")}</figcaption>`;
      reader.appendChild(fig);
    }
  });
}

function escapeHTML(s) {
  return String(s || "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));
}

function buildRanges(align, cues) {
  const out = [];
  for (const a of align) {
    const s = cues[a.cue_start], e = cues[a.cue_end];
    if (!s || !e) continue;
    out.push({ start: s.s, end: e.e, para: a.para });
  }
  out.sort((x, y) => x.start - y.start);
  return out;
}

function cueAt(t) {
  let lo = 0, hi = state.cues.length - 1;
  while (lo <= hi) {
    const mid = (lo + hi) >> 1, c = state.cues[mid];
    if (t < c.s) hi = mid - 1;
    else if (t > c.e) lo = mid + 1;
    else return c;
  }
  return null;
}

function paraAt(t) {
  let found = -1;
  for (const r of state.ranges) {
    if (t >= r.start) found = r.para; else break;
  }
  return found;
}

function tick() {
  if (!audio.paused) {
    const t = audio.currentTime;
    const cue = cueAt(t);
    $("#subtitle").textContent = cue ? cue.t : "—";
    const p = paraAt(t);
    if (p !== state.activePara) {
      state.activePara = p;
      document.querySelectorAll("#reader p.on").forEach((n) => n.classList.remove("on"));
      const el = document.querySelector(`#reader p[data-para="${p}"]`);
      if (el) {
        el.classList.add("on");
        if (state.follow) el.scrollIntoView({ block: "center", behavior: "smooth" });
      }
    }
    $("#seek").value = Math.min(1000, (t / (audio.duration || 1)) * 1000);
    updateClock();
  }
  requestAnimationFrame(tick);
}

function updateClock() {
  $("#clock").textContent = `${fmt(audio.currentTime)} / ${fmt(audio.duration)}`;
  $("#play").textContent = audio.paused ? "▶" : "❚❚";
}

$("#play").onclick = () => {
  if (!audio.src) return;
  audio.paused ? audio.play() : audio.pause();
};
$("#back15").onclick = () => { audio.currentTime = Math.max(0, audio.currentTime - 15); };
$("#fwd15").onclick = () => { audio.currentTime = Math.min(audio.duration || 0, audio.currentTime + 15); };
$("#seek").oninput = (e) => {
  if (!audio.duration) return;
  audio.currentTime = (e.target.value / 1000) * audio.duration;
};
$("#refresh").onclick = loadLibrary;

// 手动滚动时暂停自动跟随，3 秒后恢复
let scrollTimer = null;
$("#reader").addEventListener("scroll", () => {
  state.follow = false;
  clearTimeout(scrollTimer);
  scrollTimer = setTimeout(() => { state.follow = true; }, 3000);
}, { passive: true });

audio.addEventListener("play", updateClock);
audio.addEventListener("pause", updateClock);
audio.addEventListener("loadedmetadata", () => {
  if (state.resumeAt && state.resumeAt < (audio.duration || 0) - 5) {
    audio.currentTime = state.resumeAt;
    $("#subtitle").textContent = `从上次停下的地方继续（${fmt(state.resumeAt)}）`;
  }
  state.resumeAt = 0;
  updateClock();
});
setInterval(savePosition, 5000);
window.addEventListener("beforeunload", savePosition);
audio.addEventListener("error", () => {
  $("#subtitle").textContent = "这一章还没生成音频。在服务器上跑：tingshu rebuild --chapter " + state.num;
});
audio.addEventListener("timeupdate", () => {
  $("#seek").value = Math.min(1000, (audio.currentTime / (audio.duration || 1)) * 1000);
  updateClock();
});

loadLibrary();
requestAnimationFrame(tick);
