# 生成与播放分离（Windigo 客户端生成 / serve 播放）设计

日期：2026-12-21
状态：方向、发布契约与书库维护页规则已确认并冻结（用户选定方案 A、客户端定稿 Windigo 桌面应用）；标注"留给 builder"的部分在实施时决定。

## 1. 背景与问题

### 1.1 现状（2026-12-21）

- 一个 Go 二进制 `tingshu` 部署在 sh（4 核 / 3.7G 内存 / 44G 空闲磁盘 / 上行 5M）。PDF 抽取、LLM 改写口播稿、对齐、打包的编排都跑在 sh 上。
- 真正慢的两件事在台式机（Windows）上：
  - `llama_tts` 克隆引擎（Qwen3-TTS，`llama-server` 监听台式机 `127.0.0.1:9931`）；
  - whisper 强制对齐（`internal/asr` 通过 `ssh`/`scp` 到 `asr.ssh_host` 上的 `whisper-cli`）。
  - 二者都靠 `start-tts.ps1` 建立的 ssh 端口映射/ssh 通道接入。因此"生成在台式机"实际只是借道 ssh 的假象：sh 一直参与生成编排，启动时要先起隧道，排错要跨两台机器。
- 数据全部是文件系统，没有数据库。现有布局：
  `data/library/<作者>/<书名>/{book.json, source.pdf, pronounce.json, figcache.json, chapters/NN/{meta.json, script.txt, cues.json, source.json, align.json, audio.mp3, done.json, fig-*.png}}`。
  `internal/store` 负责 JSON 原子写；`done.json` 用输入哈希做续跑缓存；`internal/server` 有单 worker 任务队列和 HTTP API + token/cookie 认证；单用户私人部署。
- 前端 `web/`（无构建链，`embed` 进二进制）把书库维护、导入表单、选音色重生、整本生成、任务进度和阅读器/播放器混在同一屏（见 `web/index.html` 的 `＋ 导入`、导入表单、`regen-modal`、`#tree` 里的任务进度与 `#reader`/`#player` 共存）。

### 1.2 用户提出的三个问题

1. 生成与播放彼此耦合，依赖 ssh 端口映射，启动麻烦、排错难。
2. 播放网站混杂生成功能；希望像音乐播放器那样，"曲库维护"与"播放界面"分离。
3. 翻译/TTS 耗时，希望有 desktop client：本地选书、调本地 TTS、上传文本和音频到播放网站、实时看进度。

### 1.3 已定方向

- 采用**方案 A**：同一代码库、两个部署角色，共享 Go 包与冻结的发布契约（`internal/publish`）。
  - **台式机客户端 = Windigo 原生桌面应用**（`github.com/rodrigocfd/windigo`，纯 Go Win32 GUI，无 CGo、无 WebView2）：编译成单个 Windows exe，双击打开有窗口、无命令行黑框，不是网页也不是 CLI 客户端。后端进程内复用现有 Go 包（`pipeline`/`tts`/`asr`/`store`/`library` 等）；界面原生绘制，不要求重现 web 播放界面。本地 LLM 网关、本地 TTS、本地 ASR 都在台式机，不再走 ssh；本地生成、本地试听、确认无误后显式"上架"到 sh。
  - **sh = `tingshu serve` 服务**（systemd 常驻）：纯播放 + 服务端书库维护。提供两个页面：只读播放页 `/` 与独立的书库维护页 `/library`（同现有 cookie/token 认证）。删掉生成/TTS/ASR/任务队列/ssh 相关代码与配置；上架/更新由客户端通过发布 API（`/api/publish/...`）完成；删除整本/单章、下架与恢复上架由用户在服务端书库维护页完成（`/api/library/admin/...`），客户端（Windigo）不做删除/下架 UI。
- 台式机与 sh 连的是同一个 LLM，但台式机有本地网关可直接用本地 LLM。
- 台式机家宽无公网 IP，只能主动外连 sh；上架用 HTTPS 推送（台式机主动外连），**不用** ssh 隧道、**不用**文件同步服务。客户端只主动外连 sh 与本机模型服务，不监听/不暴露公网。
- 上架粒度：书内**按章增量**（只传新增或内容哈希变化的章节）；**上架动作按整本确认触发**。
- **用户硬要求**：要给"上传中"的章节一个中间状态；上传中的章节不允许播放，上传完成后状态更新为可播才可以播放。
- **章清单完整性**：manifest 必须至少包含 `meta.json`、`audio.mp3`、`cues.json`、`script.txt`，缺任何一个不可能 commit 成 `ready`；`source.json`、`align.json`、`fig-*.png` 为可选（本地有就上传，没有也能 `ready`）。
- **整本上架规则**：客户端只上传四个必需文件齐全、且该章当前没有生成任务在跑的章节；同章正在生成时不得开始上传；其余章节跳过，服务端保持 `absent` 或旧版本；点击整本上架前先给出可上架/跳过章数摘要并让用户确认；不要求整本全部生成完才能上架。
- **服务端书库维护**：删除整本、删除单章、下架（`off_shelf`，文件保留、不可播、不在播放页书库列表、可恢复上架）与恢复上架只在 sh 的 `/library` 维护页完成；上传中的章节不允许下架/删除单章。
- **客户端试听范围**：只要播放/暂停、可拖动进度条、歌词式文字（按 `cues.json` 显示当前句并高亮、前后若干句；拖动进度条后音频和文字一起跳转；选中章节时加载该章音频、cues 和文本）。原文视图、段落高亮、主题、PWA、整章全文滚动只留在 sh 的 web 播放页，客户端不做。
- **开发流程**：服务端继续在 sh 上开发，客户端在台式机起新分支开发；在分叉前的公共 base 上先冻结发布契约（契约文档 + 共享 Go 包 `internal/publish`），两端都从它出发并 import 它；最后确认真实联调无误再合并。详见第 6 节。

