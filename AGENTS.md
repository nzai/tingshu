# tingshu — 开发约束与速查

把 PDF 书做成"说书人"音频的私人听书网站：同一代码库两个部署角色——sh 上的 `tingshu serve`（只读播放页 `/` + 书库维护页 `/library` + 发布/维护 API）和台式机 Windigo 桌面客户端（本地生成 + 试听 + 上架，属于客户端分支，见 `docs/superpowers/plans/2026-12-21-studio-client.md`，尚未合入本服务端分支）。单 Go 二进制 + `web/` 内嵌前端；数据全部落在文件系统上，没有数据库。

## 常用命令

```sh
make build          # 产出 bin/tingshu
make test           # go test ./...（依赖已 vendor，测试不联网）
gofmt -w cmd internal web

./bin/tingshu serve --config config.yaml      # 默认 127.0.0.1:3999；最小配置见 config.example.yaml
./bin/tingshu rebuild --book "<作者>/<书名>" [--chapter N] [--from figures|narrate|align|tts]
./bin/tingshu verify  --book "<作者>/<书名>"
./bin/tingshu toc     --book "<作者>/<书名>" [--apply] [--force]
./bin/tingshu align-asr --book "<作者>/<书名>" --chapter N
```

- Go 1.27（go.mod 1.27.1）。`serve` 只需要 Go 运行时，不需要 poppler/ffmpeg/Python/LLM/TTS/ASR；这些是生成侧（台式机客户端与本地高级命令）的依赖。
- `config.yaml` 不入库（`.gitignore` 已忽略），复制 `config.example.yaml` 改。`config.example.yaml` 是 serve 最小样例（`addr`/`data_dir`/`auth`）；生成侧配置由客户端使用独立的 `studio.yaml`（客户端计划，尚未合入）。**改了配置字段时同步 `config.example.yaml` 和 README。**
- `data/` 是用户内容（书库、章状态、上传会话/暂存、密钥），不入库，不要主动删除。
- `add`/`rebuild`/`verify`/`toc`/`align-asr` 是本地书库的高级/维护命令，目前仍用 `config.yaml` 的生成字段；不是 serve 的生成入口。

## 临时文件与目录

1. 在工作目录根目录下新建 `tmp` 子目录，所有临时代码、临时文件都放在该目录下，不允许放到系统临时文件夹。
2. 任何可能要在工作目录外新建目录或者在外运行测试代码的请求，都要考虑是否能在工作目录内新建一个子目录（尤其是 `tmp` 目录下）来执行。

能放在工作目录内完成的操作，不要申请工作目录外的权限。

## 代码地图

