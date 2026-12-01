# tingshu 设计文档

日期：2026-11-23
状态：已批准（2026-11-23）

## 这是什么

把 PDF 书变成"说书人"音频的私人听书网站：上传一本 PDF，LLM 逐章重写成中文口播稿，TTS 合成音频，网页上边听边看原文，文字跟着声音走。

它解决的具体问题：眼睛累了但脑子还清醒时，没法继续读书。现有有声书是逐字朗读，听不懂的地方没有解释；而"说书"是把一章的论证、例子、数字重新讲一遍，适合躺着听。

## 目标

1. 上传 PDF（可解析的原版 PDF），后台自动生成完整内容包：分章、图注、口播稿、音频、句级时间轴、原文段落、抽取的图。
2. 侧栏三级树（作者 → 书 → 章），点章即播。
3. 右侧：原文段落 + 插图为主视图，随音频滚动并高亮当前段落；播放器下方一条字幕带，显示正在说的那句解说（句级高亮，整句点亮）。**讲解会提到图**——讲到图所在的位置时，解说里会有一句告诉你这张图在说什么。
4. 播放器可拖拽 seek，拖到 12:31 就从 12:31 播，文字同步跳转。
5. 认证照 DSH 的做法：首次访问带 `?token=`，校验通过后写入签名 cookie，之后靠 cookie。
6. 前后端一个静态可执行文件：`go build` 出单个二进制，前端资源 `embed` 进去。

## 非目标（这一版不做）

- 多用户、分享链接、评论、笔记、书签、全文搜索。
- 逐字级高亮（中文拿不到字级时间戳，见"约束"）。
- 扫描版 PDF 的 OCR。
- 原生 App。
- 网页上改稿、单章重生成（第一版只在命令行重跑，但支持按章、按步骤重跑）。
- 网页上配置新引擎（加引擎 = 改 `config.yaml` 加一段，重启生效；上传时只是选用已注册的引擎）。

## 反目标（做出来也算失败）

- 为了"通用"把 PDF 解析做成纯 Go、结果和 `pdftotext` 差一截——宁可依赖 poppler。
- 上传后卡在一个看不到进度的长任务里，用户不知道卡在哪一步。
- 时间轴漂移：拖到某处文字和声音差十几句。
- 部署需要我（作者）在没有 sudo 的前提下动系统配置。

## 约束

- **中文只有句级时间戳。** edge-tts 对中文只返回 `SentenceBoundary`，没有 `WordBoundary`。所以高亮粒度是句，不是字。这条决定了字幕带的实现。
- **部署机没有 sudo**（沙箱禁提权）：nginx 配置与证书要用户亲手执行，我只产出可直接粘贴的片段。
- **生成很慢**：350 页的书要 13 次 LLM 调用 + 约 4 小时音频的合成（实测约 40 分钟）。必须后台任务化，不能同步等。
- **依赖**：`pdftotext`/`pdfimages`（poppler）、`ffmpeg`/`ffprobe`、`edge-tts`（python）。二进制用 `exec` 调他们；不要求用户机器上有 Go 以外的构建工具。
- **单账号限流**：edge-tts 并发超过 2 会开始返回空音频（实测），任务队列必须串行、合成并发固定 2。
- **磁盘**：约 75MB/本（4 小时 48kbps 单声道）。

## 方案候选与取舍

### 1. 前端形态

| 方案 | 取舍 |
| --- | --- |
| 纯静态 HTML/CSS/JS，无打包，`embed` 进二进制 | 没有 node 构建链，改一行不用重装依赖；适合 3 个页面量的 SPA。**选这个** |
| Preact/React + Vite 打包 | 组件化更好写，但给一个私人项目引入整套构建链和后端两套依赖，收益不够 |
| 服务端模板渲染 | 拖拽 seek 和随声滚动本来就是客户端逻辑，模板反而更绕 |

### 2. 音频与 TTS

TTS 不是一个被写死的步骤，而是一个**可拔插的部件**（详见下面"TTS 部件"一节）。Edge 只是第一个实现。

| 方案 | 取舍 |
| --- | --- |
| 引擎走统一的**子进程协议**，Edge 是其中一个实现 | 加新引擎 = 丢一个可执行文件 + 一段配置，不用改 Go；任何语言都能写。**选这个** |
| Go 直接 `import` 各家 SDK | 每加一家都要改代码、重新编译，和"可替换"背道而驰 |
| Go plugin / Wasm | 跨版本脆弱，收益不抵成本 |

