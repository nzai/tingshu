const $ = (s) => document.querySelector(s);
const state = {
  book: null, num: 0, view: "narration",
  cues: [], paras: [], align: [], ranges: [],
  figsByPara: new Map(), figsByCueEnd: new Map(),
  audio: new Audio(), active: -1, follow: true, resumeAt: 0,
};
const audio = state.audio;
audio.preload = "auto";

const fmt = (sec) => {
  sec = Math.max(0, Math.floor(sec || 0));
  const h = Math.floor(sec / 3600), m = Math.floor((sec % 3600) / 60), s = sec % 60;
  const mm = String(m).padStart(2, "0"), ss = String(s).padStart(2, "0");
  return h ? `${h}:${mm}:${ss}` : `${mm}:${ss}`;
};
const esc = (s) => String(s || "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c]));

// 手机上没法开控制台，把错误直接显示在页面上
window.addEventListener("error", (e) => {
  const tree = document.getElementById("tree");
  if (tree) tree.innerHTML = `<p class="hint">脚本报错：${e.message}<br>${(e.filename||"").split("/").pop()}:${e.lineno}</p>`;
});
window.addEventListener("unhandledrejection", (e) => {
  const tree = document.getElementById("tree");
  if (tree) tree.innerHTML = `<p class="hint">请求失败：${e.reason && e.reason.message ? e.reason.message : e.reason}</p>`;
});

async function loadLibrary() {
  const tree = $("#tree");
  try {
    const res = await fetch("/api/library", { cache: "no-store" });
    if (!res.ok) {
      const text = (await res.text()).slice(0, 80);
      tree.innerHTML = `<p class="hint">书库接口返回 ${res.status}：${esc(text)}</p>`;
      return;
    }
    const lib = await res.json();
    if (!lib.authors || !lib.authors.length) {
      tree.innerHTML = `<p class="hint">书库是空的。用「＋ 导入」传一本 PDF。</p>`;
      return;
    }
    tree.innerHTML = "";
    for (const a of lib.authors) {
      const ad = document.createElement("details");
      ad.open = true;
      ad.innerHTML = `<summary>${esc(a.name)}</summary>`;
      for (const b of a.books) {
        const bd = document.createElement("details");
        bd.className = "book";
        bd.open = a.books.length === 1;
        bd.innerHTML = `<summary>${esc(b.title)}${b.broken ? "（数据损坏）" : ""}</summary>`;
        for (const ch of b.chapters) {
          const btn = document.createElement("button");
          btn.className = "ch" + (ch.ready ? "" : " pending");
          btn.dataset.book = b.id;
          btn.dataset.num = ch.num;
          btn.innerHTML = `${ch.num}. ${esc(ch.title)}<span class="dur">${ch.seconds ? fmt(ch.seconds) : ""}</span>`;
          btn.onclick = () => (ch.ready ? openChapter(b.id, ch.num, btn) : startBuild(b.id, ch.num, btn));
          bd.appendChild(btn);
        }
        ad.appendChild(bd);
      }
      tree.appendChild(ad);
    }
  } catch (e) {
    tree.innerHTML = `<p class="hint">扫描失败：${esc(e)}</p>`;
  }
}

async function startBuild(book, num, btn) {
  btn.classList.add("active");
  btn.innerHTML = `${num}. 排队中…`;
  const res = await fetch("/api/build", {
    method: "POST", headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ book, n: num }),
  });
  if (!res.ok) { btn.innerHTML = `${num}. 启动失败`; return; }
  const job = await res.json();
  const poll = async () => {
    const st = await (await fetch(`/api/job?id=${job.id}`)).json();
    btn.innerHTML = `${num}. ${st.done ? (st.err ? "失败" : "好了，点开听") : st.phase}`;
    if (!st.done) { setTimeout(poll, 2000); return; }
    if (st.err) { btn.title = st.err; return; }
    await loadLibrary();
  };
  setTimeout(poll, 1500);
}

