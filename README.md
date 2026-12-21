# tingshu（听书）

把 PDF 书做成"说书人"音频的私人听书网站。代码库有两个部署角色：

- **`tingshu serve`（sh 播放服务）**：只读播放页 `/`、独立的书库维护页 `/library`、发布 API `/api/publish/...`（Bearer）与维护 API `/api/library/admin/...`；只保存播放产物，带认证与访问日志。不做 PDF 导入、LLM 改写、TTS/ASR 合成，也没有生成任务队列。
- **台式机生成侧**：PDF 导入、LLM 改写、TTS/ASR、任务队列与"上架"由台式机 Windigo 桌面客户端完成，通过冻结的发布契约把章节推送、提交到 serve。客户端及其 `studio.yaml`、本机 ASR 等实现属于客户端分支，细节以 [客户端计划](docs/superpowers/plans/2026-12-21-studio-client.md) 与 [设计文档](docs/superpowers/specs/2026-12-21-studio-player-split-design.md) 为准；**这些客户端文件尚未合入本服务端分支**。

本分支已实现的是服务端播放/发布/维护能力，以及两端共用的 Go 包：

- `internal/publish`：冻结的发布契约——wire 类型与常量、文件白名单、内容哈希、清单校验和 HTTP 客户端（契约测试含黄金向量）。
- `internal/jobs`：单 worker 任务队列，由服务端抽出供客户端复用；`serve` 本身不再使用它。

前后端是一个 Go 二进制：`go build` 出 `bin/tingshu`，前端（`web/`）用 `embed` 打进去，运行时不依赖 Node 构建链。

## 功能（serve）

- **播放页 `/`（只读）**：书库浏览、章节播放/暂停、进度条、时间、音量 0–200%（Web Audio，`<audio>.volume` 上限 1）、逐句字幕跟随、点某句从那里开始播、`看原文` 切到段落视图并显示插图、四套主题（紙紅、青苔、靛金、墨瓶）、可加入主屏幕（PWA）、手机窄屏两行布局。播放页没有任何导入、生成、重生、删除或维护入口。
- **书库维护页 `/library`**：列出服务端所有书与章节及其状态（`uploading`/`ready`/`off_shelf`），提供删除整本（带确认，先中止该书未完成上传）、删除单章（带确认）、单章下架与恢复上架。`uploading` 章节不允许下架/删除单章，按钮禁用且服务端返回 409。删除/下架/恢复只在这里触发。
- **认证**：首次访问带 `?token=` 换签名 cookie，之后靠 cookie；`data/.token` 留空时首次启动生成并打印在启动日志里。播放接口与页面使用 cookie/`?token=`；发布 API 只接受 `Authorization: Bearer <data/.token 的值>`；维护 API 接受 cookie/`?token=` 或 Bearer。
- **状态可见**：上传中的章节在播放页列出但禁用并标注"上传中"；`absent` 和 `off_shelf` 章节不出现在播放页书库列表中。

## 章节状态与播放

每章持久化状态为 `absent` / `uploading` / `ready` / `off_shelf`：

- `absent`：未上架（服务端无该章可播版本，不出现在书库列表）。
- `uploading`：上传中（`begin` 后持久化；不可播）。
- `ready`：已上架（可播）。
- `off_shelf`：已下架（文件保留、不可播、不出现在播放页书库列表，可在 `/library` 恢复为 `ready`）。
- 历史已有书没有状态记录时一律按 `ready` 对待，无需迁移。

播放侧行为：

- `/api/library` 不列出 `absent` 与 `off_shelf` 章节；`uploading` 章节列出但禁用并标注"上传中"。
- `/api/chapter`、`/api/audio`（以及插图接口）对 `uploading` 章节返回 **409** `{"error":"chapter_uploading","detail":[...]}`，对 `off_shelf` 章节返回 **409** `{"error":"chapter_off_shelf","detail":[...]}`；不提供音频或正文内容。
- 非法书标识/章号返回 422；书或章不存在返回 404；未认证返回 401。
- 旧数据兼容：没有状态文件的历史章节目录按 `ready` 播放。