Edge 实现仍走 python（`tools/edge_bridge.py`，用 `edge_tts.Communicate.stream()` 拿逐句 `SentenceBoundary`）——它是协议的第一个实现，也顺带证明协议够用。

### 3. 存储

| 方案 | 取舍 |
| --- | --- |
| 文件系统：`<作者>/<书名>/` 直接对应侧栏三层，启动扫盘 | 可 `rsync`、可 `git`、出问题能手工看、没有迁移成本。**选这个** |
| SQLite | 查询方便，但内容本来就是"一本书一堆文件"，DB 只会多一层不可见的中间态 |

### 4. 同步数据

| 方案 | 取舍 |
| --- | --- |
| 构建期预生成 `cues.json`（句 → 起止时间），前端只做二分查找 | 播放时零计算、零网络请求，拖动立即对齐。**选这个** |
| 播放时实时对齐 | 需要模型或强制对齐，播放端扛不住 |

## TTS 部件（可替换）

### 契约

一个引擎就是两件事：报出自己有哪些音色，和把一段文字合成成音频。用**子进程协议**表达（`internal/tts/exec`）：

```sh
# 1) 报音色：stdout 输出 JSON
my-tts --list-voices
{"engine":"my-tts","boundaries":true,"rates":true,
 "voices":[{"id":"v1","label":"张老师·男声","lang":"zh-CN"}]}

# 2) 合成：读请求，写音频与边界
my-tts --synth req.json out.mp3
# req.json: {"text":"...","voice":"v1","rate":"+8%","pitch":"+0Hz"}
# 同一目录写 out.events.json:
# [{"offset_ms":0,"duration_ms":2531,"text":"第5章，只做第二阶段。"}, ...]
```

退出码非 0 即失败；stdout 只放 JSON，音频一律写文件（不往 stdout 混二进制）。
另有一个 `http` 适配器：POST `/voices`、POST `/synthesize`（返回 base64 音频 + 同样的 events 数组），给那些只提供 HTTP 的服务用。

### 能力声明与降级

引擎在 `--list-voices` 里自报 `boundaries`：能不能给出逐句时间。

- `boundaries: true` → 字幕带用引擎给的时间，`cue_source: "boundary"`。
- `boundaries: false` → 按字数把每块时长按比例切给各句，`cue_source: "estimated"`。字幕带仍然能用，但可能整句偏移半秒到一秒；章节标 `sync` 降一档，界面上在字幕带旁显示"时间轴为估算"。

这个字段是**选引擎时唯一会看的能力**。挑一个没有边界的引擎，等于放弃精确歌词，界面上会明说。

### 配置与选择

```yaml
tts:
  default_engine: edge
  engines:
    - id: edge                     # 内置，指向仓库自带的 python 桥
      type: exec
      command: [python, tools/edge_bridge.py]
      args: [--config-voice, "-4%"]
    - id: my-cloud                 # 第三方：任何可执行文件
      type: exec
      command: [/opt/my-tts/bin/my-tts]
    - id: some-http                # 第三方：HTTP 服务
      type: http
      base_url: http://127.0.0.1:5055
```

`GET /api/tts/engines` 返回全部引擎及其音色（带缓存，5 分钟过期）。上传表单里级联两个下拉：引擎 → 音色；默认取 `default_engine`。

**选择结果落进书里**（`book.json` 的 `tts: {engine, voice, rate, pitch}`），之后这本书的重跑默认沿用，除非显式覆盖。所以同一个书架里可以混着不同引擎合成的书。

### 发音覆盖表（顺带解决多音字）

`data/library/<id>/pronounce.json`：`{"重启":"chong qi","行号":"hang hao"}` 这类词级替换，只在送进 TTS 之前生效。

- 替换按句内进行，不跨句、不改标点，所以句子数不变，边界仍然对得上；
- 字幕和原文显示**原文**，只是念的时候用替换后的文本；
- 构建日志里列出实际生效的条目，便于核对。

这不是万灵药（Edge 的多音字错误多半在词边界判断上），但它给了你一个不用换引擎就能补救的开关。

## 决定下来的做法

### 目录与内容包

