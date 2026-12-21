# Windigo 桌面客户端（tingshu studio）实施计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use subagent-driven-development (recommended) or executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 在台式机（Windows 11）交付 `cmd/studio` 的 Windigo 原生桌面客户端：本机书库、PDF 导入、书级/章节级配音设置、单 worker 本地生成/重生与真实进度、简化试听（播放/暂停/拖动/歌词式文字）、整本上架（摘要确认、按章增量、真实字节进度、失败重试）与环境自检。

**Architecture:** 同一代码库两个部署角色，本计划只改客户端一侧。新增 `cmd/studio`（Windigo 纯 Go Win32 GUI，windows-only 文件 + 非 Windows stub）与 `internal/studio/*`（`config`、核心服务 `studio`、`envcheck`、`publisher`、`player`，全部 platform-independent，可在 sh 上单测）。生成完全复用 `internal/pipeline`、`internal/tts`、`internal/asr`（改为本机 `exec.CommandContext` 调 `whisper-cli`）；任务队列用公共 base 抽出的 `internal/jobs`；上架只通过公共 base 冻结的 `internal/publish.Client` 按章增量上传。

**Tech Stack:** Go 1.27.1（`go.mod` 1.27.1、vendor、测试不联网）、`github.com/rodrigocfd/windigo`（v0.2.7+，纯 Go Win32 syscall，无 CGo）、Windows MCI（`winmm.dll` 的 `mciSendStringW`）播放/seek、`internal/publish`、`internal/jobs`、`internal/pipeline`、`internal/tts`、`internal/asr`、`internal/library`、`internal/store`、`internal/pdf`、`internal/llm`、`github.com/spf13/cobra`（`cmd/tingshu` 维护子命令）。

**Spec:** `docs/superpowers/specs/2026-12-21-studio-player-split-design.md`（2026-12-21；契约 5.3/5.4 与规则已冻结）与 `docs/superpowers/specs/2026-12-21-publish-contract.md`（独立契约文档；协议细节与黄金向量以该文档为准）

## Global Constraints

- **Go 1.27**（`go.mod` 为 1.27.1）；`go.mod` 依赖已 vendor，`make test` / `make build` 不需要联网；测试用 fake 引擎、本地 `httptest` 假服务、临时假可执行文件，不引入真实 LLM/TTS/ASR 网络调用。
- **客户端形态**：台式机客户端是 `github.com/rodrigocfd/windigo` 编译出的单个 Windows exe，纯 Go Win32 GUI，**无 CGo、无 WebView2、无 Node、无 Wails/Electron**；双击打开有窗口、无命令行黑框（`-ldflags "-s -w -H=windowsgui"`）。Windigo 相关代码只放在 `//go:build windows` 文件中，并提供 `//go:build !windows` 的 stub，保证 sh 上 `gofmt -l cmd internal web`、`make test`、`make build` 仍通过。Windows 依赖在台式机上 `go get` 获取，`go mod vendor` 提交；代理地址只在执行命令时临时设置，**不写入仓库/配置/Makefile**。
- **分支与基线**：客户端分支从含 `internal/publish`（含 wire 类型、章内容哈希、校验、HTTP Client 与契约一致性测试/黄金向量）和 `internal/jobs`（原 `internal/server/jobs.go` 原样迁移，`NewJobs(stateDir string, run func(context.Context, *Job)) *Jobs` 及现有方法、`Job` 字段不变）的公共 base 起。该公共 base 由服务端计划 `docs/superpowers/plans/2026-12-21-studio-serve.md` 的 Task 1–3 交付：先实现并合入 `main`，客户端与服务端两个分支再从该 `main` 建分支并 import 这两个包。**两个包的 API 已冻结，本计划只引用，不改名、不另行定义协议类型**。
- **契约事实来源**：所有协议细节（路径、字段、错误码、状态、超时与黄金向量）以 `docs/superpowers/specs/2026-12-21-publish-contract.md` 为准；本计划中的接口摘要是实现提示，若与契约文档冲突，以契约文档为准。契约变更顺序：先改契约文档 → 改公共 base 共享包与契约测试 → 两端再适配。
- **无数据库**：所有状态落在文件系统，JSON 读写一律走 `internal/store`（`store.Save` 原子写、`store.Load` / `store.LoadErr`）；沿用 `data/library/<作者>/<书名>/...` 完整草稿布局（`book.json`、`source.pdf`、`pronounce.json`、`figcache.json`、`chapters/NN/{meta.json, script.txt, cues.json, source.json, align.json, audio.mp3, done.json, fig-*.png}`）。
- **缓存键不变**：`done.json` 的 `ttsKey = hash(body|voice|rate)`、`chapterKey = hash(text|voice|rate)`（`internal/pipeline` 既有实现），不加入引擎名或新字段。
- **配音覆盖语义**：章节级覆盖存在 `chapters/NN/meta.json` 的 `engine/voice/rate`（空 = 沿用 `book.json` 的 `tts`）；`runChapter` 开工时从盘上重读覆盖；改章节配音只写覆盖，不手写 `done.json`。
- **任务队列（`internal/jobs`）**：单 worker 串行，不并行两章；同一章已有排队/运行中任务不新建（`UnfinishedFor`），排队中的用 `ForceTTSStep` 升级为从 tts 重跑；整本任务（`Chapter=0`）每章开工前用 `SkipChapter` 调 `HasPendingFor(book, num, job.ID)` 跳过有同章待办的章；进度只通过 `Jobs.Progress` 记录；不重新引入 `state.json`。
- **ASR 改本机**：`internal/asr.Runner` 用 `exec.CommandContext` 本机调用 `whisper-cli`（输入经 `ffmpeg` 转 16k 单声道 wav），**去掉 `ssh_host`、ssh/scp**；不再依赖 ssh 隧道。客户端只主动外连本机服务（本地 LLM 网关、`llama_tts` `127.0.0.1:9931`、本机 whisper）与 sh 的发布接口；不监听、不暴露公网端口。
- **冻结发布契约（只引用 `internal/publish` 的符号）**：`StateAbsent/StateUploading/StateReady/StateOffShelf`、`CodeChapterUploading/CodeChapterOffShelf/CodeMissingRequiredFiles`、`RequiredFiles`、`FileEntry{Path,SHA256,Size}`、`ChapterManifest{Hash,Files}`、`BeginResponse{UploadID,State}`、`ChapterStatus{Num,State,Hash}`、`BookStatus{Author,Title,Chapters}`、`CommitResponse{State,Hash}`、`ErrorResponse{Error,Detail}`、`APIError{StatusCode,Code,Detail}`；`IsAllowedFile(name) bool`、`ContentHash(files) (string,error)`、`ValidateManifest(files) error`、`BuildManifest(chapterDir) (ChapterManifest,error)`；`NewClient(baseURL, token string) *Client`、`(*Client).BookStatus(ctx, author, title) (*BookStatus,error)`、`(*Client).Begin(ctx, author, title string, num int, m ChapterManifest) (*BeginResponse,error)`、`(*Client).UploadFile(ctx, uploadID string, e FileEntry, r io.Reader, onBytes func(sent int64)) error`、`(*Client).Commit(ctx, uploadID string) (*CommitResponse,error)`、`(*Client).Abort(ctx, uploadID string) error`。
- **上架规则**：按章增量（本地内容哈希 = 服务端章哈希则跳过；未变化的 `off_shelf` 章跳过并保持下架；新增/变化章上传后 `ready`）；manifest 必需 `meta.json`/`audio.mp3`/`cues.json`/`script.txt`（缺则 422 `missing_required_files` 且不可能 `ready`），`source.json`/`align.json`/`fig-*.png` 可选；不传 `book.json`（服务端从各章 `meta.json` 推导总时长）；整本上架前先给"可上架 X/Y 章，跳过 Z 章"摘要并让用户确认；只上传必需文件齐全且该章当前**没有生成任务在跑**的章节；上传中章节服务端不可播（409 `chapter_uploading`），commit 成功即 `ready`。
- **客户端范围**：不做删除/下架的服务端 UI（服务端书库维护只在 sh 的 `/library` 页）；本地核心服务提供删除本机草稿的方法但 UI 不暴露。试听只有播放/暂停、可拖动进度条、歌词式文字（按 `cues.json` 当前句高亮 + 前后若干句）；**不做**原文视图、段落高亮、主题、PWA、整章全文滚动。设置页只做只读配置摘要（改 `studio.yaml` 后重启生效）。
- **传输与认证**：生产用 HTTPS；仅本机 loopback 调试允许 HTTP（`server.allow_insecure_http: true` 或 loopback 主机）。发布认证用 `Authorization: Bearer <token>`（token 即 sh 上 `data/.token`），客户端配置 `studio.yaml` 保存 `server.url` + `server.token`。
- **临时文件**：运行期临时目录用配置 `tmp_dir`（默认 `./tmp`，工作目录内）；单元测试沿用仓库现有 `t.TempDir()` 写法。临时文件与探针不落到系统临时目录。
- **每个任务结束提交一次**（`git add` 该任务文件并 `git commit`，消息见各任务末步）；不改 `internal/publish`、`internal/jobs` 的公共 API——若确需改动，先回公共 base 改包并补契约测试，再 rebase 客户端分支。

## Review Focus

1. **含中文、空格或超长路径的 Windows 路径**（`data_dir`、`<作者>/<书名>`、PDF 文件名、`audio.mp3` 路径）：导入/读写 JSON/调 `ffmpeg`/`whisper-cli` 必须 `exec.Command` 逐参数传递（不拼 shell 字符串），YAML 单引号保留反斜杠；MCI `open` 必须用带引号路径的 `mciSendStringW`。期望：中文书名目录下导入、生成、试听、上架都成功，而不是子进程解析错乱或 MCI 打不开文件。
2. **外部进程/服务缺失、拒绝连接或卡住**（poppler、ffmpeg、python+edge-tts、`llama-server` 9931、本机 whisper、本地 LLM 网关、sh）：环境自检每项独立超时（默认 5s）并返回可读原因；生成/重生失败时章节保持未生成、任务 `Phase=failed` 且 `Err` 明确，不静默产出空文件或永远转圈。
3. **拖动进度条到边界、句间空隙或末句之后**：`Seek` 后音频位置与歌词当前行立即一致，位置夹在 `[0, 时长]`；`PositionToLine` 按 `[Start, 下一句 Start)` 归属、句间空隙归前一句、超出末句保持末句、空 cues 返回 -1、早于首句返回 -1；播到结尾后 `Tick` 把播放状态置为暂停，再按播放从 0 开始。
4. **上传中断/校验失败/状态残留**（断网、401、409、422、客户端崩溃留下服务端 `uploading`）：单文件 PUT 瞬时错误有限重试（3 次），重试耗尽或 commit 失败必须 best-effort `Abort` 并回退旧状态；401 提示 token 与 sh `data/.token` 不一致；422 `missing_required_files` 在 Plan 阶段就跳过不上传；再次上架先重新 `Plan`，只重传变化/失败章节，未变化章节和未变化 `off_shelf` 章不触发任何写请求。
5. **生成与上架并发、Windigo 线程模型**：某章有单章任务或整本任务（`Chapter=0`，用 `Cur` 判断尚未轮到的章）在跑时，`Plan` 和 `Publish` 开始每章前都跳过该章；所有控件读写只在 UI 线程（事件回调或 `wnd.UiThread(func(){...})`）执行，后台 goroutine 只跑服务/上传/探测并通过 `UiThread` 回投结果；关窗后停止 ticker 并 `Close` 播放器，避免退出卡死或跨线程崩溃。

## 文件结构（本计划新增 / 修改）

```
config.studio.example.yaml              新增：客户端样例配置（Windows 路径、本机 LLM/TTS/ASR、server.url/token）
config.example.yaml                     修改：asr 块改为本机字段（去掉 ssh_host/work_dir），注明客户端配置见 studio
.gitignore                              修改：忽略 studio.yaml
Makefile                                修改：新增 build-studio（sh 上交叉构建 tmp/studio.exe 用于校验）
cmd/studio/main.go                      新增：解析 --config（默认 studio.yaml），调用 winui.Run
internal/winui/run_windows.go           新增：Windigo 真实入口与全部界面（后续按页面拆 *_windows.go）
internal/winui/run_other.go             新增：非 Windows stub，Run 返回 error
internal/winui/tags_test.go             新增：扫描 windigo import 必须带 //go:build windows
internal/winui/run_other_test.go        新增：!windows 下 stub 行为
internal/winui/page_*_windows.go        新增（Task 7）：书库/导入/试听/上架/设置/自检页面
cmd/tingshu/main.go 等                  修改：新增 --studio-config（默认 studio.yaml）；add/rebuild/toc/verify/align-asr 改用 studio 配置
internal/config/config.go               修改：ASR 结构改本机字段（WhisperCLI/Model/Lang/Threads/TmpDir），加 ApplyDefaults
internal/asr/runner.go                  修改：本机 exec.CommandContext 调 whisper-cli（去掉 ssh/scp/WorkDir）
internal/asr/runner_test.go             新增：helper-process 假 ffmpeg/whisper-cli 测试
internal/studio/config/config.go        新增：package studiocfg，Config + Load + 默认值 + 校验
internal/studio/config/config_test.go   新增：默认值、校验、样例可加载
internal/studio/deps.go                 新增：BuildDeps（cmd/tingshu 与 studio 共用装配）
internal/studio/service.go              新增：Service、Library/Book 视图、LastJob、任务键
internal/studio/import.go               新增：ImportPDF（复用 library.Import + pipeline.EnsureChapters）
internal/studio/settings.go             新增：SetBookTTS / SetChapterTTS（meta.json 覆盖）
internal/studio/jobs.go                 新增：runBuild、StartChapter / RegenChapter / StartBook、ChapterBusy
internal/studio/delete.go               新增：DeleteDraft（仅核心服务，UI 不用）
internal/studio/*_test.go               新增：fake PDF/LLM/TTS + 真实 ffmpeg 的本地单测
internal/studio/envcheck/check.go       新增：环境自检（poppler/ffmpeg/edge-tts/llama_tts/whisper/llm/server）
internal/studio/envcheck/check_test.go  新增：httptest + 临时假文件 + 注入 Command
internal/studio/publisher/publisher.go  新增：Publisher、Plan/Publish、ExplainError、状态常量
internal/studio/publisher/*_test.go     新增：httptest 假发布服务（按冻结契约）+ 测试
internal/studio/player/cues.go          新增：Cue 别名、PositionToLine、LineWindow
internal/studio/player/script.go        新增：LoadChapter（cues.json/meta.json/audio.mp3 检查）
internal/studio/player/controller.go    新增：Player 接口、Controller、State
internal/studio/player/audio_windows.go 新增：MCI Player 实现（windows-only）
internal/studio/player/audio_other.go   新增：无音频 stub（!windows）
internal/studio/player/*_test.go         新增：纯函数表测试 + fake Player 控制器测试
README.md / AGENTS.md                   修改：客户端、配置、Windows 依赖安装、开发流程与验证
```

公共 base 的冻结依赖（由服务端计划 Task 1–3 交付并合入 `main`；不在本计划修改）：

- `internal/publish`：见 Global Constraints 的符号清单（含 HTTP 客户端 `NewClient`/`BookStatus`/`Begin`/`UploadFile`/`Commit`/`Abort` 与契约文档黄金向量测试）；只用作类型、`BuildManifest`/`ValidateManifest`、HTTP Client。
- `internal/jobs`：`jobs.NewJobs(stateDir string, run func(context.Context, *jobs.Job)) *jobs.Jobs`；`*jobs.Job` 字段 `ID/Book/Chapter/From/Phase/Done/Err/Updated/Cur/Total/Sub/SubTotal/Frac/Started/ETA/Elapsed/Running`；方法 `Start(book string, chapter int, from string) *Job`、`Progress(job *Job, phase string, cur, total, sub, subTotal int)`、`UnfinishedFor(book string, chapter int) *Job`、`ForceTTSStep(id string)`、`HasUnfinishedFor(book string) bool`、`Forget(book string)`、`HasPendingFor(book string, chapter int, excludeID string) bool`、`Get(id string) (*Job, bool)`、`Active() []*Job`、`Finish(job *Job, err error)`。`Job.Book` 用书 id `"<作者>/<书名>"`，整本任务 `Chapter=0`。

---

### Task 1: 工程基础、Windigo 依赖与双平台构建骨架

**Files:**
- Modify: `go.mod`, `go.sum`, `vendor/`（执行 `go get` + `go mod vendor` 的产物）
- Modify: `Makefile`（新增 `build-studio` 目标）
- Create: `cmd/studio/main.go`
- Create: `internal/winui/run_windows.go`, `internal/winui/run_other.go`
- Test: `internal/winui/tags_test.go`, `internal/winui/run_other_test.go`

**Interfaces:**
- Consumes: 公共 base 的 `internal/publish`、`internal/jobs`（本任务只校验存在，不改动）；Windigo 文档确认的 API：`ui.NewMain(ui.OptsMain().Title(...).Center(true).Size(ui.Dpi(w,h)).Style(...))`、`wnd.RunAsMain() int`（阻塞到窗口关闭）、控件构造 `ui.NewStatic/NewButton/NewEdit/NewComboBox/NewListView/NewProgressBar/NewTrackbar(wnd, ui.OptsXxx()...)`、事件 `btn.On().BnClicked(func(){})`、`wnd.On().WmCreate(func(ui.WmCreate) int)`、跨 goroutine 回 UI 线程 `wnd.UiThread(func(){})`（同步 SendMessage，只允许在 UI 线程碰控件）、`ui.MsgOkCancel(wnd.Hwnd(), title, caption, body, okText)`、原生文件框用 `win.CoInitializeEx` + `winsh.IFileOpenDialog`（`Show(wnd.Hwnd())`）。
- Produces:
  - `func winui.Run(cfgPath string) error`（windows：建窗并运行消息循环；!windows：返回错误）。
  - `func NewPlayer() player.Player` 之外的 UI 入口（Task 7 在 `internal/winui` 内替换 `Run` 的实现，签名不变）。
  - `cmd/studio` 可执行入口：`studio.exe [--config studio.yaml]`。
  - Makefile 目标 `build-studio`：`GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w -H=windowsgui" -o bin/studio.exe ./cmd/studio`。

- [ ] **Step 1: 确认公共 base 与分支**

在同时含 `internal/publish` 与 `internal/jobs` 的 base 提交上建客户端分支：

```sh
ls internal/publish internal/jobs
go doc github.com/nzai/tingshu/internal/publish
git switch -c studio-client
```

Expected: 两个目录存在且 `go doc` 打印出冻结的 `Client` / `BuildManifest` / `RequiredFiles`；当前分支为 `studio-client`。

- [ ] **Step 2: 获取 Windigo 并 vendor**

（网络仅此命令需要；代理只写在本次命令的环境变量里，不写入任何文件。）

```sh
HTTPS_PROXY=http://127.0.0.1:20000 HTTP_PROXY=http://127.0.0.1:20000 go get github.com/rodrigocfd/windigo@v0.2.7
go mod vendor
grep -n 'windigo' go.mod
```

Expected: `go.mod` 的 `require` 出现 `github.com/rodrigocfd/windigo v0.2.7`（或 `@latest` 解析到的版本）；`vendor/github.com/rodrigocfd/windigo/{ui,win,co,x/winsh}` 存在；`git status` 只多出 `go.mod`、`go.sum`、`vendor/`。

- [ ] **Step 3: 写构建标签守卫与 stub 测试（先失败）**

`internal/winui/tags_test.go`：

