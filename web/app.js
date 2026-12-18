const $ = (s) => document.querySelector(s);
const THEMES = [
  { id: "shu",    name: "紙紅", desc: "暖纸 · 朱红 · 明朝体", sw: ["#f9f7f3", "#a8000f", "#2f3437"] },
  { id: "moss",   name: "青苔", desc: "鼠尾草绿 · 安静",     sw: ["#f4f6f3", "#5b7561", "#313632"] },
  { id: "indigo", name: "靛金", desc: "白底 · 靛蓝 · 一点金", sw: ["#fbfbfa", "#484774", "#c99a2e"] },
  { id: "bottle", name: "墨瓶", desc: "近黑 · 极简细线",     sw: ["#12171a", "#e2ded5", "#2c3438"] },
];
const savedTheme = () => { try { return localStorage.getItem("theme") || "shu"; } catch (e) { return "shu"; } };

const state = {
  book: null, num: 0, view: "narration",
  cues: [], paras: [], align: [], ranges: [],
  figsByPara: new Map(), figsByCueEnd: new Map(),
  audio: new Audio(), active: -1, follow: true, resumeAt: 0,
  picked: null,
};
const audio = state.audio;
audio.preload = "auto";
audio.setAttribute("playsinline", "");
audio.hidden = true;
document.body.appendChild(audio); // iOS 对脱离文档的 <audio> 更挑剔，挂到 DOM 上更稳

// 浏览器 <audio>.volume 最大只有 1.0，要做到 200% 必须走 Web Audio 的增益节点。
// 超过 100% 时用一个软限幅器压一下，避免削波失真。
let audioCtx = null, gainNode = null, volume = 100;
function ensureAudioGraph() {
  if (audioCtx) return;
  const AC = window.AudioContext || window.webkitAudioContext;
  if (!AC) return; // 老浏览器就退回 volume 0~1
  try {
    audioCtx = new AC();
    const src = audioCtx.createMediaElementSource(audio);
    gainNode = audioCtx.createGain();
    const limiter = audioCtx.createDynamicsCompressor();
    limiter.threshold.value = -3;
    limiter.knee.value = 0;
    limiter.ratio.value = 20;
    limiter.attack.value = 0.003;
    limiter.release.value = 0.25;
    src.connect(gainNode).connect(limiter).connect(audioCtx.destination);
  } catch (e) {
    audioCtx = null;
  }
}
function applyVolume() {
  const pct = Math.max(0, Math.min(200, Number(volume) || 0));
  if (gainNode) gainNode.gain.value = pct / 100;
  else audio.volume = Math.min(1, pct / 100); // 无 Web Audio 时只能到 100%
  $("#vol-pct").textContent = pct + "%";
  $("#volume").value = String(pct);
  $("#vol-icon").textContent = pct === 0 ? "🔇" : pct > 120 ? "🔊" : "🔉";
}
try {
  const saved = localStorage.getItem("volume");
  if (saved !== null) volume = Number(saved);
} catch (e) {}
$("#volume").oninput = (e) => {
  volume = Number(e.target.value);
  try { localStorage.setItem("volume", String(volume)); } catch (e) {}
  applyVolume();
};
$("#vol-icon").onclick = (e) => {
  e.stopPropagation();
  $("#vol-pop").hidden = !$("#vol-pop").hidden;
};
$("#vol-mute").onclick = (e) => {
  e.stopPropagation();
  volume = volume === 0 ? 100 : 0;
  try { localStorage.setItem("volume", String(volume)); } catch (e) {}
  applyVolume();
};
document.addEventListener("click", (e) => {
  const pop = $("#vol-pop");
  if (!pop.hidden && !pop.contains(e.target) && e.target.id !== "vol-icon") pop.hidden = true;
});
$("#vol-pop").addEventListener("click", (e) => e.stopPropagation());

// 章节准备遮罩：在音频真正可播之前盖住正文，避免"文字在滚、却没有声音"
function showCover(text, hint) {
  $("#cover-text").textContent = text || "正在准备这一章…";
  $("#cover-hint").textContent = hint || "";
  $("#cover").hidden = false;
}
function hideCover() { $("#cover").hidden = true; }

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