## 2. 意图与目标

把"生成"和"播放"拆成两个部署角色，各跑在自己最合适的机器上：台式机有 GPU、大磁盘、本地模型服务和原生桌面窗口，负责慢生成与上架操作；sh 资源小、在线稳定、有公网入口，只负责存储和播放。这样：

- 生成侧不再依赖 ssh 隧道，双击桌面应用即可用，排错只在一台机器上；
- 播放站保持只读、轻量、稳定，界面就是"曲库 + 播放器"；
- 台式机生成的章节以显式、可验证、可中断的推送"上架"，上传过程状态对播放端可见且不可播放未完成内容；
- 两端围绕冻结的发布契约并行开发，避免界面与协议互相等待。

### 2.1 目标

1. **Windigo 桌面客户端（台式机）**：单个 Windows exe，双击有窗口无黑框；本地书库（与现 `data/library` 同布局）；进程内复用现有 Go 包与单 worker 任务队列；本地 LLM/TTS/ASR 配置（ASR 改本机执行，不再有 ssh）；原生文件选择框导入 PDF；界面包含书库/章节列表、章节配音设置、触发生成/重生及生成进度、简化试听播放器、上架（每章状态与真实上传进度）、设置、环境自检页。整本上架只上传必需文件齐全且该章当前无生成任务在跑的章节，点击前给出摘要并确认；不做删除/下架 UI。
2. **serve 模式（sh，systemd 常驻）**：只读播放页 `/`（书库浏览、章节播放、字幕、原文、插图、主题、PWA）+ 独立书库维护页 `/library`（同认证；列出书与章状态、删除整本/单章、下架/恢复上架）；播放页无任何生成/导入/维护/进度入口；对"上传中"章节拒绝播放并明确展示；`off_shelf` 章节不可播且不出现在播放页书库列表。
3. **冻结的发布契约**（见 5.3）：HTTPS + `Authorization: Bearer` token 的 begin → 上传暂存 → commit（校验后原子替换）→ abort；按章增量；同一章重传按哈希覆盖；清单必须包含四个必需文件（`meta.json`、`audio.mp3`、`cues.json`、`script.txt`），缺失返回 422 `missing_required_files`；删除/下架/恢复走服务端维护 API；契约由 `internal/publish` 共享包与契约一致性测试固化。
4. **章级状态机服务端持久化**：未上架（absent）/ 上传中（uploading）/ 已上架（ready）/ 已下架（off_shelf）；uploading 期间播放接口返回 409 `chapter_uploading` 且播放页禁用，commit 成功才 ready；off_shelf 播放接口返回 409 `chapter_off_shelf`；下架/恢复只由维护页触发。
5. **现有 sh 上已生成的书零迁移即可继续播放**（无状态文件按 ready 处理）。
6. **契约先行、两端并行、联调后合并**的开发流程落地（见第 6 节）。
7. README、AGENTS.md、`config.example.yaml` 同步更新为新架构（实现阶段完成）。

### 2.2 非目标

- 多用户、账号体系、权限分级。
- 浏览器端向 sh 上传 PDF/书库；在播放页做生成/重生/维护操作（删除整本/单章、下架/恢复只在独立的 `/library` 维护页由用户操作）。
- 客户端（Windigo）做删除/下架 UI（删除、下架/恢复在 sh 服务端维护页完成）。
- 把生成做成网页或 CLI 客户端形态（`tingshu studio` 命令不再作为客户端）；客户端不依赖 Node、Wails、WebView2、CGo。
- 客户端复刻 web 阅读/播放页的全部功能（原文视图、段落高亮、主题、PWA、整章全文滚动只在 sh 播放页）。
- 自动/后台静默同步（如定时扫描台式机推送）——上架必须是显式动作。
- 对外公开分享链接、评论、搜索、移动原生 App。
- 跨平台打包安装器、Windows 服务化常驻（台式机不要求 24 小时在线）；客户端不监听或暴露公网端口。
- 在 sh 部署数据库或对象存储，或引入 ssh/文件同步服务。
- 把现有 CLI 子命令 `add`/`rebuild`/`toc`/`verify`/`align-asr` 当作日常用户入口（仅保留为本地书库的高级/维护命令）。

### 2.3 反目标（做出来也算失败）

- 上架过程中出现半截章节被播放（旧文件/新文件混播、缺 cue 或缺图）。
- 上传中的章节在播放页仍然可点、可播。
- 客户端崩溃或断线后，章节永久停在"上传中"无法恢复。
- 客户端出现命令行黑框、依赖 WebView2/Node，或双击无法直接打开窗口。
- 客户端试听不能播、不能拖动、拖动后文字不同步。
- 两端绕开 `internal/publish` 各自解释协议，字段/哈希/状态不一致。
- 台式机仍需建立 ssh 隧道才能生成；或 sh 上还保留 TTS/ASR/LLM/任务队列代码路径。
- 往 `done.json` 缓存键里塞新字段导致已有书全部重做。
- 播放页 `/` 出现导入、生成进度、重生、删除、下架/维护等任何写操作入口（维护操作只在独立的 `/library` 页）。
- 上传中的章节可被下架/删除单章；`off_shelf` 章节出现在播放页书库列表或可被播放。
- 必需文件不齐的章节 commit 成 `ready`；客户端整本上架时上传缺少必需文件或正在生成中的章节。
- 发布接口没有哈希校验、可被路径穿越覆盖书库外的文件。
- web 前端引入构建链或依赖 Node 打包。