```go
package winui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindigoImportsAreWindowsTagged(t *testing.T) {
	for _, dir := range []string{".", filepath.Join("..", "..", "cmd", "studio")} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("读目录 %s: %v", dir, err)
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
				continue
			}
			raw, _ := os.ReadFile(filepath.Join(dir, e.Name()))
			src := string(raw)
			if !strings.Contains(src, `"github.com/rodrigocfd/windigo`) {
				continue
			}
			if !strings.HasPrefix(src, "//go:build windows\n") {
				t.Errorf("%s 引用了 windigo 但首行不是 //go:build windows", filepath.Join(dir, e.Name()))
			}
		}
	}
	for _, f := range []string{"run_windows.go", "run_other.go"} {
		if _, err := os.Stat(f); err != nil {
			t.Errorf("缺少 %s: %v", f, err)
		}
	}
	if _, err := os.Stat(filepath.Join("..", "..", "cmd", "studio", "main.go")); err != nil {
		t.Errorf("缺少 cmd/studio/main.go: %v", err)
	}
}
```

`internal/winui/run_other_test.go`（`//go:build !windows`）：

```go
package winui

import (
	"strings"
	"testing"
)

func TestRunIsStubOffWindows(t *testing.T) {
	err := Run("studio.yaml")
	if err == nil || !strings.Contains(err.Error(), "Windows") {
		t.Fatalf("非 Windows 上 Run 应返回明确错误，得到 %v", err)
	}
}
```

- [ ] **Step 4: 运行测试确认失败**

Run: `go test ./internal/winui`
Expected: FAIL，`缺少 run_windows.go`、`缺少 run_other.go`、`缺少 cmd/studio/main.go`（编译也可能先因缺少 `Run` 报错）。

- [ ] **Step 5: 实现入口、stub、Windigo 最小骨架与 Makefile 目标**

`cmd/studio/main.go`（无 build tag，只依赖 `winui`）：

```go
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/nzai/tingshu/internal/winui"
)

func main() {
	cfgPath := flag.String("config", "studio.yaml", "客户端配置文件")
	flag.Parse()
	if err := winui.Run(*cfgPath); err != nil {
		fmt.Fprintln(os.Stderr, "studio:", err)
		os.Exit(1)
	}
}
```

`internal/winui/run_other.go`（`//go:build !windows`）：

```go
package winui

import "errors"

func Run(string) error {
	return errors.New("tingshu studio 只能在 Windows 上运行")
}
```

`internal/winui/run_windows.go`（`//go:build windows`）的最小 Windigo 骨架（Task 7 会扩展为完整界面，此处只验证 API 与构建链）：

```go
package winui

import (
	"runtime"

	"github.com/rodrigocfd/windigo/co"
	"github.com/rodrigocfd/windigo/ui"
)

func Run(cfgPath string) error {
	runtime.LockOSThread() // Windigo：窗口必须在同一个 OS 线程创建与运行消息循环
	wnd := ui.NewMain(
		ui.OptsMain().
			Title("tingshu studio").
			Center(true).
			Size(ui.Dpi(1100, 720)).
			Style(co.WS_CAPTION|co.WS_SYSMENU|co.WS_CLIPCHILDREN|
				co.WS_VISIBLE|co.WS_MINIMIZEBOX|co.WS_MAXIMIZEBOX|co.WS_SIZEBOX),
	)
	lbl := ui.NewStatic(wnd, ui.OptsStatic().Position(ui.Dpi(20, 20)).Text("配置："+cfgPath))
	btn := ui.NewButton(wnd, ui.OptsButton().Position(ui.Dpi(20, 60)).Text("测试"))
	btn.On().BnClicked(func() {
		go func() { // 后台工作不能直接碰控件，用 UiThread 回投
			wnd.UiThread(func() { lbl.Hwnd().SetWindowText("控件更新必须经 UiThread") })
		}()
	})
	wnd.RunAsMain()
	return nil
}
```

`Makefile` 增加（放在 `build:` 之后）：

```make
build-studio:
	GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w -H=windowsgui" -o bin/studio.exe ./cmd/studio
```

（`bin/` 已在 `.gitignore`。）

- [ ] **Step 6: 运行双平台构建与测试**

Run:
```sh
gofmt -l cmd internal web
go test ./internal/winui
go build ./...
GOOS=windows GOARCH=amd64 go build ./...
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w -H=windowsgui" -o tmp/studio.exe ./cmd/studio
make test
```
Expected: `gofmt -l` 无输出；`go test ./internal/winui` PASS（Linux 上跑 `run_other_test.go`，Windows 上跳过该文件但 `run_windows.go` 同步参与交叉编译）；`go build ./...` 与 `GOOS=windows GOARCH=amd64 go build ./...` 均退出 0；`tmp/studio.exe` 生成；`make test` 全部 PASS。

台式机（Windows 11）上的最终构建命令与产物：在仓库根目录执行 `go build -trimpath -ldflags "-s -w -H=windowsgui" -o studio.exe ./cmd/studio`，得到单个 `studio.exe`，双击有窗口、无控制台黑框。

- [ ] **Step 7: Commit**

```sh
git add go.mod go.sum vendor Makefile cmd/studio internal/winui
git commit -m "feat: add studio entrypoint, Windigo dependency and dual-platform skeleton"
```

---

### Task 2: Studio 配置、本机 ASR Runner 与 CLI 子命令切换

**Files:**
- Create: `internal/studio/config/config.go`（`package studiocfg`）
- Create: `internal/studio/config/config_test.go`
- Create: `config.studio.example.yaml`
- Modify: `.gitignore`（加 `studio.yaml`）、`config.example.yaml`（asr 块去 ssh）
- Modify: `internal/config/config.go`, `internal/config/config_test.go`
- Modify: `internal/asr/runner.go`
- Create: `internal/asr/runner_test.go`
- Create: `internal/studio/deps.go`, `internal/studio/deps_test.go`
- Modify: `cmd/tingshu/main.go`, `cmd/tingshu/add.go`, `cmd/tingshu/rebuild.go`, `cmd/tingshu/verify.go`, `cmd/tingshu/toc.go`, `cmd/tingshu/alignasr.go`, `cmd/tingshu/util.go`, `cmd/tingshu/add_test.go`

**Interfaces:**
- Consumes: `internal/config` 的 `LLM`/`TTS`/`Engine`/`ASR`/`Poppler`/`FFmpeg`/`Duration`；`internal/tts.Build/Pick`；`internal/llm.New`；`internal/pdf.NewRunner`；`internal/asr.Runner`；`internal/store`。
- Produces:
  - `studiocfg.Server{URL, Token string; AllowInsecureHTTP bool}`（yaml 标签 `url`/`token`/`allow_insecure_http`）
  - `studiocfg.Config{DataDir, TmpDir string; LLM config.LLM; TTS config.TTS; ASR config.ASR; Poppler config.Poppler; FFmpeg config.FFmpeg; Server Server}`
  - `func studiocfg.Load(path string) (*Config, error)`
  - `config.ASR{Enabled bool; WhisperCLI, Model, Lang string; Threads int; TmpDir string}`（yaml：`enabled`/`whisper_cli`/`model`/`lang`/`threads`/`tmp_dir`），`func (a *ASR) ApplyDefaults()`
  - `asr.Runner{Cfg config.ASR; FFmpeg string; Command func(ctx context.Context, name string, args ...string) *exec.Cmd}`；`(*Runner).Transcribe(ctx, audioPath) ([]Segment, error)`
  - `func studio.BuildDeps(cfg *studiocfg.Config, node func(phase string, ch, total, sub, subTotal int)) (pipeline.Deps, error)`
  - CLI：根命令保留 `--config`（默认 `config.yaml`，只给 `serve`）；新增持久 `--studio-config`（默认 `studio.yaml`），`add/rebuild/toc/verify/align-asr` 改用它。

- [ ] **Step 1: 写配置与 ASR 的失败测试**

`internal/studio/config/config_test.go`：

```go
package studiocfg

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeStudioYAML(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "studio.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

const minimalStudioYAML = `
llm:
  base_url: http://127.0.0.1:3425/v1
  model: m
tts:
  engines:
    - id: edge
      type: exec
      command: [python, tools/edge_bridge.py]
server:
  url: https://tingshu.example.com
  token: tok
`

func TestLoadStudioDefaults(t *testing.T) {
	c, err := Load(writeStudioYAML(t, minimalStudioYAML))
	if err != nil {
		t.Fatal(err)
	}
	if c.DataDir != "./data" || c.TmpDir != "./tmp" {
		t.Fatalf("data_dir/tmp_dir = %q %q", c.DataDir, c.TmpDir)
	}
	if c.LLM.MaxTokens != 32000 || time.Duration(c.LLM.Timeout) != 10*time.Minute {
		t.Fatalf("llm 默认值不对: %+v", c.LLM)
	}
	if c.TTS.DefaultEngine != "edge" || c.TTS.DefaultVoice != "zh-CN-YunxiNeural" ||
		c.TTS.DefaultRate != "+8%" || c.TTS.Workers != 2 {
		t.Fatalf("tts 默认值不对: %+v", c.TTS)
	}
	if c.Poppler.Pdftotext != "pdftotext" || c.FFmpeg.FFmpeg != "ffmpeg" {
		t.Fatalf("外部命令默认值不对: %+v %+v", c.Poppler, c.FFmpeg)
	}
	if c.ASR.Lang != "zh" || c.ASR.Threads != 4 || c.ASR.TmpDir != c.TmpDir {
		t.Fatalf("asr 默认值不对: %+v（tmp_dir 应回落到顶层 tmp_dir）", c.ASR)
	}
}

func TestLoadStudioRejects(t *testing.T) {
	cases := map[string]string{
		"缺 server.url":      "server:\n  token: t\n",
		"缺 server.token":    "server:\n  url: https://x.test\n",
		"非 loopback 的 http": "server:\n  url: http://x.test\n  token: t\n",
		"默认引擎未注册":          "tts:\n  default_engine: nope\n  engines:\n    - {id: edge, type: exec, command: [python]}\nserver:\n  url: https://x.test\n  token: t\n",
		"llama_tts 缺 speaker_ref": "tts:\n  engines:\n    - {id: q, type: llama_tts, base_url: 'http://127.0.0.1:9931'}\nserver:\n  url: https://x.test\n  token: t\n",
		"asr 启用但缺 whisper_cli": "asr:\n  enabled: true\nserver:\n  url: https://x.test\n  token: t\n",
	}
	for name, body := range cases {
		if _, err := Load(writeStudioYAML(t, body)); err == nil {
			t.Errorf("%s: 应该报错", name)
		}
	}
}

func TestLoadStudioAllowsLoopbackHTTPAndWindowsPaths(t *testing.T) {
	p := writeStudioYAML(t, `
data_dir: 'D:\听书 data\library'
tmp_dir: 'D:\听书 data\tmp'
llm:
  base_url: http://127.0.0.1:3425/v1
  model: m
tts:
  engines:
    - {id: edge, type: exec, command: ['D:\venv edge\Scripts\python.exe', 'D:\tingshu\tools\edge_bridge.py']}
server:
  url: http://127.0.0.1:3999
  token: tok
`)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if c.DataDir != `D:\听书 data\library` {
		t.Fatalf("Windows 路径被改写: %q", c.DataDir)
	}
	if !strings.HasSuffix(c.TTS.Engines[0].Command[0], `venv edge\Scripts\python.exe`) {
		t.Fatalf("带空格路径解析不对: %q", c.TTS.Engines[0].Command[0])
	}
}

func TestExampleConfigLoads(t *testing.T) {
	c, err := Load(filepath.Join("..", "..", "..", "config.studio.example.yaml"))
	if err != nil {
		t.Fatalf("config.studio.example.yaml 加载失败: %v", err)
	}
	if c.Server.URL == "" || len(c.TTS.Engines) == 0 {
		t.Fatalf("样例缺少 server.url 或 tts 引擎: %+v", c)
	}
}
```

（需要 `import "os"`。）

`internal/asr/runner_test.go`：

```go
package asr

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nzai/tingshu/internal/config"
)

// 测试助手：GO_WANT_ASR_HELPER=1 时本进程假扮 ffmpeg / whisper-cli（跨平台，不依赖 shell）。
func TestASRHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_ASR_HELPER") != "1" {
		return
	}
	sep := 0
	for i, a := range os.Args {
		if a == "--" {
			sep = i
			break
		}
	}
	mode, rest := os.Args[sep+1], os.Args[sep+2:]
	switch mode {
	case "ffmpeg":
		if err := os.WriteFile(rest[len(rest)-1], []byte("RIFF"), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(9)
		}
	case "whisper":
		if os.Getenv("ASR_FAIL") == "1" {
			fmt.Fprintln(os.Stderr, "boom")
			os.Exit(7)
		}
		of := ""
		for i := 0; i+1 < len(rest); i++ {
			if rest[i] == "-of" {
				of = rest[i+1]
			}
		}
		body := `{"transcription":[{"offsets":{"from":0,"to":900},"text":"甲。",
			"tokens":[{"offsets":{"from":0,"to":400},"text":"甲"},
			          {"offsets":{"from":450,"to":900},"text":"乙"}]}]}`
		if os.Getenv("ASR_BADJSON") == "1" {
			body = "{not json"
		}
		os.WriteFile(of+".json", []byte(body), 0o644)
	}
	os.Exit(0)
}

func fakeRunnerCmd(t *testing.T) func(context.Context, string, ...string) *exec.Cmd {
	t.Helper()
	return func(ctx context.Context, name string, args ...string) *exec.Cmd {
		mode := "ffmpeg"
		if strings.Contains(name, "whisper") {
			mode = "whisper"
		}
		all := append([]string{"-test.run=TestASRHelperProcess", "--", mode}, args...)
		cmd := exec.CommandContext(ctx, os.Args[0], all...)
		cmd.Env = append(os.Environ(), "GO_WANT_ASR_HELPER=1")
		return cmd
	}
}

func TestTranscribeRunsWhisperLocally(t *testing.T) {
	tmpRoot := filepath.Join(t.TempDir(), "听书 tmp")
	audio := filepath.Join(t.TempDir(), "音频 1.mp3")
	os.WriteFile(audio, []byte("fake"), 0o644)
	r := &Runner{
		Cfg:     config.ASR{WhisperCLI: "whisper-cli", Model: `D:\models\ggml.bin`, TmpDir: tmpRoot, Lang: "zh", Threads: 4},
		FFmpeg:  "ffmpeg",
		Command: fakeRunnerCmd(t),
	}
	segs, err := r.Transcribe(context.Background(), audio)
	if err != nil {
		t.Fatal(err)
	}
	if len(segs) != 2 ||
		segs[0].Start != 0 || segs[0].End != 0.4 || segs[0].Text != "甲" ||
		segs[1].Start != 0.45 || segs[1].End != 0.9 || segs[1].Text != "乙" {
		t.Fatalf("segments = %+v", segs)
	}
	if left, _ := os.ReadDir(tmpRoot); len(left) != 0 {
		t.Fatalf("临时目录没清理: %v", left)
	}
}

func TestTranscribeMissingConfig(t *testing.T) {
	r := &Runner{Cfg: config.ASR{Model: "m.bin", TmpDir: t.TempDir()}, Command: fakeRunnerCmd(t)}
	if _, err := r.Transcribe(context.Background(), "a.mp3"); err == nil || !strings.Contains(err.Error(), "whisper_cli") {
		t.Fatalf("err = %v", err)
	}
}

func TestTranscribeWhisperFailureAndBadJSON(t *testing.T) {
	cfg := config.ASR{WhisperCLI: "whisper-cli", Model: "m.bin", TmpDir: t.TempDir()}
	audio := filepath.Join(t.TempDir(), "a.mp3")
	os.WriteFile(audio, []byte("x"), 0o644)

	t.Setenv("ASR_FAIL", "1")
	r := &Runner{Cfg: cfg, FFmpeg: "ffmpeg", Command: fakeRunnerCmd(t)}
	if _, err := r.Transcribe(context.Background(), audio); err == nil ||
		!strings.Contains(err.Error(), "whisper 转写失败") || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("失败原因不明确: %v", err)
	}

	t.Setenv("ASR_FAIL", "")
	t.Setenv("ASR_BADJSON", "1")
	if _, err := r.Transcribe(context.Background(), audio); err == nil || !strings.Contains(err.Error(), "解析 whisper JSON") {
		t.Fatalf("err = %v", err)
	}
}
```

（`encoding/json` 若未用到则删掉。）

`internal/studio/deps_test.go`（先写期望）：

```go
package studio

import (
	"strings"
	"testing"

	studiocfg "github.com/nzai/tingshu/internal/studio/config"
	rootcfg "github.com/nzai/tingshu/internal/config"
)

func TestBuildDepsValidatesTTSAndBuildsASR(t *testing.T) {
	cfg := &studiocfg.Config{
		DataDir: t.TempDir(),
		LLM:     rootcfg.LLM{BaseURL: "http://127.0.0.1:3425/v1", Model: "m"},
		TTS: rootcfg.TTS{DefaultEngine: "edge", Workers: 2, Engines: []rootcfg.Engine{
			{ID: "edge", Type: "exec", Command: []string{"python", "x.py"}},
		}},
		ASR: rootcfg.ASR{Enabled: true, WhisperCLI: "whisper-cli", Model: "m.bin", TmpDir: "tmp"},
	}
	deps, err := BuildDeps(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	if deps.ASR == nil || deps.Engines["edge"] == nil || deps.TTS == nil {
		t.Fatalf("deps 装配不全: %+v", deps)
	}
	cfg.ASR.Enabled = false
	if deps, _ := BuildDeps(cfg, nil); deps.ASR != nil {
		t.Fatal("asr.enabled=false 时 deps.ASR 应为 nil")
	}
	cfg.TTS.DefaultEngine = "nope"
	if _, err := BuildDeps(cfg, nil); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("err = %v", err)
	}
}
```

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/asr ./internal/studio/config ./internal/studio`
Expected: FAIL（`config.ASR` 没有 `TmpDir`/`Lang`/`Threads` 或字段不匹配、`Runner.Command` 未定义、`BuildDeps` 未定义、`studiocfg` 包不存在）。

- [ ] **Step 3: 改 `internal/config` 的 ASR 结构并添加默认值**

```go
// ASR 是本机 whisper.cpp 强制对齐：音频转 16k 单声道 wav 后本机调 whisper-cli。
type ASR struct {
	Enabled    bool   `yaml:"enabled"`
	WhisperCLI string `yaml:"whisper_cli"`
	Model      string `yaml:"model"`
	Lang       string `yaml:"lang"`
	Threads    int    `yaml:"threads"`
	TmpDir     string `yaml:"tmp_dir"`
}

// ApplyDefaults 补齐本机 ASR 默认值（lang=zh、threads=4、tmp_dir=tmp）。
func (a *ASR) ApplyDefaults() {
	if a.Lang == "" {
		a.Lang = "zh"
	}
	if a.Threads <= 0 {
		a.Threads = 4
	}
	if a.TmpDir == "" {
		a.TmpDir = "tmp"
	}
}
```

在 `Config.applyDefaults()` 末尾调用 `c.ASR.ApplyDefaults()`；`internal/config/config_test.go` 增加 `TestLoadASRDefaults`：YAML 只写 `asr: {enabled: true}`，断言 `Lang=="zh"`、`Threads==4`、`TmpDir=="tmp"`。`config.example.yaml` 的 `asr:` 块改为新字段（删掉 `ssh_host`、`work_dir`），并加注释"客户端生成配置见 studio.yaml 与 config.studio.example.yaml；serve 不需要生成项"。`.gitignore` 加 `studio.yaml`。

- [ ] **Step 4: 实现 `studiocfg` 配置包**

`internal/studio/config/config.go`：

```go
// Package studiocfg 是台式机客户端（cmd/studio）的配置：本地书库、本机模型/TTS/ASR、外部命令路径与 sh 发布端点。
package studiocfg

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	rootcfg "github.com/nzai/tingshu/internal/config"
)

type Server struct {
	URL               string `yaml:"url"`
	Token             string `yaml:"token"`
	AllowInsecureHTTP bool   `yaml:"allow_insecure_http"`
}