- `cmd/tingshu` — cobra CLI：serve / add / rebuild / verify / align-asr / toc。`newDeps` 只供 `add`/`rebuild` 装配流水线依赖；`serve` 路径不调用 `newDeps`（只用 config/server/web 与前端内嵌资源）。
- `internal/server` — 播放 API（`/api/library`、`/api/chapter`、`/api/audio`、`/api/fig`）、发布 API（`/api/publish/...`，仅 Bearer）、维护 API（`/api/library/admin/...`，cookie/`?token=`/Bearer）、token/cookie 认证、章级状态机、上传暂存与原子替换、`book.json` 重算。无生成依赖。
- `internal/publish` — 两端共用的冻结发布契约：wire 类型与常量（`State*`、`Code*`、`RequiredFiles`、`FileEntry`、`ChapterManifest`、`BeginResponse`、`ChapterStatus`、`BookStatus`、`CommitResponse`、`ErrorResponse`、`APIError`）、`IsAllowedFile`、`ContentHash`、`ValidateManifest`、`BuildManifest` 与 HTTP 客户端 `NewClient`/`BookStatus`/`Begin`/`UploadFile`/`Commit`/`Abort`。契约测试含黄金向量。
- `internal/jobs` — 单 worker 任务队列（`data/jobs/*.json`），由 `internal/server` 抽出供台式机客户端复用；`serve` 不再使用它。
- `internal/library` — 书库扫描、导入、名字清洗（`internal/naming`）。
- `internal/config` — 配置结构与默认值；保留生成字段供 CLI/客户端复用，`serve` 只读取 `addr`/`data_dir`/`auth`（缺失的生成字段按默认值补齐，不做生成校验）。
- `internal/store` — 唯一的 JSON 落盘入口（原子写、编码错误会返回）。
- `internal/pipeline` — 每章生成流水线：抽文/图 → 图注 → 朗读稿 → 对齐 → TTS → 字幕对齐 → 打包。`done.json` 用输入哈希做续跑；`Options.From` 控制从哪步重跑；`Options.SkipChapter` 供整本任务跳过已有单章待办的章。生成侧代码（`internal/server` 不依赖它）。
- `internal/tts` — `Engine` 接口（`ID/Voices/Synth`）与三种实现：`exec` 子进程协议、`http` 远程协议、`llama_tts` 克隆引擎。生成侧。
- `internal/asr` — whisper.cpp 强制对齐（当前实现经 `asr.*` 配置走 ssh/scp；客户端分支计划改成本机 `whisper-cli`，见客户端计划）。生成侧代码（`internal/server` 不依赖它）。
- `internal/llm` — OpenAI 兼容客户端；`finish_reason=length` 时会提高上限重试，三次仍截断返回 `ErrTruncated`，绝不能把半句话落盘。生成侧。
- `internal/pdf` — poppler 封装与目录/章节识别（`plan.go`）。生成侧。
- `web/` — 无构建链的原生 JS/CSS/HTML，`embed` 进二进制。`/` 只读播放，`/library` 书库维护；无导入/生成/重生/任务进度入口。
- `tools/` — `edge_bridge.py`（edge-tts 桥）、`make_pronounce.py`（发音表生成）、`polyphone_report.py`（多音字扫描）。生成侧。

## 必须守住的约定

**发布契约（`internal/publish` + 契约文档）**

- 事实来源是 `docs/superpowers/specs/2026-12-21-publish-contract.md`，可执行形式是 `internal/publish`。契约变更顺序：先改契约文档 → 改共享包与契约测试 → 两端再适配。禁止绕开共享包自行解释、复制或扩展协议类型/哈希/校验。
- 章状态固定为 `absent`/`uploading`/`ready`/`off_shelf`；错误码冻结 `chapter_uploading`、`chapter_off_shelf`、`missing_required_files`；错误体统一 `{"error":"...","detail":[...]}`。
- 必需文件固定为 `meta.json`、`audio.mp3`、`cues.json`、`script.txt`；缺任一不能 commit 成 `ready`（422 `missing_required_files`）；`source.json`、`align.json`、`fig-*.png` 可选。文件必须是第 5 节白名单中的单个 ASCII 文件名。
- 章内容哈希：清单按 `path` 升序的紧凑 JSON 数组（字段顺序 `path`/`sha256`/`size`）的 SHA-256 hex；契约测试必须断言契约文档第 8 节两个黄金向量。不要改算法或字段顺序。
- 状态机：`begin` 立即持久化 `uploading` 并记住上一个稳定状态；`commit` 全部校验通过才置 `ready`；`abort`/校验失败/超时回退到上一稳定状态。无活动超时 10 分钟、总时限 60 分钟（常量可调，语义固定）；服务启动清理残留 `uploading`；旧数据无状态记录按 `ready`。
- 暂存区与书库同文件系统；只有 commit 校验全部通过才原子替换章节目录，失败/abort/超时不得破坏旧版本。任何请求不得写到 `data/library` 之外；书标识、章号、文件名一律校验，非法返回 422。
- `book.json` 由服务端从 `ready` 章的 `meta.json` 推导重算（commit、删除整本、删除单章、下架、恢复时）；客户端不单独上传 `book.json`。
- 发布 API 只用 Bearer；播放页/播放接口用 cookie/`?token=`；维护 API 接受 cookie/`?token=` 或 Bearer。发布接口 401、404、409、422 语义严格按契约。

**播放与维护（`internal/server`）**

