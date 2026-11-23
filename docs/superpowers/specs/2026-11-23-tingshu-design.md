# tingshu 设计文档

日期：2026-11-23
状态：待批准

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

| 方案 | 取舍 |
| --- | --- |
| `exec` 调 `edge-tts` CLI 合成 | 已在生产验证过 13 章/4 小时；拿到 `SentenceBoundary` 要自己解析 SRT（CLI 的 `--write-subtitles` 只给行级，需改用 Python API 或解析 stderr 事件）。**选这个** |
| Go 自己实现 Edge 的 WebSocket 协议 | 能彻底摆脱 python，但要自己处理二进制帧、句边界事件、重连；这是第二版的事 |
| 换云 TTS（Azure/火山） | 声音选择更多，但有 key、有账单、有配额 |

v1 采用：**`exec` 一个内嵌的 python 小脚本**（`tools/tts.py`），它用 `edge_tts.Communicate.stream()` 逐句吐 `SentenceBoundary` 与音频块，Go 只读它的 JSON 行输出。这样时间戳是精确的，且不依赖 SRT 的合并逻辑。

### 3. 存储

| 方案 | 取舍 |
| --- | --- |
| 文件系统：每本书一个目录，JSON 元数据 | 可 `rsync`、可直接 `git`、出问题能手工看。**选这个** |
| SQLite | 查询方便，但内容本来就是"一本书一堆文件"，DB 只会多一层不可见的中间态 |

### 4. 同步数据

| 方案 | 取舍 |
| --- | --- |
| 构建期预生成 `cues.json`（句 → 起止时间），前端只做二分查找 | 播放时零计算、零网络请求，拖动立即对齐。**选这个** |
| 播放时实时对齐 | 需要模型或强制对齐，播放端扛不住 |

## 决定下来的做法

### 目录与内容包

```
data/library/<book-id>/
  book.json                 作者、书名、章节列表、总时长、生成时间
  source.pdf                上传的原始 PDF（重抽文、重抽图都要它）
  chapters/05/
    meta.json               章号、中文标题、原书页码范围、时长、sync 状态
    script.txt              口播稿（TITLE 行 + 正文），可读可改
    cues.json               [{"s":12.31,"e":18.02,"t":"这一章讲风险。"}, ...]
    source.json             [{"page":284,"text":"...","figs":[{"file":"fig-01.png","caption":"..."}]}, ...]
    align.json              cues 下标区间 → source 段落下标
    audio.mp3               24kHz 单声道 48kbps
    fig-01.png              从该章页码抽出的插图
    figcache.json           图片内容哈希 → 图注（跨书本复用，重跑不重付）
```

`book-id` = 作者与书名的 ASCII slug（`minervini-trade-like-a-stock-market-wizard`）。

### 作者与书名从哪来

- 上传时先读 PDF 元数据（`Title` / `Author`，`pdfinfo` 可取），预填进表单；
- **表单必填这两项**，用户可改。它们同时决定目录名和 URL 里的 `book-id`；
- 同名 `book-id` 已存在时，上传被拒绝并返回已存在的那本；页面给出"覆盖"按钮，覆盖走同一套 202 + 任务流程，旧目录先移到 `data/library/.trash/<id>-<ts>/`。

### 构建流水线（`internal/pipeline`，七步，每步产物落盘可续跑）

1. **extract** — `pdftotext -layout` 逐页抽文；中文拼行、去页眉页脚与页码；`pdfimages -list` 找出每页的图，`pdfimages -png` 抽出，过滤掉宽度 < 300px 或面积占比过小的（线条、logo）。
2. **plan** — 定章节边界：先读 PDF 目录页（`pdftotext` 找 "Contents"/"目录"+ "CHAPTER n" 模式）；目录缺失或噪声大时，退化为"每页首行喂给 LLM 判定是否章首"。输出 `[{num, title, start, end}]`。**允许用户在上传时手动指定页码范围覆盖识别结果。**
3. **describe** — 每张图一次视觉调用（`llm.vision_model`，默认同 `llm.model`），产出 1–3 句中文图注：这张图在说什么、该看哪里。图注按**图片内容哈希**缓存，同一张图跨书、跨章重跑都不重付。视觉调用失败（模型不认图、图糊）时图注留空，后续 narrate 就当作这张图不存在。
4. **narrate** — 每章一次 LLM 调用。输入 = 该章英文原文 + 按页插入的 `[图｜第212页] 图注：…`；要求：讲到那一处时用一句话把图讲给听众听（"看这张图……"），**但只能描述图注里已经有的东西**，图注为空则不提。输出 `TITLE: …` + 中文口播稿。`finish_reason == "length"` 视为截断，提高 `max_tokens` 重试。
5. **align** — 一次 LLM 调用：输入编号后的原文段落与口播句，输出 JSON `[{cue_start, cue_end, para}]`。
6. **tts** — 按 ~450 字切块（不切断句子），并发 2 合成；每块记录 `SentenceBoundary` 的相对偏移，块时长用 `ffprobe` 精确取；块解码为 24k WAV 后无损拼接，最后一次编码成 mp3（避免 mp3 帧长累积漂移）。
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
- `GET /api/library` → 三级树（作者 → 书 → 章，含时长）。
- `GET /api/books/{id}/chapters/{n}` → meta + cues + source + align（一次拿全，避免滚动时再请求）。
- `GET /api/books/{id}/chapters/{n}/audio` → `http.ServeFile`，Range 由标准库处理。
- `GET /api/books/{id}/chapters/{n}/figs/{file}` → 图片。
- `POST /api/books` → multipart 上传（≤300MB），表单字段：`file`、`author`、`title`（必填，预填自 PDF 元数据）、可选 `page_range` 覆盖章节识别；返回 `job_id`，202。同名书 409，带已存在那本的 id。
- `POST /api/books/{id}/overwrite` → 覆盖重传，返回新 `job_id`。
- `POST /api/books/{id}/chapters/{n}/realign` → 只重跑该章对齐，返回 `job_id`。
- `GET /api/jobs/{id}` → 状态与进度；`GET /api/jobs/{id}/events` → SSE 推送每一步的进度行（含 `narrating 3/13`、`synthesizing 8/26` 这类细粒度）。
- 任务串行（单 worker），状态机 `queued → extracting → planning → describing(k/n) → narrating(k/n) → aligning → synthesizing(k/n) → packaging → done | failed(step, err)`。重启后扫描未完成任务续跑；未完成的书在侧栏带进度角标，只有已打包的章可以点开播放。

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
  voice: zh-CN-YunxiNeural
  rate: "+8%"
  workers: 2
  python: /home/peter/projects/.audiobook/venv/bin/python
limits:
  upload_mb: 300
poppler:
  pdftotext: pdftotext
  pdfimages: pdfimages
```

命令行：`tingshu serve --config config.yaml`、`tingshu add --config config.yaml book.pdf --author X --title Y`（不走网页也能加书）、`tingshu rebuild --config config.yaml --book <id> --chapter 5 --from align`。

### 部署

- `systemd --user` 单元 `tingshu.service`，`WorkingDirectory` 指向仓库，`ExecStart` 跑 `serve`。
- nginx：新增 `books.smallbaby.vip` server 块，`proxy_pass http://127.0.0.1:3999`，`client_max_body_size 300m`，关闭 `proxy_buffering`（SSE 要实时），`proxy_read_timeout 3600s`。
- 证书：`certbot --nginx -d books.smallbaby.vip`。这两步需要 sudo，由用户执行，我提供可直接粘贴的命令与配置。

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