type Config struct {
	DataDir string         `yaml:"data_dir"`
	TmpDir  string         `yaml:"tmp_dir"`
	LLM     rootcfg.LLM    `yaml:"llm"`
	TTS     rootcfg.TTS    `yaml:"tts"`
	ASR     rootcfg.ASR    `yaml:"asr"`
	Poppler rootcfg.Poppler `yaml:"poppler"`
	FFmpeg  rootcfg.FFmpeg  `yaml:"ffmpeg"`
	Server  Server         `yaml:"server"`
}

func Load(path string) (*Config, error) { /* 读文件 → yaml.Unmarshal → applyDefaults → validate */ }
```

`applyDefaults` 的固定值：`DataDir="./data"`、`TmpDir="./tmp"`、`LLM.MaxTokens=32000`、`LLM.Timeout=10m`、`LLM.VisionModel=LLM.Model`、`TTS.DefaultEngine="edge"`、`TTS.DefaultVoice="zh-CN-YunxiNeural"`、`TTS.DefaultRate="+8%"`、`TTS.Workers=2`、`Poppler.Pdftotext/Pdfimages/Pdfinfo="pdftotext"/"pdfimages"/"pdfinfo"`、`FFmpeg.FFmpeg/FFprobe="ffmpeg"/"ffprobe"`；然后 `if c.ASR.TmpDir == "" { c.ASR.TmpDir = c.TmpDir }`，再 `c.ASR.ApplyDefaults()`。

`validate` 规则（每条返回带字段名的中文错误）：
- `Server.URL` 必须是带 host 的绝对 `http`/`https` URL；`http` 仅允许 host 为 `127.0.0.1`/`localhost`/`::1` 或 `Server.AllowInsecureHTTP` 为 true（用 `url.Parse` + `net.SplitHostPort`/`net.ParseIP(...).IsLoopback()` 判断）。
- `Server.Token` 非空（错误提示：填 sh 上 `data/.token` 的值）。
- `LLM.BaseURL`、`LLM.Model` 非空。
- `TTS.Engines` 非空、每项 `ID` 非空且不重复；`type` 仅 `exec`/`http`/`llama_tts`，校验与 `internal/config` 相同（exec 要 `command`，http/llama_tts 要 `base_url`，llama_tts 要 `speaker_ref`）；`TTS.DefaultEngine` 必须在 `engines` 里。
- `ASR.Enabled` 为 true 时 `ASR.WhisperCLI`、`ASR.Model` 非空。

`config.studio.example.yaml`（root）：

```yaml
# tingshu studio（台式机 Windigo 客户端）配置样例。复制成 studio.yaml 再改。
# Windows 路径用单引号，反斜杠不用转义。
data_dir: 'D:\tingshu\data'          # 本地书库 data/library/... 与 data/jobs/...
tmp_dir: 'D:\tingshu\tmp'            # 运行期临时目录（ffmpeg/whisper 中转）

llm:
  base_url: http://127.0.0.1:3425/v1
  api_key: ""
  model: opencode-go/deepseek-v4.1-flash
  vision_model: ""
  max_tokens: 32000
  temperature: 0.7
  timeout: 10m

tts:
  default_engine: edge
  default_voice: zh-CN-YunxiNeural
  default_rate: "+8%"
  workers: 2
  engines:
    - id: edge
      type: exec
      command: ['D:\tools\venv-edge\Scripts\python.exe', 'D:\tingshu\tools\edge_bridge.py']
    - id: qwen
      type: llama_tts
      base_url: http://127.0.0.1:9931
      speaker_ref: 'D:\tingshu\data\voice\mark-12s.mp3'
      lang: zh
      label: Mark 克隆

asr:                                 # 本机 whisper.cpp（不再 ssh/scp）
  enabled: true
  whisper_cli: 'D:\tools\whisper\whisper-cli.exe'
  model: 'D:\tools\whisper\models\ggml-large-v3-turbo-q5_0.bin'
  lang: zh
  threads: 4
  tmp_dir: 'D:\tingshu\tmp'

poppler:
  pdftotext: 'D:\tools\poppler\Library\bin\pdftotext.exe'
  pdfimages: 'D:\tools\poppler\Library\bin\pdfimages.exe'
  pdfinfo: 'D:\tools\poppler\Library\bin\pdfinfo.exe'

ffmpeg:
  ffmpeg: 'D:\tools\ffmpeg\bin\ffmpeg.exe'
  ffprobe: 'D:\tools\ffmpeg\bin\ffprobe.exe'

server:
  url: https://tingshu.example.com   # 生产必须 HTTPS；本机调试 http://127.0.0.1:3999 可用
  token: ""                          # 填 sh 上 data/.token 的值
  allow_insecure_http: false         # 仅开发期允许非 loopback 的 http
```

- [ ] **Step 5: 实现本机 ASR Runner**

重写 `internal/asr/runner.go`（删掉 `SSHHost`/`WorkDir`/`scp`/`scpFrom`/PowerShell 逻辑）：

```go
type Runner struct {
	Cfg    config.ASR
	FFmpeg string
	// Command 可注入（测试用）；nil 时用 exec.CommandContext。
	Command func(ctx context.Context, name string, args ...string) *exec.Cmd
}

func (r *Runner) command(ctx context.Context, name string, args ...string) *exec.Cmd {
	if r.Command != nil {
		return r.Command(ctx, name, args...)
	}
	return exec.CommandContext(ctx, name, args...)
}
```

`Transcribe` 步骤与关键值：
1. 校验 `r.Cfg.WhisperCLI == "" || r.Cfg.Model == ""` → `fmt.Errorf("asr 没配置完整（需要 whisper_cli / model）")`。
2. 临时根 `root := r.Cfg.TmpDir`；空则 `"tmp"`；`os.MkdirAll(root, 0o755)`；`tmp, err := os.MkdirTemp(root, "asr-*")`；`defer os.RemoveAll(tmp)`。
3. `wav := filepath.Join(tmp, "in.wav")`；`ff := r.FFmpeg`（空则 `"ffmpeg"`）；参数 `-hide_banner -loglevel error -y -i <audioPath> -ar 16000 -ac 1 -c:a pcm_s16le <wav>`；失败返回 `转 16k wav 失败: %w <stderr>`。
4. `lang := r.Cfg.Lang`（空 `"zh"`）、`threads := r.Cfg.Threads`（`<=0` 取 4）；`outBase := filepath.Join(tmp, "out")`；参数 `-m <Model> -f <wav> -l <lang> -ojf -of <outBase> -t <threads>`；失败返回 `whisper 转写失败: %w <stderr>`。
5. 读 `outBase+".json"`（缺失返回 `读 whisper 输出 ...`）；`json.Unmarshal` 失败返回 `解析 whisper JSON: %w`；解析逻辑沿用旧实现：每个 `Transcription` 元素，有 `Tokens` 时逐 token 生成 `Segment{Start: From/1000, End: To/1000, Text}`，否则整段；跳过空白文本；`len(segs)==0` 返回 `whisper 没有返回任何片段`。

- [ ] **Step 6: 实现 `studio.BuildDeps` 并切换 CLI 子命令**

`internal/studio/deps.go`：

```go
package studio

func BuildDeps(cfg *studiocfg.Config, node func(phase string, ch, total, sub, subTotal int)) (pipeline.Deps, error) {
	engines, err := tts.Build(cfg.TTS)
	if err != nil {
		return pipeline.Deps{}, err
	}
	engine, err := tts.Pick(engines, cfg.TTS.DefaultEngine)
	if err != nil {
		return pipeline.Deps{}, err
	}
	var asrRunner *asr.Runner
	if cfg.ASR.Enabled {
		asrRunner = &asr.Runner{Cfg: cfg.ASR, FFmpeg: cfg.FFmpeg.FFmpeg}
	}
	return pipeline.Deps{
		ASR: asrRunner, LLM: llm.New(cfg.LLM), PDF: pdf.NewRunner(cfg.Poppler),
		TTS: engine, Engines: engines, Workers: cfg.TTS.Workers,
		FFmpeg: cfg.FFmpeg.FFmpeg, FFprobe: cfg.FFmpeg.FFprobe, Node: node,
	}, nil
}
```

`cmd/tingshu`：
- `main.go`：保留 `root.PersistentFlags().StringVar(&cfgPath, "config", "config.yaml", "serve 配置文件")`，新增 `var studioCfgPath string` + `root.PersistentFlags().StringVar(&studioCfgPath, "studio-config", "studio.yaml", "客户端/本地维护子命令配置")`；`newAddCmd/newRebuildCmd/newVerifyCmd/newTOCCmd/newAlignASRCmd` 传 `&studioCfgPath`；`newServeCmd` 继续传 `&cfgPath`。
- 五个子命令把 `config.Load(...)` 换成 `studiocfg.Load(...)`，读取 `cfg.DataDir`/`cfg.TTS`/`cfg.Poppler`/`cfg.FFmpeg`；`rebuild.go`、`add.go`、`alignasr.go` 的 `newDeps(...)` 换成 `studio.BuildDeps(cfg, node)`；`toc.go` 用 `pdf.NewRunner(cfg.Poppler)` 不变（配置类型字段一致）；`verify.go` 只用 `cfg.DataDir`。`add` 保留原有"登记后章节识别失败仍保留书目录"行为（`cmd/tingshu/add_test.go` 已固定），不要改成事务回滚。
- `cmd/tingshu/util.go`：删除 `newDeps` 及不再用的 import，保留 `elapsed/fmtDuration/twoDigits`。
- `add_test.go` 的 `writeConfig` 改为写 studio 配置：在原有 `data_dir` 与 `llm.model` 基础上补 `llm.base_url: http://127.0.0.1:3425/v1`、`server:\n  url: https://example.test\n  token: t\n`。

- [ ] **Step 7: 运行本任务测试与全量构建**

Run:
```sh
gofmt -l cmd internal web
go test ./internal/config ./internal/asr ./internal/studio/... ./cmd/tingshu
make test
make build
```
Expected: 全部 PASS（`TestExampleConfigLoads`、`TestLoadStudio*`、`TestTranscribe*`、`TestBuildDeps*`、`TestAdd*` 通过）；`make build` 产出 `bin/tingshu`；`go run ./cmd/tingshu add --help` 显示 `--studio-config`。

- [ ] **Step 8: Commit**

```sh
git add config.studio.example.yaml config.example.yaml .gitignore internal/config internal/asr internal/studio/config internal/studio/deps.go internal/studio/deps_test.go cmd/tingshu
git commit -m "feat: studio config, local whisper ASR runner and CLI config switch"
```

---

### Task 3: 核心服务（本地书库、导入、配音设置、单 worker 任务）

**Files:**
- Create: `internal/studio/service.go`（`Service`、`New`/`newService`、`Library`、`Book`、视图、`LastJob`）
- Create: `internal/studio/import.go`（`ImportPDF`）
- Create: `internal/studio/settings.go`（`SetBookTTS`、`SetChapterTTS`、`writeChapterTTS`、`validateEngine`）
- Create: `internal/studio/jobs.go`（`runBuild`、`StartChapter`、`RegenChapter`、`StartBook`、`ChapterBusy`、`chapterBusy`）
- Create: `internal/studio/delete.go`（`DeleteDraft`）
- Test: `internal/studio/jobs_test.go`, `internal/studio/service_test.go`, `internal/studio/import_test.go`, `internal/studio/settings_test.go`, `internal/studio/delete_test.go`

**Interfaces:**
- Consumes: `studiocfg.Config`、`studio.BuildDeps`、`jobs.NewJobs` 与冻结方法、`library.Scan`/`library.ResolveBook`/`library.Import`/`library.ErrBookExists`、`pipeline.EnsureChapters`/`pipeline.Build`/`pipeline.Options{OnlyChapter,From,SkipChapter}`、`pdf.NewRunner(cfg.Poppler).Metadata`、`store.LoadErr`/`store.Save`、`util.FileNonEmpty`。
- Produces（全部导出，供 Task 4–7 与cmd/tingshu 使用）：

```go
type ImportRequest struct {
	PDFPath, Author, Title string
	Engine, Voice, Rate    string
	PageRange              string // 可选：认不出目录时手工给 "1-20,21-40"
}

type BookView struct {
	ID, Author, Title string
	Dir               string
	TotalSeconds      float64
	TTS               library.BookTTS
	Broken            bool
	BrokenReason      string
	Chapters          []ChapterView
}

type ChapterView struct {
	Num           int
	Title         string
	Seconds       float64
	Dir           string
	AudioPath     string
	HasAudio      bool
	HasCues       bool
	CueSource     string
	Sync          string
	Engine        string // 章节覆盖（空 = 沿用书的默认）
	Voice         string
	Rate          string
	Busy          bool   // 有单章任务，或整本任务尚未轮到/正在处理这一章
	LastJobID     string // 最近一次任务 id，配合 Jobs().Get(id) 显示进度/失败原因
}

func New(cfg *studiocfg.Config) (*Service, error)
func (s *Service) Jobs() *jobs.Jobs
func (s *Service) Library() ([]BookView, error)
func (s *Service) Book(id string) (BookView, bool)
func (s *Service) ImportPDF(ctx context.Context, req ImportRequest) (BookView, error)
func (s *Service) SetBookTTS(bookID string, tts library.BookTTS) error
func (s *Service) SetChapterTTS(bookID string, num int, engine, voice, rate string) error
func (s *Service) StartChapter(bookID string, num int) (*jobs.Job, error)
func (s *Service) RegenChapter(bookID string, num int, engine, voice, rate string) (*jobs.Job, error)
func (s *Service) StartBook(bookID string) (*jobs.Job, error)
func (s *Service) ChapterBusy(bookID string, num int) bool
func (s *Service) LastJob(bookID string, num int) (*jobs.Job, bool) // num=0 表示整本任务
func (s *Service) DeleteDraft(bookID string) error
```

（`ChapterView.Num` 的类型是 `int`，`Rate` 为 `string`。）

- [ ] **Step 1: 写失败的测试（fake PDF/LLM/TTS，不联网）**

公共测试辅助（放 `jobs_test.go`，同包共享）：

```go
package studio

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nzai/tingshu/internal/jobs"
	"github.com/nzai/tingshu/internal/library"
	"github.com/nzai/tingshu/internal/pdf"
	"github.com/nzai/tingshu/internal/pipeline"
	"github.com/nzai/tingshu/internal/store"
	"github.com/nzai/tingshu/internal/tts"
	rootcfg "github.com/nzai/tingshu/internal/config"
	studiocfg "github.com/nzai/tingshu/internal/studio/config"
)

type fakePDF struct{}

func (fakePDF) PageCount(context.Context, string) (int, error) { return 4, nil }
func (fakePDF) Pages(context.Context, string, int, int) ([]string, error) {
	return []string{"no toc", "no toc", "no toc", "no toc"}, nil
}
func (fakePDF) Text(_ context.Context, _ string, start, end int) (string, error) {
	if start >= 3 {
		return "第二章段落一。\n\n第二章段落二。", nil
	}
	return "第一章段落一。\n\n第一章段落二。", nil
}
func (fakePDF) Paragraphs(_ context.Context, _ string, start, end int) ([]pdf.SourcePara, error) {
	if start >= 3 {
		return []pdf.SourcePara{{Page: start, Text: "第二章段落一。"}, {Page: end, Text: "第二章段落二。"}}, nil
	}
	return []pdf.SourcePara{{Page: start, Text: "第一章段落一。"}, {Page: end, Text: "第一章段落二。"}}, nil
}
func (fakePDF) ExtractFigures(context.Context, string, int, int, string) ([]pdf.RawFigure, error) {
	return nil, nil
}

type fakeLLM struct{}

func (fakeLLM) Chat(_ context.Context, _, user string) (string, error) {
	if strings.Contains(user, "第二章") {
		return "TITLE: 第二章标题\n\n第二甲。第二乙。", nil
	}
	return "TITLE: 第一章标题\n\n第一甲。第一乙。", nil
}
func (fakeLLM) Describe(context.Context, string, string, []byte) (string, error) { return "图注", nil }

type fakeSynth struct {
	mu      sync.Mutex
	texts   []string
	started chan struct{} // 首次 Synth：close 后阻塞到 release
	release chan struct{}
	blocked bool
	failOn  string
}

func (f *fakeSynth) ID() string { return "fake" }
func (f *fakeSynth) Voices(context.Context) ([]tts.Voice, tts.Caps, error) {
	return []tts.Voice{{ID: "v1"}}, tts.Caps{}, nil
}
func (f *fakeSynth) Synth(ctx context.Context, req tts.Request) (tts.Result, error) {
	f.mu.Lock()
	f.texts = append(f.texts, req.Text)
	block := f.started != nil && !f.blocked
	if block {
		f.blocked = true
	}
	f.mu.Unlock()
	if block {
		close(f.started)
		<-f.release
	}
	if f.failOn != "" && strings.Contains(req.Text, f.failOn) {
		return tts.Result{}, errors.New("模拟合成失败")
	}
	raw, err := os.ReadFile(filepath.Join("..", "pipeline", "testdata", "chunk.mp3"))
	if err != nil {
		return tts.Result{}, err
	}
	if err := os.WriteFile(req.OutPath, raw, 0o644); err != nil {
		return tts.Result{}, err
	}
	return tts.Result{AudioPath: req.OutPath, Boundaries: true,
		Events: []tts.Event{{OffsetMS: 0, DurationMS: 500, Text: "甲。"}}}, nil
}

func (f *fakeSynth) countText(sub string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, t := range f.texts {
		if strings.Contains(t, sub) {
			n++
		}
	}
	return n
}

func testStudioCfg(dataDir string) *studiocfg.Config {
	return &studiocfg.Config{
		DataDir: dataDir,
		TmpDir:  filepath.Join(dataDir, "tmp"),
		TTS: rootcfg.TTS{DefaultEngine: "fake", DefaultVoice: "v1", DefaultRate: "+0%", Workers: 1,
			Engines: []rootcfg.Engine{{ID: "fake", Type: "exec", Command: []string{"true"}}}},
	}
}

func testDeps(synth tts.Engine) pipeline.Deps {
	return pipeline.Deps{
		LLM: fakeLLM{}, PDF: fakePDF{}, TTS: synth,
		Engines: map[string]tts.Engine{"fake": synth}, Workers: 1,
	}
}

// seedBook 在 <dataDir>/library/<bookID> 下建 book.json 与指定章目录（meta 带标题，避免回填目录）。
func seedBook(t *testing.T, dataDir, bookID string, nums ...int) string {
	t.Helper()
	author, title, _ := strings.Cut(bookID, "/")
	dir := filepath.Join(dataDir, "library", filepath.FromSlash(bookID))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(filepath.Join(dir, "book.json"), library.BookJSON{
		Author: author, Title: title,
		TTS: library.BookTTS{Engine: "fake", Voice: "v1", Rate: "+0%"},
	}); err != nil {
		t.Fatal(err)
	}
	for _, n := range nums {
		chDir := filepath.Join(dir, "chapters", library.ChapterDirName(n))
		if err := os.MkdirAll(chDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := store.Save(filepath.Join(chDir, "meta.json"), library.ChapterMeta{
			Num: n, Title: "章节 " + string(rune('0'+n)), Pages: [2]int{n*2 - 1, n * 2},
		}); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func waitJob(t *testing.T, svc *Service, id string, timeout time.Duration) *jobs.Job {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if j, ok := svc.Jobs().Get(id); ok && j.Done {
			return j
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("任务 %s 在 %v 内没有结束", id, timeout)
	return nil
}
```

`jobs_test.go` 的用例：