- `/api/library` 不列 `absent`/`off_shelf`，`uploading` 列出但禁用并标"上传中"；`/api/chapter`、`/api/audio` 对 `uploading` 返回 409 `chapter_uploading`，对 `off_shelf` 返回 409 `chapter_off_shelf`。
- `uploading` 章节不允许下架、删除单章（409）；删除整本先中止该书所有未完成上传；下架/恢复/删除只走 `/api/library/admin/...`，由 `/library` 页触发。
- 状态与上传会话的 JSON 仍走 `internal/store`；章状态在 `data/state/<作者>/<书名>/<NN>.json`、会话在 `data/uploads/<uploadId>.json`、暂存在 `data/staging/<uploadId>/`；损坏/非规范状态文件隔离到 `.invalid/`。
- `serve` 不得重新引入生成/导入/排队/TTS/ASR 依赖或 `/api/engines`、`/api/build`、`/api/buildall`、`/api/regen`、`/api/jobs`、`/api/job`、旧浏览器上传/删除入口。

**任务队列（`internal/jobs`）**

- 单 worker 串行：TTS 并发本身是瓶颈，别改成并行处理两章。
- 同一章已有排队/运行中的任务时不要新建（`UnfinishedFor`）；排队中的会被升级为强制重跑（`ForceTTSStep`）。
- 整本任务（`Chapter=0`）每章开工前用 `SkipChapter` 检查队列里是否有同章待办（`HasPendingFor`），有则跳过，避免同章生成两遍。
- 进度只通过 `deps.Node` / `Jobs.Progress` 记录；不要重新引入 `state.json`。
- `internal/jobs` 是客户端复用的共享包；`serve` 不再装配它。

**生成侧：数据与缓存、TTS、字幕与发音（serve 不使用，客户端/本地高级命令共用）**

- 所有 JSON 读写走 `internal/store`（`store.Save` 原子写、编码失败报错；`store.Load` 不存在按空处理）。不要手写 `os.WriteFile` 存 JSON。
- `done.json` 的缓存键是输入哈希。`ttsKey = hash(body|voice|rate)`、`chapterKey = hash(text|voice|rate)`——**不要往键里加引擎名或改格式**，否则所有已有书的缓存都会失效、全部重做。要让老数据失效时单独想办法。
- 章节级配音覆盖存在章节 `meta.json` 的 `engine/voice/rate`（空=沿用书的 `book.json`）；`runChapter` 开工时从盘上重读一次覆盖，避免排队期间的修改被旧快照冲掉。
- 渲染时间轴：`cues.json` 为 `{s,e,t}`；无句边界引擎时先尝试 ASR，ASR 不可用/失败才回退静音吸附（`SnapCues`）或按字数估算。`cue_source` 取值 `boundary|estimated|asr`。首句起点必须为 0，末句结束不得超出音频时长。
- `llama_tts` 请求必须带 `n_predict = 5×字数+400`（默认 512 帧≈41 秒，超出的音频会被静默截断），且不能发 `speed`（模型返回 400）。语速由拼接后的 `ffmpeg atempo` 处理，并同步缩放 cue 时间。
- 音色/引擎列表属于生成侧（客户端与本地高级命令）；`serve` 不再提供 `/api/engines`。新增克隆声音 = 参考音频放 `data/voice/` + 在生成侧配置中加一个 `llama_tts` 引擎；不改代码。
- ASR 配置在 `asr.*`：当前本地高级命令仍通过 ssh/scp 调另一台机器上的 whisper.cpp，不在本仓库内；客户端分支计划改为本机调用 `whisper-cli`（见客户端计划）。`align-asr` 只重排字幕时间，不动音频。
- `pronounce.json` 是整句→整句的替换表，只在合成前应用、字幕显示时还原；`tools/make_pronounce.py` 生成时**绝不能把名词性"地"改成"的"**（`高地/平地/把地卖了` 等在 `NOUN_LEFT` 与介词判断保护里）。改了发音表后，受影响的章节需要重新配音才生效。
- 旧消息里出现过的 `"地→的"` 误改已经清理过一次；不要再把"语速"当规则（语速因人因场景而异）。

**目录识别（`internal/pipeline/plan.go`）**

- `ParseTOC` 扫描前 30 页，只解析"像目录的页"（含 `Contents` 或 ≥3 条编号行；目录从第一页命中页连成一片到最后一页命中页后两页），支持 `CHAPTER n Title page`、无 `CHAPTER` 的 `n Title page`、折行标题；`ParseTOC` 失败才回退 `detectByHeadings`（只收章号+标题，支持 `SECTION n`，同章号去重）。改完用 `tingshu toc --book ...` 核对，可参考 `internal/pipeline/testdata/wizard_toc.txt` 和 `toc_num_test.go`。
- 章节页码偏移优先 `detectOffset`（页眉 `CHAPTER n ... page`），失败再用页脚裸页码投票 `detectOffsetByPageNumber`。