```
data/library/<作者>/<书名>/
  book.json                 显示名、章节列表、总时长、生成时间、tts:{engine,voice,rate}
  source.pdf                上传的原始 PDF（重抽文、重抽图都要它）
  chapters/05/
    meta.json               章号、中文标题、原书页码范围、时长、sync 状态、cue_source
    script.txt              口播稿（TITLE 行 + 正文），可读可改
    cues.json               [{"s":12.31,"e":18.02,"t":"这一章讲风险。"}, ...]
    source.json             [{"page":284,"text":"...","figs":[{"file":"fig-01.png","caption":"..."}]}, ...]
    align.json              cues 下标区间 → source 段落下标
    audio.mp3               24kHz 单声道 48kbps
    fig-01.png              从该章页码抽出的插图
    figcache.json           图片内容哈希 → 图注（跨书本复用，重跑不重付）
```

`<作者>/<书名>` 就是侧栏的前两层，第三层是书里的 `chapters/NN/`。**目录结构 = 树，没有数据库。**

**导入时清洗一次，之后全系统只有一套名字。** 目录名、侧栏显示名、`book.json`、URL 用的是同一个字符串——不存在"原名"和"存名"两套，也就没有对不上的可能。

清洗规则（`internal/naming`，纯函数，可单测）：

| 情况 | 处理 |
| --- | --- |
| `/ \ : * ? " < > \|` | 换成对应全角字符（`／ ＼ ： ＊ ？ ＂ ＜ ＞ ｜`），肉眼几乎看不出差别，文件系统接受 |
| 控制字符、换行 | 删掉 |
| 首尾空格与句点 | 去掉（Windows 接受不了结尾的 `.`） |
| 名字为 `.` / `..` / 保留名（`CON` `PRN` `AUX` `NUL` `COM1`…） | 前面加 `_` |
| 长度 > 80 字节 | 按 UTF-8 边界截断，加 `…` |
| NFC 归一化 | 统一做，避免"看起来一样"的两个目录 |
| 清洗后为空 | 退回 `未命名-<时间戳>` |

导入界面在按下"开始"之前就显示**最终会叫什么**（`将保存为：Mark Minervini / Think and Trade Like a Champion`），改作者/书名实时重算。所以你在导入那一刻就已经看到并且认可了这个名字。

重名（同作者下同名书）→ 409，页面给"覆盖"和"加序号保存"两个选择，不静默改名。

URL 里的 `book-id` = 相对 `library/` 的路径，按需转义；不额外造 slug。

### 目录即数据库（启动时扫描）

- 服务启动时递归扫 `data/library/` 两层，认 `<作者>/<书名>/book.json` 为一个条目；第三层 `chapters/*/meta.json` 读章。**目标：100 本书的目录扫描在 200ms 内**（只读 JSON，不读音频）。
- 上传完成、重跑完成、`POST /api/library/rescan`、`fsnotify` 检测到目录变化时重扫；重扫是幂等的，直接替换内存里的树。
- **一本坏书不拖垮整棵树**：`book.json` 缺字段或解析失败时，该书标 `broken` 并在侧栏用灰字显示"数据损坏"，其余照常。
- 没有全局状态文件：书的存在与否 = 目录是否存在。删书 = 删目录。改作者名、书名 = 改目录名（`book.json` 同时改），下次扫描就生效。
- 播放进度不进服务端：`localStorage` 按 `book-id + 章节` 存 `currentTime`，换设备不同步——这是有意为之，服务端不持有任何用户状态。

### 作者与书名从哪来

- 上传时先读 PDF 元数据（`Title` / `Author`，`pdfinfo` 可取），预填进表单；
- **表单必填这两项**，用户可改。它们同时决定目录名和 URL 里的 `book-id`；
- 同名 `book-id` 已存在时，上传被拒绝并返回已存在的那本；页面给出"覆盖"按钮，覆盖走同一套 202 + 任务流程，旧目录先移到 `data/library/.trash/<id>-<ts>/`。

### 懒生成：导入只登记，点开哪章才生成哪章

导入一本书不再一口气跑完整本（实测整本 7 小时）。`add` 只做三件事：存 PDF、读元数据、认章节登记；音频在你点开某一章时才生成，生成完就缓存。