let lastLib = null;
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
    lastLib = lib;
    if (!lib.authors || !lib.authors.length) {
      tree.innerHTML = `<p class="hint">书库是空的。用「＋ 导入」传一本 PDF。</p>`;
      return;
    }
    tree.innerHTML = "";
    renderEmpty(lib);
    for (const a of lib.authors) {
      const ad = document.createElement("details");
      ad.open = true;
      ad.innerHTML = `<summary>${esc(a.name)}</summary>`;
      for (const b of a.books) {
        const bd = document.createElement("details");
        bd.className = "book";
        bd.dataset.book = b.id;
        bd.open = a.books.length === 1;
        bd.innerHTML = `<summary><span class="bt">${esc(b.title)}${b.broken ? "（数据损坏）" : ""}</span>`
          + `<button class="book-run" type="button" title="把这本书没生成的章节一次排进队列">▶ 全书</button>`
          + `<button class="book-del" type="button" title="删除这本书（PDF、音频与生成结果）">删除</button></summary>`
          + `<div class="progress" data-book="${esc(b.id)}" hidden>`
          + `<div class="bar"><i></i></div><span class="txt"></span></div>`;
        for (const ch of b.chapters) {
          const row = document.createElement("div");
          row.className = "ch-row";
          const btn = document.createElement("button");
          btn.className = "ch" + (ch.ready ? "" : " pending");
          btn.dataset.book = b.id;
          btn.dataset.num = ch.num;
          btn.innerHTML = `${ch.num}. ${esc(ch.title)}<span class="dur">${ch.seconds ? fmt(ch.seconds) : ""}</span>`;
          btn.onclick = () => (ch.ready ? openChapter(b.id, ch.num, btn) : startBuild(b.id, ch.num, btn));
          const re = document.createElement("button");
          re.className = "ch-regen";
          re.title = "重新生成（可选音色）";
          re.textContent = "↻";
          re.onclick = (e) => { e.stopPropagation(); openRegen(b.id, ch.num, btn); };
          row.appendChild(btn);
          row.appendChild(re);
          bd.appendChild(row);
        }
        bd.querySelector(".book-run").onclick = (ev) => {
          ev.preventDefault(); ev.stopPropagation();
          runBook(b.id, bd);
        };
        bd.querySelector(".book-del").onclick = async (ev) => {
          ev.preventDefault(); ev.stopPropagation();
          if (!confirm(`删除《${b.title}》？\n会删掉 PDF、音频和所有生成结果，无法恢复。`)) return;
          const res = await fetch("/api/book?book=" + encodeURIComponent(b.id), { method: "DELETE" });
          const out = await res.json();
          if (!res.ok) { alert(out.error || "删除失败"); return; }
          await loadLibrary();
        };
        ad.appendChild(bd);
      }
      tree.appendChild(ad);
    }
  } catch (e) {
    tree.innerHTML = `<p class="hint">扫描失败：${esc(e)}</p>`;
  }
}

// 轮询一个任务直到完成（重生流程用；不自动打开章节）
async function watchJob(jobId, btn, num) {
  const poll = async () => {
    const st = await (await fetch(`/api/job?id=${jobId}`)).json();
    if (!st.done) {
      btn.innerHTML = `${num}. ${jobShort(st)}`;
      setTimeout(poll, 2000);
      return;
    }
    if (st.err) {
      btn.innerHTML = `${num}. 重生失败`;
      btn.title = st.err;
      return;
    }
    await loadLibrary();
    showCover(`第 ${num} 章已重生`, "点一下就能听");
    setTimeout(hideCover, 1400);
  };
  setTimeout(poll, 1500);
}

// 没选章节时的欢迎页：用法提示 + 书库统计
function renderEmpty(lib) {
  if (state.num) return;
  let books = 0, chapters = 0, ready = 0, seconds = 0;
  for (const a of lib.authors) {
    for (const b of a.books) {
      books++;
      chapters += b.chapters.length;
      for (const c of b.chapters) {
        if (c.ready) { ready++; seconds += c.seconds || 0; }
      }
    }
  }
  const hours = Math.floor(seconds / 3600), mins = Math.round((seconds % 3600) / 60);
  $("#reader").innerHTML = `
    <div class="empty">
      <img class="logo" src="/icon.svg" alt="tingshu">
      <h3>选一章开始</h3>
      <div class="stats">
        <div><b>${books}</b><span>本书</span></div>
        <div><b>${chapters}</b><span>章</span></div>
        <div><b>${ready}</b><span>章可听</span></div>
        <div><b>${hours ? hours + " 小时 " : ""}${mins}</b><span>分钟音频</span></div>
      </div>
      <ul class="tips">
        <li>点左侧任意一章开始听。没生成过的章会先排队生成，一章通常几分钟。</li>
        <li>正文会跟着声音逐句高亮；右上角「看原文」切到英文原书，书里的图会出现在对应位置。</li>
        <li>进度条可拖动，−15/+15 微调；关掉页面再回来，会从上次停下的地方继续。</li>
        <li>想跳到某一句：鼠标移到那行左边会冒出 ▶，点它就从这句开始播（手机上直接点那句）。</li>
        <li>想加书：点「＋ 导入」传一本 PDF，认出章节后按需生成。</li>
        <li>手机上选中章节后侧栏会收起，点左上角「目录」再展开。</li>
      </ul>
    </div>`;
}

