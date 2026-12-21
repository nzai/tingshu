// 独立书库维护页：列书/章与状态，提供删除整本、删除单章、下架、恢复上架。
// 这里只做维护，不包含任何生成、导入或任务接口。
const $ = (s) => document.querySelector(s);
const msgEl = $("#msg");
const booksEl = $("#books");

const STATE_LABEL = { ready: "已上架", uploading: "上传中", off_shelf: "已下架" };

const fmt = (sec) => {
  sec = Math.max(0, Math.floor(sec || 0));
  const h = Math.floor(sec / 3600), m = Math.floor((sec % 3600) / 60), s = sec % 60;
  const mm = String(m).padStart(2, "0"), ss = String(s).padStart(2, "0");
  return h ? `${h}:${mm}:${ss}` : `${mm}:${ss}`;
};

function showMsg(text, isErr) {
  msgEl.textContent = text || "";
  msgEl.classList.toggle("lib-err", !!isErr);
  msgEl.hidden = !text;
}

// 服务端错误体是 {"error":"<code>","detail":[...]}；chapter_uploading 给中文提示。
async function readError(res) {
  let code = "", detail = "";
  try {
    const data = await res.json();
    if (data && data.error) code = String(data.error);
    if (data && Array.isArray(data.detail)) detail = data.detail.join("；");
  } catch (e) {}
  if (code === "chapter_uploading") return "上传中的章节不能下架/删除";
  if (code === "not_found") return "书或章节不存在，可能已被删除，请刷新";
  if (code === "unauthorized") return "登录已失效，请重新用带 token 的地址打开";
  if (code === "invalid_state") return "章节状态已变化，请刷新后重试";
  const parts = [];
  if (code) parts.push(code);
  if (detail) parts.push(detail);
  return parts.length ? parts.join("：") : "请求失败（HTTP " + res.status + "）";
}

// 书/章的 URL 路径段来自 id（目录名），显示名可能被 book.json 覆盖，二者不能混用。
function bookSegments(book) {
  const id = String(book.id || "");
  const i = id.indexOf("/");
  if (i > 0) return [id.slice(0, i), id.slice(i + 1)];
  return [book.author || "", book.title || ""];
}

function bookPath(book) {
  const [author, title] = bookSegments(book);
  return "/api/library/admin/books/" + encodeURIComponent(author) + "/" + encodeURIComponent(title);
}

function chapterPath(book, num) {
  return bookPath(book) + "/chapters/" + encodeURIComponent(String(num));
}

async function requestJson(url, options) {
  const res = await fetch(url, Object.assign({ cache: "no-store" }, options || {}));
  if (!res.ok) throw new Error(await readError(res));
  return res;
}

function makeButton(label, cls, handler) {
  const btn = document.createElement("button");
  btn.type = "button";
  btn.className = cls;
  btn.textContent = label;
  btn.addEventListener("click", async () => {
    btn.disabled = true;
    try {
      await handler();
    } catch (e) {
      showMsg(e && e.message ? e.message : String(e), true);
    } finally {
      btn.disabled = false;
    }
  });
  return btn;
}

// 执行一个操作：成功提示后重新拉取列表，失败把错误放进 #msg。
async function act(url, options, okText) {
  showMsg("", false);
  await requestJson(url, options);
  if (okText) showMsg(okText, false);
  await load();
}