- 第一次点某一章：等该章的合成时间（一章 3–15 分钟）。
- 之后再点：直接播缓存，和预生成没区别。
- 全书可以只生成你正在听的那几章，磁盘和等待都按需付费。
- 代价：导入后整本书的"总时长"是边听边补的，侧栏只能对已生成的章显示时长。

### 构建流水线（`internal/pipeline`，七步，每步产物落盘可续跑）

1. **extract** — `pdftotext -layout` 逐页抽文；中文拼行、去页眉页脚与页码；`pdfimages -list` 找出每页的图，`pdfimages -png` 抽出，过滤掉宽度 < 300px 或面积占比过小的（线条、logo）。
2. **plan** — 定章节边界：先读 PDF 目录页（`pdftotext` 找 "Contents"/"目录"+ "CHAPTER n" 模式）；目录缺失或噪声大时，退化为"每页首行喂给 LLM 判定是否章首"。输出 `[{num, title, start, end}]`。**允许用户在上传时手动指定页码范围覆盖识别结果。**
3. **describe** — 每张图一次视觉调用（`llm.vision_model`，默认同 `llm.model`），产出 1–3 句中文图注：这张图在说什么、该看哪里。图注按**图片内容哈希**缓存，同一张图跨书、跨章重跑都不重付。视觉调用失败（模型不认图、图糊）时图注留空，后续 narrate 就当作这张图不存在。
4. **narrate** — 每章一次 LLM 调用。输入 = 该章英文原文 + 按页插入的 `[图｜第212页] 图注：…`；要求：讲到那一处时用一句话把图讲给听众听（"看这张图……"），**但只能描述图注里已经有的东西**，图注为空则不提。输出 `TITLE: …` + 中文口播稿。`finish_reason == "length"` 视为截断，提高 `max_tokens` 重试。
5. **align** — 一次 LLM 调用：输入编号后的原文段落与口播句，输出 JSON `[{cue_start, cue_end, para}]`。
6. **tts** — 调书里选定的引擎：按 ~450 字切块（不切断句子），并发 2 合成；每块拿到引擎给的句子边界（或降级为按字数估算），块时长用 `ffprobe` 精确取；块解码为 24k WAV 后无损拼接，最后一次编码成 mp3（避免 mp3 帧长累积漂移）。合成前套用 `pronounce.json` 的发音替换。
7. **package** — 累加块起点得到绝对时间，写 `cues.json`；按 `align` 生成段落高亮区间；写 `book.json`。

**每步带输入哈希**，产物可复用。`tingshu rebuild --book X --chapter 5 --from align` 只让该章从指定步骤往下重跑；手改完 `script.txt` 后重跑默认从 `align` 开始（对齐 + 合成只花这一章的时间，不是整本 40 分钟）。

### 对齐全流程的验收线

字幕带的文字来自 TTS 的句子边界，**永远准**。会退化的只有"原文段落跟着滚"这一层。规则：

- 对齐后反查：被至少一句解说覆盖的原文段落占比 **≥ 70%**，且最大连续未覆盖跨度 **≤ 3 段**，记为 `sync: ok`。
- 不达线但模型返回了映射：记 `sync: partial`，段落高亮照用但降级为淡色，正文不自动滚动。
- 模型调用失败或输出不可解析：退化为按位置等比映射，记 `sync: proportional`，正文静态显示、不跟滚。
- 后两种都在章节标题旁挂一个灰点，章内提供"重新对齐"按钮 → 只跑 align（约 30 秒），不需要重新合成。
- 一本书里全部章节都不是 `ok` 不算成功，迁移验收按 `ok` 章节数报。

### 服务（`internal/server`）