async function startBuild(book, num, btn) {
  btn.classList.add("active");
  btn.innerHTML = `${num}. 排队中…`;
  showCover(`第 ${num} 章还没有音频`, "正在排队生成，好了会自动打开");
  const res = await fetch("/api/build", {
    method: "POST", headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ book, n: num }),
  });
  if (!res.ok) { btn.innerHTML = `${num}. 启动失败`; return; }
  const job = await res.json();
  const poll = async () => {
    const st = await (await fetch(`/api/job?id=${job.id}`)).json();
    btn.innerHTML = `${num}. ${st.done ? (st.err ? "失败" : "好了，点开听") : jobShort(st)}`;
    if (!st.done) $("#cover-text").textContent = `第 ${num} 章正在生成…`;
    if (st.err) { $("#cover-text").textContent = "生成失败"; $("#cover-hint").textContent = st.err; }
    if (!st.done) { setTimeout(poll, 2000); return; }
    if (st.err) { btn.title = st.err; return; }
    await loadLibrary();
    openChapter(book, num, document.querySelector(`#tree .ch[data-book="${CSS.escape(book)}"][data-num="${num}"]`));
  };
  setTimeout(poll, 1500);
}

async function openChapter(book, num, btn, opts = {}) {
  document.querySelectorAll("#tree .ch.active").forEach((n) => n.classList.remove("active"));
  if (btn) btn.classList.add("active");
  Object.assign(state, { book, num, active: -1, follow: true, view: "narration" });

  const q = `book=${encodeURIComponent(book)}&n=${num}`;

  // 选中章节就开播：必须在点击手势里同步调用 play()，
  // iOS Safari 不接受"await 之后"再播（会当成自动播放拦截）。
  ensureAudioGraph();
  if (audioCtx && audioCtx.state === "suspended") audioCtx.resume();

  showCover(`正在准备第 ${num} 章…`, "首次打开要从服务器取音频，通常几秒；慢的话再等等");
  let covered = true;
  const uncover = () => { if (covered) { covered = false; hideCover(); } };
  audio.addEventListener("canplay", uncover, { once: true });
  audio.addEventListener("error", () => {
    if (!covered) return;
    covered = false;
    showCover("这一章暂时打不开", "可能是音频还没生成，或网络中断。点右上角刷新重试");
  }, { once: true });
  setTimeout(() => {
    if (!covered) return;
    $("#cover-hint").textContent = "比平时慢，正在继续加载…";
  }, 12000);

  audio.src = `/api/audio?${q}`;
  audio.load();
  const started = opts.autoplay === false ? null : audio.play();
  try { localStorage.setItem("last", JSON.stringify({ book, num })); } catch (e) {}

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
  state.meta = meta;
  renderBar(meta);

  render();
  $("#player").hidden = false;
  $("#view").hidden = false;
  if (window.innerWidth <= 760) document.body.classList.add("reading");
  syncDrawer();
  state.resumeAt = Number(localStorage.getItem(`pos:${book}:${num}`) || 0);
  $("#subtitle").textContent = "—";
  updateClock();
  if (started) {
    started.catch(() => {
      $("#subtitle").textContent = "这一章还没有音频，点章节会先生成";
    });
  }
}