async function openChapter(book, num, btn) {
  document.querySelectorAll("#tree .ch.active").forEach((n) => n.classList.remove("active"));
  if (btn) btn.classList.add("active");
  Object.assign(state, { book, num, active: -1, follow: true });

  const q = `book=${encodeURIComponent(book)}&n=${num}`;
  const data = await (await fetch(`/api/chapter?${q}`)).json();
  state.cues = data.cues || [];
  state.paras = data.source || [];
  state.align = data.align || [];
  state.figsByPara = new Map();
  state.figsByCueEnd = new Map();
  state.paras.forEach((p, i) => { if ((p.figs || []).length) state.figsByPara.set(i, p.figs); });
  for (const s of state.align) {
    if (!state.figsByCueEnd.has(s.cue_end)) state.figsByCueEnd.set(s.cue_end, s.para);
  }
  state.ranges = buildRanges(state.align, state.cues);

  const meta = data.meta || {};
  $("#chapter-title").textContent = `${meta.num}. ${meta.title}`;
  $("#chapter-meta").textContent = [
    meta.pages ? `原书 ${meta.pages[0]}–${meta.pages[1]} 页` : "",
    meta.duration_seconds ? fmt(meta.duration_seconds) : "",
  ].filter(Boolean).join(" · ");

  render();
  // 没选章节时不显示播放器；选了才出现
  $("#player").hidden = false;
  $("#view").hidden = false;
  if (window.innerWidth <= 760) document.body.classList.add("reading");
  audio.src = `/api/audio?${q}`;
  audio.load();
  state.resumeAt = Number(localStorage.getItem(`pos:${book}:${num}`) || 0);
  $("#subtitle").textContent = "—";
  updateClock();
}

function render() {
  const reader = $("#reader");
  reader.innerHTML = "";
  if (state.view === "source") return renderSource(reader);
  if (!state.cues.length) {
    reader.innerHTML = `<p class="hint">这一章还没有生成音频。</p>`;
    return;
  }
  state.cues.forEach((c, i) => {
    const p = document.createElement("p");
    p.dataset.cue = i;
    p.textContent = c.t;
    reader.appendChild(p);
    const para = state.figsByCueEnd.get(i);
    if (para !== undefined) {
      for (const f of state.figsByPara.get(para) || []) appendFigure(reader, f);
    }
  });
}

function renderSource(reader) {
  state.paras.forEach((p, i) => {
    const el = document.createElement("p");
    el.dataset.para = i;
    el.innerHTML = `<span class="page">${p.page}</span>${esc(p.text)}`;
    reader.appendChild(el);
    for (const f of p.figs || []) appendFigure(reader, f);
  });
  if (!state.paras.length) reader.innerHTML = `<p class="hint">这一章还没有原文。</p>`;
}

function appendFigure(reader, f) {
  const fig = document.createElement("figure");
  fig.innerHTML = `<img loading="lazy" src="/api/fig?book=${encodeURIComponent(state.book)}&n=${state.num}&f=${encodeURIComponent(f.file)}" alt="">
    <figcaption>${esc(f.caption || "")}</figcaption>`;
  reader.appendChild(fig);
}

function buildRanges(align, cues) {
  const out = [];
  for (const a of align) {
    const s = cues[a.cue_start], e = cues[a.cue_end];
    if (s && e) out.push({ start: s.s, end: e.e, para: a.para });
  }
  return out.sort((x, y) => x.start - y.start);
}

function cueIndexAt(t) {
  let lo = 0, hi = state.cues.length - 1;
  while (lo <= hi) {
    const mid = (lo + hi) >> 1, c = state.cues[mid];
    if (t < c.s) hi = mid - 1;
    else if (t > c.e) lo = mid + 1;
    else return mid;
  }
  return -1;
}

function paraAt(t) {
  let found = -1;
  for (const r of state.ranges) { if (t >= r.start) found = r.para; else break; }
  return found;
}