- `GET /` → 静态 SPA（`embed`）。
- `GET /api/library` → 扫盘得到的树（作者 → 书 → 章，含时长、`sync` 状态、`broken` 标记）。
- `POST /api/library/rescan` → 强制重扫，返回新树。
- `GET /api/books/{id}/chapters/{n}` → meta + cues + source + align（一次拿全，避免滚动时再请求）。
- `GET /api/books/{id}/chapters/{n}/audio` → `http.ServeFile`，Range 由标准库处理。
- `GET /api/books/{id}/chapters/{n}/figs/{file}` → 图片。
- `GET /api/tts/engines` → 已注册引擎及其音色、能力（`boundaries`）、是否默认。
- `POST /api/books` → multipart 上传（≤300MB），表单字段：`file`、`author`、`title`（必填，预填自 PDF 元数据）、`tts_engine`、`tts_voice`、可选 `page_range` 覆盖章节识别；返回 `job_id`，202。同名书 409，带已存在那本的 id。
- `POST /api/books/{id}/overwrite` → 覆盖重传，返回新 `job_id`。
- `POST /api/books/{id}/chapters/{n}/realign` → 只重跑该章对齐，返回 `job_id`。
- `GET /api/jobs/{id}` → 状态与进度：`{phase, chapter, chapters_total, sub, sub_total, elapsed_s, eta_s, stalled, updated_at}`。刷新页面先打这个接口复原进度。
- `GET /api/jobs/{id}/events` → SSE：每次进度变化推一帧，另外每 15 秒推一个心跳帧（客户端靠它判断连接还活着）。
- 任务串行（单 worker），状态机 `queued → extracting → planning → describing(k/n) → narrating(k/n) → aligning → synthesizing(k/n) → packaging → done | failed(step, err)`。重启后扫描未完成任务续跑；未完成的书在侧栏带进度角标，只有已打包的章可以点开播放。

### 进度与存活（别让人以为程序死了）

一本书 60–70 分钟，中间必须有**看得见的动**。分三层，都不是实时流：

1. **章级进度**：`第 5 章 / 共 13 章`，这是标题行，变化最慢但一定要准。
2. **章内子步骤**：`写稿中` → `图注 3/8` → `合成 8/26 块`，粒度到块，平均每分钟会跳一次，正好是你想要的频率。
3. **存活心跳**：客户端本地每秒刷新"已用时 12:34"；服务端每 15 秒推一个 SSE 注释帧。**即使什么都没有推进，界面也在动**，这是让人放心的关键。

任务状态每推进一步就落盘到 `data/jobs/<id>.json`（含 `phase`、`chapter`、`sub`、`updated_at`）。所以刷新页面、手机切后台再回来、甚至进程重启，都能接着看到同一份进度，而不是从 0 开始。

**看门狗**：`updated_at` 超过 10 分钟没动，前端把状态标成 `stalled`，显示"可能卡住了"和一个"看日志"入口。宁可告警一次，也不要静默挂着。

**预计剩余时间**用已完成章节的移动平均算，前两章用实测值校准后显示；估不准就不显示数字，只显示"还剩约 5 章"。

### 认证

- 配置里 `auth.token`；留空则启动时随机生成并打印到日志。
- cookie 签名密钥持久化在 `data/.secret`（0600，首次启动生成）。**不能每次重启重生成**——否则 90 天的 cookie 会全部失效，手机每次都要重新带 token。
- `GET /?token=xxx`：常数时间比较，通过后 `Set-Cookie: ts=<exp>.<HMAC-SHA256(exp, secret)>`，`HttpOnly; Secure; SameSite=Lax; Max-Age=90d`，然后 302 到 `/`（把 token 从地址栏抹掉）。
- 中间件包住所有 `/api` 与音频路径；无效则 401，返回一个只有一句话的页面。
- 音频的 Range 请求同样过中间件，Range 头交给 `ServeFile`。

### 前端（`web/`，无构建）

- 单个 `index.html` + `app.js` + `style.css`，`embed`。
- 侧栏：`<details>` 做作者/书的百叶窗，章是叶子；当前章高亮。
- 主区：原文段落（`<p>`，带页码角标）+ 图（`<figure>`，点击放大）+ 图注（折叠一行，悬停/点击展开）。
- 字幕带：播放器下方固定一条，显示当前 cue 的整句；章内可上一句/下一句跳。
- `sync` 不是 `ok` 的章节：正文静态显示、不跟滚，章标题旁一个灰点，章内显示"未对齐·重新对齐"按钮。
- 同步：`requestAnimationFrame` 读 `audio.currentTime`，对 `cues` 二分；跨句/跨段时更新高亮与滚动位置。用户手动滚动后暂停自动跟随 3 秒。
- 播放器：原生 `<audio>` + 自定义进度条（可拖拽）+ 章内 ±15s + 语速保持 1.0。
- 上传面板：拖入 PDF → 预填作者/书名（可改）→ 引擎/音色两个下拉（引擎不具备 `boundaries` 时旁边显示"该引擎无法精确对齐字幕"）→ 开始。
- 进度面板：开始后页面顶部（或侧栏该书条目下）常驻一条进度条，三行字——`第 5 章 / 共 13 章`、`合成 8/26 块`、`已用时 12:34 · 预计还需 18 分钟`。切到别的页面也不影响，回来还在。