```go
func TestChapterBusyTable(t *testing.T) {
	running := func(j *jobs.Job) *jobs.Job { j.Running = true; return j }
	cases := []struct {
		name  string
		list  []*jobs.Job
		book  string
		num   int
		busy  bool
	}{
		{"单章任务同一章", []*jobs.Job{running(&jobs.Job{Book: "b", Chapter: 1})}, "b", 1, true},
		{"单章任务别的章", []*jobs.Job{running(&jobs.Job{Book: "b", Chapter: 1})}, "b", 2, false},
		{"整本排队未开工：所有章都算忙", []*jobs.Job{{Book: "b", Chapter: 0, Running: false}}, "b", 3, true},
		{"整本已开工在 Cur=2：前面的章不忙", []*jobs.Job{running(&jobs.Job{Book: "b", Chapter: 0, Cur: 2})}, "b", 1, false},
		{"整本已开工在 Cur=2：当前章忙", []*jobs.Job{running(&jobs.Job{Book: "b", Chapter: 0, Cur: 2})}, "b", 2, true},
		{"整本已开工在 Cur=2：后面的章忙", []*jobs.Job{running(&jobs.Job{Book: "b", Chapter: 0, Cur: 2})}, "b", 3, true},
		{"别的书不忙", []*jobs.Job{running(&jobs.Job{Book: "other", Chapter: 1})}, "b", 1, false},
		{"已结束任务不算", []*jobs.Job{{Book: "b", Chapter: 1, Done: true}}, "b", 1, false},
	}
	for _, c := range cases {
		if got := chapterBusy(c.list, c.book, c.num); got != c.busy {
			t.Errorf("%s: busy=%v, want %v", c.name, got, c.busy)
		}
	}
}

func TestStartChapterProgressFinishAndDedup(t *testing.T) {
	dataDir := t.TempDir()
	bookID := "作者 名/书 名"
	seedBook(t, dataDir, bookID, 1, 2)
	synth := &fakeSynth{started: make(chan struct{}), release: make(chan struct{})}
	svc := newService(testStudioCfg(dataDir), testDeps(synth))
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(synth.release) }) }
	defer release()

	j, err := svc.StartChapter(bookID, 1)
	if err != nil {
		t.Fatal(err)
	}
	<-synth.started

	// 同章已有未结束任务：不再新建
	dup, err := svc.StartChapter(bookID, 1)
	if err != nil || dup.ID != j.ID {
		t.Fatalf("同章任务应复用 %s，得到 %+v (%v)", j.ID, dup, err)
	}

	got, ok := svc.Jobs().Get(j.ID)
	if !ok || got.Done {
		t.Fatalf("运行中的任务不可读: %+v", got)
	}
	if got.Phase != "synthesizing" || got.Frac <= 0 || got.Frac > 1 ||
		got.Started.IsZero() || got.ETA == "" {
		t.Fatalf("运行中进度不是真实值: phase=%s frac=%v started=%v eta=%q",
			got.Phase, got.Frac, got.Started, got.ETA)
	}

	release() // 释放后被阻塞的合成继续
	done := waitJob(t, svc, j.ID, 10*time.Second)
	if done.Phase != "done" || done.Err != "" {
		t.Fatalf("任务应成功结束: phase=%s err=%q", done.Phase, done.Err)
	}
	for _, f := range []string{"audio.mp3", "cues.json", "meta.json", "script.txt"} {
		if _, err := os.Stat(filepath.Join(dataDir, "library", filepath.FromSlash(bookID), "chapters", "01", f)); err != nil {
			t.Fatalf("缺少产物 %s: %v", f, err)
		}
	}
	if last, ok := svc.LastJob(bookID, 1); !ok || last.ID != j.ID {
		t.Fatalf("LastJob = %+v, %v", last, ok)
	}
}
```

（`close(synth.release)` 用 `defer` 保护：可改用 `sync.Once` 包装的 `releaseOnce()`，避免重复关闭 panic。）

`TestJobFailureMarksChapterFailed`：`fakeSynth{failOn: "第二"}`，seedBook 2 章，`StartChapter(bookID, 2)`，`waitJob` 后断言 `Phase=="failed"`、`Err` 含 `"模拟合成失败"`、`chapters/02/audio.mp3` 不存在、`LastJob(bookID,2)` 仍可取到失败任务。

`TestStartBookSkipsChapterWithQueuedSingleJob`：seedBook 2 章；`synth{started,release}`；`StartChapter(bookID,1)` → 等 `started` → `whole, _ := svc.StartBook(bookID)` → `single2, _ := svc.StartChapter(bookID,2)`（此时 worker 被 ch1 占用，二者都在队列，顺序 whole 在前）→ 释放 → 等三个任务都 `Done`。断言 `whole.Phase=="done"`、`single2.Phase=="done"`、`synth.countText("第二")==1`（整本任务跳过第 2 章，只由单章任务做一次）、`chapters/02/audio.mp3` 存在。同时断言 `whole.ID != single2.ID`。

`TestRegenChapterUpgradesQueuedJobAndWritesOverride`：seedBook 2 章；阻塞型 synth 先 `StartChapter(bookID,1)` 占住 worker 并等 `started`；`queued, _ := svc.StartChapter(bookID,2)`（排队，`From==""`）；`re, err := svc.RegenChapter(bookID, 2, "fake", "v3", "+5%")` → `re.ID == queued.ID`、`svc.Jobs().Get(queued.ID).From == "tts"`；读 `chapters/02/meta.json` 断言 `Engine=="fake" && Voice=="v3" && Rate=="+5%"`；随后对第 1 章之外的未排队章调用 `RegenChapter(bookID, 1, ...)` 时因第 1 章正在运行而复用同一运行任务（ID 不变，`ForceTTSStep` 对已运行任务不生效——保持 `internal/jobs` 原语义，不要改包）；测试结束后释放并等任务完成。

`TestLibraryAndBookViews`：seedBook（中文+空格的作者/书名，2 章）；给第 1 章写非空 `audio.mp3` 与 `cues.json`；`svc := newService(cfg, pipeline.Deps{})`；`lib, err := svc.Library()` → 1 本书、2 章按 `Num` 升序；`Chapters[0].HasAudio && HasCues`，`Chapters[1]` 两者 false，`Chapters[0].Dir` 指向章目录；`svc.Book(bookID)` 命中；`svc.Book("../../etc")` 返回 false；空 `data_dir/library` 不存在时 `Library()` 返回空切片且无错误。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/studio`
Expected: FAIL（`newService`/`chapterBusy`/`Service` 等未定义）。

- [ ] **Step 3: 实现 `service.go` 与 `jobs.go`**

固定行为：
- `New(cfg)`：`deps, err := BuildDeps(cfg, nil)`，成功则 `newService(cfg, deps)`；`newService` 建 `map[string]string` 的 `last` 并用 `jobs.NewJobs(filepath.Join(cfg.DataDir, "jobs"), s.runBuild)` 启队列（`data/jobs/<jobID>.json`）。
- `jobKey(bookID, num) = fmt.Sprintf("%s#%d", bookID, num)`；`recordJob(bookID, num, id)` 写 `last`（加锁）；`LastJob` 查表后 `s.jobs.Get(id)`；`ChapterView.LastJobID` 从该表读。
- `Library()`：`library.Scan(filepath.Join(s.cfg.DataDir, "library"))`；目录不存在（`errors.Is(err, fs.ErrNotExist)`）返回空切片、nil；按 `library.Library` 顺序构造 `BookView`（书的 `Chapters` 逐章构造 `ChapterView`，`AudioPath = ch.Audio`、`HasAudio = util.FileNonEmpty(ch.Audio)`、`HasCues = util.FileNonEmpty(ch.Cues)`、`Busy = s.ChapterBusy(book.ID, ch.Num)`、`LastJobID = ...`）。`Book(id)` 先在 `Library()` 结果里找 `ID == id`。
- `runBuild(ctx, job)` 与 `internal/server/server.go` 的 `runBuild` 同构：

```go
func (s *Service) runBuild(ctx context.Context, job *jobs.Job) {
	bookDir, ok := library.ResolveBook(s.cfg.DataDir, job.Book)
	if !ok {
		s.jobs.Finish(job, fmt.Errorf("书不存在：%s", job.Book))
		return
	}
	deps := s.deps
	deps.Node = func(phase string, ch, total, sub, subTotal int) {
		s.jobs.Progress(job, phase, ch, total, sub, subTotal)
	}
	opts := pipeline.Options{OnlyChapter: job.Chapter, From: job.From}
	if job.Chapter == 0 {
		opts.SkipChapter = func(num int) bool {
			return s.jobs.HasPendingFor(job.Book, num, job.ID)
		}
	}
	s.jobs.Finish(job, pipeline.Build(ctx, deps, bookDir, opts))
}
```

- `chapterBusy(list []*jobs.Job, book string, num int) bool`：跳过 `j.Done || j.Book != book`；`j.Chapter == num` → true；`j.Chapter == 0` 时 `!j.Running || j.Cur <= num` → true（整本任务排队中所有章保守算忙；已开工则只对当前章及之后的章算忙）。`ChapterBusy` 用 `chapterBusy(s.jobs.Active(), bookID, num)`。
- `StartChapter(bookID, num)`：`library.ResolveBook` 找不到 → `找不到这本书：<id>`；章目录 `chapters/NN/meta.json` 不存在 → `第 N 章不存在`；`if existing := s.jobs.UnfinishedFor(bookID, num); existing != nil { return existing, nil }`；否则 `job := s.jobs.Start(bookID, num, "")`，`recordJob`，返回。
- `StartBook(bookID)`：书存在校验；`if existing := s.jobs.UnfinishedFor(bookID, 0); existing != nil { return existing, nil }`；`job := s.jobs.Start(bookID, 0, "")`，`recordJob(bookID, 0, job.ID)`，返回。
- `RegenChapter`：先 `writeChapterTTS`；`if existing := s.jobs.UnfinishedFor(bookID, num); existing != nil { s.jobs.ForceTTSStep(existing.ID); fresh, _ := s.jobs.Get(existing.ID); recordJob(...); return fresh, nil }`；否则 `Start(bookID, num, "tts")` 并 `recordJob`。

- [ ] **Step 4: 实现 `import.go`、`settings.go`、`delete.go`**

`ImportPDF` 行为：
1. `author, title := strings.TrimSpace(req.Author), strings.TrimSpace(req.Title)`；任一为空时用 `pdf.NewRunner(s.cfg.Poppler).Metadata(ctx, req.PDFPath)` 填充 `meta["Author"]`/`meta["Title"]`（读元数据失败返回 `读 PDF 元数据: %w`）。
2. `engine := inv(req.Engine, s.cfg.TTS.DefaultEngine)`、`voice := inv(req.Voice, s.cfg.TTS.DefaultVoice)`、`rate := inv(req.Rate, s.cfg.TTS.DefaultRate)`；`engine` 必须存在于 `s.deps.Engines`，否则 `没有注册 TTS 引擎 %q`。
3. `book, err := library.Import(s.cfg.DataDir, library.ImportRequest{PDFPath: req.PDFPath, Author: author, Title: title, TTS: library.BookTTS{Engine: engine, Voice: voice, Rate: rate}})`；错误原样返回（`library.ErrBookExists` 可 `errors.Is`）。
4. `if _, err := pipeline.EnsureChapters(ctx, s.deps, book.Dir, req.PageRange); err != nil { _ = os.RemoveAll(book.Dir); return BookView{}, fmt.Errorf("认不出章节：%w（可以指定页码范围重试）", err) }`。
5. `v, _ := s.Book(book.ID)`，返回 `v, nil`。

`SetChapterTTS(bookID, num, engine, voice, rate)`：`validateEngine(engine)`（空串允许，表示沿用）；`bookDir, ok := library.ResolveBook`；读 `chapters/NN/meta.json`（`store.LoadErr`，失败 → `没有这一章`）；写回 `Engine=strings.TrimSpace(engine)`、`Voice=strings.TrimSpace(voice)`、`Rate=strings.TrimSpace(rate)`，`store.Save`。
`SetBookTTS(bookID, tts)`：`validateEngine(tts.Engine)`；要求 `tts.Engine != "" && tts.Voice != ""`（错误 `书级配音必须给 engine 和 voice`）；读 `book.json`，只更新 `TTS` 三个字段（trim），保留 `Author/Title/TotalSeconds`，`store.Save`。
`validateEngine(id)`：空串返回 nil；不在 `s.deps.Engines` → `没有注册 TTS 引擎 %q`。

`DeleteDraft(bookID)`：`library.ResolveBook` 失败 → `找不到这本书：<id>`；`if s.jobs.HasUnfinishedFor(bookID) { return fmt.Errorf("这本书还有任务在跑，不能删除") }`；`os.RemoveAll(bookDir)`；`s.jobs.Forget(bookID)`；清掉 `last` 中前缀为 `bookID+"#"` 的键；返回。**UI 不接入这个方法**（Task 7 不做删除 UI），它只供本机维护/测试。

- [ ] **Step 5: 补其余测试文件并运行**

`import_test.go`：
- `TestImportPDFRollsBackOnEnsureFailure`：`ImportRequest{PDFPath: fakePDF 文件, Author:"作者 名", Title:"书 名", Engine:"fake", Voice:"v1"}`（不传 `PageRange`，fakePDF 的 Pages 无目录）→ 返回错误含 `认不出章节`，`data/library/作者 名/书 名` 不存在。
- `TestImportPDFSuccessAndDuplicate`：同一请求加 `PageRange:"1-2,3-4"` → 成功；返回 `BookView` 有 2 章且 `Dir` 存在；`book.json` 的 `tts` 与请求一致；`source.pdf` 已复制；再导入同作者/同名 → `errors.Is(err, library.ErrBookExists)`。
- `TestImportPDFRejectsUnknownEngine`：`Engine:"nope"` → 错误含 `没有注册 TTS 引擎`。

`settings_test.go`：
- `TestSetChapterTTSAndInherit`：`SetChapterTTS(bookID, 1, "fake", "v2", "+10%")` 后 meta 三字段写入；再传空串三字段后 meta 里对应字段为空串（`omitempty` 不落盘）；未知章号 → 错误 `没有这一章`。
- `TestSetBookTTSPreservesMetadata`：seedBook 后手工把 `book.json` 的 `total_seconds` 设为 12.5，`SetBookTTS` 改成 `{fake, v9, +0%}` 后 `TotalSeconds==12.5`、`Author/Title` 不变；`SetBookTTS` 给空 voice 或未知引擎 → 错误。

`delete_test.go`：`TestDeleteDraftRefusesWhileRunningAndForgets`：阻塞任务运行中调用 `DeleteDraft(bookID)` → 错误含 `还有任务在跑` 且书目录仍在；释放并 `waitJob` 完成后 `DeleteDraft(bookID)` 成功，书目录被删、`svc.Jobs().Active()` 为空、`data/jobs/<jobID>.json` 不存在。

Run: `go test ./internal/studio -count=1`
Expected: PASS（全部测试；不访问网络；ffmpeg/ffprobe 用仓库已有要求）。

- [ ] **Step 6: 运行全量检查**

Run: `gofmt -l cmd internal web && go test ./... && make test`
Expected: `gofmt -l` 无输出；所有包 PASS。

- [ ] **Step 7: Commit**

```sh
git add internal/studio
git commit -m "feat: studio local library service with jobs and settings"
```

---

### Task 4: 环境自检（poppler / ffmpeg / edge-tts / llama_tts / whisper / LLM / sh）

**Files:**
- Create: `internal/studio/envcheck/check.go`
- Test: `internal/studio/envcheck/check_test.go`

**Interfaces:**
- Consumes: `studiocfg.Config`、`*publish.Client`（`BookStatus(ctx, author, title)` 与 `*publish.APIError{StatusCode, Code, Detail}`）、`exec.CommandContext`、`net/http`、`encoding/json`。
- Produces:

```go
package envcheck

type Item struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Reason string `json:"reason,omitempty"`
}

type Options struct {
	// Command 可注入（测试用）；nil 时用 exec.CommandContext。
	Command func(ctx context.Context, name string, args ...string) *exec.Cmd
	// HTTPClient 可注入；nil 时用带 Timeout 的 http.Client。
	HTTPClient *http.Client
	// Timeout 是单项超时，默认 5s。
	Timeout time.Duration
}

// Check 并行执行全部检查，但按固定顺序返回。
func Check(ctx context.Context, cfg *studiocfg.Config, client *publish.Client, opts Options) []Item
```

固定顺序与判定（`name` 精确值）：

1. `poppler`：`cfg.Poppler.Pdftotext`、`Pdfimages`、`Pdfinfo` 三个可执行存在（含路径分隔符则 `os.Stat` 且非目录；否则 `exec.LookPath`）；缺失项拼成 `"pdftotext: <err>; pdfinfo: <err>"`。
2. `ffmpeg`：`cfg.FFmpeg.FFmpeg`、`cfg.FFmpeg.FFprobe` 同上。
3. `edge-tts`：在 `cfg.TTS.Engines` 里找 `ID == "edge"` 且 `Type == "exec"` 的引擎；找不到 → `OK=true, Reason="未配置 edge 引擎（可选）"`。找到则：`command` 非空、`command[0]` 存在、所有以 `.py` 结尾的参数所指文件存在，然后执行 `<command[0]> -c "import edge_tts"`（经 `Options.Command`，单项超时）；失败 reason 取 `strings.TrimSpace(string(output))` 截断 200 字符。
4. `llama_tts:<engineID>`：对每个 `Type == "llama_tts"` 的引擎（按 ID 升序）一项；`GET <base_url 去尾斜杠>/health`：200 → ok；503 → `GET /health 返回 503（模型可能还在加载）`；其他状态 → `GET /health 返回 <code>`；请求错误 → `连不上 <base_url>（llama-server 启动了吗？）: <err>`。
5. `whisper`：`!cfg.ASR.Enabled` → `OK=true, Reason="asr.enabled=false（未启用）"`；否则检查 `cfg.ASR.WhisperCLI` 可执行存在、`cfg.ASR.Model` 文件存在，缺失项拼进 reason（如 `whisper_cli 不存在: ...`、`model 不存在: ...`）。
6. `llm`：`BaseURL` 空 → `未配置 llm.base_url`；`Model` 空 → `未配置 llm.model`；`GET <base_url 去尾斜杠>/models`（`api_key` 非空时带 `Authorization: Bearer <api_key>`）；非 200 → `GET /models 返回 <code>`；否则解析 `{"data":[{"id":"..."}]}`，`Model` 不在列表中 → `模型 <model> 不在 /models 列表`；成功 `OK=true`。请求错误 → `连不上 <base_url>: <err>`。
7. `server`：`client == nil` → `未配置 server（server.url / server.token）`；调用 `client.BookStatus(ctx, "tingshu-envcheck", "probe")`：成功 → `OK=true`；`*publish.APIError` 且 `StatusCode == 404` → `OK=true, Reason="已连接，token 有效"`；`401` → `OK=false, Reason="认证失败：token 不对（应为 sh 上 data/.token）"`；其他 API 错误 → `服务端返回 <StatusCode>: <Code> <Detail>`；非 API 错误 → `连不上 <cfg.Server.URL>: <err>`。

每项在独立 goroutine 里跑，各自用 `context.WithTimeout(ctx, timeout)`（`opts.Timeout <= 0` 取 5s），结果按索引收集后返回；`Reason` 为空的成功项也保留。

- [ ] **Step 1: 写失败的测试（httptest + 临时假文件 + 注入 Command）**

`internal/studio/envcheck/check_test.go` 的关键部分：

```go
package envcheck

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nzai/tingshu/internal/publish"
	rootcfg "github.com/nzai/tingshu/internal/config"
	studiocfg "github.com/nzai/tingshu/internal/studio/config"
)

func TestEnvcheckHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_ENVCHECK_HELPER") != "1" {
		return
	}
	if os.Getenv("ENVCHECK_FAIL") == "1" {
		fmt.Fprintln(os.Stderr, "ModuleNotFoundError: No module named 'edge_tts'")
		os.Exit(1)
	}
	os.Exit(0)
}

