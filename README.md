# tingshu（听书）

把 PDF 书做成"说书人"音频的私人听书网站：LLM 把每一章改写成中文口播稿，TTS 合成音频，网页上边听边看讲解稿或原文，文字跟着声音走。

前后端是一个 Go 二进制：`go build` 出 `bin/tingshu`，前端（`web/`）用 `embed` 打进去，运行时不依赖 Node 构建链。

## 功能

- **PDF 导入**：网页 `＋ 导入` 或 `tingshu add`。自动读目录、识别章节和页码，抽取正文与插图；认不出目录时可用 `--pages` 手工给页码范围。
- **懒生成 + 整本生成**：导入只登记章节；点开哪章才生成哪章。导入表单勾选「导入后立刻生成整本」（默认勾选），或点书旁的 `▶ 全书`，把没生成的章节一次性排队。
- **生成进度**：书下面有进度条与文字（第几章/共几章、阶段、配音块数、预计剩余时间），刷新页面也能看到。
- **配音角色可选**：
  - 导入时选音色和语速；
  - 每章右侧的 `↻` 可以换个音色/语速单独重生这一章（只重做配音，原文和稿子复用）；
  - 每本书的默认配音在 `book.json`，单章覆盖在章节的 `meta.json`。
- **播放器**：播放/暂停、进度条、时间、音量 0–200%（弹出层里的垂直滑块，可静音）；字幕逐句跟随；点某句从那里开始播；`看原文` 切到段落视图并显示插图；手机窄屏自动折成两行布局。
- **主题 / PWA**：四套皮肤（紙紅、青苔、靛金、墨瓶），可加入主屏幕。
- **删除书**：书旁的 `删除` 会删掉 PDF、音频和全部生成结果；该书作者目录下没有别的书时，作者目录一起删掉。有任务在跑时拒绝删除。
- **认证**：首次访问带 `?token=` 换签名 cookie，之后靠 cookie。`config.yaml` 里不填 token 时会生成并持久化到 `data/.token`。

## 工作原理

每一章流水线（`internal/pipeline`）：

1. **抽取**（`extracting`）：poppler 抽正文段落和插图。
2. **读图表**（`describing`）：视觉 LLM 给每张图写一句图注（带缓存，重跑不重付）。
3. **写朗读稿**（`narrating`）：LLM 把英文原文改写成中文口播稿（`script.txt`）。
4. **对齐**（`aligning`）：LLM 把稿子的句子对应到原文段落（`align.json`，供原文视图高亮）。
5. **配音**（`synthesizing`）：按句切成 ≤450 字的块送 TTS，拼接成 `audio.mp3`，写 `cues.json`。
6. **字幕对齐**：能返回句边界的引擎（edge）直接用引擎时间；克隆引擎没有边界时，把音频交给 ASR（whisper.cpp）按 token 级时间戳对齐；ASR 不可用或失败时退回静音吸附 / 按字数估算。
7. **打包**：写 `meta.json`（标题、时长、sync 状态、cue_source），记录各步哈希到 `done.json`，输入没变就跳过，实现断点续跑。

一章失败不拖累其他章，最后统一报错。网页任务队列是单 worker 串行（TTS 并发本身是瓶颈）；同一章已有排队/运行中的任务时不会重复建任务，整本任务每章开工前会跳过"在队列里另有单章任务"的章节。

## 数据目录

`data/`（运行时生成，不入库）：

```
data/library/<作者>/<书名>/
  book.json             作者、书名、总时长、默认 tts{engine,voice,rate}
  source.pdf            上传的原始 PDF
  pronounce.json        可选：发音改写表（见下）
  figcache.json         图注缓存
  chapters/NN/
    meta.json           章号、标题、页码、时长、sync、cue_source、章节配音覆盖
    script.txt          朗读稿（TITLE: 行 + 正文）
    cues.json           字幕时间轴 [{"s":秒,"e":秒,"t":"..."}]
    source.json         原文段落 + 图
    align.json          句子→段落对齐
    audio.mp3           合成音频
    done.json           各步骤输入哈希（续跑缓存）
    fig-p<页>-<序号>.png 插图
data/voice/             克隆参考音频（如 mark-12s.mp3、coco-12s.mp3）
data/jobs/              任务记录
data/.token, .secret    认证 token 与 cookie 签名密钥
data/access.log         访问日志
```

`-` 目录名就是侧栏的「作者 → 书 → 章」；没有数据库，删书即删目录。

## 快速开始

依赖：

- Go 1.27（`go.mod` 里是 1.27.1）；依赖已 vendor，`make build` / `make test` 不需要联网。
- poppler：`pdftotext`、`pdfimages`、`pdfinfo`
- `ffmpeg`、`ffprobe`
- Python 3 + `edge-tts`（内置 `edge` 引擎通过 `tools/edge_bridge.py` 调）

```sh
cp config.example.yaml config.yaml     # 按需修改
make build                             # 产出 bin/tingshu
./bin/tingshu serve --config config.yaml
```

首次启动会在日志里打印带 token 的地址，浏览器打开一次即可；不带 token 的请求返回 401。

部署（nginx + 证书 + systemd）见 `deploy/`：`deploy/setup-subdomain.sh`（需要 root）和 `deploy/tingshu.service`（系统级单元）。

## 命令行

所有命令都接受全局 `--config`（默认 `config.yaml`）。