## 3. 约束

- **sh 资源**：4 核 / 3.7G 内存 / 44G 空闲 / 上行 5M。只做存储、播放、少量发布/维护 API 与维护页；不做重计算、不跑模型、不做 PDF 抽取。上行 5M 意味着整本音频上传是分钟级操作，必须显示真实进度、可中断重试。
- **台式机**：Windows 11，6 核 / 16G，大磁盘；有本地 LLM 网关、本地 `llama-server`（TTS）、本地 whisper；不 24 小时在线。客户端是 **Windigo**（`github.com/rodrigocfd/windigo`，纯 Go Win32 GUI，无 CGo、无 WebView2）编译的单个 Windows exe，双击打开有窗口无黑框；后端进程内复用现有 Go 包；PDF 用原生文件选择框；播放器只做播放/暂停、可拖动进度条、歌词式文字。
- **构建工具链**：Windigo 纯 Go 依赖只影响台式机打包——台式机装 Go 即可编译客户端；不需要 Node、Wails、WebView2 运行时。sh 上 `tingshu serve` 及 CLI 构建方式不变。音频播放/seek 的具体实现（Windows MCI 或 Go 音频库）留给 builder。
- **客户端网络边界**：只在进程内连接本机服务（本地 LLM 网关、`llama_tts` `127.0.0.1:9931`、本机 whisper）并主动外连 sh 的 HTTPS 发布接口；不监听、不暴露公网端口。
- **无数据库**：所有状态落在文件系统，JSON 读写走 `internal/store` 原子写；沿用现有 `data/library` 目录布局。
- **缓存键不变**：`done.json` 的 `ttsKey = hash(body|voice|rate)`、`chapterKey = hash(text|voice|rate)` 保持原格式，不加入引擎名或新字段，否则已有书缓存全部失效。
- **web 前端**：`web/` 仍是无构建链的 `embed` 资源，只服务 sh 的播放页 `/` 与书库维护页 `/library`；无打包步骤；服务对资源设 `no-store`。
- **单用户**：不引入用户模型。
- **认证**：沿用现有 `data/.token` 机制。发布接口用 `Authorization: Bearer <token>`（token 即 `data/.token` 的值），不依赖 cookie；播放接口与维护页/维护 API 仍用现有浏览器认证（cookie/`?token=`），维护 API 也接受 Bearer token。客户端配置（`studio.yaml`）保存 `server.url` + `server.token`；serve 继续支持首次 `?token=` 换签名 cookie。
- **布局兼容**：客户端本地书库沿用现 `data/library/<作者>/<书名>/...` 完整草稿布局（PDF、figcache、pronounce、done.json 等都在本地），serve 只保留播放产物。
- **传输**：上架通过 HTTPS 由台式机主动外连 sh；不引入 ssh、Syncthing、rclone、WebDAV 等外部同步工具。生产必须 HTTPS；仅本机调试可放宽 HTTP（由 builder 决定断言方式）。
- **开发期同步**：台式机获取代码/同步用 git 远端（或被允许的开发期通道）；主分支在 sh，客户端分支在台式机，定期 rebase 到 base/main。

## 4. 方案比较

### 方案 A：同代码库两角色（Windigo 桌面客户端生成 + serve 播放），共享契约的 HTTP 推送显式上架（已选）

同一代码库产出两个部署形态：台式机是 Windigo 原生桌面客户端（复用 Go 包做本地生成、试听与上架），sh 上是 `tingshu serve`（systemd 常驻的播放与书库维护服务）。两端共享 `internal/publish` 契约包；客户端显式触发"整本上架"，通过 HTTPS 推送接口按章增量上传；serve 只存播放产物，提供只读播放页 `/`、独立书库维护页 `/library`（删除整本/单章、下架/恢复上架）与发布 API，维护章级状态（含 `off_shelf`）并拒绝上传中/已下架章节的播放。

- 优点：单一代码库、共享书库格式与后端 Go 包；客户端是原生 exe，启动简单无黑框；生成侧彻底摆脱 ssh；推送有显式 begin/commit 与哈希校验，半写章节不可能被播；状态机可清晰表达"上传中"与"下架"；删除/下架在服务端维护页集中完成、与播放页分离；契约先行让两端可并行开发；无额外常驻同步服务；不引入 Node/WebView2/CGo。
- 代价：需要新增发布 API、维护 API、维护页、暂存区、状态文件与客户端上传/进度 UI；需要处理客户端崩溃/超时导致的状态锁定；Windigo 原生界面与音频播放需要额外实现工作。

### 方案 B：本地生成 + Syncthing/rclone/WebDAV 文件同步上架

客户端生成到本地目录，用文件同步工具把 `data/library` 镜像到 sh。

- 缺点（弱）：发布不显式——同步一启动就可能把半写章节、草稿文件（PDF、done.json、figcache）带过去；没有服务端状态机，"上传中"无法表达，也无法阻止播放端读到写了一半的文件；冲突、删除传播、权限与排错都依赖第三方同步工具，与"启动简单、排错单机"的目标相悖。不选。

### 方案 C：保留 sh 生成能力，另在 sh 上加 `/studio` 管理页

sh 上继续跑流水线，增加一个 `/studio` 管理页面与播放页分离。