func fakeFile(t *testing.T, name string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

type servers struct {
	llm, llama, sh *httptest.Server
}

func newServers(t *testing.T) servers {
	t.Helper()
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" { t.Errorf("unexpected llm path %s", r.URL.Path) }
		w.Write([]byte(`{"data":[{"id":"m1"},{"id":"m2"}]}`))
	}))
	llama := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health" { t.Errorf("unexpected llama path %s", r.URL.Path) }
		w.WriteHeader(200)
	}))
	sh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer tok" {
			w.WriteHeader(401)
			w.Write([]byte(`{"error":"unauthorized"}`))
			return
		}
		w.WriteHeader(404)
		w.Write([]byte(`{"error":"book_not_found"}`))
	}))
	t.Cleanup(func() { llm.Close(); llama.Close(); sh.Close() })
	return servers{llm, llama, sh}
}

func baselineCfg(t *testing.T, s servers) *studiocfg.Config {
	t.Helper()
	py := fakeFile(t, "python.exe")
	script := fakeFile(t, "edge_bridge.py")
	return &studiocfg.Config{
		LLM: rootcfg.LLM{BaseURL: s.llm.URL + "/v1", Model: "m1"},
		TTS: rootcfg.TTS{DefaultEngine: "edge", Engines: []rootcfg.Engine{
			{ID: "edge", Type: "exec", Command: []string{py, script}},
			{ID: "qwen", Type: "llama_tts", BaseURL: s.llama.URL, SpeakerRef: "x.mp3"},
		}},
		ASR: rootcfg.ASR{Enabled: true, WhisperCLI: fakeFile(t, "whisper-cli.exe"), Model: fakeFile(t, "ggml.bin")},
		Poppler: rootcfg.Poppler{Pdftotext: fakeFile(t, "pdftotext.exe"),
			Pdfimages: fakeFile(t, "pdfimages.exe"), Pdfinfo: fakeFile(t, "pdfinfo.exe")},
		FFmpeg: rootcfg.FFmpeg{FFmpeg: fakeFile(t, "ffmpeg.exe"), FFprobe: fakeFile(t, "ffprobe.exe")},
		Server: studiocfg.Server{URL: s.sh.URL, Token: "tok"},
	}
}

func okCmd(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=TestEnvcheckHelperProcess", "--")
	cmd.Env = append(os.Environ(), "GO_WANT_ENVCHECK_HELPER=1")
	return cmd
}

func byName(items []Item, name string) Item {
	for _, it := range items {
		if it.Name == name {
			return it
		}
	}
	return Item{Name: name, OK: false, Reason: "missing item"}
}

func TestCheckAllOKInFixedOrder(t *testing.T) {
	s := newServers(t)
	cfg := baselineCfg(t, s)
	items := Check(context.Background(), cfg, publish.NewClient(cfg.Server.URL, cfg.Server.Token),
		Options{Command: okCmd, Timeout: 2 * time.Second})
	want := []string{"poppler", "ffmpeg", "edge-tts", "llama_tts:qwen", "whisper", "llm", "server"}
	if len(items) != len(want) {
		t.Fatalf("items = %+v", items)
	}
	for i, n := range want {
		if items[i].Name != n || !items[i].OK {
			t.Errorf("第 %d 项 = %+v，期望 %s 且 ok", i, items[i], n)
		}
	}
}
```

其余用例（断言见括号）：
- `TestCheckMissingBinaries`：`cfg.Poppler.Pdfinfo=filepath.Join(t.TempDir(),"nope")`、`cfg.FFmpeg.FFprobe=.../"nope"`、`cfg.ASR.Model=.../"nope.bin"` → `byName(items,"poppler")` 失败且 Reason 含 `pdfinfo`；`ffmpeg` 失败且 Reason 含 `ffprobe`；`whisper` 失败且 Reason 含 `nope.bin`；其他项仍 ok。
- `TestCheckEdgeTTSPythonImport`：`opts.Command` 返回带 `ENVCHECK_FAIL=1` 的 helper 进程 → `edge-tts` 失败且 Reason 含 `edge_tts`；把 `edge` 引擎删掉 → `edge-tts` ok 且 Reason 含 `可选`；把 python 路径指向不存在文件 → 失败且 Reason 含该路径。
- `TestCheckLlamaServer`：`/health` 503 → 失败 Reason 含 `503`；`s.llama.Close()` 后 → 失败 Reason 含 `连不上`。
- `TestCheckLLM`：cfg.LLM.Model 改为 `"m9"` → 失败 Reason 含 `m9`；`/models` 返回非 200 → 失败 Reason 含状态码；关闭 `s.llm` → 失败 Reason 含 `连不上`。
- `TestCheckServer`：正常 404 → `server` ok；把 `publish.NewClient` 换成错 token（handler 返回 401）→ 失败 Reason 含 `data/.token`；`s.sh.Close()` 后 → 失败 Reason 含 `连不上`。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/studio/envcheck`
Expected: FAIL（包/`Check` 未定义）。

- [ ] **Step 3: 实现 `check.go`**

按 Interfaces 的判定逐项实现，要点：
- `lookExecutable(name string) error`：空串 → `errors.New("未配置")`；含 `/` 或 `\` → `os.Stat`，`info.IsDir()` → 报错，否则 `exec.LookPath(name)`；错误消息带路径。
- `run(ctx, name, args...)` 通过 `opts.Command`（nil 时 `exec.CommandContext`）执行并 `CombinedOutput()`，超时用单项 ctx。
- 并行执行：`items := make([]Item, len(tasks))`，`var wg sync.WaitGroup`，每项 goroutine 只写自己的下标，`wg.Wait()` 后按顺序返回。`ctx` 先包一层默认超时再为每项派生。
- 复用同一个 `*http.Client`（`opts.HTTPClient` 为 nil 时 `&http.Client{}`——超时由每项 ctx 控制）。构造请求用 `http.NewRequestWithContext`。
- 不要把 URL、token、或堆栈写进 `Reason` 之外的地方；失败原因保持用户能照着修（缺哪个路径、哪个状态码、连不上哪个 host）。

- [ ] **Step 4: 运行测试确认通过**

Run: `go test ./internal/studio/envcheck -v`
Expected: PASS（全部子用例；只连本机 `httptest`，不联网）。

- [ ] **Step 5: Commit**

```sh
git add internal/studio/envcheck
git commit -m "feat: studio environment self-check"
```

---

### Task 5: 上架流程（按章增量、摘要、真实字节进度、失败 abort/重试）

**Files:**
- Create: `internal/studio/publisher/publisher.go`（类型、`New`、`ExplainError`）
- Create: `internal/studio/publisher/plan.go`（`Plan`、`missingRequired`、`validateBookID`）
- Create: `internal/studio/publisher/publish.go`（`Publish`、重试、abort）
- Test: `internal/studio/publisher/fake_server_test.go`（按冻结契约的 httptest 假发布服务）
- Test: `internal/studio/publisher/plan_test.go`、`internal/studio/publisher/publish_test.go`

**Interfaces:**
- Consumes（只引用冻结 API）：`publish.NewClient(baseURL, token)`、`(*publish.Client).{BookStatus,Begin,UploadFile,Commit,Abort}`、`publish.BuildManifest`、`publish.ValidateManifest`、`publish.RequiredFiles`（四个必需文件名）、`publish.IsAllowedFile`、`publish.ContentHash`、`publish.APIError{StatusCode,Code,Detail}`、`publish.{StateUploading,StateReady,StateOffShelf,CodeChapterUploading,CodeChapterOffShelf,CodeMissingRequiredFiles}`、`publish.ChapterManifest/FileEntry/BeginResponse/CommitResponse/BookStatus/ChapterStatus`。
- Produces：

```go
package publisher

// Busy 报告该章当前是否有生成任务（排队或运行）。nil 表示都空闲。
type Busy func(bookID string, num int) bool

type ChapterInfo struct {
	Num   int
	Title string
	Dir   string
}

type ChapterState string

const (
	StateNotGenerated ChapterState = "not_generated" // 未生成：缺少必需文件
	StateSkipped      ChapterState = "skipped"       // 跳过：正在生成中
	StateToUpload     ChapterState = "to_upload"     // 待上传：新增或内容变化
	StateUploading    ChapterState = "uploading"     // 上传中
	StateReady        ChapterState = "ready"         // 已上架
	StateOffShelf     ChapterState = "off_shelf"     // 已下架
	StateFailed       ChapterState = "failed"        // 失败
)

type ChapterPlan struct {
	Num         int
	Title       string
	Dir         string
	State       ChapterState
	Reason      string
	Missing     []string // 缺失或为空的必需文件（按字母序）
	Hash        string   // 本地章内容哈希（publish.BuildManifest）
	Files       []publish.FileEntry
	Bytes       int64 // 本章待上传总字节
	ServerState string
	ServerHash  string
	Uploadable  bool
}

type Plan struct {
	BookID     string
	Author     string
	Title      string
	Chapters   []ChapterPlan
	Uploadable int
	Skipped    int
	TotalBytes int64
	Summary    string // "可上架 X/Y 章，跳过 Z 章"
}

type Progress struct {
	BookID  string
	Chapter int
	Phase   string // "begin" | "upload" | "commit" | "done" | "failed" | "abort" | "skipped"
	File    string
	Reason  string
	Sent    int64 // 本次上架已发送字节（含当前文件已发送部分）
	Total   int64 // Plan.TotalBytes
	Err     error // 已翻译成用户可读中文
}

type ChapterResult struct {
	Num           int
	State         ChapterState
	Reason        string
	Err           error
	UploadedBytes int64
}

// Result 只统计 Plan 中 Uploadable 的章；其余章（ready/off_shelf/not_generated/skipped）
// 不进入 Chapters，调用方在上传结束后重新 Plan 获取最新状态。
type Result struct {
	Chapters  []ChapterResult
	Uploaded  int
	Failed    int
	Skipped   int
	SentBytes int64
}

type Publisher struct {
	// Backoff 可注入（测试设为 0）；nil 时 attempt 次重试前等 attempt*500ms。
	Backoff func(attempt int) time.Duration
	// ...
}

func New(client *publish.Client, busy Busy) *Publisher
func (p *Publisher) Plan(ctx context.Context, bookID string, chapters []ChapterInfo) (Plan, error)
func (p *Publisher) Publish(ctx context.Context, bookID string, plan Plan, onProgress func(Progress)) Result
func ExplainError(err error) string
```

固定规则：

- **`Plan`**：
  1. `validateBookID(bookID)` 拆出 `author, title`：必须恰有一个 `/`，两段非空、不含 `..`、`\`、控制字符；`title` 里不能再有 `/`。
  2. `GET BookStatus`：`*publish.APIError` 404 → 视作所有章 `absent`（空 map）；其他错误返回 `fmt.Errorf("查询服务端状态: %s", ExplainError(err))`。
  3. 逐章（顺序按传入 `chapters`）：
     - **先查 Busy**：`busy != nil && busy(bookID, ch.Num)` → `State=StateSkipped, Reason="正在生成中"`（不可上传）。
     - **必需文件**：对 `publish.RequiredFiles` 的每个名字，文件不存在或 `Info().Size() == 0` 记入 `Missing`（按字母序）；非空 → `State=StateNotGenerated, Reason="缺少必需文件: "+strings.Join(missing, ", ")`。
     - `m, err := publish.BuildManifest(ch.Dir)`：错误 → `State=StateFailed, Reason="读章节文件失败: "+err.Error()`；`publish.ValidateManifest(m.Files)` 错误 → `State=StateNotGenerated, Reason="章节清单不完整: "+err.Error()`。
     - 与服务端比对（`srv, exists := serverStates[ch.Num]`）：
       - `exists && srv.State != publish.StateUploading && srv.Hash == m.Hash`：`srv.State == off_shelf` → `State=StateOffShelf, Reason="未变化（保持下架）"`；`ready` → `State=StateReady, Reason="未变化"`；其他同哈希状态 → `State=StateSkipped, Reason="哈希未变化"`。均不可上传。
       - 否则可上传：`State=StateToUpload, Uploadable=true, Bytes=sum(Files.Size)`；`Reason`：`!exists → "新增"`；`srv.State == uploading → "服务端有未完成的上传（重新开始）"`；否则 `"内容有变化"`。
     - 记录 `ServerState/ServerHash`（存在时）、`Hash=m.Hash`、`Files=m.Files`。
  4. 汇总：`Uploadable` = 可上传章数；`Skipped = len(chapters) - Uploadable`；`TotalBytes` = 可上传章 `Bytes` 之和；`Summary = fmt.Sprintf("可上架 %d/%d 章，跳过 %d 章", Uploadable, len(chapters), Skipped)`。
- **`Publish`**（只遍历 `plan.Chapters` 中 `Uploadable` 的章）：
  1. 每章开始前**再检查**：`ctx.Err() != nil` 则停止；`busy(bookID, ch.Num)` → `ChapterResult{State: StateSkipped, Reason:"正在生成中"}`（emit `Progress{Phase:"skipped"}`）；再 `publish.BuildManifest(ch.Dir)`，若失败/缺必需文件/`m.Hash != ch.Hash` → `StateSkipped, Reason:"本地内容已变化，请重新上架"`（emit skipped）。跳过的章 `Result.Skipped++`。
  2. `Begin(ctx, author, title, num, publish.ChapterManifest{Hash: m.Hash, Files: m.Files})`；失败 → `StateFailed`，`Err = errors.New(ExplainError(err))`，不发 abort（没有 uploadId），继续下一章。
  3. 文件按 `Path` 升序上传；对每个文件每轮重试重新打开文件：`UploadFile(ctx, uploadID, entry, f, func(sent int64){ emit(Progress{Phase:"upload", Chapter:num, File:entry.Path, Sent: baseSent+chapterSent+sent, Total: plan.TotalBytes}) })`。`baseSent` 是本次已完整上架的章字节和，`chapterSent` 是本章已完整传完的文件字节和。**重试**：仅对传输错误或 `*publish.APIError` 的 `429`/`>=500` 重试，同一文件最多 3 次尝试，第 n 次失败后按 `Backoff(n)` 等待（`select` 监听 `ctx.Done()`）；`4xx`（除 429）不重试。失败 → **best-effort `abort`**（用独立的 `context.WithTimeout(context.Background(), 15*time.Second)` 调 `client.Abort(uploadID)`，忽略其错误）→ `StateFailed, Err = errors.New("上传 <path> 失败: "+ExplainError(err))`，emit `failed`，继续下一章。
  4. `Commit`：仅对传输错误/`429`/`>=500` 最多尝试 2 次；失败同样 best-effort `abort`，`StateFailed, Err = errors.New("提交失败: "+ExplainError(err))`。成功 → `StateReady`；`UploadedBytes=ch.Bytes`；`baseSent += ch.Bytes`；`Uploaded++`；emit `done`。
  5. 全部结束 `Result.SentBytes = baseSent`。终态章接着计划里的下一章继续，不因一章失败中断整本。
- **`ExplainError`**（用 `errors.As` 匹配 base 上 `publish.APIError` 的实际错误值；`Detail` 按实际类型用 `fmt.Sprint` 格式化，不假设是 string）：
  - 401 → `认证失败：检查 studio.yaml 的 server.token（应为 sh 上 data/.token 的值）`
  - 404 → `服务端找不到这本书`
  - 409：`CodeChapterUploading` → `该章正在上传中（不可播）`；`CodeChapterOffShelf` → `该章已下架`；其他 → `冲突（409）: <code>`
  - 422：`CodeMissingRequiredFiles` → `缺少必需文件（missing_required_files）: <detail>`；其他 → `校验失败: <code> <detail>`
  - 其他状态码 → `服务端返回 <StatusCode>: <code> <detail>`；非 API 错误 → `err.Error()`；nil → `""`。

- [ ] **Step 1: 写假发布服务与失败的测试**

`fake_server_test.go` 要点（状态机按冻结契约 5.3/5.4）：
- `httptest.NewServer` 路由：
  - 认证：所有 `/api/publish/...` 请求要求 `Authorization: Bearer <token>`，否则 401 `{"error":"unauthorized"}`。
  - `GET /api/publish/books/{author}/{title}`：作者书名不符 → 404 `{"error":"book_not_found"}`；否则序列化 `publish.BookStatus`（`absent` 章不出现，`off_shelf`/`uploading` 出现并带 `Hash`）。
  - `POST .../chapters/{num}/begin`：把请求体解码到测试本地结构（字段 `Hash string` 配 JSON 标签 `json:"hash"`，`Files []publish.FileEntry` 配 `json:"files"`；不依赖 `ChapterManifest` 字段 tag，按冻结 JSON 字段写）；缺四个必需文件 → 422 `{"error":"missing_required_files","detail":[...]}`（用 `publish.CodeMissingRequiredFiles`）；记录 `prevState/prevHash/prevFiles`，章状态置 `uploading`、章 hash 置 begin 的 `Hash`，创建 `uploadID`（随机 hex），返回 `publish.BeginResponse{UploadID, State: "uploading"}`（响应字段按冻结 JSON：`uploadId`/`state`，可直接编码 `BeginResponse`）；同章重开使旧 `uploadId` 失效。
  - `PUT /api/publish/uploads/{uploadId}/files/{path}?sha256=<hex>`：校验收到的 path 白名单（`publish.IsAllowedFile`）与简单文件名，取请求体验 sha256 与 query 比较，暂存到 session；body 不直接改书库章文件。
  - `POST /api/publish/uploads/{uploadId}/commit`：把 session 文件合成 `publish.FileEntry` 列表，校验收到的必需文件与 `publish.ContentHash(entries) == session.hash`；通过 → 原子把 session 文件应用到章、`state=ready`、`hash=session.hash`，返回 `publish.CommitResponse{State: publish.StateReady, Hash: ...}`；失败 → 回退上一稳定状态（文件清空/恢复 `prevState/prevHash/prevFiles`，`prevState` 为 absent 则删章）并返回 422（`failNextCommit` 用 `{"error":"hash_mismatch","detail":[...]}`）。
  - `POST /api/publish/uploads/{uploadId}/abort`：恢复上一稳定状态、删除 session，返回 200 `{}`。
- 测试可控字段：`writes []string`（记录 `"begin:<n>"`、`"put:<n>:<path>"`、`"commit:<n>"`、`"abort:<n>"`）、`failNextCommit int`、`failPut map[string]int`（剩余 500 次数）、`rejectBegin422 bool`、`token string`；辅助方法 `seedReady(num, hash, files)`、`seedOffShelf(num, hash, files)`、`seedUploading(num, hash)`、`chapter(num)`、`writesCopy()`、`filesOf(num)`。
- 测试构造章目录辅助：`writeChapterDir(t, bookDir, num, files map[string]string)` 写 `chapters/NN/<name>`；`completeFiles()` 返回四个必需文件（`meta.json` 为 `{"num":N}`、`audio.mp3` 为 `"AUDIO-<n>"`、`cues.json` 为 `[{"s":0,"e":1,"t":"甲。"}]`、`script.txt` 为 `"TITLE: 测\n\n甲。"`）。

`plan_test.go` 关键用例（含断言）：

```go
func TestPlanSummaryStatesAndMissing(t *testing.T) {
	fake := newFakeServer(t, "作者 名", "书 名")
	bookDir := t.TempDir()
	files1 := completeFiles(1)
	files2 := completeFiles(2)
	files3 := completeFiles(3)
	delete(files3, "cues.json")
	ch1Dir := writeChapterDir(t, bookDir, 1, files1)
	writeChapterDir(t, bookDir, 2, files2)
	writeChapterDir(t, bookDir, 3, files3)

	m1, err := publish.BuildManifest(ch1Dir)
	if err != nil { t.Fatal(err) }
	fake.seedReady(1, m1.Hash, files1) // 服务端已是同内容

	chapters := []ChapterInfo{{Num: 1, Title: "一", Dir: ch1Dir},
		{Num: 2, Title: "二", Dir: filepath.Join(bookDir, "chapters", "02")},
		{Num: 3, Title: "三", Dir: filepath.Join(bookDir, "chapters", "03")}}
	pub := New(publish.NewClient(fake.srv.URL, "tok"), nil)
	plan, err := pub.Plan(context.Background(), "作者 名/书 名", chapters)
	if err != nil { t.Fatal(err) }
	if plan.Uploadable != 1 || plan.Skipped != 2 ||
		plan.Summary != "可上架 1/3 章，跳过 2 章" {
		t.Fatalf("汇总不对: %+v", plan)
	}
	if plan.Chapters[0].State != StateReady || plan.Chapters[1].State != StateToUpload ||
		plan.Chapters[1].Reason != "新增" || plan.Chapters[2].State != StateNotGenerated {
		t.Fatalf("章状态不对: %+v", plan.Chapters)
	}
	if len(plan.Chapters[2].Missing) != 1 || plan.Chapters[2].Missing[0] != "cues.json" {
		t.Fatalf("missing = %v", plan.Chapters[2].Missing)
	}
	wantBytes := int64(len(files2["meta.json"]) + len(files2["audio.mp3"]) +
		len(files2["cues.json"]) + len(files2["script.txt"]))
	if plan.TotalBytes != wantBytes || plan.Chapters[1].Bytes != wantBytes {
		t.Fatalf("总字节 = %d，单章 = %d，期望 %d", plan.TotalBytes, plan.Chapters[1].Bytes, wantBytes)
	}
}
```

其余 `plan_test.go` 用例：
- `TestPlanBusyWinsOverMissingAndBlocksUpload`：busy 返回 true 的章即使四个文件齐全也 `StateSkipped, Reason=="正在生成中"`、`Uploadable=false`；缺文件的忙章同样是 `skipped` 而非 `not_generated`。
- `TestPlanEachRequiredFileMissing`：对 `meta.json`/`audio.mp3`/`cues.json`/`script.txt` 逐个删除（及把 `audio.mp3` 写成 0 字节）→ `StateNotGenerated`、`Missing` 含该文件、不可上传。
- `TestPlanOptionalAndWhitelist`：章目录加 `done.json`、`figcache.json`、`pronounce.json`、`source.pdf` → 不进 `Files`、不影响可上传；加 `source.json`、`align.json`、`fig-p1-1.png` 时进 `Files`；不加可选文件仍可上传。
- `TestPlanOffShelfAndUploading`：服务端 `off_shelf` 且哈希相同 → `StateOffShelf`、Reason 含 `保持下架`、不可上传；`off_shelf` 但哈希不同 → `StateToUpload`、Reason 含 `内容有变化`；`uploading` 且哈希相同 → `StateToUpload`、Reason 含 `未完成`（允许重新 begin 重开）。
- `TestPlanServerAuthAnd404`：token 错 → `Plan` 返回错误含 `认证失败`；服务端 404（书不存在）→ 所有完整章均为 `to_upload`（`新增`）。
- `TestPlanRejectsBadBookID`：`"no-slash"`、`"a/../b"`、`"/b"`、`"a/"`、`"a/b/c"`、`"a\\b/c"` 全部返回错误。

`publish_test.go` 关键用例：

```go
func TestPublishReportsRealByteProgress(t *testing.T) {
	fake := newFakeServer(t, "A", "B")
	bookDir := t.TempDir()
	files1, files2 := completeFiles(1), completeFiles(2)
	d1 := writeChapterDir(t, bookDir, 1, files1)
	d2 := writeChapterDir(t, bookDir, 2, files2)
	chapters := []ChapterInfo{{Num: 1, Dir: d1}, {Num: 2, Dir: d2}}
	pub := New(publish.NewClient(fake.srv.URL, "tok"), nil)
	plan, err := pub.Plan(context.Background(), "A/B", chapters)
	if err != nil || plan.Uploadable != 2 { t.Fatalf("plan=%+v err=%v", plan, err) }

	var events []Progress
	res := pub.Publish(context.Background(), "A/B", plan, func(p Progress) { events = append(events, p) })
	if res.Uploaded != 2 || res.Failed != 0 || res.SentBytes != plan.TotalBytes {
		t.Fatalf("result = %+v, total=%d", res, plan.TotalBytes)
	}
	var sawPartial bool
	last := int64(-1)
	for _, e := range events {
		if e.Phase == "upload" {
			if e.Sent < last { t.Fatalf("上传进度回退: %d -> %d", last, e.Sent) }
			last = e.Sent
			if e.Sent > 0 && e.Sent < plan.TotalBytes { sawPartial = true }
		}
	}
	if !sawPartial { t.Fatalf("没有看到中间字节进度（不能只在 done 时跳到 100%%）: %+v", events) }
	if events[len(events)-1].Phase != "done" || events[len(events)-1].Sent != plan.TotalBytes {
		t.Fatalf("最后一个事件 = %+v", events[len(events)-1])
	}
	if fake.chapter(1).state != "ready" || fake.chapter(2).state != "ready" {
		t.Fatalf("服务端状态未变 ready: %+v %+v", fake.chapter(1), fake.chapter(2))
	}
}
```

其余 `publish_test.go` 用例：
- `TestPublishIncrementalOnlyChanged`：服务端 ch1 已 `ready` 且哈希匹配，本地只改 ch2 → `Plan` 只有 ch2 可上传；`Publish` 后 `fake.writes` 只含 ch2 的 `begin/put/commit`（无 ch1 写请求），`res.Uploaded==1`；服务端 ch1 原文件未被覆盖。
- `TestPublishBusyAndChangedAtPublishTime`：`Plan` 时两章均可上传；`Publish` 前把 `busy` 切成 ch1 忙、并把 ch2 的 `cues.json` 改掉 → `res.Skipped==2`、`res.Uploaded==0`、`fake.writes` 为空、`Progress` 有 `skipped` 事件。
- `TestPublishRetriesTransientPutAndAbortsOnFailure`：`fake.failPut["audio.mp3"]=1`、`pub.Backoff=func(int) time.Duration { return 0 }` → 成功且 `put:1:audio.mp3` 记录 2 次；再设 `failPut["audio.mp3"]=99`（重新 Plan，服务端因上次 abort 回到 absent）→ `res.Failed==1`，`put:1:audio.mp3` 记录 3 次，`fake.writes` 含 `abort:1`，服务端 ch1 不存在，失败事件 `Err` 文本含 `上传 audio.mp3 失败`。
- `TestPublishCommitFailureRollsBackAndRetrySucceeds`：两章均可上传，`fake.failNextCommit=1`（第 2 章首次 commit 422）→ 第一次 `Publish`：ch1 ready、ch2 失败（`Err` 含 `校验失败`）、服务端 ch2 回滚为 absent；再次 `Plan` → `Summary=="可上架 1/2 章，跳过 1 章"` 且只有 ch2 可上传；再次 `Publish` → ch2 ready。401：错 token 的 `Plan` 返回错误含 `认证失败`；422 begin：`fake.rejectBegin422=true` → `Publish` 该章 `StateFailed`、`Err` 含 `缺少必需文件`、无 `abort` 请求。
- `TestPublishOldFilesUntouchedWhileUploading`：服务端 ch1 原为 `ready`（旧 hash、旧 `audio.mp3` 内容 `old`），本地音频改为 `new`；在 `onProgress` 收到 `Phase=="upload"` 时读 `fake.chapter(1)`：`state==uploading` 且 `files["audio.mp3"]=="old"`；`Publish` 返回后 `state==ready` 且文件为 `new`。
- `TestPublishOffShelfUnchangedNoWrites`：服务端 ch1 `off_shelf` 且哈希相同 → `Uploadable==0`，`Publish` 零写请求，状态仍 `off_shelf`。
- `TestPublishManifestExcludesDraftFiles`：章目录混入 `done.json`/`pronounce.json`/`figcache.json`/`source.pdf`，且含可选 `source.json`/`fig-p1-1.png` → `fake.filesOf(1)` 的键集合 == 四个必需文件 + 两个可选文件；无 `done.json` 等。
- `TestExplainErrorMapping`：表驱动断言前缀（401→`认证失败`，409+`CodeChapterUploading`→`上传中`，409+`CodeChapterOffShelf`→`下架`，422+`CodeMissingRequiredFiles`→`缺少必需文件`，500→`500`，`errors.New("boom")`→`boom`，nil→`""`）。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/studio/publisher`
Expected: FAIL（包与 `Publisher` 等未定义）。

