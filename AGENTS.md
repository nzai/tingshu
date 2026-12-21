# tingshu — 开发约束与速查

把 PDF 书做成"说书人"音频的私人听书网站。单 Go 二进制 + `web/` 内嵌前端；流水线与数据全部落在文件系统上，没有数据库。

## 常用命令

```sh
make build          # 产出 bin/tingshu
make test           # go test ./...（依赖已 vendor，测试不联网）
gofmt -w cmd internal web

./bin/tingshu serve --config config.yaml      # 默认 127.0.0.1:3999
./bin/tingshu rebuild --book "<作者>/<书名>" [--chapter N] [--from figures|narrate|align|tts]
./bin/tingshu verify  --book "<作者>/<书名>"
./bin/tingshu toc     --book "<作者>/<书名>" [--apply] [--force]
./bin/tingshu align-asr --book "<作者>/<书名>" --chapter N
```

- Go 1.27（go.mod 1.27.1）。外部命令：poppler（pdftotext/pdfimages/pdfinfo）、ffmpeg/ffprobe；用 `edge` 引擎时还需要装了 `edge-tts` 的 Python。
- `config.yaml` 不入库（`.gitignore` 已忽略），复制 `config.example.yaml` 改。**改了配置字段时同步 `config.example.yaml` 和 README。**
- `data/` 是用户内容（书库、音频、任务、密钥），不入库，不要主动删除。

## 临时文件与目录

1. 在工作目录根目录下新建 `tmp` 子目录，所有临时代码、临时文件都放在该目录下，不允许放到系统临时文件夹。
2. 任何可能要在工作目录外新建目录或者在外运行测试代码的请求，都要考虑是否能在工作目录内新建一个子目录（尤其是 `tmp` 目录下）来执行。

能放在工作目录内完成的操作，不要申请工作目录外的权限。

## 代码地图

- `cmd/tingshu` — cobra CLI：serve / add / rebuild / verify / align-asr / toc。`newDeps` 是唯一装配 Deps 的地方，三个命令共用。
- `internal/pipeline` — 每章流水线：抽文/图 → 图注 → 朗读稿 → 对齐 → TTS → 字幕对齐 → 打包。`done.json` 用输入哈希做续跑；`Options.From` 控制从哪步重跑；`Options.SkipChapter` 供整本任务跳过已有单章待办的章。
- `internal/tts` — `Engine` 接口（`ID/Voices/Synth`）与三种实现：`exec` 子进程协议、`http` 远程协议、`llama_tts` 克隆引擎。
- `internal/asr` — whisper.cpp 强制对齐：本机转 16k wav → `scp` 到 `asr.ssh_host` → `whisper-cli -ojf` → 取 token 级时间戳 → Smith-Waterman 对齐稿子句子。
- `internal/server` — HTTP API、token/cookie 认证、单 worker 任务队列（`data/jobs/*.json`）。
- `internal/library` — 书库扫描、导入、名字清洗（`internal/naming`）。
- `internal/pdf` — poppler 封装与目录/章节识别（`plan.go`）。
- `internal/llm` — OpenAI 兼容客户端；`finish_reason=length` 时会提高上限重试，三次仍截断返回 `ErrTruncated`，绝不能把半句话落盘。
- `internal/store` — 唯一的 JSON 落盘入口（原子写、编码错误会返回）。
- `web/` — 无构建链的原生 JS/CSS/HTML，`embed` 进二进制。
- `tools/` — `edge_bridge.py`（edge-tts 桥）、`make_pronounce.py`（发音表生成）、`polyphone_report.py`（多音字扫描）。

## 必须守住的约定

**数据格式与缓存**

- 所有 JSON 读写走 `internal/store`（`store.Save` 原子写、编码失败报错；`store.Load` 不存在按空处理）。不要手写 `os.WriteFile` 存 JSON。
- `done.json` 的缓存键是输入哈希。`ttsKey = hash(body|voice|rate)`、`chapterKey = hash(text|voice|rate)`——**不要往键里加引擎名或改格式**，否则所有已有书的缓存都会失效、全部重做。要让老数据失效时单独想办法。
- 章节级配音覆盖存在章节 `meta.json` 的 `engine/voice/rate`（空=沿用书的 `book.json`）；`runChapter` 开工时从盘上重读一次覆盖，避免排队期间的修改被旧快照冲掉。
- 渲染时间轴：`cues.json` 为 `{s,e,t}`；无句边界引擎时先尝试 ASR，ASR 不可用/失败才回退静音吸附（`SnapCues`）或按字数估算。`cue_source` 取值 `boundary|estimated|asr`。首句起点必须为 0，末句结束不得超出音频时长。

**任务队列（`internal/server/jobs.go`）**