- 缺点（不推荐）：没有真正解决生成慢与 ssh 依赖的问题（仍要借道台式机的 TTS/whisper）；sh 仍承担重计算与任务队列；同一套服务多一套界面，生成与维护继续割裂；台式机本地 LLM/ASR 能力没被利用。不选。

**结论**：选 A。B 发布不显式、无法保证"上传中不可播"；C 没解决根因且保留两套界面。客户端形态在 A 内定稿为 Windigo 原生桌面应用（而非本地网页/Wails/WebView2）。

## 5. 详细设计

### 5.1 角色与入口

同一代码库，两个部署角色 + 高级维护命令：

- **`tingshu serve`（sh，systemd 常驻，播放 + 服务端书库维护）**：
  - 只保留书库/章节/音频/图片读取、播放页与书库维护页，带现有认证与访问日志。
  - 提供两个页面：只读播放页 `/`、独立的书库维护页 `/library`（同现有 cookie/token 认证）；播放页对浏览器完全只读，维护操作全部在 `/library`。
  - **去掉** `/api/engines`、`/api/build`、`/api/buildall`、`/api/regen`、`/api/jobs`、`/api/job`、浏览器端 `/api/books` 上传、`/api/book` 的旧浏览器删除入口（删除/下架改由维护页调用 `/api/library/admin/...`；上架由客户端发布 API 完成）。
  - 新增 `/api/publish/...` 发布 API（仅接受 Bearer token 认证，不暴露给播放页，见 5.3）与 `/api/library/admin/...` 维护 API（现有浏览器认证 cookie/`?token=`，也接受 Bearer token，见 5.3）。
  - `/api/library` 返回每章 state，不列出 `absent` 和 `off_shelf` 章；`uploading` 章列出但禁用并标"上传中"；`/api/chapter`、`/api/audio` 对 `uploading` 返回 409 `chapter_uploading`，对 `off_shelf` 返回 409 `chapter_off_shelf`。
  - 配置只需要播放所需项：`addr`、`data_dir`、`auth`（cookie_ttl 等）等；不再要求/加载 `llm`、`tts`、`asr`、`poppler`、`ffmpeg`（配置校验对缺失的生成字段宽容，具体规则留给 builder）。
- **Windigo 桌面客户端（台式机，生成与上架）**：
  - 单个 Windows exe（Windigo 纯 Go Win32 GUI，无 CGo、无 WebView2），双击打开有窗口、无命令行黑框，不监听公网。
  - 后端进程内复用现有 Go 包：`internal/pipeline`、`internal/tts`、`internal/asr`、`internal/store`、`internal/library` 等，及共享契约包 `internal/publish`；本地跑单 worker 任务队列（沿用 `UnfinishedFor` / `SkipChapter` 等约定）。
  - 本地书库沿用与现 `data/library` 相同的完整草稿布局（PDF、所有产物、`done.json`、`figcache.json`、`pronounce.json` 等）。
  - LLM/TTS/ASR 全走本地配置：本地 LLM 网关；`llama_tts` 直连本机 `127.0.0.1:9931`；ASR 改本机调用 whisper（Windows 本地路径），去掉 `ssh_host`/ssh/scp。
  - 配置为客户端单独一份 `studio.yaml`：Windows 路径（poppler/ffmpeg/edge-tts venv）、本地 LLM 网关、本地 TTS（`llama_tts`）、本机 whisper、本地书库目录、`server.url` + `server.token` 等；具体字段示例在实现阶段写入 `config.example.yaml`（或新增样例文件）。
  - 界面详见 5.5：书库/章节列表、导入（原生文件选择框）、章节配音设置、触发生成/重生及生成进度、简化试听播放器、上架（含整本上架摘要确认与跳过规则）、设置、环境自检页；不做删除/下架 UI。
- **CLI 子命令 `add` / `rebuild` / `toc` / `verify` / `align-asr`**：保留为作用于本地书库的高级/维护命令（使用客户端/本地配置），不是客户端形态，也不是用户日常入口。`tingshu studio` 不再作为客户端形态。

### 5.2 服务端书库内容（只存播放所需产物）

serve 的 `data/library/<作者>/<书名>/` 只保留：

```
book.json                         作者、书名、总时长、默认 tts{engine,voice,rate}
chapters/NN/
  meta.json                       章号、标题、页码、时长、sync、cue_source、章节配音覆盖
  script.txt                      朗读稿
  cues.json                       字幕时间轴
  source.json                     原文段落 + 图
  align.json                      句子→段落对齐
  audio.mp3                       合成音频
  fig-*.png                       插图
```

**不上传**到 sh：`source.pdf`、`done.json`、`figcache.json`、`pronounce.json`（草稿留在台式机本地书库）。章节状态文件与暂存目录由服务端维护（格式/命名留给 builder，语义见 5.3/5.4）。`book.json` 的总时长等元数据由服务端在 commit/删除时从各章 `meta.json` 推导重算，客户端不单独上传 `book.json`。

**章清单完整性**：`meta.json`、`audio.mp3`、`cues.json`、`script.txt` 为四个必需文件（manifest 必须包含，缺任何一个不能 commit 成 `ready`）；`source.json`、`align.json`、`fig-*.png` 为可选文件（本地有就进 manifest 上传，没有也能 `ready`）。`off_shelf` 章节的文件保留在服务端但不可播、不出现在播放页书库列表。

### 5.3 冻结的发布契约

以下路径、字段名与语义已冻结，实现必须一致；类型、内容哈希函数与校验放在共享 Go 包 `internal/publish`，两端共用，契约一致性测试随包提供。