- [ ] **Step 3: 实现 `publisher.go` / `plan.go` / `publish.go`**

按 Interfaces 的固定规则实现。要点：
- `missingRequired(dir)` 返回排序后的缺失文件名（`publish.RequiredFiles` 中 `os.Stat` 失败或 size==0 的名字）。
- `Publisher` 持有 `client *publish.Client`、`busy Busy`；`Backoff` 字段在 `Publish` 内读（nil 用默认）。
- 上传文件前排序：`files := append([]publish.FileEntry(nil), m.Files...); sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })`；传给 `Begin` 的用 `m`（`publish.BuildManifest` 的结果）。
- `isRetryable(err)`：`ctx.Err()` 非空 → false；`errors.As(err, &apiErr)` → `apiErr.StatusCode == 429 || apiErr.StatusCode >= 500`；其他错误 → true。
- `waitBackoff(ctx, attempt)` 用 `p.Backoff` 或默认值，`time.NewTimer` + `select`；`attempt` 从 1 开始。
- `abort(uploadID)` 独立 15s context；忽略错误。
- 不要在包内保存跨次 `Publish` 的上传状态（每次都用 `Plan` 结果重新开始）；不修改 `internal/publish` 的任何文件。

- [ ] **Step 4: 运行测试确认通过**

Run: `gofmt -l internal/studio/publisher && go test ./internal/studio/publisher -count=1 -v`
Expected: 全部 PASS（假服务只监听 `127.0.0.1`；测试不联网）。

- [ ] **Step 5: Commit**

```sh
git add internal/studio/publisher
git commit -m "feat: studio incremental chapter publisher with abort and retry"
```

---

### Task 6: 试听播放器核心（纯函数 + 控制器 + Windows MCI 后端）

**Files:**
- Create: `internal/studio/player/cues.go`（`Cue` 别名、`PositionToLine`、`LineWindow`）
- Create: `internal/studio/player/script.go`（`ChapterScript`、`LoadChapter`）
- Create: `internal/studio/player/controller.go`（`Player` 接口、`Controller`、`State`、`Line`）
- Create: `internal/studio/player/audio_windows.go`（`//go:build windows`，MCI 实现）
- Create: `internal/studio/player/audio_other.go`（`//go:build !windows`，stub）
- Test: `internal/studio/player/cues_test.go`, `internal/studio/player/controller_test.go`, `internal/studio/player/audio_other_test.go`

**Interfaces:**
- Consumes: `pipeline.Cue`（JSON 字段 `s`/`e`/`t`，直接复用避免协议重复）、`store.LoadErr`、`util.FileNonEmpty`、`meta.json`（标题）。
- Produces：

```go
package player

type Cue = pipeline.Cue

const (
	DefaultBefore = 2
	DefaultAfter  = 3
)

// PositionToLine 返回 pos 秒所在的句下标：取 Start <= pos 中 Start 最大的句；
// 早于所有句（含空 cues）返回 -1；句间空隙归前一句；超出末句仍返回末句；不要求 cues 有序。
func PositionToLine(cues []Cue, pos float64) int

// LineWindow 返回要显示的行下标（升序）：以 cur 为锚点前后各 before/after 句，裁到 [0,len)。
// cur < 0 时锚点取 0，cur >= len 时锚点取 len-1，负数 before/after 按 0 处理；空 cues 返回空切片。
func LineWindow(cues []Cue, cur, before, after int) []int

type ChapterScript struct {
	Dir       string
	Title     string
	AudioPath string
	Cues      []Cue
}

// LoadChapter 读 chDir 的 meta.json（可选）、cues.json（必需且非空）、audio.mp3（必需非空）。
func LoadChapter(chDir string) (ChapterScript, error)

// Player 是平台音频后端（Windows 用 MCI；测试用 fake）。
type Player interface {
	Load(path string) error   // 打开音频、准备播放（不自动播放）
	Play() error              // 从当前位置播放；已到末尾则由 Controller 先 Seek(0)
	Pause() error
	Seek(seconds float64) error // 跳到位置；播放中则继续播放
	Position() (float64, error)
	Duration() (float64, error)
	Close() error
}

// NewPlayer 由 audio_windows.go / audio_other.go 各实现一份。
func NewPlayer() Player

type Line struct {
	Index   int
	Text    string
	Current bool
}

type State struct {
	Loaded   bool
	Playing  bool
	Position float64
	Duration float64
	Current  int // -1 = 无当前句
	Lines    []Line
}

type Controller struct{ /* player, cues, before, after, loaded, playing, pos, dur, cur */ }

func NewController(p Player, before, after int) *Controller
func (c *Controller) Load(chDir string) error
func (c *Controller) Play() error
func (c *Controller) Pause() error
func (c *Controller) Toggle() error
func (c *Controller) Seek(seconds float64) error
func (c *Controller) Tick() error // 读 Player.Position 并更新当前句；播到末尾把 Playing 置 false
func (c *Controller) State() State
func (c *Controller) Close() error
```

（`Controller` 只在 UI 线程调用，不做内部加锁。）

固定行为：
- `Load`：先 `player.Close()`（忽略错误）再 `LoadChapter`；成功则 `player.Load(AudioPath)`、`player.Duration()`（错误容忍，记 0）；`loaded=true, playing=false, position=0, current=PositionToLine(cues, 0)`。任何一步失败保持 `Loaded=false` 并返回带原因的 error（`读 cues.json: ...`、`缺少 audio.mp3：<path>（这一章还没生成音频）`、`打开音频: ...`）。
- `Play`：未加载返回错误 `没有加载章节`；已播放直接返回 nil；若 `duration > 0 && position >= duration-0.05` 先 `Seek(0)`；再 `player.Play()`，成功后 `playing=true`。
- `Pause`：未加载报错；未播放直接返回 nil；否则 `player.Pause()` 后 `playing=false`，读一次 `Position()` 更新 `position/current`（读失败忽略）。
- `Seek(seconds)`：未加载报错；`duration <= 0` 时重读 `player.Duration()`；`target` 夹到 `[0, duration]`（duration 为 0 时只保证 `>=0`）；`player.Seek(target)` 失败返回错误且不改状态；成功后用 `player.Position()` 更新（失败则用 target），重算 `current`；若正在播放且 `duration > 0 && position >= duration-0.05` 则 `playing=false`。
- `Tick`：未加载返回 nil；`player.Position()` 失败返回错误且不改状态；成功后更新 `position`、`current`；若 `playing && duration > 0 && position >= duration-0.05` → `playing=false`。
- `State`：`Lines` 由 `LineWindow(cues, current, before, after)` 生成，`Current = (i == current)`；未加载时 `Current=-1`、`Lines` 为空。
- `Close`：调 `player.Close()`，重置 `loaded/playing/position/duration/current`，`cues=nil`，返回其错误。

- [ ] **Step 1: 写纯函数与控制器失败测试**

`cues_test.go`：

```go
package player

import (
	"reflect"
	"testing"
)

func TestPositionToLine(t *testing.T) {
	cues := []Cue{{Start: 0, End: 2, Text: "a"}, {Start: 2, End: 5, Text: "b"}, {Start: 6, End: 9, Text: "c"}}
	cases := []struct {
		pos  float64
		want int
	}{
		{-0.1, -1}, {0, 0}, {1.99, 0}, {2, 1}, {4.9, 1},
		{5.5, 1}, // 句间空隙归前一句
		{6, 2}, {9, 2}, {100, 2}, // 超出末句保持末句
	}
	for _, c := range cases {
		if got := PositionToLine(cues, c.pos); got != c.want {
			t.Errorf("pos=%v got=%d want=%d", c.pos, got, c.want)
		}
	}
	if got := PositionToLine(nil, 1); got != -1 {
		t.Errorf("空 cues 应返回 -1，得到 %d", got)
	}
	late := []Cue{{Start: 0.5, End: 1, Text: "a"}}
	if PositionToLine(late, 0.2) != -1 || PositionToLine(late, 0.5) != 0 {
		t.Errorf("首句非 0 起点处理不对")
	}
	unsorted := []Cue{{Start: 5, End: 6, Text: "late"}, {Start: 0, End: 1, Text: "early"}}
	if got := PositionToLine(unsorted, 1); got != 1 {
		t.Errorf("乱序 cues 应取 Start 最大的命中句，得到 %d", got)
	}
}

func TestLineWindow(t *testing.T) {
	cues := make([]Cue, 5)
	check := func(name string, cur, before, after int, want []int) {
		t.Helper()
		if got := LineWindow(cues, cur, before, after); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %v want %v", name, got, want)
		}
	}
	check("开头", 0, 1, 2, []int{0, 1, 2})
	check("中间", 2, 1, 1, []int{1, 2, 3})
	check("末尾", 4, 1, 2, []int{3, 4})
	check("无当前句", -1, 1, 2, []int{0, 1, 2})
	check("负数参数", 2, -1, -1, []int{2})
	check("cur 越界", 99, 1, 1, []int{3, 4})
	if got := LineWindow(nil, 0, 1, 1); len(got) != 0 {
		t.Errorf("空 cues 窗口应为空，得到 %v", got)
	}
}
```

`controller_test.go` 的 fake 与关键用例：