- 单 worker 串行：TTS 并发本身是瓶颈，别改成并行处理两章。
- 同一章已有排队/运行中的任务时不要新建（`UnfinishedFor`）；排队中的会被升级为强制重跑（`ForceTTSStep`）。
- 整本任务（`Chapter=0`）每章开工前用 `SkipChapter` 检查队列里是否有同章待办（`HasPendingFor`），有则跳过，避免同章生成两遍。
- 进度只通过 `deps.Node` / `Jobs.Progress` 记录；不要重新引入 `state.json`。

**TTS**

- `llama_tts` 请求必须带 `n_predict = 5×字数+400`（默认 512 帧≈41 秒，超出的音频会被静默截断），且不能发 `speed`（模型返回 400）。语速由拼接后的 `ffmpeg atempo` 处理，并同步缩放 cue 时间。
- `/api/engines` 返回引擎及音色，克隆引擎的 voice id 固定 `clone`，显示名用引擎的 `label`。新增克隆声音 = 参考音频放 `data/voice/` + 在 config 中加一个 `llama_tts` 引擎；不改代码。
- 改章节配音后缓存键随之变化；还没生成音频的章节由整本任务补齐；有任务在跑时不要删书（`handleDeleteBook` 拒绝）。

**字幕与发音**

- ASR 配置在 `asr.*`：通过 ssh/scp 调另一台机器上的 whisper.cpp，不在本仓库内。`align-asr` 只重排字幕时间，不动音频。
- `pronounce.json` 是整句→整句的替换表，只在合成前应用、字幕显示时还原；`tools/make_pronounce.py` 生成时**绝不能把名词性"地"改成"的"**（`高地/平地/把地卖了` 等在 `NOUN_LEFT` 与介词判断保护里）。改了发音表后，受影响的章节需要重新配音才生效。
- 旧消息里出现过的 `"地→的"` 误改已经清理过一次；不要再把"语速"当规则（语速因人因场景而异）。

**目录识别（`internal/pipeline/plan.go`）**

- `ParseTOC` 扫描前 30 页，只解析"像目录的页"（含 `Contents` 或 ≥3 条编号行；目录从第一页命中页连成一片到最后一页命中页后两页），支持 `CHAPTER n Title page`、无 `CHAPTER` 的 `n Title page`、折行标题；`ParseTOC` 失败才回退 `detectByHeadings`（只收章号+标题，支持 `SECTION n`，同章号去重）。改完用 `tingshu toc --book ...` 核对，可参考 `internal/pipeline/testdata/wizard_toc.txt` 和 `toc_num_test.go`。
- 章节页码偏移优先 `detectOffset`（页眉 `CHAPTER n ... page`），失败再用页脚裸页码投票 `detectOffsetByPageNumber`。

**前端（`web/`）**

- 没有打包步骤，改完重新 `make build` 并重启服务；服务对所有资源设 `no-store`（避免手机 Safari 缓存旧 JS）。
- 音频初始化 Web Audio 图后才支持 0–200% 音量（`<audio>.volume` 上限 1）；真正可播（`canplay`）之前用遮罩盖住正文，避免"文字在滚但没声音"。
- 书库任务进度来自 `/api/jobs` 的 2 秒轮询，显示的是真实 `frac`/ETA；不要在前端伪造进度。

## 测试

- `make test` 是唯一要求的测试入口；测试用 fake 引擎/本地 HTTP 服务，不要引入真实 LLM/TTS 网络调用。
- 改完至少跑：`gofmt -l cmd internal web`、`make test`、`make build`。
- 端到端验收用 `tingshu verify --book ...`（不调模型、不合成）；它只重算 `sync` 并写回 `meta.json`。

## 部署 / 外部依赖

- `deploy/tingshu.service` 是系统级 systemd 单元（不用 `--user`：这台机器 peter 没有 user session bus）；`deploy/setup-subdomain.sh` 配 nginx + certbot（需 root）。
- 服务只监听 `config.addr`（默认 `127.0.0.1:3999`）。token/cookie 密钥持久化在 `data/.token`、`data/.secret`，别删。
- 可选外部依赖（不在本仓库）：GPU 机器上的 `llama-server`（Qwen3-TTS，克隆引擎的 `/tts` 在 `127.0.0.1:9931`）与 `whisper.cpp`（ASR，经 ssh/scp 调用）。没启动时克隆引擎/ASR 会失败并明确报错；不要让它静默失败。
- 文档：`README.md` 是当前事实来源；`docs/superpowers/` 是 2026-11-23 的初版设计与计划（历史，部分已过时）；`docs/notes/polyphone.md` 是多音字教训；`docs/verify/` 是验收记录。