function renderChapter(book, ch) {
  const row = document.createElement("div");
  row.className = "lib-ch";

  const num = document.createElement("span");
  num.className = "lib-ch-num";
  num.textContent = "第 " + ch.num + " 章";
  row.appendChild(num);

  const title = document.createElement("span");
  title.className = "lib-ch-title";
  title.textContent = ch.title || "";
  row.appendChild(title);

  const state = document.createElement("span");
  state.className = "lib-state";
  state.dataset.state = ch.state || "";
  state.textContent = STATE_LABEL[ch.state] || ch.state || "";
  row.appendChild(state);

  const dur = document.createElement("span");
  dur.className = "lib-dur";
  dur.textContent = fmt(ch.seconds);
  row.appendChild(dur);

  const actions = document.createElement("div");
  actions.className = "lib-ch-actions";

  if (ch.state === "ready") {
    actions.appendChild(makeButton("下架", "lib-btn", async () => {
      if (!confirm("下架后播放页不再展示，文件保留，可在本页恢复上架")) return;
      await act(chapterPath(book, ch.num) + "/off-shelf", { method: "POST" }, "已下架第 " + ch.num + " 章");
    }));
    actions.appendChild(makeButton("删除本章", "lib-btn lib-danger", async () => {
      if (!confirm("删除第 " + ch.num + " 章文件，无法恢复")) return;
      await act(chapterPath(book, ch.num), { method: "DELETE" }, "已删除第 " + ch.num + " 章");
    }));
  } else if (ch.state === "off_shelf") {
    actions.appendChild(makeButton("恢复上架", "lib-btn", async () => {
      await act(chapterPath(book, ch.num) + "/restore", { method: "POST" }, "已恢复上架第 " + ch.num + " 章");
    }));
    actions.appendChild(makeButton("删除本章", "lib-btn lib-danger", async () => {
      if (!confirm("删除第 " + ch.num + " 章文件，无法恢复")) return;
      await act(chapterPath(book, ch.num), { method: "DELETE" }, "已删除第 " + ch.num + " 章");
    }));
  } else if (ch.state === "uploading") {
    const btn = document.createElement("button");
    btn.type = "button";
    btn.className = "lib-btn";
    btn.textContent = "上传中";
    btn.disabled = true;
    btn.setAttribute("aria-disabled", "true");
    btn.title = "上传中的章节不能下架或删除";
    actions.appendChild(btn);
  }

  row.appendChild(actions);
  return row;
}

function renderBook(book) {
  const card = document.createElement("section");
  card.className = "lib-book";

  const head = document.createElement("div");
  head.className = "lib-book-head";

  const h2 = document.createElement("h2");
  h2.textContent = book.title || "（无书名）";
  head.appendChild(h2);

  const author = document.createElement("span");
  author.className = "lib-author";
  author.textContent = book.author || "";
  head.appendChild(author);

  const total = document.createElement("span");
  total.className = "lib-total";
  total.textContent = "总时长 " + fmt(book.total_seconds);
  head.appendChild(total);

  head.appendChild(makeButton("删除整本", "lib-btn lib-danger lib-book-del", async () => {
    if (!confirm("删除《" + (book.title || "") + "》？会先中止未完成上传并删除全部文件，无法恢复。")) return;
    await act(bookPath(book), { method: "DELETE" }, "已删除整本");
  }));
  card.appendChild(head);

  const chapters = Array.isArray(book.chapters) ? book.chapters : [];
  if (!chapters.length) {
    const hint = document.createElement("p");
    hint.className = "hint";
    hint.textContent = "这本书没有章节";
    card.appendChild(hint);
  } else {
    for (const ch of chapters) card.appendChild(renderChapter(book, ch));
  }
  return card;
}

function render(books) {
  booksEl.textContent = "";
  if (!books.length) {
    const hint = document.createElement("p");
    hint.className = "hint";
    hint.textContent = "书库是空的";
    booksEl.appendChild(hint);
    return;
  }
  for (const book of books) booksEl.appendChild(renderBook(book));
}

async function load() {
  try {
    const res = await requestJson("/api/library/admin/books");
    const data = await res.json();
    render(data && Array.isArray(data.books) ? data.books : []);
  } catch (e) {
    const text = e && e.message ? e.message : String(e);
    booksEl.textContent = "";
    const hint = document.createElement("p");
    hint.className = "hint";
    hint.textContent = "加载失败：" + text;
    booksEl.appendChild(hint);
    showMsg("加载失败：" + text, true);
  }
}

load();