```go
package player

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nzai/tingshu/internal/store"
)

type fakePlayer struct {
	loaded  string
	pos     float64
	dur     float64
	playing bool
	closed  bool
	seeks   []float64

	loadErr, playErr, pauseErr, seekErr, posErr, durErr, closeErr error
}

func (f *fakePlayer) Load(path string) error {
	if f.loadErr != nil { return f.loadErr }
	f.loaded = path
	f.pos = 0
	return nil
}
func (f *fakePlayer) Play() error {
	if f.playErr != nil { return f.playErr }
	f.playing = true
	return nil
}
func (f *fakePlayer) Pause() error {
	if f.pauseErr != nil { return f.pauseErr }
	f.playing = false
	return nil
}
func (f *fakePlayer) Seek(s float64) error {
	if f.seekErr != nil { return f.seekErr }
	f.seeks = append(f.seeks, s)
	f.pos = s
	return nil
}
func (f *fakePlayer) Position() (float64, error) {
	if f.posErr != nil { return 0, f.posErr }
	return f.pos, nil
}
func (f *fakePlayer) Duration() (float64, error) {
	if f.durErr != nil { return 0, f.durErr }
	return f.dur, nil
}
func (f *fakePlayer) Close() error {
	f.closed = true
	f.playing = false
	return f.closeErr
}

func seedListenChapter(t *testing.T, cues []Cue) string {
	t.Helper()
	dir := t.TempDir()
	if err := store.Save(filepath.Join(dir, "meta.json"), map[string]any{"num": 1, "title": "第一章"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(filepath.Join(dir, "cues.json"), cues); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "audio.mp3"), []byte("ID3fake"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func testCues() []Cue {
	return []Cue{{Start: 0, End: 2, Text: "第一句。"}, {Start: 2, End: 5, Text: "第二句。"}, {Start: 6, End: 9, Text: "第三句。"}}
}

func TestControllerLoadPlayPauseAndTick(t *testing.T) {
	fp := &fakePlayer{dur: 10}
	ctrl := NewController(fp, 1, 1)
	if err := ctrl.Load(seedListenChapter(t, testCues())); err != nil {
		t.Fatal(err)
	}
	st := ctrl.State()
	if !st.Loaded || st.Playing || st.Position != 0 || st.Duration != 10 || st.Current != 0 ||
		len(st.Lines) != 2 || st.Lines[0].Index != 0 || !st.Lines[0].Current || st.Lines[1].Index != 1 {
		t.Fatalf("Load 后状态不对: %+v", st)
	}
	if err := ctrl.Play(); err != nil { t.Fatal(err) }
	if !fp.playing || !ctrl.State().Playing {
		t.Fatal("Play 未生效")
	}
	fp.pos = 3
	if err := ctrl.Tick(); err != nil { t.Fatal(err) }
	if st := ctrl.State(); st.Current != 1 || st.Position != 3 {
		t.Fatalf("Tick 未更新当前句: %+v", st)
	}
	fp.pos = 5.5
	ctrl.Tick()
	if got := ctrl.State().Current; got != 1 {
		t.Fatalf("句间空隙应保持前一句（1），得到 %d", got)
	}
	fp.pos = 6
	ctrl.Tick()
	if got := ctrl.State().Current; got != 2 {
		t.Fatalf("进入第三句应高亮 2，得到 %d", got)
	}
	if err := ctrl.Pause(); err != nil { t.Fatal(err) }
	if fp.playing || ctrl.State().Playing {
		t.Fatal("Pause 未生效")
	}
	fp.posErr = errors.New("pos boom")
	if err := ctrl.Tick(); err == nil {
		t.Fatal("Position 失败时 Tick 应返回错误")
	}
	if got := ctrl.State().Position; got != 6 {
		t.Fatalf("Position 失败时不应改状态，得到 %v", got)
	}
}

func TestControllerSeekUpdatesLyricsImmediately(t *testing.T) {
	fp := &fakePlayer{dur: 10}
	ctrl := NewController(fp, 1, 1)
	if err := ctrl.Load(seedListenChapter(t, testCues())); err != nil {
		t.Fatal(err)
	}
	if err := ctrl.Seek(6.5); err != nil { t.Fatal(err) }
	st := ctrl.State()
	if st.Position != 6.5 || st.Current != 2 || !st.Lines[len(st.Lines)-1].Current {
		t.Fatalf("Seek 后歌词应立刻跳到第三句: %+v", st)
	}
	if len(fp.seeks) != 1 || fp.seeks[0] != 6.5 {
		t.Fatalf("seeks = %v", fp.seeks)
	}
	ctrl.Seek(-1)
	if st := ctrl.State(); st.Position != 0 || st.Current != 0 || fp.pos != 0 {
		t.Fatalf("Seek(-1) 应夹到 0: state=%+v pos=%v", st, fp.pos)
	}
	ctrl.Seek(999)
	if st := ctrl.State(); st.Position != 10 || st.Current != 2 || fp.pos != 10 {
		t.Fatalf("Seek(999) 应夹到时长 10: state=%+v pos=%v", st, fp.pos)
	}
	fp.seekErr = errors.New("seek boom")
	if err := ctrl.Seek(1); err == nil {
		t.Fatal("Seek 失败应返回错误")
	}
	if st := ctrl.State(); st.Position != 10 || st.Current != 2 {
		t.Fatalf("Seek 失败不应改状态: %+v", st)
	}
}

func TestControllerEndStopsAndPlayRestartsAtZero(t *testing.T) {
	fp := &fakePlayer{dur: 10}
	ctrl := NewController(fp, 1, 1)
	if err := ctrl.Load(seedListenChapter(t, testCues())); err != nil { t.Fatal(err) }
	if err := ctrl.Play(); err != nil { t.Fatal(err) }
	fp.pos = 9.97
	if err := ctrl.Tick(); err != nil { t.Fatal(err) }
	st := ctrl.State()
	if st.Playing || st.Current != 2 {
		t.Fatalf("播到末尾应停止且保持末句高亮: %+v", st)
	}
	if err := ctrl.Play(); err != nil { t.Fatal(err) }
	if !ctrl.State().Playing || ctrl.State().Position != 0 || ctrl.State().Current != 0 ||
		len(fp.seeks) == 0 || fp.seeks[len(fp.seeks)-1] != 0 {
		t.Fatalf("末尾再播放应从 0 重新开始: state=%+v seeks=%v", ctrl.State(), fp.seeks)
	}
	ctrl.Seek(9.99)
	if ctrl.State().Playing {
		t.Fatal("播放中 Seek 到末尾应置为暂停态")
	}
}

func TestLoadChapterErrorsAndClose(t *testing.T) {
	dir := seedListenChapter(t, testCues())
	os.Remove(filepath.Join(dir, "cues.json"))
	ctrl := NewController(&fakePlayer{dur: 10}, 1, 1)
	if err := ctrl.Load(dir); err == nil || !strings.Contains(err.Error(), "cues.json") {
		t.Fatalf("缺 cues.json 应报错: %v", err)
	}
	if ctrl.State().Loaded {
		t.Fatal("加载失败后 Loaded 应为 false")
	}

	dir2 := t.TempDir()
	store.Save(filepath.Join(dir2, "cues.json"), testCues())
	if err := ctrl.Load(dir2); err == nil || !strings.Contains(err.Error(), "audio.mp3") {
		t.Fatalf("缺 audio.mp3 应报错: %v", err)
	}

	dir3 := seedListenChapter(t, testCues())
	fp := &fakePlayer{dur: 10}
	ctrl3 := NewController(fp, 1, 1)
	if err := ctrl3.Load(dir3); err != nil { t.Fatal(err) }
	if err := ctrl3.Close(); err != nil { t.Fatal(err) }
	if !fp.closed || ctrl3.State().Loaded || ctrl3.State().Current != -1 {
		t.Fatalf("Close 后状态未重置: closed=%v state=%+v", fp.closed, ctrl3.State())
	}
	fp.loadErr = errors.New("bad mp3")
	if err := ctrl3.Load(dir3); err == nil || !strings.Contains(err.Error(), "打开音频") {
		t.Fatalf("Player.Load 失败应包装错误: %v", err)
	}
}
```

`audio_other_test.go`（`//go:build !windows`）：`NewPlayer().Load("x.mp3")` 返回错误且含 `Windows`。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test ./internal/studio/player`
Expected: FAIL（包/函数未定义）。

- [ ] **Step 3: 实现 `cues.go`、`script.go`、`controller.go`、`audio_other.go`**

按 Interfaces 的固定行为实现。`LoadChapter` 用 `store.LoadErr(filepath.Join(chDir, "cues.json"), &cues)`（错误包成 `读 cues.json: %w`），`len(cues)==0` 报 `cues.json 为空`；`meta.json` 读失败忽略标题；音频用 `util.FileNonEmpty(filepath.Join(chDir, "audio.mp3"))` 检查。

`audio_other.go`：

```go
//go:build !windows

package player

import "errors"

type unsupportedPlayer struct{}

func NewPlayer() Player { return unsupportedPlayer{} }

var errNotWindows = errors.New("音频播放只在 Windows 上可用")

func (unsupportedPlayer) Load(string) error         { return errNotWindows }
func (unsupportedPlayer) Play() error               { return errNotWindows }
func (unsupportedPlayer) Pause() error              { return errNotWindows }
func (unsupportedPlayer) Seek(float64) error        { return errNotWindows }
func (unsupportedPlayer) Position() (float64, error) { return 0, errNotWindows }
func (unsupportedPlayer) Duration() (float64, error) { return 0, errNotWindows }
func (unsupportedPlayer) Close() error              { return nil }
```

- [ ] **Step 4: 实现 Windows MCI 后端 `audio_windows.go`**

选型理由（写进文件注释）：MCI 是 Windows 自带解码，无新模块依赖、无 CGo，单个 `studio.exe` + vendor 即可；`mciSendStringW` 以毫秒级 `status position/length` 与 `seek to`/`play from` 支持拖动。

```go
//go:build windows

package player

// NewPlayer 返回 MCI 后端（winmm.dll 的 mciSendStringW，纯 Go syscall）。
func NewPlayer() Player
```

实现约定：
- `syscall.NewLazyDLL("winmm.dll").NewProc("mciSendStringW")`；每次调用传 UTF-16 命令、256 字符错误缓冲，返回码非 0 时把错误缓冲转成中文错误（`MCI 命令失败：<buf>`）。命令里出现的路径用双引号包住；拒绝含 `"` 的路径。
- 每个实例唯一别名 `fmt.Sprintf("thsui%d", atomic.AddInt64(&seq, 1))`。
- `Load(path)`：若已打开先 `Close()`；发 `open "<path>" type mpegvideo alias <alias>`（失败时可选回退：用 `kernel32.GetShortPathNameW` 取 8.3 短路径再试一次，覆盖中文/空格路径）；成功后 `set <alias> time format ms`、`status <alias> length` 记时长（秒）。
- `Play()`：读 `status <alias> position` 得毫秒，发 `play <alias> from <ms>`。
- `Pause()`：`pause <alias>`。
- `Seek(seconds)`：毫秒夹到 `[0, durationMs]`；`seek <alias> to <ms>`；若播放中再发 `play <alias> from <ms>`。
- `Position()`：`status <alias> position` → 秒；`Duration()`：返回 Load 记下的时长（未打开报错）。
- `Close()`：未打开返回 nil；`close <alias>` 后清状态。
- 所有方法在未打开状态下返回错误 `没有打开音频`（`Close` 除外）。

- [ ] **Step 5: 运行测试与交叉编译**

Run:
```sh
gofmt -l internal/studio/player
go test ./internal/studio/player -count=1 -v
GOOS=windows GOARCH=amd64 go build ./internal/studio/player
```
Expected: `go test` 全部 PASS（fake Player 驱动；MCI 代码在 Linux 上不参与编译但通过交叉编译检查）；`GOOS=windows ... go build` 退出 0。

- [ ] **Step 6: Commit**

```sh
git add internal/studio/player
git commit -m "feat: studio listening player core with MCI backend"
```

---

### Task 7: Windigo 界面（windows-only 页面 + 线程模型 + 桌面手测）

**Files:**
- Modify: `internal/winui/run_windows.go`（替换 Task 1 骨架：`App`、`Run`、主窗口、导航、ticker、退出清理）
- Create: `internal/winui/page_library_windows.go`（书库/章节列表、导入区、书级/章节配音设置、生成/重生/进度）
- Create: `internal/winui/page_listen_windows.go`（试听页与 seek/歌词更新）
- Create: `internal/winui/page_publish_windows.go`（上架页：plan/摘要确认/进度/重试）
- Create: `internal/winui/page_settings_windows.go`（只读配置摘要）
- Create: `internal/winui/page_check_windows.go`（环境自检页）
- 所有上述文件首行必须是 `//go:build windows`；非 Windows 继续用 `run_other.go` stub；不改 `tags_test.go` 的约束。

**Interfaces:**
- Consumes: `studiocfg.Load`、`studio.New`/`studio.Service` 的全部方法（Task 3）、`publisher.New`/`Plan`/`Publish`/`ExplainError`/`ChapterState`（Task 5）、`player.NewPlayer`/`NewController`（Task 6）、`envcheck.Check`（Task 4）、`tts.Build` + `Engine.Voices`（列举引擎/音色）、`pdf.NewRunner(...).Metadata`（选 PDF 后预填作者/书名）、`publish.NewClient`。
- Produces: 无新导出 API（`winui.Run(cfgPath string) error` 签名不变）；界面结构与控件对应关系固定如下。

**页面与控制表（固定）** —— 单主窗口 1100×720（`ui.Dpi` 固定布局，全部控件是主窗口子控件；切页用 `win.HWND.ShowWindow(co.SW_SHOW / co.SW_HIDE)` 对每页的 HWND 组切换）：

| 页面 | 控件（Windigo） | 事件 / 行为 |
| --- | --- | --- |
| 导航（所有页顶部） | 5 个 `ui.Button`：书库 / 试听 / 上架 / 设置 / 自检 | `On().BnClicked` → `showPage`（只切显示，不销毁控件） |
| 书库页·书单 | `ui.ListView`（列：作者、书名） | `AddItem(author, title)`；`On().LvnItemChanged(func(p *win.NMLISTVIEW){...})` 里用 `p.IItem >= 0` 且 `p.UNewState&co.LVIS_SELECTED != 0` 过滤选中 → 记录 `selectedBook`（来自 `svc.Library()` 的 `BookView.ID`）→ 重建章列表 |
| 书库页·章节 | `ui.ListView`（列：章、标题、状态、音频、缺失文件、任务） | 行文本来自 `svc.Book(id).Chapters`（`HasAudio`→"已生成/未生成"；`Busy`→"生成中"；`LastJobID` 的 `Job.Phase/Err`）；`LvnItemChanged` 记录 `selectedChapter`；`LvnItemActivate`（双击）→ 打开试听页 |
| 书库页·导入区 | `ui.Button` 选择 PDF；`ui.Edit` 作者/书名/语速/页码范围；`ui.ComboBox` 引擎/音色；`ui.Button` 导入；`ui.Static` 状态行 | 选择 PDF：UI 线程里用 `winsh.IFileOpenDialog`（`win.CoInitializeEx` 已在 `Run` 中调用），过滤器 `*.pdf`；路径写入状态行，goroutine 调 `pdf.NewRunner` 读元数据后 `UiThread` 填作者/书名（仅当为空）。导入：goroutine `svc.ImportPDF(ctx, ImportRequest{...})` → `UiThread` 刷新书单/章列表/状态行（页码范围空则传空串，失败提示可填 `1-20,21-40`） |
| 书库页·配音与生成 | `ui.ComboBox` 引擎（首项"（沿用书的默认）"= `""`，其余引擎 ID）、`ui.ComboBox` 音色、`ui.Edit` 语速、`ui.Button` 设为书默认 / 生成本章 / 重生本章 / 生成整本 / 刷新；`ui.Static` 进度行 | 引擎切换 → 重建音色列表（`Engine.Voices`，缓存于 App；对 `llama_tts` 显示 `label`/`clone`；列表来自启动时 goroutine `tts.Build(cfg.TTS)`，失败只在状态行提示）。设为书默认：goroutine `svc.SetBookTTS`（必须具体引擎/音色/语速）。生成本章/整本：goroutine `svc.StartChapter`/`svc.StartBook`。重生本章：goroutine `svc.RegenChapter(bookID, num, engine, voice, rate)`（空值=沿用默认）。刷新：重新 `svc.Library()`/`svc.Book` 并重建两个列表。进度行每 tick 由 ticker 刷新（见下），不在点击处伪造 |
| 试听页 | `ui.Static` 当前句（`lblNow`）、`ui.Static` 歌词窗（`lblLyrics`，多行）、`ui.Trackbar`（`Range(0,1000)`）、`ui.Button` 播放/暂停、`ui.Static` 时间 | 进入试听（点"试听"按钮或双击章节）：UI 线程 `ctrl.Load(chapterDir)`，失败把原因写进状态行（如"缺少 audio.mp3…"）；成功后显示歌词窗（`State.Lines`，当前句前缀 `▶ `，其余行前加两个空格；用 `lblLyrics.Hwnd().SetWindowText`）。播放按钮：`ctrl.Toggle()` 并更新按钮文字 `▶ 播放`/`❚❚ 暂停`。进度条：`On().WmHScroll(func(ui.WmScroll))` → `target := dur * float64(tbSeek.Pos()) / 1000`；`ctrl.Seek(target)` → 立刻重绘歌词与时间（音频从该位置播/续播）。ticker（UI 线程内）每 ~250ms：若已加载则 `ctrl.Tick()` 后重绘当前句/窗口/时间，并在用户未拖动时 `tbSeek.SetPos(int(pos*1000/dur))` |
| 上架页 | `ui.ListView`（列：章、标题、状态、原因）、`ui.ProgressBar`（`Range(0,1000)`）、`ui.Button` 整本上架…、`ui.Button` 重试失败章节、`ui.Static` 状态行 | "整本上架…"/"重试失败章节"：goroutine `plan, err := pub.Plan(ctx, bookID, chapters)`（chapters 由 `svc.Book` 的 `ChapterView` 转 `publisher.ChapterInfo{Num,Title,Dir}`）→ `UiThread` 用 `plan.Chapters` 重填 `lvPublish`（状态中文映射：`not_generated`未生成、`skipped`跳过、`to_upload`待上传、`uploading`上传中、`ready`已上架、`off_shelf`已下架、`failed`失败；原因列显示 `Reason`/`Missing`）；`Plan` 出错在状态行显示 `err`。若 `plan.Uploadable == 0` → `ui.MsgOk(wnd.Hwnd(), "整本上架", plan.Summary, "没有可上架的章节。\n\n"+跳过明细)` 并结束。否则弹 `ui.MsgOkCancel(wnd.Hwnd(), "确认整本上架", plan.Summary, 明细, "开始上架")`：明细逐章列出 `第 N 章 待上传（<bytes> 字节）` 与 `第 N 章 跳过：<reason>`；取消则不上传。确认 → `app.publishing=true`，goroutine `res := pub.Publish(ctx, bookID, plan, onProgress)`，`onProgress` 对非终态事件节流 ≥100ms 后 `UiThread` 更新 `pbPublish.SetPos(int(Sent*1000/Total))` 与状态行（`第 N 章 <phase> <file> Sent/Total 字节`；`failed` 显示 `Err`）；Publish 返回后 `UiThread` 显示 `已上架 X 章，失败 Y 章，跳过 Z 章` 并再次 `pub.Plan` 刷新列表。重试按钮语义 = 重新 Plan → 摘要确认 → Publish（已成功章哈希未变会被跳过） |
| 设置页 | `ui.Static`（多行只读摘要） | 显示配置文件路径、`data_dir`、`tmp_dir`、`llm.base_url/model`、TTS 默认与引擎列表、ASR 启用/名义路径、poppler/ffmpeg 路径、`server.url` 与"token 已配置(不显示明文)"；底部提示"修改 studio.yaml 后重启 studio 生效" |
| 自检页 | `ui.ListView`（列：检查项、结果、说明）、`ui.Button` 重新检查 | 进入页面或点按钮：goroutine `envcheck.Check(ctx, cfg, publish.NewClient(cfg.Server.URL, cfg.Server.Token), envcheck.Options{})` → `UiThread` 重建列表（结果列 `✓`/`✗`，说明列 `Reason`）；运行中禁用按钮；不要阻塞 UI 线程 |

**线程与长任务规则（固定）**：
- `Run` 开头 `runtime.LockOSThread()`；`win.CoInitializeEx(co.COINIT_APARTMENTTHREADED|co.COINIT_DISABLE_OLE1DDE)` + `defer win.CoUninitialize()`（原生文件框需要 COM 套间）。窗口与所有控件必须在 `wnd.RunAsMain()` 之前创建好并挂好事件（`On()` 在创建后调用会 panic）。
- 所有控件读写只在 UI 线程：事件回调，或 `wnd.UiThread(func(){ ... })`。后台 goroutine 只做 I/O/服务调用，结果通过 `app.post(func(){...})`（即 `wnd.UiThread`）回投；进度回调同样经 `post`（非终态 ≥100ms 节流），避免跨线程 SendMessage 洪泛。
- `Run` 里创建可取消 `ctx, cancel := context.WithCancel(context.Background())`；`RunAsMain()` 返回（窗口关闭）后 `close(app.done)`、`cancel()`、`app.ctrl.Close()`，ticker goroutine 退出。`ticker` 每 250ms 触发一次 UI 线程刷新（`app.tick()`：更新生成进度行、试听 `ctrl.Tick()` 与歌词/进度条、自检/上架按钮禁用态）；章列表只在显式刷新/动作完成后重建，避免选中丢失。

**核心骨架（签名与装配顺序，界面体按上表补齐）**：