### 配置（`config.yaml`，启动时 `--config` 指定）

```yaml
addr: 127.0.0.1:3999
data_dir: ./data
auth:
  token: ""                 # 空 = 启动时随机生成并打印
  cookie_ttl: 2160h
llm:
  base_url: http://127.0.0.1:3425/v1
  api_key: ""
  model: opencode-go/deepseek-v4.1-flash
  vision_model: opencode-go/deepseek-v4.1-flash   # 图注用，留空则同 model
  max_tokens: 32000
  temperature: 0.7
  timeout: 10m
tts:
  default_engine: edge
  workers: 2                     # 全局并发上限，任务串行时也就这一个维度
  engines:
    - id: edge
      type: exec
      command: [/home/peter/projects/.audiobook/venv/bin/python, tools/edge_bridge.py]
    # 以后加别的声音，就在这里加一段，不需要改代码
limits:
  upload_mb: 300
poppler:
  pdftotext: pdftotext
  pdfimages: pdfimages
```

命令行：`tingshu serve --config config.yaml`、`tingshu add --config config.yaml book.pdf --author X --title Y`（不走网页也能加书）、`tingshu rebuild --config config.yaml --book <id> --chapter 5 --from align`。

### 部署

- `systemd --user` 单元 `tingshu.service`，`WorkingDirectory` 指向仓库，`ExecStart` 跑 `serve`。
- nginx：新增 `tingshu.smallbaby.vip` server 块，`proxy_pass http://127.0.0.1:3999`，`client_max_body_size 300m`，关闭 `proxy_buffering`（SSE 要实时），`proxy_read_timeout 3600s`。
- 证书：`certbot --nginx -d tingshu.smallbaby.vip`。这两步需要 sudo，由用户执行，我提供可直接粘贴的命令与配置。

### 迁移

现有《Trade Like a Stock Market Wizard》的音频与稿子是旧脚本产物，按新格式重建一次内容包，作为验收样本。重建比新建多花的时间主要在第七步之前的图注（159 张图）：整本预计 **60–70 分钟**。验收两条硬指标：13 章里 `sync: ok` 的章数，以及第 10 章（70 页走势图）的解说里是否真的在讲图。

## 留给实现者的判断

- 章节识别的启发式细节（TOC 正则、页眉编号映射）。
- 抽图过滤阈值（先用宽度 300px + 页面占比，跑一本真实书后调）。
- 字幕带在手机窄屏下折行几行、字号。
- SSE 与轮询二选一（SSE 优先，若 nginx 配置受限退化为 2 秒轮询）。
- 拼音 slug 生成（书名非 ASCII 时的兜底文件名）。
- 图注缓存放在书内还是全局（`data/figcache/`，跨书复用同一本书的不同 PDF 版本）。
- 上传表单里页码范围覆盖的输入形式（`16-330` 单段 vs 逐章 `1:16-25,2:26-41`）。

## 已知风险

| 风险 | 应对 |
| --- | --- |
| 任意 PDF 章节切分不准 | 目录优先 + LLM 兜底 + 手动页码范围 |
| 生成中途失败 | 每步落盘，按章续跑；任务状态可见 |
| LLM 输出被截断 | 检查 `finish_reason`，提高上限重试 |
| edge-tts 限流返回空音频 | 并发固定 2 + 指数退避重试 + 空文件校验 |
| 时间轴漂移 | WAV 无损拼接后统一编码；每块起点按精确时长累加 |
| 看图贵 / 图认错 | 按内容哈希缓存图注；只喂单张图而不是整页；图注为空就不提图 |
| 抽取把装饰线条当成图 | 宽度 < 300px 与面积占比双阈值；抽到的图在构建日志里列出文件名与页码，便于人工核对 |
| 手机端 75MB 音频加载慢 | 后续切片（HLS/分章文件），v1 先整章 mp3 + Range |
| 第三方引擎不给句边界 | 降级为按字数估算并显式标注；`boundaries` 是选引擎时可见的能力 |
| 新引擎协议实现跑偏 | 协议只有两条命令；自带 Edge 桥就是协议的参考实现，可当测试夹具 |