## 发布契约（客户端 → serve）

契约唯一事实来源是 [发布契约](docs/superpowers/specs/2026-12-21-publish-contract.md)；可执行形式是共享包 `internal/publish`，客户端与服务端 import 同一实现，不各自复制协议类型/哈希/校验。契约变更顺序：先改契约文档 → 改 `internal/publish` 及其契约测试 → 两端再适配。

发布接口（5 个，JSON，认证只用 Bearer）：

1. `GET /api/publish/books/{author}/{title}`：查询各章持久化状态与内容哈希；`absent` 章不出现，`off_shelf` 章保留哈希出现；服务端既无书库目录也无任何状态时 404。
2. `POST /api/publish/books/{author}/{title}/chapters/{num}/begin`：请求体含章内容哈希 `hash` 与完整清单 `files`（`path`/`sha256`/`size`）。立即持久化 `uploading` 并记住上一个稳定状态，返回随机 `uploadId`；同一章再次 begin 视为重开，旧 `uploadId` 立即失效（后续调用 404）。
3. `PUT /api/publish/uploads/{uploadId}/files/{path}?sha256=<hex>`：上传单个白名单文件的原始字节；服务端校验大小与 SHA-256 等于清单，允许幂等覆盖重传。
4. `POST /api/publish/uploads/{uploadId}/commit`：校验上传会话、清单、全部文件实际大小/哈希、必需文件与内容哈希，全部通过后原子替换章节目录、状态置 `ready`，并重算 `book.json`。校验失败返回 422 并回退到上一个稳定状态，旧文件不被破坏。
5. `POST /api/publish/uploads/{uploadId}/abort`：清理暂存会话，回退到上一个稳定状态（`ready`/`off_shelf`/`absent`），旧版本文件不变；响应返回回退后的 `state`。

规则与超时：

- 章文件白名单（单个 ASCII 文件名）：`meta.json`、`audio.mp3`、`cues.json`、`script.txt`、`source.json`、`align.json`、`fig-*.png`。
- 必需文件固定为 `meta.json`、`audio.mp3`、`cues.json`、`script.txt`；缺任一必需文件在 begin 或 commit 返回 **422** `{"error":"missing_required_files","detail":[...]}`，不完整章节永远不能 commit 成 `ready`。`source.json`、`align.json`、`fig-*.png` 可选。
- 章内容哈希：清单按 `path` 升序排列，输出字段顺序固定为 `path`/`sha256`/`size` 的紧凑 JSON 数组，对其 UTF-8 字节求 SHA-256（64 位小写十六进制）。
- 暂存区与书库在同一文件系统；commit 校验全部通过才原子替换，失败/abort/超时都不得破坏旧版本。
- 超时：**无活动 10 分钟**、**会话总时限 60 分钟**；超时、abort、提交失败都回退到上一个稳定状态。`serve` 启动时会清理残留的 `uploading` 状态并按同一规则回退。
- 暂存上传默认硬上限：单文件 512 MiB、会话总计 1 GiB、同时活跃上传最多 8 个（服务端常量）。
- 书标识与文件路径都做路径安全校验（拒绝 `..`、绝对路径、Windows 盘符、控制字符、白名单外文件名），非法请求返回 422，且不会写到 `data/library` 之外。
- 所有错误响应统一为 `{"error":"<错误码>","detail":["<补充说明>"]}`；冻结错误码 `chapter_uploading`、`chapter_off_shelf`、`missing_required_files`，其余错误码由实现定义。
- `book.json` 由服务端从各章 `meta.json` 推导重算（只聚合 `ready` 章），在 commit、删除整本、删除单章、下架、恢复上架时重算；客户端不单独上传 `book.json`。

维护接口（`/api/library/admin/...`，浏览器认证或 Bearer）：