| 命令 | 作用 |
| --- | --- |
| `tingshu serve` | 启动听书网站 |
| `tingshu add <book.pdf>` | 导入 PDF 并登记章节，不生成音频。`--author` / `--title` / `--engine` / `--voice` / `--rate` / `--pages` |
| `tingshu rebuild --book "<作者>/<书名>"` | 重跑一本书或一章（`--chapter N`），`--from figures\|narrate\|align\|tts` 指定从哪步开始 |
| `tingshu verify --book ...` | 按现有产物重算各章 `sync` 状态并打印验收表（不调模型、不合成） |
| `tingshu align-asr --book ... --chapter N` | 对已有音频重跑一次 whisper 强制对齐，重写字幕时间（需要配置 `asr.enabled`） |
| `tingshu toc --book ...` | 打印从 PDF 目录识别出的章号/标题/页码；`--apply` 把英文标题写回空的章节标题，`--force` 覆盖已有标题 |

## TTS 引擎

引擎在 `config.yaml` 的 `tts.engines` 注册；上传/重生时通过 `GET /api/engines` 列出可选音色（引擎+音色摊平成一个下拉）。

| 类型 | 说明 |
| --- | --- |
| `exec` | 子进程协议：`--list-voices` 输出 JSON（`boundaries`/`voices`），`--synth req.json out.mp3` 合成并写 `out.events.json`。内置 `edge` 引擎用的是 `tools/edge_bridge.py`（edge-tts，中文有句边界，可用音色：云希/云健/云扬/晓晓/Andrew）。 |
| `http` | 自定义 HTTP 协议：POST `/voices`、POST `/synthesize`（音频 base64 + events）。 |
| `llama_tts` | 本地克隆引擎，调 llama.cpp 的 `llama-server`：POST `/tts`（multipart，`input`/`lang`/`speaker_ref`/……），每次请求带参考音频做零样本克隆。支持 `speaker_ref`（参考音频，决定音色）、`lang`、`label`。服务端不返回句边界，字幕时间由 ASR/估算得到。 |

说明：

- `llama_tts` 需要外部服务（`llama-server` 加 Qwen3-TTS，通常在另一台带 GPU 的机器的 `127.0.0.1:9931`）；`n_predict` 按字数给足，避免默认 512 帧（约 41 秒）截断。这个服务不在本仓库内。
- 克隆引擎不接受 `speed` 参数，语速统一由流水线拼接后用 `ffmpeg atempo` 处理（会同步缩放 cue 时间）。
- 上传表单和每一章的 `↻` 都能选音色与语速；选中的书级默认写进 `book.json`，章节级覆盖写进该章 `meta.json`。
- 同一本书可以混用不同引擎/音色（章节覆盖）。

## 发音改写（多音字）

中文 TTS 可能把句末助词「地」（de）读成 dì；`data/library/<作者>/<书名>/pronounce.json` 是一个 **整句→改写后整句** 的替换表，只在送进 TTS 前做字符串替换，不改标点、不换句子，字幕显示时还原原文。

- `tools/polyphone_report.py`：扫描稿子里的多音字风险词，定位句子。
- `tools/make_pronounce.py`：用 jieba 词性自动生成"地→的"条目（名词性的"新高地/平地/把地卖了"等由 `NOUN_LEFT` 词表保护，不能改）。
- 注意：这个方法是基于字面的，不是拼音/音素输入；改完发音表后受影响的章节需要重新配音才会生效。背景与教训见 `docs/notes/polyphone.md`。

## 配置

`config.example.yaml` 是完整样例，主要保留配置：

- `addr` / `data_dir` / `auth.token` / `auth.cookie_ttl`
- `llm`：OpenAI 兼容端点（`base_url`、`model`、`vision_model`、`max_tokens`、`temperature`、`timeout`）
- `tts`：`default_engine`、`default_voice`、`default_rate`、`workers`、`engines`（`exec` / `http` / `llama_tts`）
- `asr`：`enabled`、`ssh_host`、`work_dir`、`whisper_cli`、`model`——可选。开启后把音频变成 16k 单声道 wav，`scp` 到 `ssh_host`，跑 `whisper-cli -m <model> -f <wav> -l zh -ojf -of <out>`，取 token 级时间戳对齐（`-l zh` 写死）。
- `limits.upload_mb`、`poppler.*`、`ffmpeg.*`

## 开发与测试

```sh
make test     # go test ./...
make build    # go build -o bin/tingshu ./cmd/tingshu
```

代码结构：`cmd/tingshu`（CLI）、`internal/pipeline`（分章/对齐/合成流水线）、`internal/tts`（引擎）、`internal/asr`（whisper 对齐）、`internal/server`（HTTP 与任务队列）、`internal/library`（书库与导入）、`internal/pdf`、`internal/llm`、`internal/store`、`internal/config`、`web/`（前端）、`tools/`（TTS 桥与稿子工具）。

`docs/` 里：`notes/polyphone.md`（发音结论）、`verify/`（验收记录，日期命名）、`superpowers/`（初版设计与计划，历史文档，部分描述已过时）。

## 已知限制

- 只支持可直接抽文本的 PDF；扫描版没有 OCR。目录识别是启发式，认不出时用 `add --pages`。
- 单用户私人部署；播放位置只在浏览器的 localStorage 里。
- 中文时间轴是句级；无边界引擎依赖 ASR（whisper）实测对齐，ASR 失败时退回估算/静音吸附。
- `sync` 为 `partial` 的章节是图表密集、稿子跳过了部分原文段落的情况（例如某些书的第 3、5、10 章）；字幕仍可用，只是不做段落级完整高亮。
- 克隆引擎、ASR 需要另一台机器上的 llama.cpp / whisper.cpp 服务和 ssh 通道；这些不在本仓库里。
- 生成很慢（LLM 改写 + 逐块 TTS），靠后台任务和进度展示；任务重启后未完成的会标为中断，需重新触发。