**认证与标识**

- 发布接口要求 `Authorization: Bearer <token>`，token 即现有 `data/.token` 的值；缺失/错误返回 401。播放接口与维护页/维护 API 仍用现有浏览器认证（cookie/`?token=`）；维护 API 也接受 Bearer token。发布与维护认证可分开。
- 书标识：`/api/publish/books/{author}/{title}`（客户端发布）与 `/api/library/admin/books/{author}/{title}`（维护 API），两段分别 URL 转义；拒绝 `..`、绝对路径及路径穿越，非法返回错误（不写入书库外）。

**接口**

1. `GET /api/publish/books/{author}/{title}` → 200 `{"author":..,"title":..,"chapters":[{"num":3,"state":"uploading|ready|off_shelf","hash":"<hex>"}]}`。未上架（`absent`）的章不出现在列表中；`off_shelf` 章出现在列表中（state=`off_shelf`）；书不存在返回 404。
2. `POST /api/publish/books/{author}/{title}/chapters/{num}/begin`，请求体：
   `{"hash":"<章内容哈希>","files":[{"path":"audio.mp3","sha256":"<hex>","size":123}, ...]}`。
   清单必须满足章清单完整性（见下）；缺必需文件时 begin 可拒绝，或在最终 commit 校验时拒绝，均返回 422 `{"error":"missing_required_files","detail":[...]}`，语义固定：不完整章节不可能 commit 成 `ready`。服务端**立即持久化**该章 `state=uploading` 并创建暂存会话，返回 `{"uploadId":"<随机>","state":"uploading"}`。同章再 begin 视为重开，旧 `uploadId` 失效（之前为 `off_shelf` 的章 begin 后 abort/失败/超时回退到 `off_shelf`）。
3. `PUT /api/publish/uploads/{uploadId}/files/{path}?sha256=<hex>`，请求体为文件原始字节；`path` 为章节内相对路径（URL 转义）。可重试/覆盖；成功返回 200。只允许白名单文件：`meta.json`、`script.txt`、`cues.json`、`source.json`、`align.json`、`audio.mp3`、`fig-*.png`（其中 `meta.json`、`audio.mp3`、`cues.json`、`script.txt` 为必需，其余为可选）。
4. `POST /api/publish/uploads/{uploadId}/commit`：校验清单中所有文件存在、大小与 sha256 一致、章内容哈希等于 begin 时的 `hash`，且四个必需文件齐全；通过后**原子**替换 `data/library/<作者>/<书名>/chapters/NN`，状态置 `ready`（上传完成即上架可播），并重算书的总时长（服务端从各章 `meta.json` 推导更新 `book.json`，不需要客户端上传 `book.json`），返回 `{"state":"ready","hash":"..."}`。失败返回 422：缺必需文件时 `{"error":"missing_required_files","detail":[...]}`，其他校验失败 `{"error":"...","detail":[...]}`，并回退到上一个稳定状态。
5. `POST /api/publish/uploads/{uploadId}/abort` → 清理暂存、回退旧状态。
6. 客户端发布 API 只保留以上 5 个接口（GET 状态、begin、PUT 文件、commit、abort）；删除/下架/恢复走下方服务端书库维护 API（`/api/library/admin/...`）。

**服务端书库维护 API（冻结）**

维护页与维护 API 使用现有浏览器认证（cookie/`?token=`），也接受 `Authorization: Bearer <token>`（与发布接口认证可分开）。删除/下架/恢复只由服务端维护页触发，客户端不做这些 UI。

- `GET /api/library/admin/books`：返回所有书与章（含章状态 `uploading`/`ready`/`off_shelf`、标题等）。
- `POST /api/library/admin/books/{author}/{title}/chapters/{num}/off-shelf`：`ready` → `off_shelf`（文件保留、不可播、不出现在播放页书库列表）。
- `POST /api/library/admin/books/{author}/{title}/chapters/{num}/restore`：`off_shelf` → `ready`。
- `DELETE /api/library/admin/books/{author}/{title}`：删除整本（先中止该书所有未完成上传；维护页带确认）。
- `DELETE /api/library/admin/books/{author}/{title}/chapters/{num}`：删除单章（下架并删除文件），重算书的总时长。
- 上传中（`uploading`）的章节不允许下架/删除单章，返回 409。删除/下架/恢复后服务端重算 `book.json` 总时长。

**章清单完整性（冻结）**

- manifest 必须至少包含四个必需文件：`meta.json`、`audio.mp3`、`cues.json`、`script.txt`。缺任何一个，begin 或 commit 校验拒绝并返回 422 `{"error":"missing_required_files","detail":[...]}`（在 begin 或最终 commit 校验均可；语义固定：不完整章节不可能 commit 成 `ready`）。
- `source.json`、`align.json`、`fig-*.png` 为可选：本地有就进 manifest 上传，没有也能 commit 成 `ready`。

**章内容哈希（冻结）**

- `files` 按 `path` 升序排列，对紧凑 JSON 数组 `[{"path","sha256","size"}]` 求 sha256 hex；实现放在 `internal/publish` 并加测试，两端共用同一函数。
- manifest 只包含该章白名单播放产物（见 5.2、5.3 白名单），并满足上述完整性规则；必需文件名集合作为共享常量放在 `internal/publish`，两端共用。

**章节状态与播放拒绝**

