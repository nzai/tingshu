# 台式机接手：Windigo 客户端（studio）working notes

日期：2026-12-21。写给在台式机上接手客户端开发的会话。

**背景一句话**：sh 与台式机两个分支独立并行开发；契约与共享 Go 包已先冻结并落在 `main`，台式机从当前 `main` 拉分支做 Windigo 客户端，sh 在另一分支做 `serve`。

## 当前 main 已包含的资产

| 资产 | 路径 / 提交 |
| --- | --- |
| 设计文档（生成/播放分离，方案 A） | `docs/superpowers/specs/2026-12-21-studio-player-split-design.md` |
| 契约文档（**唯一事实来源**，含两个黄金向量） | `docs/superpowers/specs/2026-12-21-publish-contract.md` |
| 客户端实施计划（Task 1–8，从 Task 1 开始） | `docs/superpowers/plans/2026-12-21-studio-client.md` |
| 服务端计划（sh 继续 Task 4–11） | `docs/superpowers/plans/2026-12-21-studio-serve.md` |
| 共享 Go 包 `internal/publish` | wire 类型/常量、`IsAllowedFile`、`ContentHash`、`ValidateManifest`、`BuildManifest`、`APIError`、HTTP 客户端 `NewClient`/`BookStatus`/`Begin`/`UploadFile`/`Commit`/`Abort`；提交 `d6b70c3`、`6dc0385` |
| 共享 Go 包 `internal/jobs` | 从 `internal/server/jobs.go` 原样抽出的单 worker 队列；`NewJobs(stateDir, run)`、`Job` 字段与 `Start/Progress/UnfinishedFor/ForceTTSStep/HasUnfinishedFor/Forget/HasPendingFor/Get/Active/Finish` 不变；提交 `b922fdb` |

注意：`cmd/studio`、`internal/studio`、`internal/winui`、`config.studio.example.yaml` 当前都还不存在（都是客户端计划 Task 1–7 的产物）。`internal/publish` 的契约测试 `internal/publish/manifest_test.go` 已断言契约第 8 节的两个黄金向量。

先读这两包代码/测试和契约文档，再动手。协议细节只引用契约文档，不在这里重复。

## 台式机接手步骤

1. **拉最新 main 并建客户端分支**（分支必须包含上述共享包提交）：

   ```sh
   git pull origin main
   git switch -c feat/windigo-studio
   git log --oneline -5     # 应看到 6dc0385 / d6b70c3 / b922fdb
   ```

   （客户端计划 Task 1 里分支名写作 `studio-client`，只是示例；用哪个名字自定，全文一致即可。）

2. **阅读顺序**：设计文档 → 契约文档 → 客户端计划；然后按客户端计划 Task 1–8 逐任务实现（每个 Task 末尾有独立提交）。Task 1 起即可直接 import `internal/publish` / `internal/jobs`，**不要**复制或重定义协议类型、常量、哈希或队列实现。

3. **环境与依赖**（依客户端计划 Task 2 / Task 8 Step 1，以本机实际路径为准；当前仓库 `README.md` 还是拆分前版本，由计划 Task 8 更新）：
   - Go 1.27+（`go.mod` 为 1.27.1）。
   - Windigo `github.com/rodrigocfd/windigo`：在台式机 `go get` 获取并 `go mod vendor` 提交（计划 Task 1 Step 2；代理地址只在执行命令时临时设置，不写进仓库/配置）。
   - 运行时依赖：poppler（pdftotext/pdfimages/pdfinfo）、ffmpeg/ffprobe、Python + `edge-tts` 的 venv、本机 `llama-server`（`127.0.0.1:9931`，Qwen3-TTS 克隆引擎）、本机 `whisper-cli` + ggml 模型、本地 LLM 网关（默认 `http://127.0.0.1:3425/v1`）。
   - 客户端 `studio.yaml` 用客户端计划 Task 2 里的 Windows 路径样例（Task 2 同时新增 `config.studio.example.yaml`）；必填 `server.url` 与 `server.token`（token 即 sh 上 `data/.token` 的值）。
   - ASR 改本机执行（`exec.CommandContext` 调 `whisper-cli`，经 ffmpeg 转 16k 单声道 wav），**没有 ssh/scp，也不再需要 ssh 隧道**。

4. **测试 / 构建**：
   - sh 上/通用：`gofmt -l cmd internal web`、`go test ./...`（或 `make test`），Windows 交叉编译 `GOOS=windows GOARCH=amd64 go build ./...`。
   - 台式机最终构建（客户端计划 Task 1 / Task 8 Step 3）：`go build -trimpath -ldflags "-s -w -H=windowsgui" -o studio.exe ./cmd/studio`，得到单 exe、双击有窗口无黑框；运行期依赖 Windows MCI（`winmm.dll`）。
   - 共享包契约测试已断言两个黄金向量，客户端自己的测试**不要改弱**它们。

5. **改动边界**——客户端分支只改客户端侧：
   - 可改/新增：`cmd/studio`、`internal/studio/**`、`internal/winui`、`internal/asr` 本机化、`internal/config` 的 ASR 字段、`internal/studio/config`、客户端配置样例与 `config.example.yaml` 调整、README/AGENTS 的客户端部分、`go.mod`/`go.sum`/`vendor` 加 Windigo、`Makefile` 的 `build-studio`。
   - **不要改**：`internal/server`、`cmd/tingshu/serve.go` 和 sh 的播放/维护页（服务端分支在 sh 上做）。
   - `internal/publish` / `internal/jobs` 是共享包：若确需改，顺序固定为 **先改契约文档 → 改共享包与契约测试 → 通知服务端同步**，不要只改一端。

6. **完成标准**：客户端计划 Task 8 的检查（`gofmt -l` 空、`make test`、`make build`、Windows 交叉/本机构建）通过，外加任务 8 Step 4 的真实 E2E（等 sh 的 `serve` 分支可用后做）：导入/生成/试听/整本上架（摘要确认、跳过未完成/生成中章）/上传中不可播/commit 后可播；以及 sh `/library` 维护页的下架/恢复/删除后客户端状态刷新（重新 Plan 显示已下架、已上架、未上架；客户端不做删除/下架 UI）。合并前 `make test`、`make build`、契约测试、E2E 全部通过。

## 两个分支合并前的联系点

- **共享包语义冻结**：`internal/publish` 与 `internal/jobs` 的 API 与语义不再单方面改；契约文档是唯一事实来源。
- **README / AGENTS / config 样例**：两端各自更新自己的部分，合并时**取并集**（服务端精简 + 客户端章节）。
- **合并动作**：客户端分支完成后推送到 origin，供 sh 合并；服务端分支与客户端分支都定期 `git rebase` 到 `main`。