```go
// internal/winui/run_windows.go
//go:build windows

package winui

type App struct {
	wnd  *ui.Main
	cfg  *studiocfg.Config
	svc  *studio.Service
	pub  *publisher.Publisher
	ctrl *player.Controller

	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	// 控件分组（按上表创建；页面组 []win.HWND 用于 ShowWindow 切页）
	pageLibrary, pageListen, pagePublish, pageSettings, pageCheck []win.HWND
	lvBooks, lvChapters, lvPublish, lvCheck                      *ui.ListView
	cbEngine, cbVoice                                            *ui.ComboBox
	edAuthor, edTitle, edRate, edPages                           *ui.Edit
	tbSeek                                                       *ui.Trackbar
	pbPublish                                                    *ui.ProgressBar
	lblLibraryStatus, lblNow, lblLyrics, lblTime                 *ui.Static
	lblPublishStatus, lblSettings                                *ui.Static
	// + 上表所有按钮字段

	selectedBook    string
	selectedChapter int
	engines         []engineVoices // 引擎 + 音色缓存（启动 goroutine 填充）
	publishing      bool
	checking        bool
	// ...
}

func Run(cfgPath string) error {
	runtime.LockOSThread()
	if _, err := win.CoInitializeEx(co.COINIT_APARTMENTTHREADED | co.COINIT_DISABLE_OLE1DDE); err != nil {
		return err
	}
	defer win.CoUninitialize()

	cfg, err := studiocfg.Load(cfgPath)
	if err != nil {
		ui.MsgError(win.HWND(0), "tingshu studio", "无法加载配置："+cfgPath, err.Error())
		return err
	}
	svc, err := studio.New(cfg)
	if err != nil {
		ui.MsgError(win.HWND(0), "tingshu studio", "初始化失败", err.Error())
		return err
	}
	wnd := ui.NewMain(ui.OptsMain().
		Title("tingshu studio").Center(true).Size(ui.Dpi(1100, 720)).
		Style(co.WS_CAPTION | co.WS_SYSMENU | co.WS_CLIPCHILDREN | co.WS_VISIBLE |
			co.WS_MINIMIZEBOX | co.WS_MAXIMIZEBOX | co.WS_SIZEBOX))
	app := &App{wnd: wnd, cfg: cfg, svc: svc, done: make(chan struct{})}
	app.ctx, app.cancel = context.WithCancel(context.Background())
	app.pub = publisher.New(publish.NewClient(cfg.Server.URL, cfg.Server.Token), svc.ChapterBusy)
	app.ctrl = player.NewController(player.NewPlayer(), player.DefaultBefore, player.DefaultAfter)
	app.build() // 建全部控件、装事件、加载引擎/音色与首屏数据（必须在 RunAsMain 前）
	go app.ticker()
	_ = wnd.RunAsMain()
	close(app.done)
	app.cancel()
	_ = app.ctrl.Close()
	return nil
}

func (a *App) post(fn func()) { a.wnd.UiThread(fn) }
func (a *App) showPage(page []win.HWND) { /* 先隐藏各页 HWND 组，再 ShowWindow(SW_SHOW) 目标页 */ }
func (a *App) tick() { /* 只在 UI 线程调用：生成进度、试听 Tick、按钮禁用态 */ }
```

各页面文件里的 `build` 方法签名固定为 `func (a *App) buildLibraryPage()`, `buildListenPage()`, `buildPublishPage()`, `buildSettingsPage()`, `buildCheckPage()`, 由 `run_windows.go` 的 `build()` 依次调用；事件处理器命名 `onSelectBook`, `onSelectChapter`, `onPickPDF`, `onImport`, `onSetBookTTS`, `onGenChapter`, `onRegenChapter`, `onGenBook`, `onRefreshLibrary`, `onTogglePlay`, `onSeek`, `onPlanPublish`, `onRetryPublish`, `onRecheck`。所有按钮点击后禁用相关按钮直到对应 goroutine 通过 `post` 恢复，避免重复触发。

- [ ] **Step 1: 实现界面骨架与页面（按上表）**

按上表与骨架实现 6 个 windows 文件；不要新增导出 API；不要做删除/下架按钮、原文视图、主题等范围外 UI。

- [ ] **Step 2: 交叉编译与静态检查**

Run:
```sh
gofmt -l cmd internal web
go test ./internal/winui
GOOS=windows GOARCH=amd64 go build ./...
GOOS=windows GOARCH=amd64 go vet ./cmd/studio ./internal/winui
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w -H=windowsgui" -o tmp/studio.exe ./cmd/studio
```
Expected: `gofmt -l` 空；`go test ./internal/winui` PASS（含 windigo import 必须 `//go:build windows` 的守卫测试）；交叉编译与 vet 退出 0；`tmp/studio.exe` 生成（PE32+ GUI）。

- [ ] **Step 3: 台式机快速手测（构建 + 冒烟）**

在台式机（Windows 11）仓库根目录：

```powershell
go build -trimpath -ldflags "-s -w -H=windowsgui" -o studio.exe ./cmd/studio
```

手测清单（真实深度联调在 Task 8）：
- [ ] 双击 `studio.exe`：出现窗口，无控制台黑框，标题 `tingshu studio`。
- [ ] 故意把 `studio.yaml` 改名后启动：弹窗提示无法加载配置，不崩溃。
- [ ] 5 个导航页可切换；关闭窗口后任务管理器无残留 `studio.exe`。
- [ ] 选 PDF（原生文件框）→ 作者/书名预填可编辑 → 导入成功，书与章出现在列表（目录含中文/空格也要试）。
- [ ] 选引擎/音色/语速 → 生成本章：列表状态与进度行出现真实阶段/百分比/ETA，完成后音频与字幕出现。
- [ ] 试听：播放/暂停正常；拖动进度条，音频与歌词当前行同时跳转，当前行有 `▶` 标记并显示前后句。
- [ ] 切到自检页点重新检查：列出各项结果与原因（此时不需要 sh 也可显示失败原因）。
- [ ] 上架页点"整本上架…"：能弹出摘要确认（无网络时显示明确错误而不是卡死）。

- [ ] **Step 4: Commit**

```sh
git add internal/winui
git commit -m "feat: Windigo studio UI pages with threaded updates and native dialogs"
```

---

### Task 8: 文档、Windows 依赖安装说明与最终验证（含真实 E2E）

**Files:**
- Modify: `README.md`、`AGENTS.md`（不新增其它文档）

**Interfaces:**
- Consumes: 前 7 个任务的全部命令、配置样例与界面流程；服务端分支的 `tingshu serve`（`/api/publish/...`、`/api/library/admin/...`、`/library`，由服务端计划实现，合并前联调）。
- Produces: 文档中的事实来源：两个部署角色、客户端构建/运行/配置、Windows 依赖安装步骤、契约先行开发流程、最终验收命令与 E2E 清单。

- [ ] **Step 1: 更新 `README.md`**

按以下结构调整（保留既有有效内容，冲突处以本节与设计文档为准）：
1. 开头说明两个部署角色：sh `tingshu serve`（`/` 只读播放页 + `/library` 书库维护页 + `/api/publish/...` + `/api/library/admin/...`）；台式机 `cmd/studio` Windigo 原生桌面客户端（本地生成 + 试听 + 整本上架，不监听公网端口）。
2. 新增「台式机客户端（Windows 11）」章节：
   - 依赖安装步骤（按本机实际路径改 `studio.yaml`）：
     1. Go 1.27.x（Windows amd64 安装包，`go version` 验证）；
     2. poppler-windows（解压到如 `D:\tools\poppler`，配置 `poppler.pdftotext/pdfimages/pdfinfo` 指向 `Library\bin\*.exe`，`pdftotext -v` 验证）；
     3. ffmpeg（gyan.dev 的 release 解压，配置 `ffmpeg.ffmpeg/ffprobe`，`ffmpeg -version` 验证）；
     4. Python 3.11（python.org）+ 虚拟环境：`python -m venv D:\tools\venv-edge`，`D:\tools\venv-edge\Scripts\pip install edge-tts`；`tts.engines` 的 `edge` 配 `command: ['D:\tools\venv-edge\Scripts\python.exe', '<仓库>\tools\edge_bridge.py']`；
     5. 本地 TTS 克隆：`llama.cpp` 的 `llama-server.exe` + Qwen3-TTS 模型，启动在 `127.0.0.1:9931`（`llama-server -m <模型> --host 127.0.0.1 --port 9931`，模型路径按本机），`tts.engines` 配 `type: llama_tts`、`base_url: http://127.0.0.1:9931`、`speaker_ref` 指向参考音频、`label` 为显示名；本机无 GPU 或换模型不属于本仓库；
     6. 本机 ASR：`whisper.cpp` release 的 `whisper-cli.exe` + ggml 模型（如 `ggml-large-v3-turbo-q5_0.bin`），配置 `asr.whisper_cli` / `asr.model` / `asr.tmp_dir`，`asr.enabled: true`；不再需要 ssh/scp 与隧道；
     7. 本地 LLM 网关（OpenAI 兼容，默认 `http://127.0.0.1:3425/v1`，`llm.base_url/model`）；不要求台式机对外提供端口；
     8. git：`git switch studio-client && git pull --rebase` 同步代码。
   - 配置：`cp config.studio.example.yaml studio.yaml`，填 Windows 路径、`server.url`（生产 HTTPS）与 `server.token`（sh 上 `cat data/.token`）。
   - 构建与运行：`go build -trimpath -ldflags "-s -w -H=windowsgui" -o studio.exe ./cmd/studio` → 双击 `studio.exe`（单 exe、无黑框）；首次先到"自检"页确认 7 项全绿；流程：导入 PDF → 选音色/语速（书默认或单章覆盖）→ 生成本章/整本并看真实进度 → 试听（播放/暂停、拖动、歌词高亮当前句与前后句）→ 整本上架（先摘要确认，只上传必需文件齐全且当前没有生成任务在跑的章）→ 在 sh `/library` 做删除/下架/恢复。客户端不做删除/下架 UI。
3. 「命令行」表格：`serve` 用 `--config config.yaml`；`add`/`rebuild`/`toc`/`verify`/`align-asr` 用 `--studio-config studio.yaml`（本地书库高级/维护命令，不再是日常入口）；`serve` 不再有生成/任务/`/api/engines` 等入口（服务端分支完成后生效）。
4. 「配置」：分两节——`config.example.yaml`（serve，仅 `addr/data_dir/auth` 等播放所需项）与 `config.studio.example.yaml`（客户端，完整字段）；`studio.yaml`/`config.yaml` 不入库。
5. 「开发与测试」：加「契约先行两端并行」小节——公共 base 冻结 `internal/publish`（wire 类型/哈希/校验/Client/契约测试）与 `internal/jobs`；sh 开发 serve 分支，台式机 `studio-client` 分支，均从该 base 出发并 import `internal/publish`，禁止各自定义协议类型；客户端先用 fake/`httptest` 假服务测试，不等服务端；双方定期 `git rebase` 到 `main`；服务端完成后在台式机真实构建客户端对 sh 真实 serve 联调；**合并前必须**：`gofmt -l cmd internal web` 空、`make test`（含契约测试）、`make build`、Windows 交叉/本机构建、真实 E2E 通过。
6. 「已知限制」更新：客户端仅 Windows；试听只做播放/暂停、拖动与歌词式文字（原文/主题/PWA/整章滚动只在 sh 播放页）；上传中章节不可播（409）；`off_shelf` 不在播放页列表（409）；音色克隆与 ASR 依赖本机 `llama-server`/`whisper-cli`，未启动时明确报错。
7. 「数据目录」：客户端本地 `data/library/<作者>/<书名>/` 保留完整草稿（含 `source.pdf`/`done.json`/`figcache.json`/`pronounce.json`）与 `data/jobs/`；sh 只保留播放产物（服务端分支文档为准）。

- [ ] **Step 2: 更新 `AGENTS.md`**

- 常用命令：加 `make build-studio`（`GOOS=windows GOARCH=amd64` 交叉构建校验，产物 `bin/studio.exe`）、台式机构建命令 `go build -trimpath -ldflags "-s -w -H=windowsgui" -o studio.exe ./cmd/studio`、`./studio.exe --config studio.yaml`；注明 CLI 子命令用 `--studio-config`。
- 代码地图：加 `cmd/studio`、`internal/winui`（Windigo 界面，必须 `//go:build windows` + `run_other.go` stub）、`internal/studio`（核心服务）、`internal/studio/config`、`internal/studio/envcheck`、`internal/studio/publisher`、`internal/studio/player`、`internal/publish`（共享冻结契约，两端共用，不各自定义协议类型）、`internal/jobs`（单 worker 队列，从 `internal/server` 抽出）。
- 必须守住的约定：Windigo 相关代码只在 windows 文件，`tags_test.go` 守卫；临时文件放配置 `tmp_dir`（默认 `./tmp`，工作区内）；发布/上架只走 `internal/publish.Client`；整本上架规则与 `ChapterBusy`（单章任务 + 整本任务 `Cur`）在 `Plan`/`Publish` 两处都要跳过；UI 线程规则（控件只在 UI 线程或 `wnd.UiThread` 更新）；ASR 改本机 `exec.CommandContext` 调用 `whisper-cli`，无 ssh/scp/`ssh_host`；客户端不做删除/下架 UI。
- 外部依赖：`llama-server`（Qwen3-TTS，台式机 `127.0.0.1:9931`）、本机 `whisper.cpp`、本地 LLM 网关、poppler/ffmpeg/python+edge-tts；不再写"经 ssh/scp 调用另一台机器"。
- 文档指针：`docs/superpowers/specs/2026-12-21-studio-player-split-design.md` 与 `docs/superpowers/plans/2026-12-21-studio-client.md`。

- [ ] **Step 3: sh 上最终验证**

Run:
```sh
gofmt -l cmd internal web
make test
make build
GOOS=windows GOARCH=amd64 go build ./...
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-s -w -H=windowsgui" -o tmp/studio.exe ./cmd/studio
git status --short
```
Expected:
- `gofmt -l` 无输出；
- `make test` 全部包 PASS（契约一致性测试、`internal/asr`、`internal/studio/...`、`internal/winui` 的守卫/stub 测试；不需要网络）；
- `make build` 产出 `bin/tingshu`；
- Windows 交叉编译退出 0，`tmp/studio.exe` 生成（PE32+ GUI，无控制台）；
- `git status --short` 干净（`tmp/`、`bin/`、`data/` 均被忽略）。

- [ ] **Step 4: 台式机真实 E2E（与服务端分支联调，合并前门槛）**

前置：sh 上服务端分支已实现并跑起 `tingshu serve`（`/api/publish/...`、`/api/library/admin/...`、`/library` 页）；台式机已按 Step 1 安装依赖、`studio.yaml` 填好 `server.url`（HTTPS；本机调试可 `http://127.0.0.1:3999`）与 `server.token`；客户端在台式机 `go build -trimpath -ldflags "-s -w -H=windowsgui" -o studio.exe ./cmd/studio`。

逐项勾验（真实 `tingshu serve`，不伪造）：
- [ ] 自检页：poppler / ffmpeg / edge-tts / llama_tts / whisper / llm / server 全部 ✓；停掉 `llama-server` 重新检查 → 该项 ✗ 且原因含连接失败/状态码，恢复后变 ✓。
- [ ] 导入：选一本路径含中文与空格的 PDF → 作者/书名预填 → 导入成功；`data/library/<作者>/<书名>/chapters/NN/meta.json` 与 `source.pdf` 存在。
- [ ] 生成：生成本章与整本，进度行显示真实阶段/`frac`/ETA（不跳变伪造）；完成后四必需文件齐全；`done.json` 键格式未变（`internal/pipeline` 测试同步通过）。
- [ ] 试听：播放/暂停；拖动到句首/句间空隙/末句之后/拖回开头，音频与歌词当前行同步跳转；结束后再按播放从 0 开始；窗口关闭无残留进程。
- [ ] 整本上架摘要：故意留一章缺 `cues.json`、并让另一章处于生成中 → 点"整本上架…"提示"可上架 X/Y 章，跳过 Z 章"及跳过原因；取消 → 服务端无任何写请求（看服务端日志）。
- [ ] 确认上架：进度条按真实字节增长；完成后客户端重新 Plan 显示已上架；sh `/api/library` 列出该章可播。
- [ ] 上传中不可播：上架大章期间（观察客户端处于"上传中"），在 sh 用带认证的请求验证 `GET /api/library` 列出该章但禁用/标"上传中"，`GET /api/chapter?book=...&n=...` 与 `GET /api/audio?book=...&n=...` 返回 409 `{"error":"chapter_uploading"}`；commit 成功后 `GET /api/audio` 返回 200（Range 可用）且 `/` 播放页可播；客户端 Plan 显示 `ready`。
- [ ] 按章增量：只重新生成/改配音一章成不同内容 → Plan 只标该章"待上传"，其余"已上架 未变化"；上架只发该章请求。
- [ ] 下架/恢复/删除（sh `/library` 维护页）：下架一章 → 客户端重新 Plan 显示"已下架"（未变化跳过），sh `/api/chapter`、`/api/audio` 返回 409 `chapter_off_shelf` 且 `/api/library` 不列出；恢复上架 → 客户端 Plan 显示"已上架"；删除单章/整本 → 客户端 Plan 视为未上架（不报错崩溃）；客户端界面始终没有删除/下架按钮。
- [ ] 失败与恢复：把 `server.token` 改错 → Plan/上架提示 token 与 sh `data/.token` 不一致，改回正常；上架中途关闭 `studio.exe` → 服务端超时/重启清理后回退上一稳定状态（旧版本仍可播或 `absent`），重启客户端再上架只补传该章且成功；断网时显示明确错误并可重试。
- [ ] 失败章节重试：制造一次上传失败（如中途断网后恢复）→ 按"重试失败章节"重新 Plan → 确认 → 只补传失败章；已成功章不被重传。

- [ ] **Step 5: 合并前说明与 Commit**

与服务器分支合并 `README.md` / `AGENTS.md` / `config.example.yaml` 时按设计文档取并集（服务端精简 + 客户端章节）；不改 `internal/publish`、`internal/jobs` 公共 API。

```sh
git add README.md AGENTS.md
git commit -m "docs: document Windigo studio client, config and dev workflow"
```

---

## Review Focus 覆盖对照

| Review Focus | 对应任务与测试 |
| --- | --- |
| 1. Windows 中文/空格/长路径 | Task 2 `TestLoadStudioAllowsLoopbackHTTPAndWindowsPaths`、`TestTranscribeRunsWhisperLocally`（中文+空格 tmp/音频）；Task 3 `TestLibraryAndBookViews`/`TestImportPDF*`（`作者 名/书 名`）；Task 6 MCI 引号路径 + 台式机手测；Task 8 E2E |
| 2. 外部依赖缺失/卡住 | Task 2 `TestTranscribeWhisperFailureAndBadJSON`；Task 3 `TestJobFailureMarksChapterFailed`；Task 4 全部 `envcheck` 用例（每项独立超时与可读原因）；Task 7 自检页手测；Task 8 E2E 停 `llama-server` |
| 3. 拖动 seek 边界 | Task 6 `TestPositionToLine`、`TestLineWindow`、`TestControllerSeekUpdatesLyricsImmediately`、`TestControllerEndStopsAndPlayRestartsAtZero`；Task 8 E2E 试听勾验 |
| 4. 上传中断/校验失败/状态残留 | Task 5 `TestPublishRetriesTransientPutAndAbortsOnFailure`、`TestPublishCommitFailureRollsBackAndRetrySucceeds`、`TestPlanServerAuthAnd404`、`TestPlanOffShelfAndUploading`、`TestExplainErrorMapping`；Task 7 上架页重试；Task 8 E2E 失败与恢复 |
| 5. 生成与上架并发 / UI 线程 | Task 3 `TestChapterBusyTable`、`TestStartBookSkipsChapterWithQueuedSingleJob`；Task 5 `TestPlanBusyWinsOverMissingAndBlocksUpload`、`TestPublishBusyAndChangedAtPublishTime`；Task 7 线程规则与 `tags_test.go`；Task 8 E2E 生成中跳过 |

## 留给实现者的开放点

- 各页控件的精确像素坐标、分组与间距（沿用 `ui.Dpi` 与 1100×720 固定布局），以及是否在窗口缩放时做动态排布。
- 上架进度 UI 的刷新节流窗口（计划固定 ≥100ms）与字节/时长格式化文案。
- MCI `open` 失败时是否启用 `GetShortPathNameW` 8.3 短路径回退（仅作中文/超长路径兜底）。
- 引擎/音色下拉的显示文案（`label` vs `id`）与排序。
- `README.md`/`AGENTS.md`/`config.example.yaml` 与并行服务端分支的文本合并细节（以设计文档为准取并集）。