function highlight(kind, idx) {
  if (idx === state.active) return;
  state.active = idx;
  document.querySelectorAll("#reader .on").forEach((n) => n.classList.remove("on"));
  if (idx < 0) return;
  const el = document.querySelector(`#reader p[data-${kind}="${idx}"]`);
  if (!el) return;
  el.classList.add("on");
  if (state.follow) el.scrollIntoView({ block: "center", behavior: "smooth" });
}

function tick() {
  if (!audio.paused) {
    const t = audio.currentTime;
    const ci = cueIndexAt(t);
    $("#subtitle").textContent = ci >= 0 ? state.cues[ci].t : "—";
    highlight(state.view === "source" ? "para" : "cue", state.view === "source" ? paraAt(t) : ci);
    $("#seek").value = Math.min(1000, (t / (audio.duration || 1)) * 1000);
    updateClock();
  }
  requestAnimationFrame(tick);
}

function updateClock() {
  $("#clock").textContent = `${fmt(audio.currentTime)} / ${fmt(audio.duration)}`;
  $("#play").textContent = audio.paused ? "▶" : "❚❚";
}

function savePosition() {
  if (state.book && state.num && audio.currentTime > 3) {
    localStorage.setItem(`pos:${state.book}:${state.num}`, String(Math.floor(audio.currentTime)));
  }
}

$("#play").onclick = () => { if (audio.src) audio.paused ? audio.play() : audio.pause(); };
$("#back15").onclick = () => { audio.currentTime = Math.max(0, audio.currentTime - 15); };
$("#fwd15").onclick = () => { audio.currentTime = Math.min(audio.duration || 0, audio.currentTime + 15); };
$("#seek").oninput = (e) => { if (audio.duration) audio.currentTime = (e.target.value / 1000) * audio.duration; };
$("#refresh").onclick = loadLibrary;
$("#import-btn").onclick = () => { $("#import").hidden = false; };
$("#imp-cancel").onclick = () => { $("#import").hidden = true; };
$("#import").onsubmit = async (e) => {
  e.preventDefault();
  const fd = new FormData();
  const file = $("#imp-file").files[0];
  if (!file) { $("#imp-msg").textContent = "先选一个 PDF"; return; }
  fd.append("file", file);
  fd.append("author", $("#imp-author").value);
  fd.append("title", $("#imp-title").value);
  $("#imp-msg").textContent = "上传中…";
  const res = await fetch("/api/books", { method: "POST", body: fd });
  const body = await res.json();
  if (!res.ok) { $("#imp-msg").textContent = body.error || "导入失败"; return; }
  $("#imp-msg").textContent = `已导入《${body.title}》，识别 ${body.chapters} 章`;
  $("#import").hidden = true;
  await loadLibrary();
};
$("#open-list").onclick = () => document.body.classList.remove("reading");
$("#view").onclick = () => {
  state.view = state.view === "source" ? "narration" : "source";
  state.active = -1;
  $("#view").textContent = state.view === "source" ? "看讲解" : "看原文";
  render();
};

let scrollTimer = null;
$("#reader").addEventListener("scroll", () => {
  state.follow = false;
  clearTimeout(scrollTimer);
  scrollTimer = setTimeout(() => { state.follow = true; }, 3000);
}, { passive: true });

audio.addEventListener("loadedmetadata", () => {
  if (state.resumeAt && state.resumeAt < (audio.duration || 0) - 5) {
    audio.currentTime = state.resumeAt;
    $("#subtitle").textContent = `从上次的 ${fmt(state.resumeAt)} 继续`;
  }
  state.resumeAt = 0;
  updateClock();
});
audio.addEventListener("error", () => {
  $("#subtitle").textContent = "这一章还没有生成音频。";
});
audio.addEventListener("play", updateClock);
audio.addEventListener("pause", updateClock);
audio.addEventListener("timeupdate", () => {
  $("#seek").value = Math.min(1000, (audio.currentTime / (audio.duration || 1)) * 1000);
  updateClock();
});
setInterval(savePosition, 5000);
window.addEventListener("beforeunload", savePosition);

loadLibrary();
requestAnimationFrame(tick);