// 标题栏的标题/副标题在两处用到（打开章节、从换肤页回来），抽出来免得漂移
function renderBar(m) {
  if (!m) {
    $("#chapter-title").textContent = "选一章开始";
    $("#chapter-meta").textContent = "";
    $("#view").hidden = true;
    $("#player").hidden = true;
    return;
  }
  $("#chapter-title").textContent = `${m.num}. ${m.title}`;
  $("#chapter-meta").textContent = [
    m.pages ? `原书 ${m.pages[0]}–${m.pages[1]} 页` : "",
    m.duration_seconds ? fmt(m.duration_seconds) : "",
  ].filter(Boolean).join(" · ");
  $("#view").hidden = false;
  $("#player").hidden = false;
  $("#view").textContent = state.view === "source" ? "看讲解" : "看原文";
}

function renderThemePanel() {
  const reader = $("#reader");
  const cur = savedTheme();
  reader.innerHTML = `
    <div class="theme-pick">
      <p class="lead">左边书库不用退出，这里换完直接生效。点一套先在下面预览，满意再按「应用」。</p>
      <div class="theme-grid" id="theme-grid"></div>
      <div class="theme-preview" id="theme-preview"></div>
      <div class="theme-actions">
        <button class="ok" id="theme-apply">应用</button>
        <button class="cancel" id="theme-cancel">取消</button>
        <span class="who">当前使用中：${THEMES.find((t) => t.id === cur).name}</span>
      </div>
    </div>`;

  const grid = $("#theme-grid");
  for (const t of THEMES) {
    const b = document.createElement("button");
    b.className = "theme-card";
    b.dataset.picked = String(t.id === state.picked);
    b.innerHTML = `
      ${t.id === cur ? '<span class="tag">使用中</span>' : ""}
      <div class="nm">${t.name}</div>
      <div class="ds">${t.desc}</div>
      <div class="sw">${t.sw.map((c) => `<i style="background:${c}"></i>`).join("")}</div>`;
    b.onclick = () => { state.picked = t.id; renderThemePanel(); };
    grid.appendChild(b);
  }
  renderThemePreview();
  $("#theme-apply").onclick = () => {
    document.documentElement.dataset.theme = state.picked;
    try { localStorage.setItem("theme", state.picked); } catch (e) {}
    state.view = "narration";
    restoreBar();
    renderEmptyOrHint();
  };
  $("#theme-cancel").onclick = () => {
    state.view = "narration";
    restoreBar();
    renderEmptyOrHint();
  };
}

// 从换肤面板回到章节时，把标题栏和播放条恢复
function restoreBar() { renderBar(state.meta); }

function renderThemePreview() {
  const box = $("#theme-preview");
  box.innerHTML = `
    <div class="pv" data-theme="${state.picked}" style="display:grid;grid-template-columns:190px 1fr;height:330px">
      <div class="side" style="background:var(--bg2);border-right:1px solid var(--line);padding:12px 10px;color:var(--body)">
        <div class="brand" style="display:flex;gap:7px;align-items:center;padding:2px 6px 12px;color:var(--fg);font-family:var(--font-head);letter-spacing:.18em;font-size:12px">
          <img src="/icon.svg" style="width:16px;height:16px;border-radius:5px" alt="">听书</div>
        <div style="color:var(--dim);font-size:11px;padding:8px 6px 4px">Mark Minervini</div>
        <div style="padding:6px 8px;border-radius:6px;color:var(--body);font-size:12px">1. 冠军不是天生的</div>
        <div style="padding:6px 8px;border-radius:6px;background:var(--hl);color:var(--fg);font-size:12px">2. 先搞清楚这几件事</div>
        <div style="padding:6px 8px;border-radius:6px;color:var(--body);font-size:12px">3. 精确买点</div>
      </div>
      <div class="main" style="display:flex;flex-direction:column;min-width:0;background:var(--bg)">
        <div style="padding:11px 16px;border-bottom:1px solid var(--line);display:flex;align-items:center">
          <h2 style="margin:0;font-size:13px;font-family:var(--font-head);position:relative;padding-bottom:3px">
            2. 先搞清楚这几件事
            <span style="position:absolute;left:0;bottom:0;width:20px;height:2px;background:var(--accent);border-radius:2px"></span>
          </h2>
          <span style="margin-left:auto;font-size:11px;color:var(--dim)">29:29</span>
        </div>
        <div style="padding:13px 16px;flex:1;overflow:hidden">
          <p style="margin:0 0 9px;color:var(--body);font-size:12.5px;line-height:1.85">选股票这件事，先问自己一句：我手上这个东西，到底是哪一种股票。</p>
          <p style="margin:0 0 9px;background:var(--hl);color:var(--fg);border-radius:4px;box-shadow:0 0 0 6px var(--hl);font-size:12.5px;line-height:1.85">这个问题听起来很虚，其实特别实在——你得先知道这家公司做什么生意。</p>
          <p style="margin:0;color:var(--body);font-size:12.5px;line-height:1.85">分类不是为了给你贴标签玩，是为了给你一个坐标。</p>
        </div>
        <div style="border-top:1px solid var(--line);background:var(--sub);color:var(--fg);padding:8px 14px">
          <div style="font-size:11.5px;color:var(--fg);opacity:.9;white-space:nowrap;overflow:hidden;text-overflow:ellipsis;padding-bottom:6px">这个问题听起来很虚，其实特别实在——你得先知道这家公司做什么生意。</div>
          <div style="display:flex;align-items:center;gap:8px">
            <button style="background:var(--btn);color:var(--fg);border:1px solid var(--line);border-radius:6px;padding:4px 8px;font-size:11px">−15s</button>
            <button style="background:var(--btn);color:var(--fg);border:1px solid var(--line);border-radius:6px;padding:4px 8px;font-size:11px">▶</button>
            <div style="flex:1;height:3px;border-radius:3px;background:var(--line);position:relative">
              <i style="position:absolute;left:0;top:0;bottom:0;width:38%;background:var(--accent);border-radius:3px;display:block"></i>
            </div>
            <span style="font-size:11px;color:var(--dim)">06:12 / 29:29</span>
          </div>
        </div>
      </div>
    </div>`;
}