- `GET /api/library/admin/books`：列出所有书与章及状态（`uploading`/`ready`/`off_shelf`）。
- `POST /api/library/admin/books/{author}/{title}/chapters/{num}/off-shelf`：`ready` → `off_shelf`（文件保留）；`uploading` 返回 409 `chapter_uploading`。
- `POST /api/library/admin/books/{author}/{title}/chapters/{num}/restore`：`off_shelf` → `ready`，并重算 `book.json`。
- `DELETE /api/library/admin/books/{author}/{title}`：先中止并清理该书所有未完成上传，再删除整本，成功返回 204。
- `DELETE /api/library/admin/books/{author}/{title}/chapters/{num}`：删除单章文件并回到 `absent`，重算 `book.json`，成功返回 204；`uploading` 章节返回 409。

## 数据目录

`data/`（运行时生成，不入库）：

```
data/library/<作者>/<书名>/
  book.json             作者、书名、总时长、默认 tts{engine,voice,rate}
  chapters/NN/
    meta.json           章号、标题、页码、时长、sync、cue_source、章节配音覆盖
    script.txt          朗读稿
    cues.json           字幕时间轴 [{"s":秒,"e":秒,"t":"..."}]
    source.json         原文段落 + 图
    align.json          句子→段落对齐
    audio.mp3           合成音频
    fig-*.png           插图
data/state/<作者>/<书名>/<NN>.json   章状态与内容哈希
data/uploads/<uploadId>.json        上传会话
data/staging/<uploadId>/            上传暂存区（与 data/library 同文件系统）
data/.token, data/.secret           认证 token 与 cookie 签名密钥
data/access.log                     访问日志
```

serve 只保留播放所需产物。草稿（`source.pdf`、`done.json`、`figcache.json`、`pronounce.json` 等）留在台式机本地书库，不上传到 serve。状态目录里的损坏/非规范文件会被隔离到同目录的 `.invalid/`。`-` 目录名就是侧栏的「作者 → 书 → 章」；没有数据库，删书即删目录。

## 快速开始

依赖：

- Go 1.27（`go.mod` 里是 1.27.1）；依赖已 vendor，`make build` / `make test` 不需要联网。
- `serve` 本身不需要 poppler、ffmpeg、Python/edge-tts、LLM、TTS 或 ASR。这些是生成侧（台式机客户端 / 本地高级命令）的依赖。

```sh
cp config.example.yaml config.yaml     # 按需修改
make build                             # 产出 bin/tingshu
./bin/tingshu serve --config config.yaml
```

首次启动会在日志里打印带 token 的地址，浏览器打开一次即可；不带 token 的请求返回 401。

部署（nginx + 证书 + systemd）见 `deploy/`：`deploy/setup-subdomain.sh`（需要 root）和 `deploy/tingshu.service`（系统级单元）。生产环境应走 HTTPS：发布接口使用 Bearer token，`data/.token` 的值就是客户端的 `server.token`。

## 配置

`config.example.yaml` 是 serve 最小样例，只保留播放/维护所需字段：

```yaml
addr: 127.0.0.1:3999
data_dir: ./data

auth:
  token: ""              # 留空 = 首次启动生成 data/.token 并打印在启动日志里
  cookie_ttl: 2160h      # 90 天
```

- `serve` 不读取 `llm` / `tts` / `asr` / `poppler` / `ffmpeg` 等生成字段；`internal/config/config.go` 仍保留这些结构体字段供 CLI/客户端复用，缺失字段按默认值补齐。
- 生成侧配置（LLM、TTS 引擎、ASR、poppler/ffmpeg 路径等）由台式机客户端使用独立的 `studio.yaml`，样例与字段以客户端分支计划为准。
- `config.yaml`、`studio.yaml` 不入库（`config.yaml` 已在 `.gitignore`）。

## 命令行

所有命令都接受全局 `--config`（默认 `config.yaml`）。