**前端（`web/`）**

- 没有打包步骤，改完重新 `make build` 并重启服务；服务对所有资源设 `no-store`（避免手机 Safari 缓存旧 JS）。
- `/` 是只读播放页：不放导入、生成、重生、任务进度、删除/下架/维护入口；`uploading` 章列出但禁用并标"上传中"，`absent`/`off_shelf` 不显示；只有 `ready` 章才可恢复/播放。
- `/library` 是独立书库维护页：列状态、删除整本/单章、下架/恢复；`uploading` 章按钮禁用；操作前确认；只调用 `/api/library/admin/...`。
- 音频初始化 Web Audio 图后才支持 0–200% 音量（`<audio>.volume` 上限 1）；真正可播（`canplay`）之前用遮罩盖住正文，避免"文字在滚但没声音"。
- 任务进度轮询、音色列表、生成按钮等属于客户端侧；不要在前端播放页重新引入 `/api/jobs` 轮询或伪造进度。

## 测试

- `make test` 是唯一要求的测试入口，不联网；测试用 fake 引擎/本地 HTTP 服务/临时目录，不要引入真实 LLM/TTS/ASR 网络调用。
- 契约测试（含两个黄金内容哈希向量）在 `internal/publish`；共享队列测试在 `internal/jobs`；服务端发布/维护/状态机/播放测试在 `internal/server`；页面静态断言在 `web/*_test.go`（播放页无生成/维护入口、`/library` 只做维护、上传中/恢复状态保护）；配置测试在 `internal/config`（最小 serve 配置可加载、`config.example.yaml` 可加载且为 serve-only）。
- 改完至少跑：`gofmt -l cmd internal web`（无输出）、`make test`、`make build`。
- 端到端验收用 `tingshu verify --book ...`（不调模型、不合成）；它只重算 `sync` 并写回 `meta.json`。

## 部署 / 外部依赖

- `deploy/tingshu.service` 是系统级 systemd 单元（不用 `--user`：这台机器 peter 没有 user session bus）；`deploy/setup-subdomain.sh` 配 nginx + certbot（需 root）。
- 服务只监听 `config.addr`（默认 `127.0.0.1:3999`）。token/cookie 密钥持久化在 `data/.token`、`data/.secret`，别删；`data/.token` 的值也是客户端发布用的 Bearer token。
- 生产环境必须 HTTPS：发布接口与维护 API 的 Bearer token 不能走明文；仅本机调试可放宽为 HTTP。
- `serve` 不依赖 LLM、TTS、ASR、poppler、ffmpeg、ssh 隧道或任务队列。生成侧的外部依赖（poppler/ffmpeg/Python+edge-tts、`llama-server`、本机 whisper、本地 LLM 网关）属于台式机客户端/本地高级命令；`llama_tts` 与 ASR 不可用时必须明确报错，不要静默失败。
- 客户端（Windigo、`cmd/studio`、`studio.yaml`、本机 ASR、Windows 依赖）由 `docs/superpowers/plans/2026-12-21-studio-client.md` 实现，尚未合入本分支；与本分支合并时按设计文档取并集，不改 `internal/publish`、`internal/jobs` 公共 API。
- 文档：`README.md` 是当前事实来源；发布契约是 `docs/superpowers/specs/2026-12-21-publish-contract.md`（协议唯一事实来源）；设计和两端计划在 `docs/superpowers/specs/2026-12-21-studio-player-split-design.md`、`docs/superpowers/plans/2026-12-21-studio-serve.md`、`docs/superpowers/plans/2026-12-21-studio-client.md`；`docs/notes/polyphone.md` 是多音字教训；`docs/verify/` 是验收记录；`docs/superpowers/specs/2026-11-23-tingshu-design.md` 与 `plans/2026-11-23-pipeline.md` 是 2026-11-23 初版设计与计划（历史，部分已过时）。