function renderEmptyOrHint() {
  if (state.book && state.num) { render(); return; }
  fetch("/api/library", { cache: "no-store" })
    .then((r) => r.json())
    .then((lib) => { state.num = 0; renderEmpty(lib); })
    .catch(() => { $("#reader").innerHTML = `<p class="hint">选一章开始</p>`; });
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

    // 行首的"从这句开始播"按钮：桌面悬停出现，手机点句子本身也能跳
    const btn = document.createElement("button");
    btn.className = "cue-play";
    btn.type = "button";
    // 用几何三角形而不是 ▶ 字形：字体里这个字符左右留白不对称，放在圆里总偏
    btn.innerHTML = '<svg width="7" height="8" viewBox="0 0 7 8" aria-hidden="true"><path d="M0.6 0.4 6.6 4 0.6 7.6Z" fill="currentColor"/></svg>';
    btn.title = `从 ${fmt(c.s)} 开始播`;
    btn.setAttribute("aria-label", `从 ${fmt(c.s)} 开始播`);
    btn.addEventListener("click", (e) => { e.stopPropagation(); playFrom(i); });

    p.appendChild(btn);
    p.appendChild(document.createTextNode(c.t));
    if (window.matchMedia("(hover: none)").matches) {
      p.addEventListener("click", () => playFrom(i)); // 手机上点句子即跳转
    }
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

// 从某一句开始播：拖动条找不到的位置，在正文里点一下就到
function playFrom(index) {
  const cue = state.cues[index];
  if (!cue) return;
  if (!audio.src) return;
  audio.currentTime = cue.s;
  const p = audio.play();
  if (p) p.catch(() => {});
  state.follow = true;
  highlight(state.view === "source" ? "para" : "cue", index);
  $("#subtitle").textContent = cue.t;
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

$("#play").onclick = () => {
  if (!audio.src) return;
  ensureAudioGraph();
  if (audioCtx && audioCtx.state === "suspended") audioCtx.resume();
  audio.paused ? audio.play() : audio.pause();
};
$("#seek").oninput = (e) => { if (audio.duration) audio.currentTime = (e.target.value / 1000) * audio.duration; };
$("#refresh").onclick = loadLibrary;

// 换肤在应用内完成：右侧内容区切成"选主题"，左侧书库不动
$("#theme-btn").onclick = () => {
  state.view = "theme";
  state.picked = savedTheme();
  $("#player").hidden = true;
  $("#view").hidden = true;
  $("#chapter-title").textContent = "换肤";
  $("#chapter-meta").textContent = "选一套，点「应用」生效";
  renderThemePanel();
};

$("#import-btn").onclick = () => { $("#import").hidden = false; loadEngines(); };
$("#imp-cancel").onclick = () => { $("#import").hidden = true; };
$("#import").onsubmit = async (e) => {
  e.preventDefault();
  const fd = new FormData();
  const file = $("#imp-file").files[0];
  if (!file) { $("#imp-msg").textContent = "先选一个 PDF"; return; }
  fd.append("file", file);
  const iv = pickedVoice($("#imp-voice"));
  fd.append("engine", iv.engine);
  fd.append("voice", iv.voice);
  fd.append("rate", $("#imp-rate").value);
  fd.append("author", $("#imp-author").value);
  fd.append("title", $("#imp-title").value);
  $("#imp-msg").textContent = "上传中…";
  const res = await fetch("/api/books", { method: "POST", body: fd });
  const body = await res.json();
  if (!res.ok) { $("#imp-msg").textContent = body.error || "导入失败"; return; }
  $("#imp-msg").textContent = `已导入《${body.title}》，识别 ${body.chapters} 章，正在排队生成…`;
  $("#import").hidden = true;
  await loadLibrary();
  if ($("#imp-run").checked) await runBook(body.book, null);
};
// 目录抽屉：手机上是一个开关，两种状态下都能点
$("#open-list").onclick = () => {
  document.body.classList.toggle("reading");
  syncDrawer();
};
function syncDrawer() {
  const open = !document.body.classList.contains("reading");
  $("#open-list").textContent = open ? "✕ 收起" : "☰ 目录";
}
$("#reload").onclick = () => window.location.reload();
$("#close-list").onclick = () => { document.body.classList.add("reading"); syncDrawer(); };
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
// 进度条与时间由 tick() 每帧更新，这里不需要再写一遍
setInterval(savePosition, 5000);
window.addEventListener("beforeunload", savePosition);

applyVolume();
loadLibrary().then(() => {
  pollJobs();
  // 刷新页面后回到刚才那一章：位置仍然从 localStorage 恢复，只是不自动出声
  let last = null;
  try { last = JSON.parse(localStorage.getItem("last") || "null"); } catch (e) {}
  if (last && last.book && last.num) {
    openChapter(last.book, last.num, null, { autoplay: false });
  }
});
requestAnimationFrame(tick);

// 音色列表（引擎 + 音色摊平）：option 的 value 是 "engine|voice"
let engineData = null;
async function fetchEngines() {
  if (engineData) return engineData;
  try {
    engineData = await (await fetch("/api/engines")).json();
  } catch (e) {
    engineData = { engines: [], voices: [], default: {} };
  }
  return engineData;
}
function voiceList(d) {
  if (d.voices && d.voices.length) return d.voices;
  const out = [];
  for (const e of d.engines || []) {
    for (const v of e.voices || []) {
      const id = typeof v === "string" ? v : v.id;
      const label = typeof v === "string" ? v : (v.label || v.id);
      out.push({ engine: e.id, voice: id, label });
    }
  }
  return out;
}
function fillVoiceSelect(sel, d, wantEngine, wantVoice) {
  sel.innerHTML = "";
  for (const v of voiceList(d)) {
    const o = document.createElement("option");
    o.value = v.engine + "|" + v.voice;
    o.dataset.engine = v.engine;
    o.dataset.voice = v.voice;
    o.textContent = v.label || v.voice;
    sel.appendChild(o);
  }
  const pick = (engine, voice) => {
    const key = engine + "|" + (voice || "");
    if ([...sel.options].some((o) => o.value === key)) { sel.value = key; return true; }
    return false;
  };
  if (wantEngine) pick(wantEngine, wantVoice);
  else if (d.default && d.default.engine) pick(d.default.engine, d.default.voice);
}
function pickedVoice(sel) {
  const o = sel.selectedOptions[0];
  if (!o) return { engine: "", voice: "" };
  return { engine: o.dataset.engine || "", voice: o.dataset.voice || "" };
}
async function loadEngines() {
  const d = await fetchEngines();
  fillVoiceSelect($("#imp-voice"), d);
  if (d.default && d.default.rate) $("#imp-rate").value = d.default.rate;
}

// 「用别的配音重生这一章」
let regenCtx = null;
async function openRegen(book, num, btn) {
  const d = await fetchEngines();
  regenCtx = { book, num, btn };
  // 预选这一章当前生效的配音：章节覆盖 > 书的默认 > 全局默认
  let want = { engine: "", voice: "" };
  const b = findBook(book);
  if (b && b.tts) {
    want.engine = b.tts.engine || "";
    want.voice = b.tts.voice || "";
    if (b.tts.rate) $("#regen-rate").value = b.tts.rate;
  }
  const ch = b && (b.chapters || []).find((c) => c.num === num);
  if (ch) {
    if (ch.engine) want.engine = ch.engine;
    if (ch.voice) want.voice = ch.voice;
    if (ch.rate) $("#regen-rate").value = ch.rate;
  }
  fillVoiceSelect($("#regen-voice"), d, want.engine, want.voice);
  $("#regen-title").textContent = `第 ${num} 章 · 选择音色重新生成`;
  $("#regen-modal").hidden = false;
}
function findBook(id) {
  if (!lastLib) return null;
  for (const a of lastLib.authors || []) {
    for (const b of a.books || []) if (b.id === id) return b;
  }
  return null;
}
$("#regen-cancel").onclick = () => { $("#regen-modal").hidden = true; };
$("#regen-go").onclick = async () => {
  if (!regenCtx) return;
  const { book, num, btn } = regenCtx;
  const v = pickedVoice($("#regen-voice"));
  $("#regen-modal").hidden = true;
  btn.innerHTML = `${num}. 排队中…`;
  btn.classList.add("pending");
  const res = await fetch("/api/regen", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({
      book, n: num, engine: v.engine, voice: v.voice, rate: $("#regen-rate").value,
    }),
  });
  const job = await res.json();
  if (!res.ok) { alert(job.error || "重生失败"); return; }
  await watchJob(job.id, btn, num);
};

// 全书排队生成：把没生成的章节一次性交给服务端队列（已生成的会命中缓存被跳过）
async function runBook(book, bd) {
  await fetch("/api/buildall", {
    method: "POST", headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ book }),
  });
  pollJobsSoon();
}