- 服务端持久化的章状态集合为 `absent` / `uploading` / `ready` / `off_shelf`（下架）；begin → `uploading`；commit 校验通过 → `ready`（上传完成即上架可播）；下架/恢复只由服务端维护页触发；旧数据默认 `ready`。
- abort/失败/超时回退到上一个稳定状态：之前 `ready` → `ready`；之前 `off_shelf` → `off_shelf`；之前 `absent` → `absent`。
- 播放行为：`/api/library` 不列出 `absent` 和 `off_shelf` 章；`uploading` 章列出但禁用并标"上传中"（播放页显示禁用并标"上传中"、不可点）；`/api/chapter`、`/api/audio` 对 `uploading` 返回 409 `{"error":"chapter_uploading"}`，对 `off_shelf` 返回 409 `{"error":"chapter_off_shelf"}`。
- 历史没有状态文件的书一律按 `ready` 对待。
- 超时缺省：无活动 10 分钟、会话总时限 60 分钟（常量可调，语义固定）；惰性清理 + serve 启动时清理残留 `uploading`（按失败/过期回退到上一稳定状态）。

**其他约束**

- 按章增量：客户端按服务端已发布章哈希与本地对比，只对新增或内容哈希变化的章节发起 begin/上传/commit；未变化章节跳过。未变化的 `off_shelf` 章跳过（保持下架，不改状态）；新增/变化的章（含已下架但内容变化的章）上传 commit 后为 `ready`。
- 客户端整本上架的章节选择规则见 5.5（只有四个必需文件齐全且该章当前无生成任务在跑的章节才上传）。
- 同一章重传按哈希覆盖：commit 前书库旧文件保持不变；`uploading` 期间同样不可播。
- 安全：暂存区与书库隔离（与书库同一文件系统以便原子替换，具体目录命名留给 builder），仅 commit 时原子移入；校验清单与路径；限制单章/单文件大小与会话数量；非法路径/白名单外文件名拒绝；非本机生产强制 HTTPS（细节留给 builder）。

### 5.4 章节状态机（服务端持久化）

服务端为每章持久化一个状态（沿用 `internal/store` 原子写；文件格式与位置可通过 `internal/publish` 共享常量/类型约定，具体留给 builder）：

- `absent` 未上架
- `uploading` 上传中
- `ready` 已上架（可播）
- `off_shelf` 已下架（文件保留、不可播、不出现在播放页书库列表，可在维护页恢复为 `ready`）

规则：

1. **begin 即持久化 `uploading`**，创建暂存会话。该章在 `uploading` 期间：`/api/chapter`、`/api/audio` 返回 409 `{"error":"chapter_uploading"}`，不提供任何音频或正文；`/api/library` 列出但禁用；播放页把该章显示为禁用并标注"上传中"，不可点击播放。
2. **commit 校验通过后才置 `ready`**（上传完成即上架可播）；校验包含四个必需文件（`meta.json`、`audio.mp3`、`cues.json`、`script.txt`）齐全，不完整章节不可能 commit 成 `ready`。此后播放 API 恢复，章节可播。
3. **重传已有章节**时，旧文件在 commit 前保持不变，但 `uploading` 期间同样不可播。失败/abort/超时：回到上一个稳定状态——原本 `ready` → 回到 `ready`（旧版本继续可播）；原本 `off_shelf` → 回到 `off_shelf`；原本 `absent` → 回到 `absent`。
4. **超时与过期清理**：无活动 10 分钟、会话总时限 60 分钟（缺省常量，可调但语义固定）；惰性清理 + 后台/定时清扫均可，具体机制与微调留给 builder。serve 启动时，残留的 `uploading` 状态（会话已随进程消失）必须按失败/过期回退到上一个稳定状态。
5. **客户端显式 abort**：清理暂存、回退旧状态。
6. **旧数据兼容**：历史已有书没有状态文件/状态记录时，一律按 `ready` 对待，可播。
7. **下架/恢复只由服务端维护页触发**：`ready` → `off_shelf`（文件保留、不在播放页列表、播放接口返回 409 `{"error":"chapter_off_shelf"}`）；`off_shelf` → `ready`（恢复上架）。`uploading` 章节不允许下架/删除单章（维护 API 返回 409）；删除整本会先中止该书未完成的上传。
8. 服务端持久化的状态集合为 `absent`/`uploading`/`ready`/`off_shelf`（失败体现在回退到旧状态或 absent，不新增持久化"失败"态）。客户端界面另有"失败"、"未生成/跳过"等展示（见 5.5），那是客户端侧的状态。

### 5.5 界面分离

- **serve 播放页 `/`（sh，`web/`，只读）**：只保留书库浏览与播放/阅读/原文/段落高亮/主题/PWA（含整章全文滚动）。侧栏与顶栏不出现导入、重生、整本生成、生成进度、删除/下架等维护入口；`#tree` 里 `uploading` 章节显示为禁用并标"上传中"（不可点），`absent` 与 `off_shelf` 章节不显示。没有任何生成/导入/维护/进度入口。
- **serve 书库维护页 `/library`（sh，`web/`，同现有 cookie/token 认证）**：独立的书库维护页，与播放页分开。功能：
  - 列出所有书与章节及其状态（`uploading`/`ready`/`off_shelf`，以及标题等）；
  - 删除整本（带确认；先中止该书所有未完成上传）；
  - 删除单章（下架并删除文件）；
  - 单章"下架"：`ready` → `off_shelf`（文件保留、不可播、不出现在播放页书库列表，可在维护页"恢复上架"）；
  - "恢复上架"：`off_shelf` → `ready`；
  - 上传中（`uploading`）的章节不允许下架/删除单章（返回 409）；删除/下架/恢复后重算总时长。
  - 删除/下架/恢复只在这里触发；客户端（Windigo）不做这些 UI。