| 命令 | 作用 |
| --- | --- |
| `tingshu serve` | 启动播放与书库维护服务；用上面的最小配置即可 |
| `tingshu add <book.pdf>` | 本地高级命令：导入 PDF 并登记章节，不生成音频。`--author` / `--title` / `--engine` / `--voice` / `--rate` / `--pages` |
| `tingshu rebuild --book "<作者>/<书名>"` | 本地高级命令：重跑一本书或一章（`--chapter N`），`--from figures\|narrate\|align\|tts` 指定从哪步开始 |
| `tingshu verify --book ...` | 按现有产物重算各章 `sync` 状态并打印验收表（不调模型、不合成） |
| `tingshu align-asr --book ... --chapter N` | 对已有音频重跑一次 whisper 强制对齐，重写字幕时间（需要配置 `asr.enabled`） |
| `tingshu toc --book ...` | 打印从 PDF 目录识别出的章号/标题/页码；`--apply` 把英文标题写回空的章节标题，`--force` 覆盖已有标题 |

`serve` 是 sh 上的日常入口；`add`/`rebuild`/`verify`/`align-asr`/`toc` 是面向本地书库的高级/维护命令，目前仍读取 `config.yaml` 的生成字段（最小 serve 配置不包含这些字段）。台式机客户端及其配置方式（客户端计划中的 `studio.yaml`、本机 ASR 等）属于客户端分支，尚未合入本分支。

## 开发与测试

```sh
gofmt -l cmd internal web   # 无输出
make test                   # go test ./...，不联网
make build                  # 产出 bin/tingshu
```

- 测试使用 fake 引擎、本地 `httptest` 服务与临时目录，不引入真实 LLM/TTS/ASR 网络调用。
- 契约测试在 `internal/publish`（包含契约文档第 8 节的两个黄金内容哈希向量）；共享队列测试在 `internal/jobs`；服务端状态机/发布/维护/播放测试在 `internal/server`；配置测试在 `internal/config`（含 `config.example.yaml` 可加载且不含生成字段）；播放页与维护页的静态断言在 `web/*_test.go`。
- 代码结构：`cmd/tingshu`（CLI）、`internal/server`（播放/发布/维护 API、认证、章状态机与暂存原子替换，无生成依赖）、`internal/publish`（冻结契约与 HTTP 客户端）、`internal/jobs`（单 worker 队列）、`internal/library`（书库扫描/名字清洗）、`internal/store`（JSON 原子写）、`internal/config`、`web/`（`/` 只读播放 + `/library` 维护，无构建链）。生成侧的 `internal/pipeline`、`internal/tts`、`internal/asr`、`internal/llm`、`internal/pdf`、`tools/` 仍在本分支代码中供本地高级命令与客户端复用；`internal/server` 与 `serve` 路径不依赖它们（流水线装配 `newDeps` 只由 `add`/`rebuild` 调用）。
- `docs/` 里：[发布契约](docs/superpowers/specs/2026-12-21-publish-contract.md)（冻结协议事实来源）、[设计文档](docs/superpowers/specs/2026-12-21-studio-player-split-design.md)、[服务端计划](docs/superpowers/plans/2026-12-21-studio-serve.md)、[客户端计划](docs/superpowers/plans/2026-12-21-studio-client.md)、`notes/polyphone.md`（发音结论）、`verify/`（验收记录，日期命名）、`superpowers/specs/2026-11-23-tingshu-design.md` 与 `superpowers/plans/2026-11-23-pipeline.md`（初版设计与计划，历史文档，部分描述已过时）。

## 已知限制

- 单用户私人部署；没有数据库，所有状态落在文件系统；播放位置只在浏览器的 localStorage 里。
- 上传超时与上限是服务端常量（无活动 10 分钟 / 总时限 60 分钟；单文件 512 MiB / 会话 1 GiB / 最多 8 个活跃上传），未纳入 `config.yaml`。
- `sync` 为 `partial` 的章节是图表密集、稿子跳过了部分原文段落的情况；字幕仍可用，只是不做段落级完整高亮。
- 上传中的章节不能播放、不能下架或删除单章；下架章不在播放页书库列表且不可播，需要在 `/library` 恢复。
- 生成、TTS 引擎、ASR、发音改写等能力属于生成侧；本服务端不提供相关接口，也不在播放页展示生成入口。