const PHASE_LABEL = {
  extracting: "抽取", describing: "读图表", narrating: "写朗读稿", aligning: "对齐",
  synthesizing: "配音", packaging: "打包", queued: "排队中", running: "启动中", skipped: "跳过",
};
// 章节按钮上的短状态：阶段名 + 进度
function jobShort(st) {
  const l = PHASE_LABEL[st.phase] || st.phase;
  if (st.phase === "synthesizing" && st.subtotal > 0) return `${l} ${st.sub}/${st.subtotal}`;
  if (st.frac > 0) return `${l} ${Math.round(st.frac * 100)}%`;
  return l;
}
function progressText(j) {
  const l = PHASE_LABEL[j.phase] || j.phase;
  let where = "";
  if (j.chapter > 0) where = `第 ${j.chapter} 章 · `;
  else if (j.total > 0) where = `第 ${j.cur}/${j.total} 章 · `;
  let sub = "";
  if (j.phase === "synthesizing" && j.subtotal > 0) sub = ` ${j.sub}/${j.subtotal} 块`;
  const eta = j.eta ? ` · 还剩 ${j.eta}` : "";
  return `${where}${l}${sub}${eta}`;
}

let activeJobIds = new Set();
let jobTimer = null;
function pollJobsSoon() {
  if (jobTimer) return;
  jobTimer = setTimeout(() => { jobTimer = null; pollJobs(); }, 600);
}
async function pollJobs() {
  try {
    const d = await (await fetch("/api/jobs")).json();
    const jobs = d.jobs || [];
    const ids = new Set(jobs.map((j) => j.id));
    // 有任务刚结束 → 刷新书库（时长、ready 状态）
    let finished = false;
    for (const id of activeJobIds) if (!ids.has(id)) finished = true;
    activeJobIds = ids;

    document.querySelectorAll("#tree .progress").forEach((el) => {
      const mine = jobs.filter((x) => x.book === el.dataset.book);
      if (!mine.length) { el.hidden = true; return; }
      // 正在跑的那个优先显示（排队中的可能不止一个，顺序随机会导致进度跳变）
      const j = mine.find((x) => x.phase !== "queued") || mine[0];
      el.hidden = false;
      el.querySelector(".bar i").style.width = Math.min(100, (j.frac || 0) * 100).toFixed(1) + "%";
      const more = mine.length > 1 ? `（另有 ${mine.length - 1} 个排队）` : "";
      el.querySelector(".txt").textContent = progressText(j) + more;
    });
    if (finished) await loadLibrary();
    if (jobs.length > 0) pollJobsSoon(); else if (finished) activeJobIds = new Set();
  } catch (e) { /* 网络抖动，下一轮再试 */ }
}