- **Windigo 桌面客户端（台式机）**：原生窗口，至少包含：
  - 书库/章节列表；
  - 导入：原生文件选择框选 PDF，可设作者/书名/配音参数，保留现有导入流程与任务队列；
  - 章节配音设置：音色/语速（书级默认与单章覆盖）；
  - 触发生成/重生及生成进度：显示真实 `frac`/ETA，不伪造；
  - 试听播放器：只做播放/暂停、可拖动进度条、歌词式文字——按 `cues.json` 显示当前句并高亮、显示前后若干句；拖动进度条后音频和文字一起跳到该位置；选中章节时加载该章的音频、cues 和文本。不做原文视图、段落高亮、主题、PWA、整章全文滚动（这些只在 sh 播放页）；
  - 上架：每章状态显示为 未生成/跳过、待上传、上传中、已上架、已下架、失败；真实上传进度、整本上架按钮、失败重试。整本上架规则：
    - 只上传"四个必需文件（`meta.json`、`audio.mp3`、`cues.json`、`script.txt`）齐全、且该章当前没有生成任务在跑"的章节；
    - 同章正在生成时不得开始上传该章；
    - 其余（未生成 / 生成不完整 / 生成中 / 失败）跳过，服务端保持 `absent` 或旧版本（`ready`/`off_shelf` 不变）；
    - 点击整本上架前先给出摘要提示（如"可上架 7/10 章，跳过 3 章"）并让用户确认；
    - 不要求整本全部生成完才能上架；
    - 未变化的 `off_shelf` 章跳过（保持下架）；新增/变化的章上传 commit 后为 `ready`；
  - 不做删除/下架 UI（删除整本/单章、下架/恢复在 sh 维护页完成）；
  - 设置页（`studio.yaml` 相关配置）；
  - 环境自检页：检查 `poppler`、`ffmpeg`、`edge-tts`、`llama-server`（本地 TTS）、本机 whisper、本地 LLM 网关、sh 可达性，缺失时明确提示错误。
  - Windigo 窗口/控件排布、音频播放/seek 实现（如 Windows MCI 或 Go 音频库）与歌词前后句数等细节留给 builder。

### 5.6 实时进度

- 应用内显示：本机生成的进度沿用现有任务进度机制（如任务进度事件/轮询，真实 `frac`/ETA，不伪造；具体呈现方式留给 builder）。
- 整本上架前在应用内展示可上架/跳过章数摘要并等待用户确认；只对满足 5.5 条件（四个必需文件齐全且该章当前无生成任务在跑）的章节开始上传并展示真实字节进度；被跳过章节不发起上传，服务端保持 `absent` 或旧版本（`ready`/`off_shelf` 不变）。
- 客户端上架上传显示真实上传进度（按实际已发送字节/总字节统计，按章/文件聚合）；服务端章节状态以服务端持久化结果为准（客户端可在上传结束后重新查询服务端状态）。
- 书级元数据与总时长由服务端在 commit/删除/下架/恢复时从各章 `meta.json` 推导重算，客户端无需单独上传 `book.json`；具体推导实现留给 builder。

### 5.7 迁移

- sh 上现有已生成的书保持可播，默认按 `ready` 对待（无需生成状态文件），并可在 `/library` 维护页查看、下架或删除。
- 需要把现有书拿回台式机客户端管理/重配时，提供一次性的拷贝/拉取方式（例如从 sh 获取 `data/library` 到台式机本地书库；具体迁移脚本/命令细节留给 builder）。迁移后客户端按章哈希比对，只推送变化章节。
- 文档与配置同步（实现阶段）：`README.md`（架构、客户端、命令、数据目录、配置、部署）、`AGENTS.md`（代码地图、约束、外部依赖、去掉 ssh 描述、新增 `internal/publish` 与客户端）、`config.example.yaml`（serve 精简为 addr/data_dir/auth 等；新增或更新客户端 `studio.yaml` 样例：Windows 路径、poppler/ffmpeg/edge-tts venv、`llama_tts` 本机 `127.0.0.1:9931`、ASR 本机执行去掉 `ssh_host`、本地 LLM 网关、`server.url` + `server.token`）。

### 5.8 测试与验收方向

- `make test` 不联网：测试用 fake LLM/TTS/ASR 引擎与本地 `httptest` 假服务；不引入真实网络调用。
- **契约一致性测试（随 `internal/publish`）**：请求/响应类型编解码、章内容哈希算法（排序、紧凑 JSON、sha256 hex）、文件清单校验、必需文件集合常量与清单完整性（缺四个必需文件返回 `missing_required_files`；可选文件缺省仍合法）的测试与示例；两端共用该包，契约改动必须先改包与测试。
- **客户端 fake server 测试**：客户端按冻结契约对 fake/httptest 假服务实现上传流程并测试：
  - begin → PUT 文件 → commit、增量只传变化章节、失败/abort/超时处理、真实字节进度；
  - 整本上架的章节选择规则：只上传四个必需文件齐全且该章当前无生成任务在跑的章节；缺少必需文件、正在生成、未生成/失败的章节被跳过且不发起上传；摘要计数（如"可上架 7/10 章，跳过 3 章"）正确；
  - 未变化的 `off_shelf` 章跳过（保持下架）；新增/变化的章（含内容变化的已下架章）上传 commit 后为 `ready`；可选文件缺失时仍可上架成功。
- **服务端测试必须覆盖**：
  1. begin 后该章不可播（`/api/chapter`、`/api/audio` 返回 409 `chapter_uploading`；`/api/library` 列出但禁用并标"上传中"），commit 后恢复可播；
  2. abort/失败回退：`uploading` → 原有 `ready` / `off_shelf` / `absent` 恢复，旧文件未被破坏、旧版本仍可播；
  3. 超时回退（10 分钟无活动 / 60 分钟总时限，用可注入时钟测试）与 serve 重启时残留 `uploading` 被回退；
  4. 增量发布：只传新增/哈希变化的章节，未变章节不重传；未变 `off_shelf` 章保持 `off_shelf`；
  5. 旧数据兼容：无状态文件的历史书按 `ready` 可播；
  6. 校验失败：commit 时哈希/清单/大小不匹配返回 422 并回退，不替换旧版本；清单缺少任一必需文件（`meta.json`、`audio.mp3`、`cues.json`、`script.txt`）在 begin 或 commit 返回 422 `{"error":"missing_required_files","detail":[...]}` 且不能置 `ready`；缺少可选文件（`source.json`/`align.json`/`fig-*.png`）仍可 commit 成 `ready`；
  7. 路径安全：非法书/章/文件名、白名单外文件、`..`/绝对路径被拒绝，不写到书库外；
  8. 认证：发布接口 Bearer token 错误/缺失返回 401；维护 API 接受现有浏览器认证与 Bearer token；
  9. 服务端书库维护：`off-shelf` 使 `ready` → `off_shelf`（文件保留、`/api/library` 不列出、`/api/chapter`、`/api/audio` 返回 409 `chapter_off_shelf`）；`restore` 使 `off_shelf` → `ready`；`uploading` 章节下架/删除单章返回 409；删除整本中止未完成上传并删除目录；删除单章删除文件并重算总时长；`GET /api/library/admin/books` 返回所有书与章状态。
- **真实 E2E 联调**：台式机真实运行客户端对 sh 的真实 serve（HTTPS 或开发期允许的通道），完成导入/生成/试听/整本上架（含摘要确认与跳过）/上传中不可播/commit 后可播，并在 `/library` 维护页完成下架/恢复/删除；合并前要求 `make test`、`make build`、契约测试、真实 E2E 全部通过。
- 实现完成后按 AGENTS.md 至少跑：`gofmt -l cmd internal web`、`make test`、`make build`。

## 6. 开发与并行实施

- **分支与代码同步**：服务端继续在 sh 上开发；客户端在台式机上起一个新分支开发。台式机获取代码/同步用 git 远端（或被允许的开发期通道）；主分支在 sh，客户端分支在台式机，定期 rebase 到 base/main。
- **契约先行（分叉前先落地）**：在分叉前的公共 base 上先提交：
  1. 本契约文档（本文件 5.3/5.4 的冻结内容）；
  2. 共享 Go 包 `internal/publish`：请求/响应类型、章内容哈希函数、校验逻辑、契约一致性测试/示例。
  客户端分支与服务端分支都从该 base 出发，并且都 import `internal/publish`。契约改动必须先改这个包和测试，再动两端；禁止两端各自定义一份协议类型。
- **并行实现**：客户端先用 fake/httptest 假服务按契约实现并测试（不等待服务端完成）；服务端按契约实现发布 API、状态机与清理。
- **联调**：服务端实现后，台式机真实跑客户端对 sh 的真实 serve 联调，确认真实 HTTPS 上传、进度、状态与播放行为。
- **合并**：最后才合并回主分支；合并前要求 `make test`（含契约测试）与 `make build` 通过，且真实 E2E 通过。

## 7. 留给 builder 的决定

以下不在此文档中定死（契约字段、路径、哈希算法、清单完整性规则、维护 API、状态值与超时语义已冻结，见 5.3/5.4），由实施时决定并在代码/文档中记录：

1. **Windigo 实现细节**：窗口/控件布局、各页面排布与交互、单 exe 打包/资源/图标、无黑框启动方式；服务端书库维护页 `/library` 的页面布局与交互细节。
2. **客户端音频播放/seek 实现**：Windows MCI 或 Go 音频库等；歌词式文字显示细节（前后句数量、高亮样式、拖动同步实现）。
3. **超时常量微调**：缺省 10 分钟无活动 / 60 分钟总时限可调，语义（无活动中止、超时回退上一稳定状态）固定；清理触发频率。
4. **重试/退避与断点续传细节**：客户端失败重试粒度（整章/单文件）、退避策略、单章内文件上传是否分块/并发；服务端对重复 begin 的幂等细节（重开、旧 uploadId 失效已冻结）。
5. **暂存目录命名与布局**：服务端暂存区、状态文件的具体路径/格式（与书库同文件系统以满足原子替换；JSON 走 `store`）。
6. **迁移脚本细节**：现有书从 sh 拉回台式机本地书库的具体步骤/命令，迁移后哈希比对与首次上架行为。
7. **配置字段与样例**：`studio.yaml` 与 serve `config.yaml` 样例的具体字段命名/默认值（契约已冻结字段除外）、配置校验宽容/报错边界、客户端配置是否需要单独文件名或扩展名。
8. **服务端实现细节**：从各章 `meta.json` 推导 `book.json` 总时长的具体算法、状态文件与 `internal/publish` 共享常量/类型的具体组织、发布/维护接口错误码细节（冻结的 404/409/422/401 与 `chapter_uploading`/`chapter_off_shelf`/`missing_required_files` 语义除外）。
