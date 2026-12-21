# tingshu 发布契约共享包 + sh `serve` 服务端实现计划

> **For agentic workers:** REQUIRED SUB-SKILL: Use subagent-driven-development (recommended) or executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 先落地两端共用的公共 base（Task 1–3：`internal/jobs` 与冻结的发布契约共享包 `internal/publish`，含黄金向量测试，合入 `main`），再把 sh 上的 `tingshu serve` 精简为只读播放 + 服务端书库维护 + 发布/维护 API 的轻量服务。

**Architecture:** 同一 Go 模块、两个部署角色：本计划先交付两端共用的公共 base（Task 1–3：`internal/jobs` + `internal/publish`，先合入 `main`），再覆盖 sh 侧 `serve` 的实现（Task 4–11）；Windigo 桌面客户端由客户端计划从含该公共 base 的同一个 `main` 出发并 import 这些包。`internal/publish` 只放冻结的 wire 类型、白名单/哈希/清单校验和 HTTP 客户端；服务端在 `internal/server` 内用 `internal/store` 持久化章状态与上传会话，暂存目录与 `data/library` 同在 `data_dir` 文件系统下，commit 校验通过后原子替换章节目录；播放页 `/` 只读，维护操作集中在独立页面 `/library` 与其 `/api/library/admin/...` 接口。

**Tech Stack:** Go 1.27.1、标准库 `net/http`/`crypto/sha256`/`encoding/json`、`github.com/spf13/cobra`、`gopkg.in/yaml.v3`、原生 `web/` 静态资源（`embed`，无构建链）。

**Spec:** `docs/superpowers/specs/2026-12-21-studio-player-split-design.md` 与 `docs/superpowers/specs/2026-12-21-publish-contract.md`（独立契约文档；协议细节与黄金向量以该文档为准）

## Global Constraints

- 模块路径 `github.com/nzai/tingshu`，Go 1.27.1（`go.mod`），依赖已 `vendor/`；`make test` / `make build` 不联网（`Makefile` 已设 `GOCACHE`/`GOMODCACHE`/`GOPROXY`/`GOSUMDB`）。
- **公共 base 与分支（Task 1–3 先落 `main`）**：Task 1–3 先在 `main` 上交付共享 `internal/jobs`（从 `internal/server/jobs.go` 原样抽出，API/语义不变）与共享 `internal/publish`（wire 类型/常量、`IsAllowedFile`、`ContentHash`、`ValidateManifest`、`BuildManifest`、`APIError`、HTTP 客户端 `NewClient`/`BookStatus`/`Begin`/`UploadFile`/`Commit`/`Abort`，含契约文档黄金向量测试）；`make test` / `make build` 通过后合入 `main`。之后 sh 服务端分支与台式机客户端分支都从该 `main` 建分支并 import 这两个共享包，不各自实现协议类型/哈希/校验。契约变更顺序：先改契约文档 → 改共享包与契约测试 → 两端再适配。
- **契约事实来源**：所有协议细节（路径、字段、错误码、状态、超时与黄金向量）以 `docs/superpowers/specs/2026-12-21-publish-contract.md` 为准；本计划中的接口摘要是实现提示，若与契约文档冲突，以契约文档为准。
- 所有 JSON 读写走 `internal/store`（`store.Save` 原子写、编码失败返回错误；`store.Load` / `LoadErr`）；不得手写 `os.WriteFile` 存 JSON；不引入数据库。
- 书库布局 `data/library/<作者>/<书名>/book.json` 与 `chapters/NN/{meta.json,script.txt,cues.json,source.json,align.json,audio.mp3,fig-*.png}`；serve 只保留播放产物，不接收 `source.pdf`、`done.json`、`figcache.json`、`pronounce.json`。
- `done.json` 缓存键保持原格式：`ttsKey = hash(body|voice|rate)`、`chapterKey = hash(text|voice|rate)`，不得加入引擎名或新字段。
- 冻结契约（`internal/publish`，两端共用，**不得改名/改字段**）：章状态 `absent` / `uploading` / `ready` / `off_shelf`；错误码 `chapter_uploading`、`chapter_off_shelf`、`missing_required_files`；必需文件 `meta.json`、`audio.mp3`、`cues.json`、`script.txt`，可选 `source.json`、`align.json`、`fig-*.png`；内容哈希为按 `path` 升序的紧凑 JSON 数组 `[{"path","sha256","size"}]` 的 sha256 hex。
- 章状态语义：begin 立即持久化 `uploading`（不可播）；commit 校验通过才 `ready`；abort/失败/超时/serve 启动清理回退到上一个稳定状态（`ready`/`off_shelf`/`absent`）；`off_shelf` 文件保留、不可播、不出现在播放页书库列表；历史无状态文件的章按 `ready`；超时缺省无活动 10 分钟、会话总时限 60 分钟（时钟可注入测试，常量可调但语义固定）。
- 认证：发布接口只接受 `Authorization: Bearer <token>`（token 即 `data/.token` 值），不接受 cookie/`?token=`；播放接口、页面与维护页沿用现有 cookie/`?token=`；维护 API 接受 cookie/`?token=` 与 Bearer。单用户，不引入用户模型。
- 库维护边界：删除整本/单章、下架、恢复上架只由 `/library` 维护页触发；`uploading` 章不可下架/删除单章（409）；删除整本先中止该书未完成上传；客户端不做删除/下架 UI。
- 原子替换：暂存区 `data/staging/<uploadId>/` 与书库同在 `data_dir` 下同一文件系统；commit 校验全部通过后先把旧章节目录 rename 到 `data/staging/<uploadId>.old` 备份，再把暂存目录 rename 到章节目录、持久化 state=ready、最后删除备份；替换/写状态失败恢复原状并回退状态，状态已 ready 后的残留备份/暂存由启动清理删除；失败/abort/超时不破坏旧版本。
- `web/` 无构建链、无 Node/打包步骤，全部资源 `embed` 进单二进制；响应设 `Cache-Control: no-store, must-revalidate`；播放页 `/` 不得出现导入、生成、重生、进度、删除/下架入口。
- 测试不联网：只用 `testing`、`httptest`、fake 引擎与 `t.TempDir()`，不调真实 LLM/TTS/ASR/网络；临时代码与手工临时文件放工作区 `tmp/`，不放系统临时目录。
- 每个任务收尾跑 `gofmt -l cmd internal web`（应无输出）和相关包 `go test`；最终必须 `make test`、`make build` 全过；不提交 `bin/`、`config.yaml`、`data/`、`tmp/`。
- `tingshu serve`（`cmd/tingshu/serve.go`）不再调用 `newDeps`，不依赖 `llm`/`tts`/`asr`/`poppler`/`ffmpeg`；`newDeps` 只留给 `add`/`rebuild` 等本地命令。

## Review Focus

1. **上传中断/进程崩溃后卡在 `uploading`。** 客户端断线、abort 丢失、serve 重启后章节不能永久不可播：10 分钟无活动/60 分钟总时限必须惰性回退，超时/失效 uploadId 一律先回退清理并返回 404 `upload_not_found`；abort 成功返回 200 `{"state":"<回退后的状态>"}`；启动时必须按 `data/staging/<uploadId>.old` 恢复旧版本（先移走可能已换入的新目标目录）、清理残留 `uploading`/暂存，回到 `ready`/`off_shelf`/`absent`，旧版本仍可播且可重新 begin；状态已 `ready` 的残留 `.old`/暂存只清理、不推翻 ready。测试：Task 4 `TestBeginAbortRollsBack`、`TestTimeoutRollbackIdleAndTotal`、`TestRecoverUploadingOnStartup`；Task 5 `TestRecoverUploadingAfterSwapBeforeReady`、`TestRecoverUploadingAfterReadyBeforeBackupDelete`。
2. **重传 `ready` 章时 commit 校验失败或替换失败。** 缺必需文件、大小或 sha256 不匹配、暂存文件被篡改时，必须返回 422 并回退 `ready`，旧章节目录原样保留可播，不能出现新/旧文件混播或旧文件被删；校验通过后的替换阶段若 rename/保存 ready 失败，必须按 `<uploadId>.old` 备份恢复旧目录、回退状态并返回 500 `replace_failed`，旧版本不破坏。测试：Task 5 `TestCommitFailureRollsBackAndPreservesOldFiles`（含 `missing_required_staged`、`tampered_hash`、`size_mismatch`、`book_meta_corrupt`、`begin_rejects_incomplete_and_bad_hash`）、`TestCommitReplaceFailureRestoresOriginal`。
3. **同章重开 begin / 旧 uploadId / 并发上传。** 同章第二次 begin 必须让旧 `uploadId` 立即失效并清理旧暂存，旧 `uploadId` 的 PUT/commit/abort 按 404 `upload_not_found` 拒绝且不能改动新会话或回退状态；abort 200 返回回退后状态；原 `off_shelf` 章 abort/失败/超时回退 `off_shelf`，原 `absent` 回退 `absent`。测试：Task 4 `TestBeginRebeginInvalidatesOldUpload`、Task 5 `TestCommitFailureRollsBackAndPreservesOldFiles/stale_upload`、Task 6 `TestPublishFlowAndErrorStatuses`。
4. **路径穿越与白名单绕过。** 作者/书名/章号/上传路径中出现 `..`、`/`、`\`、绝对路径、URL 编码斜杠（`%2F`）必须拒绝且不写书库/暂存区外；白名单外文件（`source.pdf`、`done.json`、`figcache.json`、`pronounce.json`、`fig-x.jpg`）、非法 sha256、重复 path 一律拒绝（**422**，不再返回 400；`invalid_path`/`invalid_sha256` 等）。测试：Task 2 `TestIsAllowedFile`、`TestValidateManifest`、Task 5 `TestStageRejectsBadPathAndBadHash`、Task 6 `TestPublishFlowAndErrorStatuses`、Task 7 `TestPlaybackRejectsUploadingAndOffShelf`（非法 book/n 422）、Task 8 `TestAdminRejectsInvalidSegments`。
5. **旧数据兼容 + 下架/删除生命周期 + 总时长重算。** 无状态文件的历史书按 `ready` 可播且 `/api/publish/...` 返回实际内容哈希；`off_shelf` 不出现在 `/api/library` 且 `/api/chapter`、`/api/audio` 返回 409；恢复后回 `ready`；非 `ready` 重复下架、非 `off_shelf` 重复恢复返回 409（不做 200 幂等）；DELETE 整本/单章成功返回 204 无响应体；每次 commit、删除单章、下架/恢复后 `book.json.total_seconds` 按各 `ready` 章的 `meta.json` 重算（排除 `off_shelf`/`uploading`），多章混合时不沿用旧值。测试：Task 4 `TestLegacyStateAndTotalRecompute`、Task 5 `TestCommitReplacesAtomicallyAndRecomputesTotal`、Task 7 `TestLibraryFiltersAndMarksStates`、Task 8 `TestOffShelfRestoreAndDeleteChapter`、`TestAdminDeleteBookAbortsUploads`。

---

> **公共 base（Task 1–3）**：这三个任务先在 `main` 上完成并合入 `main`。之后 sh 服务端分支从该 `main` 起做 Task 4–11；台式机客户端分支从同一个 `main` 起执行客户端计划（Task 1–8）。两端都 import 共享 `internal/jobs` 与 `internal/publish`，不各自定义协议类型/哈希/校验。

### Task 1: 抽取 `internal/jobs` 共享任务队列

**Files:**
- Create: `internal/jobs/jobs.go`（由 `internal/server/jobs.go` 原样迁移，只改 `package jobs`）
- Create: `internal/jobs/jobs_test.go`（由 `internal/server/jobs_skip_test.go` 迁移并补 JSON 字段断言）
- Modify: `internal/server/server.go:18-60`（引用 `internal/jobs`，字段类型 `*jobs.Jobs`）
- Delete: `internal/server/jobs.go`、`internal/server/jobs_skip_test.go`

**Interfaces:**
- Produces: `jobs.NewJobs(stateDir string, run func(context.Context, *jobs.Job)) *jobs.Jobs`；`Job` 全部字段与 JSON tag 原样保留（`ID/Book/Chapter/From/Phase/Done/Err/Updated/Cur/Total/Sub/SubTotal/Frac/Started/ETA/Elapsed`，`Running bool` 为 `json:"-"`）；方法 `Start(book string, chapter int, from string) *Job`、`Progress(job *Job, phase string, cur, total, sub, subTotal int)`、`UnfinishedFor(book string, chapter int) *Job`、`ForceTTSStep(id string)`、`HasUnfinishedFor(book string) bool`、`Forget(book string)`、`HasPendingFor(book, chapter int, excludeID string) bool`、`Get(id string) (*Job, bool)`、`Active() []*Job`、`Finish(job *Job, err error)`。
- Consumes: 无（客户端后续直接 import `github.com/nzai/tingshu/internal/jobs` 做本地生成队列）。

- [ ] **Step 1: 写迁移后的测试（此时包不存在）** `internal/jobs/jobs_test.go`

```go
package jobs

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestHasPendingFor(t *testing.T) {
	j := &Jobs{m: map[string]*Job{}}
	j.m["book-1"] = &Job{ID: "whole", Book: "b", Chapter: 0, Phase: "running", Running: true}
	j.m["ch-2"] = &Job{ID: "ch-2", Book: "b", Chapter: 2, Phase: "queued"}
	if !j.HasPendingFor("b", 2, "whole") {
		t.Fatal("第 2 章有更晚入队的单章任务，应当跳过")
	}
	if j.HasPendingFor("b", 3, "whole") {
		t.Fatal("第 3 章没有待办任务，不应跳过")
	}
	j.m["ch-2"].Running = true
	if j.HasPendingFor("b", 2, "whole") {
		t.Fatal("已开工的任务不该触发跳过")
	}
}

func TestJobJSONShapeUnchanged(t *testing.T) {
	raw, err := json.Marshal(Job{ID: "i", Book: "b", Chapter: 2, Phase: "queued", Running: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{`"id"`, `"book"`, `"chapter"`, `"phase"`, `"done"`, `"updated"`} {
		if !strings.Contains(string(raw), k) {
			t.Fatalf("缺字段 %s: %s", k, raw)
		}
	}
	if strings.Contains(string(raw), `"Running"`) {
		t.Fatal("Running 不应落盘")
	}
}
```

- [ ] **Step 2: 运行测试确认失败** — `go test ./internal/jobs/` → FAIL（`no required module provides package .../internal/jobs` 或 undefined `Jobs`）。

- [ ] **Step 3: 迁移实现** — 把 `internal/server/jobs.go` 全文复制到 `internal/jobs/jobs.go`，只把首行 `package server` 改为 `package jobs`；不改任何导出名、字段、JSON tag、逻辑与注释。删除 `internal/server/jobs.go` 与 `internal/server/jobs_skip_test.go`。

- [ ] **Step 4: 更新 `internal/server` 引用** — `internal/server/server.go` 导入 `github.com/nzai/tingshu/internal/jobs`；`Server.jobs` 类型改为 `*jobs.Jobs`；`New` 中调用 `jobs.NewJobs(filepath.Join(cfg.DataDir, "jobs"), s.runBuild)`；`runBuild` 参数改为 `job *jobs.Job`。其余对 `s.jobs.*` 的调用保持不变（`upload.go`/`regen.go`/`delete.go` 只调方法，不引用 `Job` 类型）。

- [ ] **Step 5: 跑测试确认通过** — `go test ./internal/jobs/ ./internal/server/` → PASS（`internal/server` 现有测试全部通过）。

- [ ] **Step 6: 提交** — `git add internal/jobs internal/server && git commit -m "refactor: 把单 worker 任务队列抽到 internal/jobs"`。

---

### Task 2: 冻结契约核心 `internal/publish`（类型、白名单、哈希、清单校验）

**Files:**
- Create: `internal/publish/types.go`
- Create: `internal/publish/manifest.go`
- Create: `internal/publish/manifest_test.go`

**Interfaces:**
- Produces（冻结，不得改名/改 JSON tag）：
  - 常量 `StateAbsent = "absent"`、`StateUploading = "uploading"`、`StateReady = "ready"`、`StateOffShelf = "off_shelf"`；`CodeChapterUploading = "chapter_uploading"`、`CodeChapterOffShelf = "chapter_off_shelf"`、`CodeMissingRequiredFiles = "missing_required_files"`；`var RequiredFiles = []string{"meta.json", "audio.mp3", "cues.json", "script.txt"}`。
  - `type FileEntry struct { Path string \`json:"path"\`; SHA256 string \`json:"sha256"\`; Size int64 \`json:"size"\` }`
  - `type ChapterManifest struct { Hash string \`json:"hash"\`; Files []FileEntry \`json:"files"\` }`
  - `type BeginResponse struct { UploadID string \`json:"uploadId"\`; State string \`json:"state"\` }`
  - `type ChapterStatus struct { Num int \`json:"num"\`; State string \`json:"state"\`; Hash string \`json:"hash"\` }`
  - `type BookStatus struct { Author string \`json:"author"\`; Title string \`json:"title"\`; Chapters []ChapterStatus \`json:"chapters"\` }`
  - `type CommitResponse struct { State string \`json:"state"\`; Hash string \`json:"hash"\` }`
  - `type ErrorResponse struct { Error string \`json:"error"\`; Detail []string \`json:"detail,omitempty"\` }`
  - `type APIError struct { StatusCode int; Code string; Detail []string }`，实现 `func (e *APIError) Error() string`（返回 `Code`，有 Detail 时附详情）。
  - `func IsAllowedFile(name string) bool`
  - `func ContentHash(files []FileEntry) (string, error)`
  - `func ValidateManifest(files []FileEntry) error`
  - `func BuildManifest(chapterDir string) (ChapterManifest, error)`
- 未冻结的内部错误码（服务端/测试共用，不对外文档化）：非法清单返回 `*APIError{StatusCode: 422, Code: "invalid_manifest", Detail: ...}`；缺必需文件返回 `*APIError{StatusCode: 422, Code: CodeMissingRequiredFiles, Detail: 缺失文件名升序}`。
- Consumes（契约事实来源）: `docs/superpowers/specs/2026-12-21-publish-contract.md` 第 5、8 节；`TestContentHashGoldenVectors` 的期望值逐字取自该文档 8.2，不得在测试中自行重算。共享包的契约测试必须断言两个黄金向量，并通过后作为公共 base 合入 `main`。

- [ ] **Step 1: 写失败测试** `internal/publish/manifest_test.go`

```go
package publish

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func sha(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

func TestContentHashCanonical(t *testing.T) {
	a := []FileEntry{
		{Path: "meta.json", SHA256: strings.Repeat("a", 64), Size: 12},
		{Path: "audio.mp3", SHA256: strings.Repeat("b", 64), Size: 34},
	}
	got, err := ContentHash(a)
	if err != nil {
		t.Fatal(err)
	}
	wantJSON := `[{"path":"audio.mp3","sha256":"` + strings.Repeat("b", 64) + `","size":34},` +
		`{"path":"meta.json","sha256":"` + strings.Repeat("a", 64) + `","size":12}]`
	if got != sha(wantJSON) {
		t.Fatalf("hash = %s, want %s (canonical=%s)", got, sha(wantJSON), wantJSON)
	}
	if a[0].Path != "meta.json" {
		t.Fatal("ContentHash 不得修改调用方切片顺序")
	}
	b := []FileEntry{a[1], a[0]}
	if hb, _ := ContentHash(b); hb != got {
		t.Fatalf("输入顺序不同应得到同一哈希: %s vs %s", got, hb)
	}
}

// TestContentHashGoldenVectors 的期望值逐字取自契约文档
// docs/superpowers/specs/2026-12-21-publish-contract.md 第 8.2 节；
// 实现须按 path 升序排序并输出紧凑 JSON 数组，空切片/空输入必须是 [] 而不是 null。
func TestContentHashGoldenVectors(t *testing.T) {
	empty := []FileEntry{}
	if got, err := ContentHash(empty); err != nil || got != "4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945" {
		t.Fatalf("ContentHash([]) = %q, err=%v", got, err)
	}
	unordered := []FileEntry{
		{Path: "b.txt", SHA256: "3e23e8160039594a33894f6564e1b1348bbd7a0088d42c4acb73eeaed59c009d", Size: 1},
		{Path: "a.txt", SHA256: "ca978112ca1bbdcafac231b39a23dc4da786eff8147c4e72b9807785afee48bb", Size: 1},
	}
	if got, err := ContentHash(unordered); err != nil || got != "304711686ed3d8eb2b1426fd7774188d4e765abef14676dfd1578080db9fbcc0" {
		t.Fatalf("ContentHash(unordered) = %q, err=%v", got, err)
	}
}

func TestIsAllowedFile(t *testing.T) {
	allowed := []string{"meta.json", "script.txt", "cues.json", "source.json", "align.json", "audio.mp3", "fig-p12-1.png", "fig-cover.png"}
	denied := []string{"", ".", "..", "../meta.json", "chapters/01/meta.json", "/etc/passwd", `a\b`, "fig-../x.png", "fig-x.jpg", "fig-.png", "source.pdf", "done.json", "figcache.json", "pronounce.json", ".hidden"}
	for _, n := range allowed {
		if !IsAllowedFile(n) {
			t.Errorf("IsAllowedFile(%q) = false, want true", n)
		}
	}
	for _, n := range denied {
		if IsAllowedFile(n) {
			t.Errorf("IsAllowedFile(%q) = true, want false", n)
		}
	}
}

func mustAPIError(t *testing.T, err error, status int, code string) *APIError {
	t.Helper()
	var ae *APIError
	if !errors.As(err, &ae) {
		t.Fatalf("err = %v, want *APIError", err)
	}
	if ae.StatusCode != status || ae.Code != code {
		t.Fatalf("APIError = %d %q, want %d %q", ae.StatusCode, ae.Code, status, code)
	}
	return ae
}

func TestValidateManifest(t *testing.T) {
	req := func() []FileEntry {
		return []FileEntry{
			{Path: "meta.json", SHA256: sha("meta"), Size: 4},
			{Path: "audio.mp3", SHA256: sha("audio"), Size: 5},
			{Path: "cues.json", SHA256: sha("cues"), Size: 4},
			{Path: "script.txt", SHA256: sha("script"), Size: 6},
		}
	}
	if err := ValidateManifest(req()); err != nil {
		t.Fatalf("四个必需文件 + 无可选文件应合法: %v", err)
	}
	withOpt := append(req(), FileEntry{Path: "fig-p1-1.png", SHA256: sha("fig"), Size: 3}, FileEntry{Path: "source.json", SHA256: sha("src"), Size: 2})
	if err := ValidateManifest(withOpt); err != nil {
		t.Fatalf("含可选文件应合法: %v", err)
	}
	missing := []FileEntry{req()[0], req()[2], req()[3]}
	ae := mustAPIError(t, ValidateManifest(missing), 422, CodeMissingRequiredFiles)
	if !reflect.DeepEqual(ae.Detail, []string{"audio.mp3"}) {
		t.Fatalf("detail = %v, want [audio.mp3]", ae.Detail)
	}
	ae = mustAPIError(t, ValidateManifest([]FileEntry{req()[0]}), 422, CodeMissingRequiredFiles)
	if !reflect.DeepEqual(ae.Detail, []string{"audio.mp3", "cues.json", "script.txt"}) {
		t.Fatalf("缺失列表应升序: %v", ae.Detail)
	}
	dup := append(req(), FileEntry{Path: "meta.json", SHA256: sha("x"), Size: 1})
	mustAPIError(t, ValidateManifest(dup), 422, "invalid_manifest")
	for _, bad := range []FileEntry{
		{Path: "../meta.json", SHA256: sha("x"), Size: 1},
		{Path: "done.json", SHA256: sha("x"), Size: 1},
		{Path: "meta.json", SHA256: "not-hex", Size: 1},
		{Path: "meta.json", SHA256: strings.Repeat("A", 64), Size: 1},
		{Path: "meta.json", SHA256: sha("x"), Size: -1},
	} {
		mustAPIError(t, ValidateManifest(append(req(), bad)), 422, "invalid_manifest")
	}
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestBuildManifest(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"meta.json": `{"num":1}`, "audio.mp3": "AUDIO", "cues.json": "[]", "script.txt": "hello",
		"source.json": "[]", "fig-p1-1.png": "PNG",
		"source.pdf": "PDF", "done.json": "{}", "figcache.json": "{}", "pronounce.json": "{}", "notes.txt": "x",
	} {
		writeFile(t, filepath.Join(dir, name), body)
	}
	m, err := BuildManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, f := range m.Files {
		paths = append(paths, f.Path)
	}
	wantPaths := []string{"audio.mp3", "cues.json", "fig-p1-1.png", "meta.json", "script.txt", "source.json"}
	if !reflect.DeepEqual(paths, wantPaths) {
		t.Fatalf("paths = %v, want %v", paths, wantPaths)
	}
	if h, _ := ContentHash(m.Files); m.Hash != h {
		t.Fatalf("Hash = %s, want %s", m.Hash, h)
	}
	for _, f := range m.Files {
		if f.Path == "audio.mp3" && (f.SHA256 != sha("AUDIO") || f.Size != 5) {
			t.Fatalf("audio entry = %+v", f)
		}
	}

	// 只有四个必需文件也合法；缺可选文件不影响
	dir2 := t.TempDir()
	for name, body := range map[string]string{"meta.json": "{}", "audio.mp3": "A", "cues.json": "[]", "script.txt": "s"} {
		writeFile(t, filepath.Join(dir2, name), body)
	}
	if _, err := BuildManifest(dir2); err != nil {
		t.Fatalf("只有必需文件应合法: %v", err)
	}

	// 缺必需文件报错并列出缺失项
	dir3 := t.TempDir()
	writeFile(t, filepath.Join(dir3, "meta.json"), "{}")
	ae := mustAPIError(t, func() error { _, err := BuildManifest(dir3); return err }(), 422, CodeMissingRequiredFiles)
	if !reflect.DeepEqual(ae.Detail, []string{"audio.mp3", "cues.json", "script.txt"}) {
		t.Fatalf("detail = %v", ae.Detail)
	}
}
```

- [ ] **Step 2: 运行测试确认失败** — `go test ./internal/publish/ -run 'Test(ContentHashCanonical|ContentHashGoldenVectors|IsAllowedFile|ValidateManifest|BuildManifest)'` → FAIL（包不存在/编译失败）。

- [ ] **Step 3: 实现冻结类型与错误** `internal/publish/types.go`
  - 按 Interfaces 原样写常量、`RequiredFiles`、结构体与 JSON tag（`RequiredFiles` 用 `[]string` 值拷贝风险：`ValidateManifest`/`BuildManifest` 内部只读，不修改）。
  - `APIError.Error()` 返回 `e.Code`；若 `len(e.Detail)>0` 返回 `e.Code + ": " + strings.Join(e.Detail, ", ")`。
  - 导出 `WriteError` 非冻结不新增；服务端直接把 `APIError` 写入 `ErrorResponse`。

- [ ] **Step 4: 实现白名单、哈希、校验与扫描** `internal/publish/manifest.go`
  - `IsAllowedFile(name)`：拒绝空串、`"."`、`".."`、含 `/` 或 `\` 或 NUL、以 `.` 开头、含 `..`、`filepath.Base(name) != name`；精确匹配 `meta.json`/`script.txt`/`cues.json`/`source.json`/`align.json`/`audio.mp3`；或以 `"fig-"` 开头、以 `".png"` 结尾且长度 > `len("fig-.png")`（中间部分仅允许 `[A-Za-z0-9._-]` 且不含 `..`）。
  - `ContentHash(files)`：复制切片后按 `Path` 升序排序（`sort.Slice`，同 path 保持输入顺序或由 Validate 保证唯一），对紧凑 JSON 数组（`json.Marshal([]FileEntry)` 会按字段声明顺序输出 `path,sha256,size`，不缩进）求 `sha256.Sum256`，返回小写 hex；空切片/`nil` 必须序列化为 `[]` 而不是 `null`（用 `append([]FileEntry{}, files...)` 保证非 nil）；编码错误返回 error（实际不会发生）。实现必须命中契约文档 8.2 的两个黄金向量。
  - `ValidateManifest(files)`：逐项检查 `IsAllowedFile`、sha256 为 64 位小写 hex（`[0-9a-f]{64}`）、`Size >= 0`、`Path` 不重复；非法返回 `*APIError{422,"invalid_manifest", detail}`；收集 `RequiredFiles` 中未出现的文件名并升序，非空时返回 `*APIError{422, CodeMissingRequiredFiles, missing}`（先做项级校验，再检查必需集合）。
  - `BuildManifest(chapterDir)`：`os.ReadDir(chapterDir)`；只取常规文件且 `IsAllowedFile(name)`；读文件算 sha256 与 size（流式 `io.Copy` 到 `sha256.New()`）；按 `Path` 升序；调用 `ValidateManifest`（缺必需文件返回对应 422 错误）；`Hash = ContentHash(files)`；返回 `ChapterManifest{Hash, Files}`。

- [ ] **Step 5: 跑测试确认通过** — `go test ./internal/publish/ -run 'Test(ContentHashCanonical|ContentHashGoldenVectors|IsAllowedFile|ValidateManifest|BuildManifest)' -v` → PASS（含契约文档两个黄金向量）。

- [ ] **Step 6: 提交** — `git add internal/publish && git commit -m "feat(publish): 冻结发布契约类型、哈希与清单校验"`。

### Task 3: HTTP 客户端 `internal/publish/client.go`

**Files:**
- Create: `internal/publish/client.go`
- Create: `internal/publish/client_test.go`

**Interfaces:**
- Consumes: Task 2 的 `FileEntry`、`ChapterManifest`、`BeginResponse`、`BookStatus`、`CommitResponse`、`ErrorResponse`、`APIError`。
- Produces（冻结，不得改名）：
  - `type Client struct { baseURL, token string; hc *http.Client }`
  - `func NewClient(baseURL, token string) *Client`（去掉 `baseURL` 末尾 `/`）
  - `func (c *Client) BookStatus(ctx context.Context, author, title string) (*BookStatus, error)`
  - `func (c *Client) Begin(ctx context.Context, author, title string, num int, m ChapterManifest) (*BeginResponse, error)`
  - `func (c *Client) UploadFile(ctx context.Context, uploadID string, e FileEntry, r io.Reader, onBytes func(sent int64)) error`
  - `func (c *Client) Commit(ctx context.Context, uploadID string) (*CommitResponse, error)`
  - `func (c *Client) Abort(ctx context.Context, uploadID string) error`
- 传输约定：每个请求带 `Authorization: Bearer <token>`；作者/书名/`uploadID`/文件路径逐段 `url.PathEscape`；`UploadFile` 为 `PUT /api/publish/uploads/{uploadID}/files/{path}?sha256=<e.SHA256>`，请求体为 `r`，`ContentLength = e.Size`，对实际从 `r` 读出的字节累计调用 `onBytes(sent)`（每次 `Read` 返回 n>0 后调用一次，单调不减，结束时等于发送字节数）；所有非 2xx 响应解析 `ErrorResponse` 返回 `*APIError{StatusCode, Code: Error, Detail: Detail}`，响应体不是合法 JSON 时 `Code="http_error"`、无 Detail；`Abort` 成功为 200 JSON `{"state":"<回退后的状态>"}`，客户端忽略响应体、2xx 视为成功。

- [ ] **Step 1: 写 httptest 客户端测试** `internal/publish/client_test.go`

```go
package publish

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"testing/iotest"
)

func TestClientHappyPath(t *testing.T) {
	payload := "AUDIO-BYTES"
	entry := FileEntry{Path: "audio.mp3", SHA256: sha(payload), Size: int64(len(payload))}
	m := ChapterManifest{Hash: "hash-2", Files: []FileEntry{entry}}
	var auth []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = append(auth, r.Header.Get("Authorization"))
		switch {
		case r.Method == http.MethodGet && r.URL.EscapedPath() == "/api/publish/books/Author%20X/Book%20Y":
			w.Write([]byte(`{"author":"Author X","title":"Book Y","chapters":[{"num":1,"state":"ready","hash":"h1"}]}`))
		case r.Method == http.MethodPost && r.URL.EscapedPath() == "/api/publish/books/Author%20X/Book%20Y/chapters/2/begin":
			var got ChapterManifest
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
				t.Errorf("begin body: %v", err)
			}
			if !reflect.DeepEqual(got, m) {
				t.Errorf("begin manifest = %+v, want %+v", got, m)
			}
			w.Write([]byte(`{"uploadId":"up-1","state":"uploading"}`))
		case r.Method == http.MethodPut && r.URL.EscapedPath() == "/api/publish/uploads/up-1/files/audio.mp3":
			if r.URL.Query().Get("sha256") != entry.SHA256 {
				t.Errorf("query sha256 = %q", r.URL.Query().Get("sha256"))
			}
			raw, _ := io.ReadAll(r.Body)
			if string(raw) != payload {
				t.Errorf("uploaded body = %q", raw)
			}
			w.Write([]byte(`{"path":"audio.mp3","sha256":"` + entry.SHA256 + `","size":11}`))
		case r.Method == http.MethodPost && r.URL.EscapedPath() == "/api/publish/uploads/up-1/commit":
			w.Write([]byte(`{"state":"ready","hash":"h2"}`))
		case r.Method == http.MethodPost && r.URL.EscapedPath() == "/api/publish/uploads/up-1/abort":
			w.Write([]byte(`{"state":"ready"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	c := NewClient(server.URL+"/", "secret")
	ctx := context.Background()

	st, err := c.BookStatus(ctx, "Author X", "Book Y")
	if err != nil || st.Author != "Author X" || len(st.Chapters) != 1 || st.Chapters[0].Hash != "h1" {
		t.Fatalf("BookStatus = %+v, err=%v", st, err)
	}
	beg, err := c.Begin(ctx, "Author X", "Book Y", 2, m)
	if err != nil || beg.UploadID != "up-1" || beg.State != StateUploading {
		t.Fatalf("Begin = %+v, err=%v", beg, err)
	}
	var sent []int64
	err = c.UploadFile(ctx, "up-1", entry, iotest.OneByteReader(strings.NewReader(payload)), func(n int64) { sent = append(sent, n) })
	if err != nil {
		t.Fatal(err)
	}
	if len(sent) == 0 || sent[len(sent)-1] != int64(len(payload)) {
		t.Fatalf("progress = %v, want 累计到 %d", sent, len(payload))
	}
	for i := 1; i < len(sent); i++ {
		if sent[i] < sent[i-1] {
			t.Fatalf("progress 必须单调不减: %v", sent)
		}
	}
	com, err := c.Commit(ctx, "up-1")
	if err != nil || com.State != StateReady || com.Hash != "h2" {
		t.Fatalf("Commit = %+v, err=%v", com, err)
	}
	if err := c.Abort(ctx, "up-1"); err != nil {
		t.Fatalf("Abort: %v", err)
	}
	for _, a := range auth {
		if a != "Bearer secret" {
			t.Fatalf("Authorization = %q, want Bearer secret", a)
		}
	}
}

func TestClientMapsAPIError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/publish/uploads/missing/commit":
			w.WriteHeader(http.StatusUnprocessableEntity)
			w.Write([]byte(`{"error":"missing_required_files","detail":["audio.mp3","cues.json"]}`))
		case "/api/publish/uploads/nojson/commit":
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte("not json"))
		default:
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`{"state":"ready","hash":"h"}`))
		}
	}))
	defer server.Close()
	c := NewClient(server.URL, "tok")

	_, err := c.Commit(context.Background(), "missing")
	var ae *APIError
	if !errors.As(err, &ae) {
		t.Fatalf("err = %v, want *APIError", err)
	}
	if ae.StatusCode != 422 || ae.Code != CodeMissingRequiredFiles || !reflect.DeepEqual(ae.Detail, []string{"audio.mp3", "cues.json"}) {
		t.Fatalf("APIError = %+v", ae)
	}
	_, err = c.Commit(context.Background(), "nojson")
	if !errors.As(err, &ae) || ae.StatusCode != 401 || ae.Code != "http_error" {
		t.Fatalf("非 JSON 错误应映射为 http_error: %+v err=%v", ae, err)
	}
}
```

- [ ] **Step 2: 运行测试确认失败** — `go test ./internal/publish/ -run 'TestClient'` → FAIL（`Client`/`NewClient` 未定义）。
- [ ] **Step 3: 实现客户端** `internal/publish/client.go`
  - `NewClient` 构造 `&Client{baseURL: strings.TrimRight(baseURL, "/"), token: token, hc: &http.Client{}}`。
  - 内部 `do(ctx, method, path string, body io.Reader, out any) error`：`http.NewRequestWithContext`、设置 `Authorization: Bearer <token>`、Content-Type 仅 JSON 请求设 `application/json`；`hc.Do`；2xx 时若 `out != nil` 解码；非 2xx 读 body（限制 1 MiB）解析 `ErrorResponse`，失败则 `APIError{StatusCode: resp.StatusCode, Code: "http_error"}`；返回 `*APIError`。
  - `BookStatus` GET `/api/publish/books/{esc(author)}/{esc(title)}`；`Begin` POST `.../chapters/{num}/begin` JSON `m`；`Commit` POST `/api/publish/uploads/{esc(uploadID)}/commit`；`Abort` POST `.../abort` 忽略 `{"state":"..."}` 响应体且成功为 200；`UploadFile` 构造自定义 `countReader{r, onBytes}` 作为 body，`req.ContentLength = e.Size`（`e.Size >= 0` 时），URL query 用 `url.Values{"sha256": {e.SHA256}}.Encode()`，路径每段 `url.PathEscape`，成功用 `do` 的 2xx 判定（丢弃响应体）。
- [ ] **Step 4: 跑测试确认通过** — `go test ./internal/publish/ -v` → 本任务与 Task 2 测试全 PASS。
- [ ] **Step 5: 提交** — `git add internal/publish && git commit -m "feat(publish): 发布契约 HTTP 客户端"`。

---

### Task 4: 服务端章状态、上传会话、超时与启动清理

**Files:**
- Create: `internal/server/state.go`
- Create: `internal/server/uploads.go`
- Create: `internal/server/state_test.go`
- Modify: `internal/server/server.go`（`Server` 增加状态锁/时钟/大小与会话上限字段；`New` 初始化并调用 `recoverUploading()`）

**Interfaces:**
- 持久化位置（本计划选定，后续任务沿用）：
  - 章状态：`data/state/<作者>/<书名>/<NN>.json`（`NN` 为两位章号），`internal/store` 写入。
  - 上传会话：`data/uploads/<uploadId>.json`。
  - 暂存文件：`data/staging/<uploadId>/<文件名>`（与 `data/library` 同在 `data_dir` 同一文件系统）。
- 类型：
  ```go
  type chapterState struct {
      Num       int       `json:"num"`
      State     string    `json:"state"`               // uploading | ready | off_shelf | absent（absent 仅作显式 tombstone；无状态文件才走 legacy ready）
      Hash      string    `json:"hash,omitempty"`      // 上次成功 commit 的内容哈希
      Prev      string    `json:"prev,omitempty"`      // uploading 时的回退稳定状态：ready | off_shelf | absent
      PrevHash  string    `json:"prev_hash,omitempty"`
      UploadID  string    `json:"upload_id,omitempty"` // uploading 时当前活动会话
      UpdatedAt time.Time `json:"updated_at"`
  }
  type uploadSession struct {
      UploadID     string              `json:"upload_id"`
      Author       string              `json:"author"`
      Title        string              `json:"title"`
      Num          int                 `json:"num"`
      Hash         string              `json:"hash"` // begin 时清单内容哈希
      Files        []publish.FileEntry `json:"files"`
      Prev         string              `json:"prev"`
      PrevHash     string              `json:"prev_hash,omitempty"`
      CreatedAt    time.Time           `json:"created_at"`
      LastActiveAt time.Time           `json:"last_active_at"`
  }
  ```
- 常量：`uploadIdleTimeout = 10 * time.Minute`、`uploadTotalTimeout = 60 * time.Minute`、`defaultMaxUploadFileBytes int64 = 512 << 20`、`defaultMaxUploadSessionBytes int64 = 1 << 30`、`defaultMaxActiveUploads = 8`。
- `Server` 新增字段：`mu sync.Mutex`、`now func() time.Time`（缺省 `time.Now`，测试可替换）、`maxUploadFileBytes int64`、`maxUploadSessionBytes int64`、`maxActiveUploads int`。`New` 末尾设置这些缺省并调用 `s.recoverUploading()`。
- Produces（Task 5/6/7/8 使用）：
  - `func validSegment(s string) bool`（非空、非 `.`/`..`、不含 `/` `\` NUL、`filepath.Base(s)==s`）。
  - `func splitBookID(id string) (author, title string, ok bool)`（`strings.Cut(id, "/")`，两段均 `validSegment` 且 title 不含 `/`）。
  - `func (s *Server) statePath(author, title string, num int) string`、`sessionPath(uploadID string) string`、`stagingDir(uploadID string) string`。
  - `func (s *Server) readStateLocked(author, title string, num int) (chapterState, bool)`、`saveStateLocked(...) error`、`clearStateLocked(...) error`（`clearStateLocked` 仅物理删除状态文件，用于整本清理/测试清场，**不得用于回退到 `absent`**；回退 `absent` 一律用 `saveStateLocked` 写 tombstone）。
  - `func (s *Server) effectiveStateLocked(author, title string, num int) string`：有状态文件→`st.State`（**显式 `absent` tombstone 直接返回 `publish.StateAbsent`，不得继续回落 legacy 目录判断**）；无状态文件但 `data/library/<author>/<title>/chapters/<NN>` 目录存在→`publish.StateReady`（旧数据兼容）；否则 `publish.StateAbsent`。`func (s *Server) effectiveState(author, title string, num int) string` 加锁、先 `expireUploadsLocked(s.now())` 再返回。
  - `func (s *Server) expireUploads()`（加锁调用 `expireUploadsLocked(s.now())`）。
  - `func (s *Server) beginUpload(author, title string, num int, m publish.ChapterManifest) (*uploadSession, error)`：加锁 → 过期清理 → 校验（见步骤）→ 旧会话失效（同章重复 `begin` **不返回 409**，按契约视为重开、旧 `uploadId` 失效）→ 建暂存目录、保存 session 与状态 `uploading`（`Hash=stableHash`、`Prev=stable`、`PrevHash=stableHash`、`UploadID=id`）→ 返回 session。`s.mu` 串行化并发 begin，最终只保留一个活动 session。
  - `func (s *Server) checkActiveUploadLocked(uploadID string, now time.Time) (*uploadSession, error)`：session 文件不存在→`*publish.APIError{404,"upload_not_found"}`；已超时（`now.Sub(LastActiveAt) > uploadIdleTimeout || now.Sub(CreatedAt) > uploadTotalTimeout`）→调用 `rollbackSessionLocked(sess, now)` 回退到 Prev/PrevHash 并清理 session/暂存/`.old` 残留，返回 `*publish.APIError{404,"upload_not_found"}`（契约 §3/§4.2：失效 uploadId 按不存在处理，不再返回 409 `upload_expired`）；状态记录缺失、不是 `uploading` 或 `UploadID != session.UploadID`→404 `upload_not_found`。
  - `func (s *Server) touchUpload(uploadID string) error`（Task 5 PUT 用：检查活动/过期、`LastActiveAt=now`、`store.Save` 回 session）。
  - `func (s *Server) abortUpload(uploadID string) (state string, err error)`：加锁读 session；缺失→404 `upload_not_found`；调用 `checkActiveUploadLocked`（超时已回退清理并返回 404 `upload_not_found`）；否则回退并删除 session/暂存（含 `.old` 残留）、重算总时长，返回回退后的稳定状态（`sess.Prev` 为空或 `absent` 时为 `absent`，否则为 `sess.Prev`）与 nil。**成功响应由 Task 6 的 HTTP 层返回 200 `{"state": state}`**。
  - `func (s *Server) rollbackSessionLocked(sess uploadSession, now time.Time)`：仅当状态记录存在且 `st.UploadID == sess.UploadID` 时回退：`sess.Prev == "" || sess.Prev == publish.StateAbsent` → **写显式 tombstone** `chapterState{Num: sess.Num, State: publish.StateAbsent, UpdatedAt: now}` 到规范 `statePath(sess.Author, sess.Title, sess.Num)`（因 uploading 状态文件已存在，不得只删除状态文件；若 `chapters/NN` 目录仍存在，tombstone 也阻止 legacy 把它当 ready）；否则保存 `chapterState{Num: sess.Num, State: sess.Prev, Hash: sess.PrevHash, UpdatedAt: now}`；删除 session 文件、`stagingDir(uploadID)` 及其 `.old` 残留；若 `.old` 备份存在必须先按恢复逻辑把旧目录恢复回 `chapters/NN` 再清理，恢复失败则保留 `.old` 与 `uploading` 状态交由启动恢复，不得删除备份；调用 `recomputeBookTotalLocked(sess.Author, sess.Title)`（失败忽略/返回由调用方决定）。旧章节目录绝不触碰。
  - `func (s *Server) recomputeBookTotalLocked(author, title string) error`：遍历 `data/library/<author>/<title>/chapters/*/meta.json`（读 `library.ChapterMeta`），仅当 `effectiveStateLocked == publish.StateReady` 时累加 `DurationSeconds`；读取存在则保留 `library.BookJSON` 的 `Author/Title/TTS`，设为重算后的 `TotalSeconds` 后用 `store.Save` 写回；若 `book.json` 不存在且没有任何章节目录/非 `absent` 状态记录则返回 nil（不为只剩 `absent` tombstone 的书造 `book.json`），否则缺失时以路径段为 `Author/Title` 创建。`off_shelf`/`uploading`/`absent` 章不计入总时长。
  - `func (s *Server) recoverUploading()`（serve 启动清理）：加锁；扫描 `data/state/<author>/<title>/` 下规范 `%02d.json` 状态文件（章号从规范文件名解析，不用 JSON 内 `num`）；对 `State=="uploading"` 的记录按 `Prev`/`PrevHash` 回退：`Prev==""||Prev==absent` 写显式 tombstone `chapterState{Num: n, State: publish.StateAbsent, UpdatedAt: now}` 到规范 statePath（**不得删除状态文件**），否则写回 `State=Prev, Hash=PrevHash` 并清空 `Prev/PrevHash/UploadID`；删除 `data/uploads/*.json` 与 `data/staging` 下全部内容；最后对涉及的每本书 `recomputeBookTotalLocked`。**Task 5 扩展（由 Task 5 落地）**：Task 5 引入 `data/staging/<uploadId>.old` 备份后，启动清理必须先把 `data/staging` 中属于 `State=="uploading"` 记录的 `.old` 备份恢复回 `chapters/NN`（先移走可能已换入的新目标目录），再统一清理 `data/staging` 与 `data/uploads` 残留；若状态已是 `ready` 且残留 `.old`/暂存目录，则只删除残留、不推翻 ready。Task 5 扩展还负责把可解析的非规范状态文件名按文件名解析章号回退/写回规范 `%02d.json` 后隔离到 `.invalid`（见 Task 5 Interfaces）。扩展后的完整算法与崩溃测试见 Task 5 Interfaces/Steps。
  - `beginUpload` 校验与顺序：`validSegment(author/title)`、`num > 0` 否则 `*publish.APIError{422,"invalid_path"}`；`m.Hash` 必须是 64 位小写 hex 否则 422 `invalid_manifest` detail `["hash"]`；`publish.ValidateManifest(m.Files)`（缺必需→422 `missing_required_files`）；`publish.ContentHash(m.Files) == m.Hash` 否则 422 `invalid_manifest` detail `["hash"]`；清单 size 总和 ≤ `maxUploadSessionBytes` 否则 413 `chapter_too_large`；当前 session 数 ≥ `maxActiveUploads` 否则 429 `too_many_uploads`。稳定状态/哈希：已有状态为 `uploading` 时沿用其 `Prev/PrevHash`；已有非 uploading 状态用 `State/Hash`；无状态文件时若章节目录存在→`ready` 并尝试 `publish.BuildManifest` 取哈希（失败用 `""`），否则→`absent`、哈希 `""`。先删除同 `(author,title,num)` 的旧 session 文件、暂存目录及其 `.old` 残留（旧 `uploadId` 失效），再生成 16 字节随机 hex 的 `uploadId`、创建暂存目录、`store.Save` session，再 `store.Save` 状态；状态写入失败时清理 session 与暂存目录并返回错误。

- [ ] **Step 1: 写失败测试** `internal/server/state_test.go`（关键用例与断言）

```go
func writeTestFile(t *testing.T, path string, body []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0o644); err != nil {
		t.Fatal(err)
	}
}

func manifestFixture(t *testing.T) publish.ChapterManifest {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{
		"meta.json": `{"num":1,"title":"新章","duration_seconds":25}`,
		"audio.mp3": "NEW-AUDIO", "cues.json": `[{"s":0,"e":1,"t":"新。"}]`, "script.txt": "new script",
	} {
		writeTestFile(t, filepath.Join(dir, name), []byte(body))
	}
	m, err := publish.BuildManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func mustServerAPIError(t *testing.T, err error, status int, code string) *publish.APIError {
	t.Helper()
	var ae *publish.APIError
	if !errors.As(err, &ae) {
		t.Fatalf("err = %v, want *publish.APIError", err)
	}
	if ae.StatusCode != status || ae.Code != code {
		t.Fatalf("APIError = %d %q, want %d %q", ae.StatusCode, ae.Code, status, code)
	}
	return ae
}

func TestBeginAbortRollsBack(t *testing.T) {
	m := manifestFixture(t)
	cases := []struct {
		name, author, title, prev string
		hasDir                    bool
	}{
		{"ready", "作者", "书", publish.StateReady, true},
		{"off_shelf", "作者", "书", publish.StateOffShelf, true},
		{"absent", "新作者", "新书", publish.StateAbsent, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, _, bookDir := testServer(t)
			chDir := filepath.Join(bookDir, "chapters", "01")
			if tc.hasDir {
				writeTestFile(t, filepath.Join(chDir, "audio.mp3"), []byte("OLD-AUDIO"))
				writeTestFile(t, filepath.Join(chDir, "script.txt"), []byte("old script"))
				st := chapterState{Num: 1, State: tc.prev, Hash: "oldhash", UpdatedAt: time.Now()}
				if err := store.Save(s.statePath(tc.author, tc.title, 1), st); err != nil {
					t.Fatal(err)
				}
			}
			sess, err := s.beginUpload(tc.author, tc.title, 1, m)
			if err != nil {
				t.Fatal(err)
			}
			if got := s.effectiveState(tc.author, tc.title, 1); got != publish.StateUploading {
				t.Fatalf("begin 后 state = %q, want uploading", got)
			}
			if _, err := os.Stat(s.stagingDir(sess.UploadID)); err != nil {
				t.Fatalf("暂存目录没建: %v", err)
			}
			retState, err := s.abortUpload(sess.UploadID)
			if err != nil {
				t.Fatalf("abort: %v", err)
			}
			if retState != tc.prev {
				t.Fatalf("abort 返回 state = %q, want %q", retState, tc.prev)
			}
			if got := s.effectiveState(tc.author, tc.title, 1); got != tc.prev {
				t.Fatalf("abort 后 state = %q, want %q", got, tc.prev)
			}
			if tc.prev == publish.StateAbsent {
				st, ok := s.readStateLocked(tc.author, tc.title, 1)
				if !ok || st.State != publish.StateAbsent {
					t.Fatalf("absent 应写 tombstone 状态文件: %+v ok=%v", st, ok)
				}
				// 即使章节目录意外存在，显式 tombstone 也不得回落 legacy ready
				writeTestFile(t, filepath.Join(s.cfg.DataDir, "library", tc.author, tc.title, "chapters", "01", "audio.mp3"), []byte("ORPHAN"))
				if got := s.effectiveState(tc.author, tc.title, 1); got != publish.StateAbsent {
					t.Fatalf("absent tombstone 不得回落 legacy ready: %q", got)
				}
			} else {
				st, ok := s.readStateLocked(tc.author, tc.title, 1)
				if !ok || st.State != tc.prev || st.Hash != "oldhash" {
					t.Fatalf("回退状态 = %+v ok=%v", st, ok)
				}
				raw, _ := os.ReadFile(filepath.Join(chDir, "audio.mp3"))
				if string(raw) != "OLD-AUDIO" {
					t.Fatalf("旧音频被破坏: %q", raw)
				}
			}
			if _, err := os.Stat(s.sessionPath(sess.UploadID)); !os.IsNotExist(err) {
				t.Fatalf("session 没删: %v", err)
			}
			if _, err := os.Stat(s.stagingDir(sess.UploadID)); !os.IsNotExist(err) {
				t.Fatalf("暂存目录没删: %v", err)
			}
		})
	}
}

func TestBeginRebeginInvalidatesOldUpload(t *testing.T) {
	s, _, _ := testServer(t)
	m := manifestFixture(t)
	u1, err := s.beginUpload("作者", "书", 1, m)
	if err != nil {
		t.Fatal(err)
	}
	u2, err := s.beginUpload("作者", "书", 1, m)
	if err != nil {
		t.Fatal(err)
	}
	if u1.UploadID == u2.UploadID {
		t.Fatal("重开应生成新 uploadId")
	}
	st, _ := s.readStateLocked("作者", "书", 1)
	if st.UploadID != u2.UploadID || st.Prev != publish.StateReady {
		t.Fatalf("state = %+v", st)
	}
	if _, err := os.Stat(s.sessionPath(u1.UploadID)); !os.IsNotExist(err) {
		t.Fatalf("旧 session 没清理: %v", err)
	}
	_, err = s.abortUpload(u1.UploadID)
	mustServerAPIError(t, err, 404, "upload_not_found")
	if got := s.effectiveState("作者", "书", 1); got != publish.StateUploading {
		t.Fatalf("旧 uploadId abort 不应回退新会话: %q", got)
	}
	gotState, err := s.abortUpload(u2.UploadID)
	if err != nil {
		t.Fatal(err)
	}
	if gotState != publish.StateReady {
		t.Fatalf("abort 返回 state = %q, want ready", gotState)
	}
	if got := s.effectiveState("作者", "书", 1); got != publish.StateReady {
		t.Fatalf("abort 后 = %q, want ready", got)
	}
}

func TestConcurrentBeginKeepsOneActiveSession(t *testing.T) {
	s, _, _ := testServer(t)
	m := manifestFixture(t)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.beginUpload("作者", "书", 1, m); err != nil {
				t.Errorf("begin: %v", err)
			}
		}()
	}
	wg.Wait()
	entries, _ := os.ReadDir(filepath.Join(s.cfg.DataDir, "uploads"))
	if len(entries) != 1 {
		t.Fatalf("并发 begin 后只应有一个活动 session，得到 %d", len(entries))
	}
	st, _ := s.readStateLocked("作者", "书", 1)
	if st.State != publish.StateUploading || st.UploadID == "" {
		t.Fatalf("state = %+v", st)
	}
	gotState, err := s.abortUpload(st.UploadID)
	if err != nil {
		t.Fatal(err)
	}
	if gotState != publish.StateReady {
		t.Fatalf("abort 返回 state = %q, want ready", gotState)
	}
	if got := s.effectiveState("作者", "书", 1); got != publish.StateReady {
		t.Fatalf("abort 后 = %q, want ready", got)
	}
}

func TestTimeoutRollbackIdleAndTotal(t *testing.T) {
	m := manifestFixture(t)
	base := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	t.Run("idle", func(t *testing.T) {
		s, _, _ := testServer(t)
		cur := base
		s.now = func() time.Time { return cur }
		sess, err := s.beginUpload("作者", "书", 1, m)
		if err != nil {
			t.Fatal(err)
		}
		cur = base.Add(10 * time.Minute) // 恰好 10m 不算超时
		if err := s.touchUpload(sess.UploadID); err != nil {
			t.Fatalf("恰好 10m 不应过期: %v", err)
		}
		cur = base.Add(20*time.Minute + time.Second) // 距上次活动 10m1s
		mustServerAPIError(t, s.touchUpload(sess.UploadID), 404, "upload_not_found")
		if got := s.effectiveState("作者", "书", 1); got != publish.StateReady {
			t.Fatalf("超时后 state = %q, want ready", got)
		}
	})
	t.Run("total", func(t *testing.T) {
		s, _, _ := testServer(t)
		cur := base
		s.now = func() time.Time { return cur }
		sess, err := s.beginUpload("作者", "书", 1, m)
		if err != nil {
			t.Fatal(err)
		}
		for i := 1; i <= 11; i++ {
			cur = base.Add(time.Duration(i*5) * time.Minute)
			if err := s.touchUpload(sess.UploadID); err != nil {
				t.Fatalf("第 %d 次活动不应过期: %v", i, err)
			}
		}
		cur = base.Add(60*time.Minute + time.Second) // 距上次活动 5m1s，但总时长 >60m
		mustServerAPIError(t, s.touchUpload(sess.UploadID), 404, "upload_not_found")
		if got := s.effectiveState("作者", "书", 1); got != publish.StateReady {
			t.Fatalf("总时限超时后 state = %q, want ready", got)
		}
	})
}

func TestRecoverUploadingOnStartup(t *testing.T) {
	dataDir := t.TempDir()
	bookA := filepath.Join(dataDir, "library", "作者", "书A")
	chA := filepath.Join(bookA, "chapters", "01")
	writeTestFile(t, filepath.Join(bookA, "book.json"), []byte(`{"author":"作者","title":"书A","total_seconds":999}`))
	for name, body := range map[string]string{"meta.json": `{"num":1,"duration_seconds":12}`, "audio.mp3": "OLD-A", "cues.json": "[]", "script.txt": "a"} {
		writeTestFile(t, filepath.Join(chA, name), []byte(body))
	}
	bookB := filepath.Join(dataDir, "library", "作者", "书B")
	chB := filepath.Join(bookB, "chapters", "01")
	writeTestFile(t, filepath.Join(bookB, "book.json"), []byte(`{"author":"作者","title":"书B","total_seconds":99}`))
	for name, body := range map[string]string{"meta.json": `{"num":1,"duration_seconds":77}`, "audio.mp3": "OLD-B", "cues.json": "[]", "script.txt": "b"} {
		writeTestFile(t, filepath.Join(chB, name), []byte(body))
	}
	// 残留 uploading：A 原 ready、B 原 off_shelf、C 原 absent
	store.Save(filepath.Join(dataDir, "state", "作者", "书A", "01.json"), chapterState{Num: 1, State: publish.StateUploading, Prev: publish.StateReady, PrevHash: "hA", UploadID: "uA"})
	store.Save(filepath.Join(dataDir, "state", "作者", "书B", "01.json"), chapterState{Num: 1, State: publish.StateUploading, Prev: publish.StateOffShelf, PrevHash: "hB", UploadID: "uB"})
	store.Save(filepath.Join(dataDir, "state", "作者", "书C", "01.json"), chapterState{Num: 1, State: publish.StateUploading, Prev: publish.StateAbsent, UploadID: "uC"})
	for _, id := range []string{"uA", "uB", "uC"} {
		store.Save(filepath.Join(dataDir, "uploads", id+".json"), uploadSession{UploadID: id, Author: "作者", Title: "书" + id[1:], Num: 1})
		writeTestFile(t, filepath.Join(dataDir, "staging", id, "audio.mp3"), []byte("partial"))
	}
	cfg := &config.Config{DataDir: dataDir}
	auth, err := NewAuthenticator("tok", dataDir, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	s := New(cfg, auth, fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("ok")}}, pipeline.Deps{})
	_ = s
	stA, ok := s.readStateLocked("作者", "书A", 1)
	if !ok || stA.State != publish.StateReady || stA.Hash != "hA" {
		t.Fatalf("A 应回退 ready/hA: %+v", stA)
	}
	stB, ok := s.readStateLocked("作者", "书B", 1)
	if !ok || stB.State != publish.StateOffShelf || stB.Hash != "hB" {
		t.Fatalf("B 应回退 off_shelf/hB: %+v", stB)
	}
	stC, ok := s.readStateLocked("作者", "书C", 1)
	if !ok || stC.State != publish.StateAbsent {
		t.Fatalf("C 应写回 absent tombstone 状态: %+v ok=%v", stC, ok)
	}
	if got := s.effectiveState("作者", "书C", 1); got != publish.StateAbsent {
		t.Fatalf("C absent tombstone 不得回落 legacy ready: %q", got)
	}
	var bookAJSON, bookBJSON library.BookJSON
	if !store.Load(filepath.Join(bookA, "book.json"), &bookAJSON) || bookAJSON.TotalSeconds != 12 {
		t.Fatalf("书A 总时长应重算为 12: %+v", bookAJSON)
	}
	if !store.Load(filepath.Join(bookB, "book.json"), &bookBJSON) || bookBJSON.TotalSeconds != 0 {
		t.Fatalf("书B off_shelf 不计入总时长: %+v", bookBJSON)
	}
	if entries, _ := os.ReadDir(filepath.Join(dataDir, "uploads")); len(entries) != 0 {
		t.Fatalf("upload session 没清: %v", entries)
	}
	if entries, _ := os.ReadDir(filepath.Join(dataDir, "staging")); len(entries) != 0 {
		t.Fatalf("staging 没清: %v", entries)
	}
	raw, _ := os.ReadFile(filepath.Join(chA, "audio.mp3"))
	if string(raw) != "OLD-A" {
		t.Fatalf("旧文件被破坏: %q", raw)
	}
}

func TestLegacyStateAndTotalRecompute(t *testing.T) {
	s, _, bookDir := testServer(t) // 造了 作者/书 chapters/01（无状态文件，meta duration=12）
	if got := s.effectiveState("作者", "书", 1); got != publish.StateReady {
		t.Fatalf("无状态文件的旧章节应按 ready，得到 %q", got)
	}
	if got := s.effectiveState("作者", "书", 2); got != publish.StateAbsent {
		t.Fatalf("不存在的章 = %q, want absent", got)
	}
	if err := s.recomputeBookTotalLocked("作者", "书"); err != nil {
		t.Fatal(err)
	}
	var b library.BookJSON
	if !store.Load(filepath.Join(bookDir, "book.json"), &b) || b.TotalSeconds != 12 {
		t.Fatalf("旧数据总时长应重算为 12: %+v", b)
	}
	// 显式 absent tombstone 优先于 legacy 目录兼容
	store.Save(s.statePath("作者", "书", 1), chapterState{Num: 1, State: publish.StateAbsent, UpdatedAt: time.Now()})
	if got := s.effectiveState("作者", "书", 1); got != publish.StateAbsent {
		t.Fatalf("显式 absent tombstone 不得回落 legacy ready: %q", got)
	}
}
```

- [ ] **Step 2: 运行测试确认失败** — `go test ./internal/server/ -run 'Test(BeginAbortRollsBack|BeginRebeginInvalidatesOldUpload|TimeoutRollbackIdleAndTotal|RecoverUploadingOnStartup|LegacyStateAndTotalRecompute)'` → FAIL（`statePath`/`beginUpload` 等未定义）。
- [ ] **Step 3: 实现状态层** `internal/server/state.go` — 按 Interfaces 实现 `validSegment`、`splitBookID`、路径辅助、读写状态、`effectiveState*`、`recomputeBookTotalLocked`。所有状态文件读写用 `internal/store`；回退到 `absent` 写显式 tombstone（不删状态文件），`effectiveStateLocked` 优先返回 `absent`；`clearStateLocked` 仅物理删除状态文件用于整本清理/测试清场，不用于回退 `absent`。
- [ ] **Step 4: 实现会话与清理** `internal/server/uploads.go` — 按 Interfaces 实现 `beginUpload`、`touchUpload`、`abortUpload`、`checkActiveUploadLocked`、`rollbackSessionLocked`、`expireUploadsLocked`、`expireUploads`、`recoverUploading`。注意锁内调用 `expireUploadsLocked` 时不得再次加锁；`beginUpload` 校验失败不得写入任何状态/会话（原状态保持不变）。超时/失效 uploadId 统一按 404 `upload_not_found` 返回并先回退清理；`recoverUploading` 的 `.old` 备份恢复扩展由 Task 5 落地（Task 4 先实现基础清理，Task 5 修改 `uploads.go` 并补崩溃场景测试）。
- [ ] **Step 5: 接入 `Server` 与 `New`** `internal/server/server.go` — 增加字段、在 `New` 中初始化缺省（`now: time.Now` 等）并在返回前调用 `s.recoverUploading()`。更新 `internal/server/state_test.go` 编译通过（本任务 `New` 仍为 4 参数）。
- [ ] **Step 6: 跑测试确认通过** — `go test ./internal/server/ -run 'Test(BeginAbortRollsBack|BeginRebeginInvalidatesOldUpload|TimeoutRollbackIdleAndTotal|RecoverUploadingOnStartup|LegacyStateAndTotalRecompute)' -v` → PASS。
- [ ] **Step 7: 提交** — `git add internal/server && git commit -m "feat(server): 章状态、上传会话、超时与启动清理"`。

### Task 5: 暂存上传、commit 全量校验与原子替换

**Files:**
- Create: `internal/server/commit.go`
- Create: `internal/server/commit_test.go`
- Modify: `internal/server/uploads.go`（扩展 `recoverUploading`：恢复 `data/staging/<uploadId>.old` 备份、清理状态已 `ready` 的残留；`rollbackSessionLocked` 清理 `.old` 残留）
- Modify: `internal/server/state.go`（`saveStateLocked` 支持 `saveStateFn` 钩子，nil 时 `store.Save`）
- Modify: `internal/server/server.go`（`Server` 增加可选测试钩子字段 `renameFn func(old, new string) error`、`saveStateFn func(path string, st chapterState) error`，缺省 nil 分别走 `os.Rename`、`store.Save`）

**Interfaces:**
- Consumes: Task 4 的 `checkActiveUploadLocked`、`rollbackSessionLocked`、`recomputeBookTotalLocked`、`sessionPath`、`stagingDir`、`readStateLocked`、`effectiveState`、`validSegment`。
- Produces：
  - `func (s *Server) bookDir(author, title string) string` → `filepath.Join(cfg.DataDir, "library", author, title)`；`func (s *Server) chapterDir(author, title string, num int) string` → `bookDir(...)/chapters/<NN>`；`func (s *Server) bookJSONPath(author, title string) string` → `bookDir(...)/book.json`。
  - `func (s *Server) renamePath(old, new string) error`（`s.renameFn != nil` 时调用它，否则 `os.Rename`）；`saveStateLocked` 在 `s.saveStateFn != nil` 时调用钩子，否则 `store.Save`。
  - `func (s *Server) stageUploadFile(uploadID, name, sha256Hex string, r io.Reader) (int64, error)`：锁内 `checkActiveUploadLocked`（失效/超时→404 `upload_not_found` 并已回退）；`publish.IsAllowedFile(name)` 否则 422 `invalid_path`；`name` 必须在 session `Files` 中否则 422 `file_not_in_manifest`；`sha256Hex` 必须 64 位小写 hex 且等于 manifest 对应 `SHA256`，格式非法 422 `invalid_sha256`，与 manifest 不一致 422 `manifest_mismatch`；流式写到 `stagingDir(uploadID)/<name>.part` 同时计数与 `sha256`，超过 `s.maxUploadFileBytes` 删除临时文件返回 413 `file_too_large`；读取出错 400 `read_failed`（请求传输失败，非契约校验错误）；计数不等于 `entry.Size` 删临时文件返回 422 `size_mismatch`（Detail `[name]`）；哈希不等于 `entry.SHA256` 删临时文件返回 422 `hash_mismatch`（Detail `[name]`）；通过后 rename 成 `stagingDir/name`，更新并 `store.Save` session 的 `LastActiveAt`，返回写入字节数。
  - `func (s *Server) commitUpload(uploadID string) (*publish.CommitResponse, error)`：锁内 `checkActiveUploadLocked`（失效/超时→404 `upload_not_found` 并已回退）；全量校验；通过后按下方协议原子替换、状态置 `ready`、重算总时长、清理 session/暂存，返回 `&publish.CommitResponse{State: publish.StateReady, Hash: sess.Hash}`；**校验失败**统一调用 `rollbackSessionLocked(sess, now)` 回退到 `sess.Prev/PrevHash`、删除 session 与暂存目录、重算总时长并返回 `*publish.APIError`；**替换/写 ready 失败**按下方失败路径恢复原状后回退状态并返回 `*publish.APIError{StatusCode: 500, Code: "replace_failed"}`。旧版本全程不被触碰。
- commit 校验顺序与错误码（全量，不信任 PUT 时的校验）：
  1. `publish.ValidateManifest(sess.Files)`；`publish.ContentHash(sess.Files) == sess.Hash`（不等于→422 `invalid_manifest` Detail `["hash"]`）。
  2. 必需文件：`publish.RequiredFiles` 中每个名字要么不在 manifest、要么 `stagingDir/<name>` 不存在/非普通文件，都收集进 `missing`（升序）；非空→422 `missing_required_files`，Detail 为缺失文件名。
  3. 其余 manifest 文件按 `Path` 升序逐个检查：暂存文件不存在→422 `missing_file` Detail `[path]`；大小 != `Size`→422 `size_mismatch` Detail `[path]`；重新流式计算 sha256 != `SHA256`→422 `hash_mismatch` Detail `[path]`。
  4. 任何校验失败先回退（不触碰 `library/.../chapters/NN`），再返回错误。
- 成功后的确定性备份与原子替换协议（备份固定为 `data/staging/<uploadId>.old`，与 `data/staging/<uploadId>` 和 `data/library` 同在 `data_dir` 文件系统；不再把备份放进 `chapters/`）：
  1. 校验 `book.json`：不存在则可创建；存在必须能被 `store.LoadErr` 解析为 `library.BookJSON`（解析失败→调用 `rollbackSessionLocked` 回退状态、清 session/暂存，返回 `*publish.APIError{StatusCode: 500, Code: "book_meta"}`，尚未 swap、不触碰旧章节目录）。
  2. `target = chapterDir(author,title,num)`、`staging = stagingDir(uploadID)`、`backup = s.stagingDir(uploadID)+".old"`；若 `target` 存在先 `s.renamePath(target, backup)`（同文件系统 rename）。
  3. `s.renamePath(staging, target)` 把暂存目录整体移入书库。
  4. `s.saveStateLocked(author, title, num, chapterState{Num: num, State: publish.StateReady, Hash: sess.Hash, UpdatedAt: now})` 持久化 `ready`（清空 `Prev`/`PrevHash`/`UploadID`）。
  5. 状态持久化成功后：`os.RemoveAll(backup)` 删除旧备份，删除 `sessionPath(uploadID)`（暂存目录已移走，若有残留一并清）；最后 `recomputeBookTotalLocked(author, title)`。清理备份/session 失败不作为 commit 失败（新版本已 ready，不推翻已提交状态），残留由启动清理删除；重算总时长失败记录/忽略，不使已 ready 的章节回退。
- 替换失败路径（截获于步骤 2/3/4；`s.renamePath` 用 `s.renameFn`（nil 时 `os.Rename`），`s.saveStateFn`（nil 时 `store.Save`）可注入测试；任一失败必须恢复旧版本并回退状态）：
  - 步骤 2 rename 失败：`target` 未动、无备份；直接 `rollbackSessionLocked(sess, now)`（状态回退 Prev、删 session/staging/`.old` 残留）并返回 500 `replace_failed`。
  - 步骤 3 rename 失败：`target` 已移到 `backup`，`staging` 仍在；调用 `s.renamePath(backup, target)` 恢复旧目录；恢复成功则 `rollbackSessionLocked` 并返回 500 `replace_failed`；恢复失败则**不清理** `backup`、保留状态 `uploading`（仍为原 UploadID/Prev）并返回 500，交由下次启动的 `recoverUploading` 按 `.old` 备份恢复。
  - 步骤 4 保存 ready 失败：新 `target` 已就位且 `backup` 保存旧目录；先把新 `target` 移回 `staging`，否则删除新目标；再把 `backup` rename 回 `target` 恢复旧目录；恢复成功则 `rollbackSessionLocked(sess, now)`（状态记录仍是 `uploading` 时回退到 Prev/PrevHash，删 session/staging/`.old`）并返回 500 `replace_failed`；恢复失败则保留 `uploading` 状态与 `backup`，交由启动恢复。
- 状态回退到 `absent` 的统一规则（Task 4/5 共用）：只要 `chapters/NN` 目录仍存在或状态文件曾存在，就必须向规范 `statePath(author,title,n)` 写入显式 tombstone `chapterState{Num: n, State: publish.StateAbsent, UpdatedAt: now}`，**不得只删除状态文件**；`effectiveStateLocked` 读到 `absent` 状态文件直接返回 `publish.StateAbsent`，不得回落 legacy `ready`。启动恢复/迁移时章号一律以规范状态文件名 `%02d.json` 解析出的 `n` 为准，不信任状态 JSON 里的 `num`（`rec.Num`/`st.Num`）或 `meta.json` 的 `num`。
- 启动恢复 `recoverUploading`（Task 5 扩展；Task 4 的基础清理升级为下面的顺序）：
  1. 加锁扫描 `data/state/<author>/<title>/` 下的状态文件。**只从文件名解析章号**：文件名去掉 `.json` 得到数字串，解析为正整数 `n`；只有 `fmt.Sprintf("%02d.json", n) == name` 才是规范状态文件。定位目标目录用 `s.chapterDir(author, title, n)`，写回用规范 `s.statePath(author, title, n)`；**不得使用该 JSON 内的 `num`（`rec.Num`/`st.Num`）或 `meta.json` 的 `num`**。对每条规范状态文件：
     - 若 `State=="uploading"`：取 `uid := rec.UploadID`、`backup := s.stagingDir(uid)+".old"`、`target := s.chapterDir(author, title, n)`；若 `uid != ""` 且 `backup` 存在，先把 `target`（可能是已替换的新目录）rename 到 `stagingDir(uid)+".discard"`，再把 `backup` rename 回 `target`；恢复失败则保留 `backup` 与 `uploading` 记录不清理（下次启动重试）。恢复/清理后按 `Prev`/`PrevHash` 回退：`Prev==""||Prev==absent` 写显式 tombstone `chapterState{Num: n, State: publish.StateAbsent, UpdatedAt: now}` 到规范 `statePath`（不得删除状态文件）；否则写回 `chapterState{Num: n, State: Prev, Hash: PrevHash, UpdatedAt: now}`（清空 `Prev`/`PrevHash`/`UploadID`）。
     - 若 `State` 已是 `ready`/`off_shelf`：不修改状态文件与当前 `target`，仅按步骤 3 清理残留。
  2. **非规范状态文件名（如 `1.json`/`001.json`）**：文件名数字串可解析为正整数 `n` 时，先按 `n` 读取并处理其状态：非 `uploading` 取其 `State`/`Hash`（含 `absent` tombstone）作为稳定状态；`uploading` 按步骤 1 的 `.old` 恢复/回退规则得到稳定状态（含 `absent` tombstone）。若规范 `statePath(author,title,n)` 不存在，则把稳定状态写入规范 `%02d.json`；若规范文件已存在，以规范文件为准、不覆盖。随后把原非规范文件 rename 隔离到 `data/state/<author>/<title>/.invalid/<原文件名>`（不得只隔离而丢失可解析的稳定状态）。文件名无法解析为正整数的（如 `abc.json`/`0.json`）直接 rename 到同一 `.invalid/`，不触碰章节状态/目录。`.invalid/` 不参与状态读取。
  3. 清理残留：删除 `data/staging` 下全部内容（含已 `ready` 但残留的 `<uid>.old`/暂存目录、无主上传目录、`.discard`）。若状态已是 `ready` 且有 `.old`/暂存残留，仅删除残留、不修改 `ready` 状态与当前 `target`；清理不得删除规范状态文件（含 `absent` tombstone）。
  4. 删除 `data/uploads/*.json` 全部 session 文件（删除前读取其 `Author/Title` 供步骤 5 重算；session 内 `Num` 不用于状态回退）。
  5. 对恢复/清理涉及的书（扫描到的状态记录所在书，以及删除前从残留 `data/uploads/*.json` session 读取到的 `Author/Title` 所属书）调用 `recomputeBookTotalLocked`。
- 校验失败后的回退复用 `rollbackSessionLocked(sess, now)`（仅当状态仍是该 session 的 `uploading`）；重算总时长失败不影响 422 返回（记录/忽略）。

- [ ] **Step 1: 写失败测试** `internal/server/commit_test.go`（关键用例与断言）

```go
func manifestDirFixture(t *testing.T) (publish.ChapterManifest, string) {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{
		"meta.json": `{"num":1,"title":"新章","duration_seconds":25}`,
		"audio.mp3": "NEW-AUDIO", "cues.json": `[{"s":0,"e":1,"t":"新。"}]`, "script.txt": "new script",
		"fig-p1-1.png": "NEW-FIG",
	} {
		writeTestFile(t, filepath.Join(dir, name), []byte(body))
	}
	m, err := publish.BuildManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	return m, dir
}

func stageAll(t *testing.T, s *Server, uploadID string, m publish.ChapterManifest, srcDir string) {
	t.Helper()
	for _, e := range m.Files {
		f, err := os.Open(filepath.Join(srcDir, e.Path))
		if err != nil {
			t.Fatal(err)
		}
		_, err = s.stageUploadFile(uploadID, e.Path, e.SHA256, f)
		f.Close()
		if err != nil {
			t.Fatalf("stage %s: %v", e.Path, err)
		}
	}
}

func TestCommitReplacesAtomicallyAndRecomputesTotal(t *testing.T) {
	s, _, bookDir := testServer(t)
	ch1 := filepath.Join(bookDir, "chapters", "01")
	writeTestFile(t, filepath.Join(ch1, "audio.mp3"), []byte("OLD-AUDIO"))
	writeTestFile(t, filepath.Join(ch1, "script.txt"), []byte("old script"))
	writeTestFile(t, filepath.Join(ch1, "old-only.txt"), []byte("OLD-ONLY"))
	store.Save(s.statePath("作者", "书", 1), chapterState{Num: 1, State: publish.StateReady, Hash: "oldhash"})
	// 第 2 章 ready、时长 5；第 3 章 off_shelf、时长 99
	ch2 := filepath.Join(bookDir, "chapters", "02")
	writeTestFile(t, filepath.Join(ch2, "meta.json"), []byte(`{"num":2,"duration_seconds":5}`))
	ch3 := filepath.Join(bookDir, "chapters", "03")
	writeTestFile(t, filepath.Join(ch3, "meta.json"), []byte(`{"num":3,"duration_seconds":99}`))
	store.Save(s.statePath("作者", "书", 3), chapterState{Num: 3, State: publish.StateOffShelf, Hash: "h3"})

	m, srcDir := manifestDirFixture(t)
	sess, err := s.beginUpload("作者", "书", 1, m)
	if err != nil {
		t.Fatal(err)
	}
	stageAll(t, s, sess.UploadID, m, srcDir)
	resp, err := s.commitUpload(sess.UploadID)
	if err != nil {
		t.Fatal(err)
	}
	if resp.State != publish.StateReady || resp.Hash != m.Hash {
		t.Fatalf("commit resp = %+v", resp)
	}
	st, _ := s.readStateLocked("作者", "书", 1)
	if st.State != publish.StateReady || st.Hash != m.Hash || st.Prev != "" || st.UploadID != "" {
		t.Fatalf("state = %+v", st)
	}
	if raw, _ := os.ReadFile(filepath.Join(ch1, "audio.mp3")); string(raw) != "NEW-AUDIO" {
		t.Fatalf("新音频没替换进去: %q", raw)
	}
	if _, err := os.Stat(filepath.Join(ch1, "old-only.txt")); !os.IsNotExist(err) {
		t.Fatalf("旧文件应随目录整体替换消失: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ch1, "fig-p1-1.png")); err != nil {
		t.Fatalf("可选图应写入: %v", err)
	}
	if entries, _ := os.ReadDir(filepath.Join(bookDir, "chapters")); len(entries) != 3 {
		t.Fatalf("章节目录数量不对: %v", entries)
	}
	if _, err := os.Stat(s.stagingDir(sess.UploadID) + ".old"); !os.IsNotExist(err) {
		t.Fatalf("备份目录没删: %v", err)
	}
	if entries, _ := os.ReadDir(filepath.Join(s.cfg.DataDir, "staging")); len(entries) != 0 {
		t.Fatalf("staging 残留: %v", entries)
	}
	var b library.BookJSON
	if !store.Load(filepath.Join(bookDir, "book.json"), &b) || b.TotalSeconds != 30 {
		t.Fatalf("总时长 = %v, want 25+5=30（排除 off_shelf 99）", b.TotalSeconds)
	}
	if _, err := os.Stat(s.sessionPath(sess.UploadID)); !os.IsNotExist(err) {
		t.Fatalf("session 没删")
	}

	// 新书：begin + stage + commit 创建 book.json
	m2, src2 := manifestDirFixture(t)
	sess2, err := s.beginUpload("新作者", "新书", 1, m2)
	if err != nil {
		t.Fatal(err)
	}
	stageAll(t, s, sess2.UploadID, m2, src2)
	if _, err := s.commitUpload(sess2.UploadID); err != nil {
		t.Fatal(err)
	}
	var nb library.BookJSON
	if !store.Load(s.bookJSONPath("新作者", "新书"), &nb) || nb.Author != "新作者" || nb.Title != "新书" || nb.TotalSeconds != 25 {
		t.Fatalf("新书 book.json = %+v", nb)
	}
}

func TestCommitFailureRollsBackAndPreservesOldFiles(t *testing.T) {
	checkOldIntact := func(t *testing.T, s *Server, bookDir, ch1 string) {
		t.Helper()
		if got := s.effectiveState("作者", "书", 1); got != publish.StateReady {
			t.Fatalf("失败后 state = %q, want ready", got)
		}
		st, _ := s.readStateLocked("作者", "书", 1)
		if st.Hash != "oldhash" {
			t.Fatalf("回退 hash = %q, want oldhash", st.Hash)
		}
		if raw, _ := os.ReadFile(filepath.Join(ch1, "audio.mp3")); string(raw) != "OLD-AUDIO" {
			t.Fatalf("旧音频被破坏: %q", raw)
		}
		if _, err := os.Stat(filepath.Join(ch1, "old-only.txt")); err != nil {
			t.Fatalf("旧文件不应被动: %v", err)
		}
		if entries, _ := os.ReadDir(filepath.Join(bookDir, "chapters")); len(entries) != 1 {
			t.Fatalf("不应留备份目录: %v", entries)
		}
	}
	prepare := func(t *testing.T) (*Server, string, string) {
		t.Helper()
		s, _, bookDir := testServer(t)
		ch1 := filepath.Join(bookDir, "chapters", "01")
		writeTestFile(t, filepath.Join(ch1, "audio.mp3"), []byte("OLD-AUDIO"))
		writeTestFile(t, filepath.Join(ch1, "script.txt"), []byte("old script"))
		writeTestFile(t, filepath.Join(ch1, "old-only.txt"), []byte("OLD-ONLY"))
		store.Save(s.statePath("作者", "书", 1), chapterState{Num: 1, State: publish.StateReady, Hash: "oldhash"})
		return s, bookDir, ch1
	}
	t.Run("missing_required_staged", func(t *testing.T) {
		s, bookDir, ch1 := prepare(t)
		m, src := manifestDirFixture(t)
		sess, _ := s.beginUpload("作者", "书", 1, m)
		for _, e := range m.Files {
			if e.Path == "audio.mp3" {
				continue
			}
			f, _ := os.Open(filepath.Join(src, e.Path))
			if _, err := s.stageUploadFile(sess.UploadID, e.Path, e.SHA256, f); err != nil {
				t.Fatal(err)
			}
			f.Close()
		}
		_, err := s.commitUpload(sess.UploadID)
		ae := mustServerAPIError(t, err, 422, publish.CodeMissingRequiredFiles)
		if len(ae.Detail) != 1 || ae.Detail[0] != "audio.mp3" {
			t.Fatalf("detail = %v", ae.Detail)
		}
		checkOldIntact(t, s, bookDir, ch1)
		if _, err := os.Stat(s.sessionPath(sess.UploadID)); !os.IsNotExist(err) {
			t.Fatal("失败后 session 应清理")
		}
	})
	t.Run("tampered_hash", func(t *testing.T) {
		s, bookDir, ch1 := prepare(t)
		m, src := manifestDirFixture(t)
		sess, _ := s.beginUpload("作者", "书", 1, m)
		stageAll(t, s, sess.UploadID, m, src)
		writeTestFile(t, filepath.Join(s.stagingDir(sess.UploadID), "audio.mp3"), []byte("TAMPERED!"))
		_, err := s.commitUpload(sess.UploadID)
		ae := mustServerAPIError(t, err, 422, "hash_mismatch")
		if len(ae.Detail) != 1 || ae.Detail[0] != "audio.mp3" {
			t.Fatalf("detail = %v", ae.Detail)
		}
		checkOldIntact(t, s, bookDir, ch1)
	})
	t.Run("size_mismatch", func(t *testing.T) {
		s, bookDir, ch1 := prepare(t)
		m, src := manifestDirFixture(t)
		sess, _ := s.beginUpload("作者", "书", 1, m)
		stageAll(t, s, sess.UploadID, m, src)
		writeTestFile(t, filepath.Join(s.stagingDir(sess.UploadID), "cues.json"), []byte("x"))
		_, err := s.commitUpload(sess.UploadID)
		ae := mustServerAPIError(t, err, 422, "size_mismatch")
		if len(ae.Detail) != 1 || ae.Detail[0] != "cues.json" {
			t.Fatalf("detail = %v", ae.Detail)
		}
		checkOldIntact(t, s, bookDir, ch1)
	})
	t.Run("book_meta_corrupt", func(t *testing.T) {
		s, bookDir, ch1 := prepare(t)
		writeTestFile(t, filepath.Join(bookDir, "book.json"), []byte("{not json"))
		m, src := manifestDirFixture(t)
		sess, _ := s.beginUpload("作者", "书", 1, m)
		stageAll(t, s, sess.UploadID, m, src)
		_, err := s.commitUpload(sess.UploadID)
		mustServerAPIError(t, err, 500, "book_meta")
		checkOldIntact(t, s, bookDir, ch1)
		if _, err := os.Stat(s.sessionPath(sess.UploadID)); !os.IsNotExist(err) {
			t.Fatal("失败后 session 应清理")
		}
	})
	t.Run("stale_upload", func(t *testing.T) {
		s, _, _ := prepare(t)
		m, _ := manifestDirFixture(t)
		u1, _ := s.beginUpload("作者", "书", 1, m)
		u2, _ := s.beginUpload("作者", "书", 1, m)
		mustServerAPIError(t, func() error { _, err := s.commitUpload(u1.UploadID); return err }(), 404, "upload_not_found")
		st, _ := s.readStateLocked("作者", "书", 1)
		if st.State != publish.StateUploading || st.UploadID != u2.UploadID {
			t.Fatalf("旧 commit 不应影响新会话: %+v", st)
		}
	})
	t.Run("begin_rejects_incomplete_and_bad_hash", func(t *testing.T) {
		s, _, _ := prepare(t)
		m, _ := manifestDirFixture(t)
		bad := m
		bad.Files = m.Files[1:] // 去掉 audio.mp3（按 BuildManifest 排序后第一个是 audio.mp3）
		_, err := s.beginUpload("作者", "书", 1, bad)
		mustServerAPIError(t, err, 422, publish.CodeMissingRequiredFiles)
		bad2 := m
		bad2.Hash = "x"
		_, err = s.beginUpload("作者", "书", 1, bad2)
		mustServerAPIError(t, err, 422, "invalid_manifest")
		if got := s.effectiveState("作者", "书", 1); got != publish.StateReady {
			t.Fatalf("begin 校验失败不应改状态: %q", got)
		}
	})
	t.Run("limits", func(t *testing.T) {
		s, _, _ := prepare(t)
		m, _ := manifestDirFixture(t)
		s.maxUploadSessionBytes = 3
		_, err := s.beginUpload("作者", "书", 1, m)
		mustServerAPIError(t, err, 413, "chapter_too_large")
		s.maxUploadSessionBytes = 1 << 20
		s.maxActiveUploads = 1
		if _, err := s.beginUpload("作者", "书", 1, m); err != nil {
			t.Fatal(err)
		}
		_, err = s.beginUpload("新作者", "新书", 1, m)
		mustServerAPIError(t, err, 429, "too_many_uploads")
	})
}

func TestStageRejectsBadPathAndBadHash(t *testing.T) {
	s, _, _ := testServer(t)
	m, _ := manifestDirFixture(t)
	sess, _ := s.beginUpload("作者", "书", 1, m)
	shaAudio := ""
	for _, e := range m.Files {
		if e.Path == "audio.mp3" {
			shaAudio = e.SHA256
		}
	}
	_, err := s.stageUploadFile(sess.UploadID, "../meta.json", strings.Repeat("0", 64), strings.NewReader("x"))
	mustServerAPIError(t, err, 422, "invalid_path")
	_, err = s.stageUploadFile(sess.UploadID, "done.json", strings.Repeat("0", 64), strings.NewReader("x"))
	mustServerAPIError(t, err, 422, "invalid_path")
	_, err = s.stageUploadFile(sess.UploadID, "audio.mp3", "nothex", strings.NewReader("NEW-AUDIO"))
	mustServerAPIError(t, err, 422, "invalid_sha256")
	_, err = s.stageUploadFile(sess.UploadID, "align.json", strings.Repeat("0", 64), strings.NewReader("x"))
	mustServerAPIError(t, err, 422, "file_not_in_manifest")
	_, err = s.stageUploadFile(sess.UploadID, "audio.mp3", shaAudio, strings.NewReader("WRONG-AUD"))
	mustServerAPIError(t, err, 422, "hash_mismatch")
	_, err = s.stageUploadFile(sess.UploadID, "audio.mp3", strings.Repeat("0", 64), strings.NewReader("NEW-AUDIO"))
	mustServerAPIError(t, err, 422, "manifest_mismatch")
	s.maxUploadFileBytes = 3
	_, err = s.stageUploadFile(sess.UploadID, "audio.mp3", shaAudio, strings.NewReader("NEW-AUDIO"))
	mustServerAPIError(t, err, 413, "file_too_large")
	entries, _ := os.ReadDir(s.stagingDir(sess.UploadID))
	if len(entries) != 0 {
		t.Fatalf("失败上传不应留文件: %v", entries)
	}
}

func TestCommitSuccessWithRequiredFilesOnly(t *testing.T) {
	s, _, bookDir := testServer(t)
	ch1 := filepath.Join(bookDir, "chapters", "01")
	writeTestFile(t, filepath.Join(ch1, "old-optional.png"), []byte("OLD"))
	src := t.TempDir()
	for name, body := range map[string]string{"meta.json": `{"num":1,"duration_seconds":25}`, "audio.mp3": "NEW-AUDIO", "cues.json": "[]", "script.txt": "new script"} {
		writeTestFile(t, filepath.Join(src, name), []byte(body))
	}
	m, err := publish.BuildManifest(src) // 只含四个必需文件
	if err != nil {
		t.Fatal(err)
	}
	sess, err := s.beginUpload("作者", "书", 1, m)
	if err != nil {
		t.Fatal(err)
	}
	stageAll(t, s, sess.UploadID, m, src)
	if _, err := s.commitUpload(sess.UploadID); err != nil {
		t.Fatalf("缺可选文件也应能 commit: %v", err)
	}
	if _, err := os.Stat(filepath.Join(ch1, "old-optional.png")); !os.IsNotExist(err) {
		t.Fatal("旧可选文件应随目录替换消失")
	}
}

func TestCommitReplaceFailureRestoresOriginal(t *testing.T) {
	prepare := func(t *testing.T) (*Server, string, string) {
		t.Helper()
		s, _, bookDir := testServer(t)
		ch1 := filepath.Join(bookDir, "chapters", "01")
		writeTestFile(t, filepath.Join(ch1, "audio.mp3"), []byte("OLD-AUDIO"))
		writeTestFile(t, filepath.Join(ch1, "script.txt"), []byte("old script"))
		store.Save(s.statePath("作者", "书", 1), chapterState{Num: 1, State: publish.StateReady, Hash: "oldhash"})
		m, src := manifestDirFixture(t)
		sess, err := s.beginUpload("作者", "书", 1, m)
		if err != nil {
			t.Fatal(err)
		}
		stageAll(t, s, sess.UploadID, m, src)
		return s, ch1, sess.UploadID
	}
	checkRestored := func(t *testing.T, s *Server, ch1, uploadID string) {
		t.Helper()
		st, _ := s.readStateLocked("作者", "书", 1)
		if st.State != publish.StateReady || st.Hash != "oldhash" {
			t.Fatalf("回退状态 = %+v", st)
		}
		if raw, _ := os.ReadFile(filepath.Join(ch1, "audio.mp3")); string(raw) != "OLD-AUDIO" {
			t.Fatalf("旧音频被破坏: %q", raw)
		}
		if _, err := os.Stat(filepath.Join(ch1, "fig-p1-1.png")); !os.IsNotExist(err) {
			t.Fatalf("新文件不应留下: %v", err)
		}
		if _, err := os.Stat(s.sessionPath(uploadID)); !os.IsNotExist(err) {
			t.Fatal("session 没清理")
		}
		if _, err := os.Stat(s.stagingDir(uploadID)); !os.IsNotExist(err) {
			t.Fatal("staging 没清理")
		}
		if _, err := os.Stat(s.stagingDir(uploadID) + ".old"); !os.IsNotExist(err) {
			t.Fatal("备份没清理")
		}
		if entries, _ := os.ReadDir(filepath.Join(s.cfg.DataDir, "staging")); len(entries) != 0 {
			t.Fatalf("staging 根残留: %v", entries)
		}
	}
	t.Run("rename_target_to_backup", func(t *testing.T) {
		s, ch1, id := prepare(t)
		s.renameFn = func(old, new string) error {
			if new == s.stagingDir(id)+".old" {
				return errors.New("injected rename failure")
			}
			return os.Rename(old, new)
		}
		_, err := s.commitUpload(id)
		mustServerAPIError(t, err, 500, "replace_failed")
		checkRestored(t, s, ch1, id)
	})
	t.Run("rename_staging_to_target", func(t *testing.T) {
		s, ch1, id := prepare(t)
		s.renameFn = func(old, new string) error {
			if old == s.stagingDir(id) && new == ch1 {
				return errors.New("injected rename failure")
			}
			return os.Rename(old, new)
		}
		_, err := s.commitUpload(id)
		mustServerAPIError(t, err, 500, "replace_failed")
		checkRestored(t, s, ch1, id)
	})
	t.Run("save_ready", func(t *testing.T) {
		s, ch1, id := prepare(t)
		readySaves := 0
		s.saveStateFn = func(path string, st chapterState) error {
			if st.State == publish.StateReady {
				readySaves++
				if readySaves == 1 {
					return errors.New("injected save failure")
				}
			}
			return store.Save(path, st)
		}
		_, err := s.commitUpload(id)
		mustServerAPIError(t, err, 500, "replace_failed")
		if readySaves < 2 {
			t.Fatalf("ready 状态保存次数 = %d, want 提交尝试 + 回退", readySaves)
		}
		checkRestored(t, s, ch1, id)
	})
}

func TestRecoverUploadingAfterSwapBeforeReady(t *testing.T) {
	s, _, bookDir := testServer(t)
	ch1 := filepath.Join(bookDir, "chapters", "01")
	// 模拟替换已发生、写 ready 前崩溃：target 是新文件，数据/staging/<id>.old 是旧文件
	writeTestFile(t, filepath.Join(ch1, "audio.mp3"), []byte("NEW-AUDIO"))
	writeTestFile(t, filepath.Join(ch1, "meta.json"), []byte(`{"num":1,"title":"新章","duration_seconds":30}`))
	writeTestFile(t, filepath.Join(s.cfg.DataDir, "staging", "u1.old", "audio.mp3"), []byte("OLD-AUDIO"))
	writeTestFile(t, filepath.Join(s.cfg.DataDir, "staging", "u1.old", "meta.json"), []byte(`{"num":1,"title":"旧章","duration_seconds":12}`))
	writeTestFile(t, filepath.Join(s.cfg.DataDir, "staging", "u1.old", "cues.json"), []byte(`[{"s":0,"e":1,"t":"旧。"}]`))
	writeTestFile(t, filepath.Join(s.cfg.DataDir, "staging", "u1.old", "script.txt"), []byte("old script"))
	store.Save(s.sessionPath("u1"), uploadSession{UploadID: "u1", Author: "作者", Title: "书", Num: 1, Hash: "newhash", Prev: publish.StateReady, PrevHash: "oldhash"})
	store.Save(s.statePath("作者", "书", 1), chapterState{Num: 1, State: publish.StateUploading, Prev: publish.StateReady, PrevHash: "oldhash", UploadID: "u1"})

	s.recoverUploading()

	st, _ := s.readStateLocked("作者", "书", 1)
	if st.State != publish.StateReady || st.Hash != "oldhash" || st.Prev != "" || st.UploadID != "" {
		t.Fatalf("恢复状态 = %+v", st)
	}
	if raw, _ := os.ReadFile(filepath.Join(ch1, "audio.mp3")); string(raw) != "OLD-AUDIO" {
		t.Fatalf("旧版本未恢复: %q", raw)
	}
	if entries, _ := os.ReadDir(filepath.Join(s.cfg.DataDir, "staging")); len(entries) != 0 {
		t.Fatalf("staging 残留: %v", entries)
	}
	if entries, _ := os.ReadDir(filepath.Join(s.cfg.DataDir, "uploads")); len(entries) != 0 {
		t.Fatalf("uploads 残留: %v", entries)
	}
	var b library.BookJSON
	if !store.Load(filepath.Join(bookDir, "book.json"), &b) || b.TotalSeconds != 12 {
		t.Fatalf("恢复后总时长应重算为 12: %+v", b)
	}
}

func TestRecoverUploadingAfterReadyBeforeBackupDelete(t *testing.T) {
	s, _, bookDir := testServer(t)
	ch1 := filepath.Join(bookDir, "chapters", "01")
	// 模拟写 ready 成功、删备份前崩溃：状态 ready、当前是新文件、残留 .old 与 session
	writeTestFile(t, filepath.Join(ch1, "audio.mp3"), []byte("NEW-AUDIO"))
	writeTestFile(t, filepath.Join(ch1, "meta.json"), []byte(`{"num":1,"title":"新章","duration_seconds":25}`))
	writeTestFile(t, filepath.Join(s.cfg.DataDir, "staging", "u1.old", "audio.mp3"), []byte("OLD-AUDIO"))
	store.Save(s.sessionPath("u1"), uploadSession{UploadID: "u1", Author: "作者", Title: "书", Num: 1, Hash: "newhash", Prev: publish.StateReady, PrevHash: "oldhash"})
	store.Save(s.statePath("作者", "书", 1), chapterState{Num: 1, State: publish.StateReady, Hash: "newhash"})

	s.recoverUploading()

	st, _ := s.readStateLocked("作者", "书", 1)
	if st.State != publish.StateReady || st.Hash != "newhash" {
		t.Fatalf("ready 状态不应被改动: %+v", st)
	}
	if raw, _ := os.ReadFile(filepath.Join(ch1, "audio.mp3")); string(raw) != "NEW-AUDIO" {
		t.Fatalf("新版本不应回滚: %q", raw)
	}
	if entries, _ := os.ReadDir(filepath.Join(s.cfg.DataDir, "staging")); len(entries) != 0 {
		t.Fatalf("ready 残留备份应清理: %v", entries)
	}
	if entries, _ := os.ReadDir(filepath.Join(s.cfg.DataDir, "uploads")); len(entries) != 0 {
		t.Fatalf("uploads 残留应清理: %v", entries)
	}
	var b library.BookJSON
	if !store.Load(filepath.Join(bookDir, "book.json"), &b) || b.TotalSeconds != 25 {
		t.Fatalf("ready 残留清理后总时长应重算为 25: %+v", b)
	}
}

func TestRecoverUploadingCanonicalFilenameTombstoneAndQuarantine(t *testing.T) {
	s, _, bookDir := testServer(t)
	// 非规范文件名 1.json：按文件名解析章号 1，稳定状态写回规范 01.json 后隔离
	writeTestFile(t, filepath.Join(s.cfg.DataDir, "state", "作者", "书", "1.json"), []byte(`{"num":99,"state":"uploading","prev":"ready","prev_hash":"oldhash","upload_id":"u1"}`))
	s.recoverUploading()
	st, ok := s.readStateLocked("作者", "书", 1)
	if !ok || st.State != publish.StateReady || st.Hash != "oldhash" {
		t.Fatalf("非规范状态应按文件名解析章号写回规范 01.json: %+v ok=%v", st, ok)
	}
	if _, err := os.Stat(filepath.Join(s.cfg.DataDir, "state", "作者", "书", "1.json")); !os.IsNotExist(err) {
		t.Fatalf("非规范状态文件应隔离: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.cfg.DataDir, "state", "作者", "书", ".invalid", "1.json")); err != nil {
		t.Fatalf("非规范状态文件应移入 .invalid: %v", err)
	}
	// 回退到 absent 且章目录存在：按文件名章号写显式 tombstone，effectiveState 不得回落 legacy ready
	ch2 := filepath.Join(bookDir, "chapters", "02")
	writeTestFile(t, filepath.Join(ch2, "audio.mp3"), []byte("ORPHAN"))
	store.Save(s.statePath("作者", "书", 2), chapterState{Num: 99, State: publish.StateUploading, Prev: publish.StateAbsent, UploadID: "u2"})
	s.recoverUploading()
	st2, ok := s.readStateLocked("作者", "书", 2)
	if !ok || st2.State != publish.StateAbsent || st2.Num != 2 {
		t.Fatalf("应写规范章号的 absent tombstone: %+v ok=%v", st2, ok)
	}
	if got := s.effectiveState("作者", "书", 2); got != publish.StateAbsent {
		t.Fatalf("absent tombstone 不得回落 legacy ready: %q", got)
	}
}
```

- [ ] **Step 2: 运行测试确认失败** — `go test ./internal/server/ -run 'Test(Commit|Stage|RecoverUploading)'` → FAIL（`stageUploadFile`/`commitUpload` 未定义）。
- [ ] **Step 3: 实现 `bookDir`/`chapterDir`/`bookJSONPath` 与流式暂存** `internal/server/commit.go`（前半）— `stageUploadFile` 用 `io.LimitReader(r, s.maxUploadFileBytes+1)` 同时写临时文件与 sha256，任何失败删除 `.part`；成功后 rename 并保存 session 的 `LastActiveAt`。所有内部路径先校验 `validSegment(uploadID)`（非法→422 `invalid_path`），`name` 由 `publish.IsAllowedFile` 兜底；`size_mismatch`/`hash_mismatch`/`file_not_in_manifest`/`invalid_sha256`/`manifest_mismatch` 均返回 422。
- [ ] **Step 4: 实现 commit 全量校验、原子替换、失败恢复与启动恢复扩展** `internal/server/commit.go`（后半）与 `internal/server/uploads.go`/`state.go`/`server.go` — 按 Interfaces 实现 commit；`s.renamePath`/`s.saveStateFn` 支持测试注入、nil 时走 `os.Rename`/`store.Save`；`rollbackSessionLocked` 清理 `.old` 残留、回退 `absent` 写 tombstone；`recoverUploading` 按文件名规范章号处理 .old 恢复、非规范文件名迁移隔离、absent tombstone、ready 残留/staging/uploads 清理，并重算涉及书的总时长；同步补 Task 5 的替换失败与崩溃恢复测试。
- [ ] **Step 5: 跑测试确认通过** — `go test ./internal/server/ -run 'Test(Commit|Stage|RecoverUploading)' -v` → PASS。
- [ ] **Step 6: 提交** — `git add internal/server && git commit -m "feat(server): 暂存上传、commit 全量校验与原子替换"`。

### Task 6: 发布 HTTP API（Bearer 认证 + 五个冻结端点）

**Files:**
- Modify: `internal/server/server.go:63-81`（`Handler` 拆出浏览器 mux；`/api/publish/` 前缀走 `withBearer`，其余走 `withAuth`）
- Create: `internal/server/publish_api.go`
- Create: `internal/server/publish_api_test.go`

**Interfaces:**
- Consumes: Task 4/5 的 `beginUpload`、`stageUploadFile`、`commitUpload`、`abortUpload`（返回 `(state, error)`）、`expireUploadsLocked`、`effectiveStateLocked`、`readStateLocked`、`validSegment`、`bookDir`；Task 2/3 的 `publish.*` 类型与错误。
- Produces（路径与语义见 spec 5.3，冻结）：
  - `func (s *Server) withBearer(next http.Handler) http.Handler`：只接受 `Authorization: Bearer <token>`，缺失/格式不对/`CheckToken` 失败 → 401 `application/json` body `{"error":"unauthorized"}`；不接受 cookie 与 `?token=`。
  - Handler 分发（不用 `ServeMux` 处理 `/api/publish/`，避免其路径清理破坏 `%2F` 检测）：`Handler()` 返回 `withAccessLog(dispatcher)`；若 `strings.HasPrefix(r.URL.EscapedPath(), "/api/publish/")` → `withBearer(publishRouter)`；否则 `withAuth(browserMux)`。`browserMux` 保留本任务时的现有路由（Task 7 再删生成路由）。
  - `func (s *Server) publishRouter(w http.ResponseWriter, r *http.Request)`：取 `r.URL.EscapedPath()`，去掉前缀 `/api/publish/`，按 `/` 切段并对每段做一次 `url.PathUnescape`（解码失败→422 `invalid_path`）；路由：
    - `["books", author, title]` GET → `handlePublishBookStatus`（其他方法 405 `method_not_allowed`）
    - `["books", author, title, "chapters", num, "begin"]` POST → `handlePublishBegin`
    - `["uploads", uploadID, "files", path]` PUT → `handlePublishUploadFile`
    - `["uploads", uploadID, "commit"]` POST → `handlePublishCommit`
    - `["uploads", uploadID, "abort"]` POST → `handlePublishAbort`
    - 其他路径 404 `not_found`。每个 handler 先校验作者/书名/uploadID/path 用 `validSegment`、章号 `strconv.Atoi` 后 >0，任一非法 → 422 `{"error":"invalid_path"}`。
  - `writePublishJSON(w, status, v any)`、`writePublishError(w, err error)`：`*publish.APIError` → 对应 `StatusCode`，body `publish.ErrorResponse{Error: e.Code, Detail: e.Detail}`；其他 error → 500 `{"error":"internal"}`。
- `handlePublishBookStatus(author,title)`：锁内 `expireUploadsLocked(now)`；书不存在（`bookDir(author,title)` 目录不存在且 `data/state/<author>/<title>/` 下没有 `uploading`/`ready`/`off_shelf` 状态文件；仅 `absent` tombstone 不算）→ 404 `not_found`；否则返回 `publish.BookStatus`：`Chapters` 取「`chapters/` 目录中存在的章」∪「规范状态文件章号」，按 `Num` 升序，跳过 `effectiveStateLocked == publish.StateAbsent`（含 `absent` tombstone）；`Hash` 取状态记录 `Hash`，若为空且状态为 `ready` 则尝试 `publish.BuildManifest(chapterDir)` 的 `Hash`（失败用 `""`）；`Author`/`Title` 优先用 `book.json` 里的非空值，否则用 URL 段。
- `handlePublishBegin`：JSON body 用 `http.MaxBytesReader(w, r.Body, 1<<20)` + `json.NewDecoder` 解码为 `publish.ChapterManifest`（失败 422 `bad_request`）；调用 `s.beginUpload`；成功 200 `publish.BeginResponse{UploadID: sess.UploadID, State: publish.StateUploading}`。
- `handlePublishUploadFile`：取 query `sha256`，调用 `s.stageUploadFile(uploadID, path, sha, r.Body)`；成功 200 JSON `{"path": path, "sha256": sha, "size": n}`。
- `handlePublishCommit`：调用 `s.commitUpload(uploadID)`；成功 200 `publish.CommitResponse`。
- `handlePublishAbort`：调用 `s.abortUpload(uploadID)`；成功 200 JSON `{"state": state}`（`state` 为回退后的 `ready`/`off_shelf`/`absent`，契约 §4.5，**不是 204**）。
- 状态码汇总（与契约 §3/§4/§5 对齐）：401 认证失败；404 书不存在/uploadId 不存在或已失效（含超时回退后）/未知路由；405 方法不对；409 仅用于 Task 7 播放接口的 `chapter_uploading`/`chapter_off_shelf`（不再有 `upload_expired`）；413 `file_too_large`/`chapter_too_large`；422 非法书标识/章号/路径/白名单外文件名/哈希格式/清单/大小/哈希不符与 JSON 坏：`invalid_path`/`invalid_sha256`/`missing_required_files`/`invalid_manifest`/`hash_mismatch`/`size_mismatch`/`missing_file`/`manifest_mismatch`/`file_not_in_manifest`/`bad_request`；429 `too_many_uploads`。

- [ ] **Step 1: 写 httptest API 测试** `internal/server/publish_api_test.go`

```go
func publishRequest(t *testing.T, s *Server, method, path string, body io.Reader, bearer string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, body)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	s.Handler().ServeHTTP(rec, req)
	return rec
}

func decodeAPIError(t *testing.T, rec *httptest.ResponseRecorder, status int, code string) publish.ErrorResponse {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d, body=%s", rec.Code, status, rec.Body.String())
	}
	var er publish.ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &er); err != nil {
		t.Fatalf("error body: %v (%s)", err, rec.Body.String())
	}
	if er.Error != code {
		t.Fatalf("error = %q, want %q", er.Error, code)
	}
	return er
}

func TestPublishAuthBearerOnly(t *testing.T) {
	s, auth, _ := testServer(t)
	path := "/api/publish/books/" + url.PathEscape("作者") + "/" + url.PathEscape("书")
	decodeAPIError(t, publishRequest(t, s, http.MethodGet, path, nil, ""), 401, "unauthorized")
	decodeAPIError(t, publishRequest(t, s, http.MethodGet, path, nil, "wrong"), 401, "unauthorized")

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.AddCookie(&http.Cookie{Name: cookieName, Value: auth.Issue(time.Now())})
	s.Handler().ServeHTTP(rec, req)
	decodeAPIError(t, rec, 401, "unauthorized")

	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path+"?token="+auth.Token, nil))
	decodeAPIError(t, rec, 401, "unauthorized")

	if rec := publishRequest(t, s, http.MethodGet, path, nil, auth.Token); rec.Code != 200 {
		t.Fatalf("Bearer 正确应 200，得到 %d %s", rec.Code, rec.Body.String())
	}
}

func TestPublishFlowAndErrorStatuses(t *testing.T) {
	s, auth, bookDir := testServer(t)
	ch1 := filepath.Join(bookDir, "chapters", "01")
	writeTestFile(t, filepath.Join(ch1, "audio.mp3"), []byte("OLD-AUDIO"))
	writeTestFile(t, filepath.Join(ch1, "script.txt"), []byte("old script"))
	m, src := manifestDirFixture(t)
	base := "/api/publish/books/" + url.PathEscape("作者") + "/" + url.PathEscape("书")

	// 旧数据无状态文件：ready，且返回实际内容哈希
	rec := publishRequest(t, s, http.MethodGet, base, nil, auth.Token)
	if rec.Code != 200 {
		t.Fatalf("status: %d %s", rec.Code, rec.Body.String())
	}
	var st publish.BookStatus
	json.Unmarshal(rec.Body.Bytes(), &st)
	if len(st.Chapters) != 1 || st.Chapters[0].State != publish.StateReady || st.Chapters[0].Hash == "" {
		t.Fatalf("legacy status = %+v", st)
	}
	decodeAPIError(t, publishRequest(t, s, http.MethodGet, "/api/publish/books/nope/nope", nil, auth.Token), 404, "not_found")

	// begin 缺必需文件 → 422 missing_required_files 且不改状态
	bad := m
	bad.Files = m.Files[1:] // 去掉 audio.mp3（BuildManifest 排序后首个）
	body, _ := json.Marshal(bad)
	rec = publishRequest(t, s, http.MethodPost, base+"/chapters/1/begin", bytes.NewReader(body), auth.Token)
	er := decodeAPIError(t, rec, 422, publish.CodeMissingRequiredFiles)
	if len(er.Detail) != 1 || er.Detail[0] != "audio.mp3" {
		t.Fatalf("detail = %v", er.Detail)
	}

	// begin → uploading；PUT 文件；commit → ready
	body, _ = json.Marshal(m)
	rec = publishRequest(t, s, http.MethodPost, base+"/chapters/1/begin", bytes.NewReader(body), auth.Token)
	if rec.Code != 200 {
		t.Fatalf("begin: %d %s", rec.Code, rec.Body.String())
	}
	var beg publish.BeginResponse
	json.Unmarshal(rec.Body.Bytes(), &beg)
	if beg.UploadID == "" || beg.State != publish.StateUploading {
		t.Fatalf("begin resp = %+v", beg)
	}
	rec = publishRequest(t, s, http.MethodGet, base, nil, auth.Token)
	json.Unmarshal(rec.Body.Bytes(), &st)
	foundUploading := false
	for _, c := range st.Chapters {
		if c.Num == 1 && c.State == publish.StateUploading {
			foundUploading = true
		}
	}
	if !foundUploading {
		t.Fatalf("uploading 应出现在 book status: %+v", st)
	}
	// 路径穿越与白名单外文件名
	decodeAPIError(t, publishRequest(t, s, http.MethodPut, "/api/publish/uploads/"+beg.UploadID+"/files/..%2Fmeta.json?sha256="+strings.Repeat("0", 64), strings.NewReader("x"), auth.Token), 422, "invalid_path")
	decodeAPIError(t, publishRequest(t, s, http.MethodPut, "/api/publish/uploads/"+beg.UploadID+"/files/done.json?sha256="+strings.Repeat("0", 64), strings.NewReader("x"), auth.Token), 422, "invalid_path")
	// 错误字节 → 422 hash_mismatch（stage 不留文件）
	for _, e := range m.Files {
		if e.Path != "audio.mp3" {
			continue
		}
		decodeAPIError(t, publishRequest(t, s, http.MethodPut, "/api/publish/uploads/"+beg.UploadID+"/files/audio.mp3?sha256="+e.SHA256, strings.NewReader("WRONG-AUD"), auth.Token), 422, "hash_mismatch")
	}
	for _, e := range m.Files {
		f, err := os.Open(filepath.Join(src, e.Path))
		if err != nil {
			t.Fatal(err)
		}
		rec = publishRequest(t, s, http.MethodPut, "/api/publish/uploads/"+beg.UploadID+"/files/"+url.PathEscape(e.Path)+"?sha256="+e.SHA256, f, auth.Token)
		f.Close()
		if rec.Code != 200 {
			t.Fatalf("put %s: %d %s", e.Path, rec.Code, rec.Body.String())
		}
	}
	rec = publishRequest(t, s, http.MethodPost, "/api/publish/uploads/"+beg.UploadID+"/commit", nil, auth.Token)
	if rec.Code != 200 {
		t.Fatalf("commit: %d %s", rec.Code, rec.Body.String())
	}
	var com publish.CommitResponse
	json.Unmarshal(rec.Body.Bytes(), &com)
	if com.State != publish.StateReady || com.Hash != m.Hash {
		t.Fatalf("commit resp = %+v", com)
	}
	rec = publishRequest(t, s, http.MethodGet, base, nil, auth.Token)
	json.Unmarshal(rec.Body.Bytes(), &st)
	if st.Chapters[0].State != publish.StateReady || st.Chapters[0].Hash != m.Hash {
		t.Fatalf("commit 后 status = %+v", st)
	}

	// abort → 200 {"state":"ready"}，回到 ready；旧文件仍在
	body, _ = json.Marshal(m)
	rec = publishRequest(t, s, http.MethodPost, base+"/chapters/1/begin", bytes.NewReader(body), auth.Token)
	json.Unmarshal(rec.Body.Bytes(), &beg)
	rec = publishRequest(t, s, http.MethodPost, "/api/publish/uploads/"+beg.UploadID+"/abort", nil, auth.Token)
	if rec.Code != 200 {
		t.Fatalf("abort = %d %s", rec.Code, rec.Body.String())
	}
	var abortResp struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &abortResp); err != nil || abortResp.State != publish.StateReady {
		t.Fatalf("abort resp = %+v err=%v body=%s", abortResp, err, rec.Body.String())
	}
	rec = publishRequest(t, s, http.MethodGet, base, nil, auth.Token)
	json.Unmarshal(rec.Body.Bytes(), &st)
	if st.Chapters[0].State != publish.StateReady || st.Chapters[0].Hash != m.Hash {
		t.Fatalf("abort 后 status = %+v", st)
	}

	// 新章（absent）abort 返回 {"state":"absent"}
	rec = publishRequest(t, s, http.MethodPost, base+"/chapters/2/begin", bytes.NewReader(body), auth.Token)
	json.Unmarshal(rec.Body.Bytes(), &beg)
	rec = publishRequest(t, s, http.MethodPost, "/api/publish/uploads/"+beg.UploadID+"/abort", nil, auth.Token)
	if rec.Code != 200 {
		t.Fatalf("absent abort = %d %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &abortResp); err != nil || abortResp.State != publish.StateAbsent {
		t.Fatalf("absent abort resp = %+v err=%v body=%s", abortResp, err, rec.Body.String())
	}

	// 重开：旧 uploadId 的 commit/abort 404，不影响新会话
	rec = publishRequest(t, s, http.MethodPost, base+"/chapters/1/begin", bytes.NewReader(body), auth.Token)
	json.Unmarshal(rec.Body.Bytes(), &beg)
	u1 := beg.UploadID
	rec = publishRequest(t, s, http.MethodPost, base+"/chapters/1/begin", bytes.NewReader(body), auth.Token)
	json.Unmarshal(rec.Body.Bytes(), &beg)
	u2 := beg.UploadID
	if u1 == u2 {
		t.Fatal("重开应生成新 uploadId")
	}
	decodeAPIError(t, publishRequest(t, s, http.MethodPost, "/api/publish/uploads/"+u1+"/commit", nil, auth.Token), 404, "upload_not_found")
	decodeAPIError(t, publishRequest(t, s, http.MethodPost, "/api/publish/uploads/"+u1+"/abort", nil, auth.Token), 404, "upload_not_found")
	rec = publishRequest(t, s, http.MethodPost, "/api/publish/uploads/"+u2+"/abort", nil, auth.Token)
	if rec.Code != 200 {
		t.Fatalf("abort u2 = %d %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &abortResp); err != nil || abortResp.State != publish.StateReady {
		t.Fatalf("abort u2 resp = %+v err=%v", abortResp, err)
	}

	// 超时：commit 返回 404 upload_not_found（失效 uploadId 按不存在处理）并回退 ready
	cur := time.Now()
	s.now = func() time.Time { return cur }
	rec = publishRequest(t, s, http.MethodPost, base+"/chapters/1/begin", bytes.NewReader(body), auth.Token)
	json.Unmarshal(rec.Body.Bytes(), &beg)
	cur = cur.Add(10*time.Minute + time.Second)
	decodeAPIError(t, publishRequest(t, s, http.MethodPost, "/api/publish/uploads/"+beg.UploadID+"/commit", nil, auth.Token), 404, "upload_not_found")
	rec = publishRequest(t, s, http.MethodGet, base, nil, auth.Token)
	json.Unmarshal(rec.Body.Bytes(), &st)
	if st.Chapters[0].State != publish.StateReady {
		t.Fatalf("超时后应回退 ready: %+v", st)
	}

	// 非法书路径/章号
	badPath := "/api/publish/books/..%2Fetc/x/chapters/1/begin"
	decodeAPIError(t, publishRequest(t, s, http.MethodPost, badPath, bytes.NewReader(body), auth.Token), 422, "invalid_path")
	decodeAPIError(t, publishRequest(t, s, http.MethodPost, base+"/chapters/0/begin", bytes.NewReader(body), auth.Token), 422, "invalid_path")
	decodeAPIError(t, publishRequest(t, s, http.MethodGet, "/api/publish/unknown", nil, auth.Token), 404, "not_found")
}
```

- [ ] **Step 2: 运行测试确认失败** — `go test ./internal/server/ -run 'TestPublish'` → FAIL（`publishRouter`/`withBearer` 未定义，或旧 Handler 对 publish 路径返回 401/404）。
- [ ] **Step 3: 实现 Bearer 中间件与 Handler 分发** `internal/server/server.go` — `withBearer` 只读 Authorization 头，失败写 `publish.ErrorResponse` 401；`Handler` 用 `EscapedPath` 前缀分派，publish 分支绕过 `withAuth` 与 `ServeMux`。保持原有浏览器路由与认证行为不变。
- [ ] **Step 4: 实现发布路由与五个 handler** `internal/server/publish_api.go` — 按 Interfaces 实现路由解析（`EscapedPath` 切段 + 逐段 `PathUnescape`）、`publishBookStatus`、`handlePublishBegin/UploadFile/Commit/Abort`、错误写出；book status 的 hash 回退 `publish.BuildManifest` 只读取文件，不改磁盘。
- [ ] **Step 5: 跑测试确认通过** — `go test ./internal/server/ -run 'TestPublish' -v` → PASS；`go test ./internal/server/` 现有测试不回归。
- [ ] **Step 6: 提交** — `git add internal/server && git commit -m "feat(server): 发布 API 与 Bearer 认证"`。

### Task 7: `serve` 瘦身与播放接口的章状态拒绝

**Files:**
- Modify: `internal/server/server.go`（删 `ext`/`deps`/`jobs` 字段与 `runBuild`；`New` 改 3 参数；删生成路由）
- Modify: `internal/server/api.go:15-149`（`chapterBrief` 加 `state`；`handleLibrary` 过滤/列出 uploading；`handleChapter`/`handleAudio`/`handleFigure` 加 409 拒绝）
- Delete: `internal/server/engines.go`、`internal/server/upload.go`、`internal/server/regen.go`、`internal/server/delete.go`
- Modify: `cmd/tingshu/serve.go:27-48`（去掉 `newDeps`）、`cmd/tingshu/util.go:33-34`（注释去掉 serve）
- Modify: `internal/server/server_test.go`（`testServer` 改新签名）、`internal/server/state_test.go`（`New` 改 3 参数）
- Create: `internal/server/playback_test.go`

**Interfaces:**
- Consumes: Task 4 的 `effectiveState`、`expireUploads`、`validSegment`、`splitBookID`、`bookDir`；Task 2 的 `publish.State*`、`publish.CodeChapterUploading`、`publish.CodeChapterOffShelf`。
- Produces：
  - `func New(cfg *config.Config, auth *Authenticator, web fs.FS) *Server`（不再接收 `pipeline.Deps`；不再创建 `pdf.NewRunner`、`jobs.NewJobs`；仍打开 `data/access.log` 并在返回前 `recoverUploading()`）。
  - 路由只保留：`/`（index 与静态资源）、`/api/library`、`/api/chapter`、`/api/audio`、`/api/fig`、`/api/publish/...`（Task 6 分支）；删除 `/api/engines`、`/api/build`、`/api/buildall`、`/api/regen`、`/api/jobs`、`/api/job`、`/api/books`、`/api/book`。`cmd/tingshu/serve.go` 不再调用 `newDeps`，`serve` 只需 `config.Load` + `NewAuthenticator` + `server.New(cfg, auth, web.FS)`。
  - `chapterBrief` 增加 `State string \`json:"state"\``（`ready|uploading|off_shelf` 中的可见状态；`absent`/`off_shelf` 被过滤）。
  - `handleLibrary`：先 `s.expireUploads()`；对 `library.Scan` 结果里每章取 `effectiveState`：跳过 `absent` 与 `off_shelf`；`state == uploading` 的章保留在列表，`State="uploading"`、`Ready=false`（即使旧音频仍在）；`ready` 的章 `Ready = util.FileExists(ch.Audio)`；再补入「状态文件为 uploading 但 `chapters/NN` 目录尚不存在」的章（标题取 `stagingDir(state.UploadID)/meta.json` 的 `title`，读不到用 `fmt.Sprintf("第 %d 章", num)`；所属书/作者在 library 扫描结果中不存在时也补一个 book/author 条目，`ID = author+"/"+title`）。结果按作者名、书名、章号排序。
  - `func (s *Server) chapterForPlay(w http.ResponseWriter, r *http.Request) (dir string, ok bool)`：解析 query `book` 用 `splitBookID`（非法→422 `invalid_path`）；`n` 解析为 >0 整数（非法→422 `invalid_path`，契约 §2 非法书标识/章号）；先取 `state := s.effectiveState(author, title, n)`：`uploading` → `writeErr(w, http.StatusConflict, publish.CodeChapterUploading)` 并返回 false；`off_shelf` → `writeErr(w, http.StatusConflict, publish.CodeChapterOffShelf)` 并返回 false；再 `s.resolveBook(book)` 与 `chapters/NN` 目录 `os.Stat`，失败 404 `"没有这一章"`。`handleChapter`、`handleAudio`、`handleFigure` 全部先走它（对新建 uploading 章即使目录不存在也返回 409；`/api/audio` 在 ready 但无 `audio.mp3` 时仍保持 202 `"这一章还没生成"`）。
- `cmd/tingshu/serve.go` 保留首次 token 打印与监听 `cfg.Addr` 逻辑不变。

- [ ] **Step 1: 更新现有测试辅助** `internal/server/server_test.go`、`internal/server/state_test.go`
  - `testServer` 中 `New(cfg, auth, webFS)` 去掉 `pipeline.Deps{}` 与 `pipeline` import；`state_test.go` 的 `New(cfg, auth, fstest.MapFS{...}, pipeline.Deps{})` 改 `New(cfg, auth, fstest.MapFS{...})` 并去掉 `pipeline` import。现有 `TestChapterAndAudioEndpoints` 等断言保持（旧数据无状态文件即 ready）。

- [ ] **Step 2: 写新失败测试** `internal/server/playback_test.go`

```go
func withAuthCookie(s *Server, auth *Authenticator, req *http.Request) *http.Request {
	req.AddCookie(&http.Cookie{Name: cookieName, Value: auth.Issue(time.Now())})
	return req
}

func TestRemovedGenerationEndpoints(t *testing.T) {
	s, auth, _ := testServer(t)
	cases := []struct{ method, path string }{
		{http.MethodGet, "/api/engines"}, {http.MethodPost, "/api/build"},
		{http.MethodPost, "/api/buildall"}, {http.MethodPost, "/api/regen"},
		{http.MethodGet, "/api/jobs"}, {http.MethodGet, "/api/job?id=x"},
		{http.MethodPost, "/api/books"}, {http.MethodDelete, "/api/book?book=x"},
	}
	for _, c := range cases {
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, withAuthCookie(s, auth, httptest.NewRequest(c.method, c.path, nil)))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s %s status = %d, want 404", c.method, c.path, rec.Code)
		}
	}
}

func TestLibraryFiltersAndMarksStates(t *testing.T) {
	s, auth, bookDir := testServer(t)
	ch1 := filepath.Join(bookDir, "chapters", "01")
	writeTestFile(t, filepath.Join(ch1, "audio.mp3"), []byte("AUDIO"))
	// 02 off_shelf（目录仍在）
	ch2 := filepath.Join(bookDir, "chapters", "02")
	writeTestFile(t, filepath.Join(ch2, "meta.json"), []byte(`{"num":2,"title":"下架章","duration_seconds":5}`))
	writeTestFile(t, filepath.Join(ch2, "audio.mp3"), []byte("OLD"))
	store.Save(s.statePath("作者", "书", 2), chapterState{Num: 2, State: publish.StateOffShelf, Hash: "h2"})
	// 03 uploading（有旧目录）
	ch3 := filepath.Join(bookDir, "chapters", "03")
	writeTestFile(t, filepath.Join(ch3, "meta.json"), []byte(`{"num":3,"title":"重传章","duration_seconds":7}`))
	store.Save(s.statePath("作者", "书", 3), chapterState{Num: 3, State: publish.StateUploading, Prev: publish.StateReady, UploadID: "u3"})
	// 04 uploading（无目录，仅状态 + 暂存 meta）
	writeTestFile(t, filepath.Join(s.stagingDir("u4"), "meta.json"), []byte(`{"num":4,"title":"新上架章","duration_seconds":9}`))
	store.Save(s.statePath("作者", "书", 4), chapterState{Num: 4, State: publish.StateUploading, Prev: publish.StateAbsent, UploadID: "u4"})
	// 新书仅 uploading 状态
	writeTestFile(t, filepath.Join(s.stagingDir("u5"), "meta.json"), []byte(`{"num":1,"title":"新书首章","duration_seconds":8}`))
	store.Save(s.statePath("新作者", "新书", 1), chapterState{Num: 1, State: publish.StateUploading, Prev: publish.StateAbsent, UploadID: "u5"})

	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, withAuthCookie(s, auth, httptest.NewRequest(http.MethodGet, "/api/library", nil)))
	if rec.Code != 200 {
		t.Fatalf("library: %d %s", rec.Code, rec.Body.String())
	}
	var reply libraryReply
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	got := map[string]chapterBrief{}
	for _, a := range reply.Authors {
		for _, b := range a.Books {
			for _, c := range b.Chapters {
				got[b.ID+"/"+strconv.Itoa(c.Num)] = c
			}
		}
	}
	if c, ok := got["作者/书/1"]; !ok || c.State != publish.StateReady || !c.Ready {
		t.Fatalf("章 1 应 ready 可播: %+v", c)
	}
	if c, ok := got["作者/书/3"]; !ok || c.State != publish.StateUploading || c.Ready {
		t.Fatalf("章 3 应 uploading 且 disabled: %+v ok=%v", c, ok)
	}
	if c, ok := got["作者/书/4"]; !ok || c.State != publish.StateUploading || c.Ready || c.Title != "新上架章" {
		t.Fatalf("章 4 应 uploading + 标题来自暂存 meta: %+v ok=%v", c, ok)
	}
	if c, ok := got["作者/书/2"]; ok {
		t.Fatalf("off_shelf 章不应列出: %+v", c)
	}
	if c, ok := got["新作者/新书/1"]; !ok || c.State != publish.StateUploading || c.Title != "新书首章" {
		t.Fatalf("仅 uploading 的新书也应列出: %+v ok=%v", c, ok)
	}
}

func TestPlaybackRejectsUploadingAndOffShelf(t *testing.T) {
	s, auth, bookDir := testServer(t)
	ch1 := filepath.Join(bookDir, "chapters", "01")
	writeTestFile(t, filepath.Join(ch1, "audio.mp3"), []byte("AUDIO-BYTES"))
	writeTestFile(t, filepath.Join(ch1, "fig-p1-1.png"), []byte("PNG"))
	q := "/api/chapter?book=" + url.QueryEscape("作者/书") + "&n=1"

	store.Save(s.statePath("作者", "书", 1), chapterState{Num: 1, State: publish.StateUploading, Prev: publish.StateReady, UploadID: "u1"})
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, withAuthCookie(s, auth, httptest.NewRequest(http.MethodGet, q, nil)))
	decodeErrBody := func(rec *httptest.ResponseRecorder, status int, code string) {
		t.Helper()
		if rec.Code != status {
			t.Fatalf("status = %d, want %d (%s)", rec.Code, status, rec.Body.String())
		}
		var m map[string]string
		_ = json.Unmarshal(rec.Body.Bytes(), &m)
		if m["error"] != code {
			t.Fatalf("error = %q, want %q", m["error"], code)
		}
	}
	for _, bad := range []string{
		"/api/chapter?book=" + url.QueryEscape("../etc/x") + "&n=1",
		"/api/chapter?book=" + url.QueryEscape("作者/书") + "&n=0",
	} {
		badRec := httptest.NewRecorder()
		s.Handler().ServeHTTP(badRec, withAuthCookie(s, auth, httptest.NewRequest(http.MethodGet, bad, nil)))
		decodeErrBody(badRec, 422, "invalid_path")
	}
	decodeErrBody(rec, 409, publish.CodeChapterUploading)
	for _, p := range []string{"/api/audio?book=" + url.QueryEscape("作者/书") + "&n=1", "/api/fig?book=" + url.QueryEscape("作者/书") + "&n=1&f=fig-p1-1.png"} {
		rec = httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, withAuthCookie(s, auth, httptest.NewRequest(http.MethodGet, p, nil)))
		decodeErrBody(rec, 409, publish.CodeChapterUploading)
	}

	store.Save(s.statePath("作者", "书", 1), chapterState{Num: 1, State: publish.StateOffShelf, Hash: "h1"})
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, withAuthCookie(s, auth, httptest.NewRequest(http.MethodGet, q, nil)))
	decodeErrBody(rec, 409, publish.CodeChapterOffShelf)
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, withAuthCookie(s, auth, httptest.NewRequest(http.MethodGet, "/api/audio?book="+url.QueryEscape("作者/书")+"&n=1", nil)))
	decodeErrBody(rec, 409, publish.CodeChapterOffShelf)

	// 不存在的目录但状态 uploading：仍应 409 而非 404
	store.Save(s.statePath("作者", "新书", 1), chapterState{Num: 1, State: publish.StateUploading, Prev: publish.StateAbsent, UploadID: "un"})
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, withAuthCookie(s, auth, httptest.NewRequest(http.MethodGet, "/api/chapter?book="+url.QueryEscape("作者/新书")+"&n=1", nil)))
	decodeErrBody(rec, 409, publish.CodeChapterUploading)

	// 恢复 ready 后可播
	store.Save(s.statePath("作者", "书", 1), chapterState{Num: 1, State: publish.StateReady, Hash: "h1"})
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, withAuthCookie(s, auth, httptest.NewRequest(http.MethodGet, q, nil)))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "第一句") {
		t.Fatalf("恢复 ready 后 chapter = %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	req := withAuthCookie(s, auth, httptest.NewRequest(http.MethodGet, "/api/audio?book="+url.QueryEscape("作者/书")+"&n=1", nil))
	req.Header.Set("Range", "bytes=0-3")
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("恢复 ready 后 audio Range = %d", rec.Code)
	}
}

func TestPlaybackLazyExpiresUploading(t *testing.T) {
	s, auth, _ := testServer(t)
	m := manifestFixture(t)
	cur := time.Now()
	s.now = func() time.Time { return cur }
	sess, err := s.beginUpload("作者", "书", 1, m)
	if err != nil {
		t.Fatal(err)
	}
	cur = cur.Add(10*time.Minute + time.Second)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, withAuthCookie(s, auth, httptest.NewRequest(http.MethodGet, "/api/library", nil)))
	if rec.Code != 200 {
		t.Fatalf("library = %d", rec.Code)
	}
	var reply libraryReply
	json.Unmarshal(rec.Body.Bytes(), &reply)
	state := ""
	for _, a := range reply.Authors {
		for _, b := range a.Books {
			for _, c := range b.Chapters {
				if b.ID == "作者/书" && c.Num == 1 {
					state = c.State
				}
			}
		}
	}
	if state != publish.StateReady {
		t.Fatalf("GET /api/library 应惰性过期并回退 ready，state=%q (upload=%s)", state, sess.UploadID)
	}
}

func TestServeMinimalConfigBoots(t *testing.T) {
	dataDir := t.TempDir()
	cfg := &config.Config{DataDir: dataDir} // 无 llm/tts/asr/poppler/ffmpeg
	auth, err := NewAuthenticator("tok", dataDir, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	s := New(cfg, auth, fstest.MapFS{"index.html": &fstest.MapFile{Data: []byte("<html>ok</html>")}})
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, withAuthCookie(s, auth, httptest.NewRequest(http.MethodGet, "/api/library", nil)))
	if rec.Code != 200 {
		t.Fatalf("minimal serve /api/library = %d %s", rec.Code, rec.Body.String())
	}
}
```

- [ ] **Step 3: 运行测试确认失败** — `go test ./internal/server/ -run 'Test(RemovedGenerationEndpoints|LibraryFiltersAndMarksStates|PlaybackRejectsUploadingAndOffShelf|PlaybackLazyExpiresUploading|ServeMinimalConfigBoots)'` → FAIL（仍调用旧 `New` 签名/旧路由还在/无状态字段）。
- [ ] **Step 4: 删除旧生成实现并精简 Server** `internal/server/server.go`
  - 删除 `internal/server/engines.go`、`upload.go`、`regen.go`、`delete.go`；`server.go` 删除 `runBuild`、`ext`/`deps`/`jobs` 字段与 `pdf`/`pipeline`/`jobs` import；`New(cfg, auth, web)` 只初始化状态相关字段、打开 access log、调用 `recoverUploading()`；`browserMux` 移除 8 条生成路由（保留 `/`、`/api/library`、`/api/chapter`、`/api/audio`、`/api/fig`）。
  - 删除 `cmd/tingshu/serve.go` 中 `newDeps` 调用与相关 error 分支；`server.New(cfg, auth, web.FS)`。更新 `cmd/tingshu/util.go` 的 `newDeps` 注释（不再提 serve）。
- [ ] **Step 5: 实现书库状态返回与播放拒绝** `internal/server/api.go`
  - 按 Interfaces 改 `chapterBrief`、`handleLibrary`（含 uploading 状态补全与暂存 meta 标题）、`chapterForPlay` 并让 `handleChapter`/`handleAudio`/`handleFigure` 使用它。`writeErr` 输出现有 `{"error": msg}` 结构；`chapter_uploading`/`chapter_off_shelf` 直接作为 msg。
- [ ] **Step 6: 跑测试确认通过** — `go test ./internal/server/ -v` → 新旧测试全 PASS；`go test ./cmd/tingshu/` → PASS（编译通过，确认 serve 不依赖生成配置）。
- [ ] **Step 7: 提交** — `git add internal/server cmd/tingshu && git commit -m "refactor(serve): 移除生成端点与依赖，播放接口按章状态拒绝"`。

### Task 8: 服务端书库维护 API（`/api/library/admin/...`）

**Files:**
- Modify: `internal/server/server.go`（Handler 分发增加 `/api/library/admin/` 前缀，走 `withBrowserOrBearer`）
- Create: `internal/server/admin_api.go`
- Create: `internal/server/admin_api_test.go`

**Interfaces:**
- Consumes: Task 4 的 `expireUploadsLocked`、`effectiveStateLocked`、`saveStateLocked`、`clearStateLocked`、`sessionPath`、`stagingDir`、`recomputeBookTotalLocked`、`validSegment`；Task 5 的 `bookDir`、`chapterDir`、`bookJSONPath`；Task 2 的 `publish.State*`/`publish.CodeChapterUploading`。
- Produces：
  - `func (s *Server) withBrowserOrBearer(next http.Handler) http.Handler`：若请求带 `Authorization` 头，只接受合法 `Bearer <token>`（失败 401 `{"error":"unauthorized"}`，不回退 cookie）；否则 cookie 有效放行；否则 query `token` 有效放行（不重定向、可顺手下发 cookie）；都没有 401。`?token=` 交换 cookie 的浏览器重定向仍只由 `withAuth` 处理 `/` 页面。
  - Gateway 路由（`adminRouter`，同样基于 `r.URL.EscapedPath()` 切段 + 逐段 `PathUnescape`（解码失败→422 `invalid_path`）；**先**校验每段 `validSegment`、章号 >0（非法 422 `{"error":"invalid_path"}`），**再**匹配路由与方法（方法不对 405 `method_not_allowed`，未知路径 404 `not_found`）；错误响应统一 `writeErr(w, status, code)` 即 `{"error":"<code>"}`，与冻结的 `chapter_uploading` 等兼容）：
    - `GET /api/library/admin/books` → 200 `adminBooksReply`。
    - `DELETE /api/library/admin/books/{author}/{title}` → **204 No Content**（无响应体）。
    - `DELETE /api/library/admin/books/{author}/{title}/chapters/{num}` → **204 No Content**（无响应体）。
    - `POST /api/library/admin/books/{author}/{title}/chapters/{num}/off-shelf` → 200 `{"state":"off_shelf"}`。
    - `POST /api/library/admin/books/{author}/{title}/chapters/{num}/restore` → 200 `{"state":"ready"}`。
    - 其他 404 `not_found`。
  - 响应类型（本计划选定）：
    ```go
    type adminChapter struct {
        Num     int     `json:"num"`
        Title   string  `json:"title"`
        State   string  `json:"state"`
        Seconds float64 `json:"seconds"`
        Hash    string  `json:"hash"`
    }
    type adminBook struct {
        ID           string         `json:"id"`
        Author       string         `json:"author"`
        Title        string         `json:"title"`
        TotalSeconds float64        `json:"total_seconds"`
        Chapters     []adminChapter `json:"chapters"`
    }
    type adminBooksReply struct{ Books []adminBook `json:"books"` }
    ```
- 行为：
  - **列表**：锁内先 `expireUploadsLocked(now)`；书集合 = `library.Scan` 的书 ∪ `data/state/<author>/<title>/` 下有非 `absent` 状态记录（`uploading`/`ready`/`off_shelf`）的书（新书仅有 uploading 状态也要列出；仅 `absent` tombstone 不算）；每本书的章节 = 章节目录 ∪ 规范状态文件章号，跳过 `absent`（含 tombstone），按 `Num` 升序；`Title`/`Seconds` 优先从章节目录（或 uploading 时暂存的 `meta.json`）读 `library.ChapterMeta`，读不到标题用 `"第 N 章"`；`State` 为 `effectiveStateLocked`；`Hash` 取状态记录 `Hash`（legacy ready 时尝试 `publish.BuildManifest` 失败用空）；书的 `Author/Title/TotalSeconds` 优先读 `book.json`，不存在时用目录段与 0。按 `ID` 升序返回。
  - **下架** `off-shelf`：锁内 `expireUploadsLocked`；`effectiveStateLocked == uploading` → 409 `chapter_uploading`；`absent`（无目录且无状态）→ 404 `not_found`；`ready` → 写状态 `chapterState{Num, State: publish.StateOffShelf, Hash: 原 hash（无则 BuildManifest 回退或 ""）, UpdatedAt: now}`，保留全部章节目录文件，`recomputeBookTotalLocked`，返回 200 `{"state": "off_shelf"}`。非 `ready` 且非 `uploading`（已是 `off_shelf`）→ 409（错误码实现定义，如 `invalid_state`；契约 §9.2，不做 200 幂等）。
  - **恢复** `restore`：`uploading` → 409 `chapter_uploading`；`absent` → 404；`off_shelf` → 写状态 `State: publish.StateReady`（保留原 hash），`recomputeBookTotalLocked`，返回 200 `{"state": "ready"}`。非 `off_shelf` 且非 `uploading`（已是 `ready`）→ 409（错误码实现定义，如 `invalid_state`；契约 §9.3，不做 200 幂等）。
  - **删除整本** `DELETE /books/{author}/{title}`：锁内 `expireUploadsLocked`；书目录与状态目录都不存在 → 404 `not_found`；扫描 `data/uploads/*.json`，对 `Author/Title` 匹配的 session 直接删除 session 文件、`stagingDir(id)`、`stagingDir(id)+".old"` 与 `.discard` 残留（不写回状态，整本正在删除）；`os.RemoveAll` 删除 `library/<author>/<title>` 与 `state/<author>/<title>`；若 `library/<author>` 目录变空则 `os.Remove`（`state/<author>` 同理）；成功返回 **204 No Content**（无响应体，不返回 `{"deleted":...}`）。
  - **删除单章** `DELETE /books/{author}/{title}/chapters/{num}`：锁内 `expireUploadsLocked`；`uploading` → 409 `chapter_uploading`；`absent` 且目录不存在 → 404 `not_found`；删除章节目录 `library/<author>/<title>/chapters/NN`（`os.RemoveAll`）、向规范 `statePath(author,title,num)` 写入显式 `absent` tombstone `chapterState{Num: num, State: publish.StateAbsent, UpdatedAt: now}`（**不得只删除状态文件**；章号取路由解析的 `num`）、清理该书该章 session 与 `.old`/`.discard` 残留（若有，防御性）；`recomputeBookTotalLocked`；若书库中该书已无任何章节目录且状态目录下除 `absent` tombstone 外没有任何状态记录，则同时删除 `library/<author>/<title>` 与 `state/<author>/<title>`（连同 tombstone），并在作者目录空时删除作者目录；成功返回 **204 No Content**（无响应体，不返回 `{"deleted":...}`）。

- [ ] **Step 1: 写 httptest 维护 API 测试** `internal/server/admin_api_test.go`

```go
func adminReq(t *testing.T, s *Server, auth *Authenticator, method, path, kind string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, path, nil)
	switch kind {
	case "cookie":
		req.AddCookie(&http.Cookie{Name: cookieName, Value: auth.Issue(time.Now())})
	case "query":
		req.URL.RawQuery = "token=" + url.QueryEscape(auth.Token)
	case "bearer":
		req.Header.Set("Authorization", "Bearer "+auth.Token)
	case "wrong-bearer":
		req.Header.Set("Authorization", "Bearer wrong")
		req.AddCookie(&http.Cookie{Name: cookieName, Value: auth.Issue(time.Now())})
	}
	s.Handler().ServeHTTP(rec, req)
	return rec
}

func TestAdminAuthAndListBooks(t *testing.T) {
	s, auth, bookDir := testServer(t)
	// 02 off_shelf, 03 uploading
	store.Save(s.statePath("作者", "书", 2), chapterState{Num: 2, State: publish.StateOffShelf, Hash: "h2"})
	store.Save(s.statePath("作者", "书", 3), chapterState{Num: 3, State: publish.StateUploading, Prev: publish.StateReady, UploadID: "u3"})
	writeTestFile(t, filepath.Join(s.stagingDir("u3"), "meta.json"), []byte(`{"num":3,"title":"重传章","duration_seconds":7}`))
	store.Save(s.statePath("新作者", "新书", 1), chapterState{Num: 1, State: publish.StateUploading, Prev: publish.StateAbsent, UploadID: "u5"})
	writeTestFile(t, filepath.Join(s.stagingDir("u5"), "meta.json"), []byte(`{"num":1,"title":"新书首章","duration_seconds":8}`))
	_ = bookDir

	for _, tc := range []struct{ kind string; want int }{
		{"", 401}, {"wrong-bearer", 401}, {"cookie", 200}, {"query", 200}, {"bearer", 200},
	} {
		rec := adminReq(t, s, auth, http.MethodGet, "/api/library/admin/books", tc.kind)
		if rec.Code != tc.want {
			t.Fatalf("auth=%q status = %d, want %d (%s)", tc.kind, rec.Code, tc.want, rec.Body.String())
		}
	}
	rec := adminReq(t, s, auth, http.MethodGet, "/api/library/admin/books", "cookie")
	var reply adminBooksReply
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	byID := map[string]adminBook{}
	for _, b := range reply.Books {
		byID[b.ID] = b
	}
	b := byID["作者/书"]
	states := map[int]adminChapter{}
	for _, c := range b.Chapters {
		states[c.Num] = c
	}
	if states[1].State != publish.StateReady || states[2].State != publish.StateOffShelf || states[3].State != publish.StateUploading || states[3].Title != "重传章" {
		t.Fatalf("作者/书 chapters = %+v", b.Chapters)
	}
	if nb, ok := byID["新作者/新书"]; !ok || len(nb.Chapters) != 1 || nb.Chapters[0].Title != "新书首章" || nb.Chapters[0].State != publish.StateUploading {
		t.Fatalf("仅 uploading 的新书 = %+v ok=%v", nb, ok)
	}
}

func TestOffShelfRestoreAndDeleteChapter(t *testing.T) {
	s, auth, bookDir := testServer(t)
	ch1 := filepath.Join(bookDir, "chapters", "01")
	writeTestFile(t, filepath.Join(ch1, "audio.mp3"), []byte("AUDIO-1"))
	writeTestFile(t, filepath.Join(ch1, "script.txt"), []byte("script"))
	ch2 := filepath.Join(bookDir, "chapters", "02")
	writeTestFile(t, filepath.Join(ch2, "meta.json"), []byte(`{"num":2,"title":"第二章","duration_seconds":8}`))
	writeTestFile(t, filepath.Join(ch2, "audio.mp3"), []byte("AUDIO-2"))
	store.Save(filepath.Join(bookDir, "book.json"), library.BookJSON{Author: "作者", Title: "书", TotalSeconds: 20})
	// 03 uploading
	ch3 := filepath.Join(bookDir, "chapters", "03")
	writeTestFile(t, filepath.Join(ch3, "meta.json"), []byte(`{"num":3,"title":"上传章","duration_seconds":3}`))
	store.Save(s.statePath("作者", "书", 3), chapterState{Num: 3, State: publish.StateUploading, Prev: publish.StateReady, UploadID: "u3"})

	base := "/api/library/admin/books/" + url.PathEscape("作者") + "/" + url.PathEscape("书")
	rec := adminReq(t, s, auth, http.MethodPost, base+"/chapters/1/off-shelf", "cookie")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"state":"off_shelf"`) {
		t.Fatalf("off-shelf: %d %s", rec.Code, rec.Body.String())
	}
	if rec := adminReq(t, s, auth, http.MethodPost, base+"/chapters/1/off-shelf", "cookie"); rec.Code != 409 {
		t.Fatalf("重复下架应 409，得到 %d %s", rec.Code, rec.Body.String())
	}
	if got := s.effectiveState("作者", "书", 1); got != publish.StateOffShelf {
		t.Fatalf("state = %q", got)
	}
	if _, err := os.Stat(filepath.Join(ch1, "audio.mp3")); err != nil {
		t.Fatalf("下架必须保留文件: %v", err)
	}
	var bj library.BookJSON
	store.Load(filepath.Join(bookDir, "book.json"), &bj)
	if bj.TotalSeconds != 8 { // 只剩章 2 ready；章 3 uploading 不计
		t.Fatalf("下架后总时长 = %v, want 8", bj.TotalSeconds)
	}
	// 播放页不列、播放接口 409
	rec = adminReq(t, s, auth, http.MethodGet, "/api/library", "cookie")
	if strings.Contains(rec.Body.String(), "第一章") {
		t.Fatalf("/api/library 不应列出 off_shelf 章: %s", rec.Body.String())
	}
	rec = adminReq(t, s, auth, http.MethodGet, "/api/audio?book="+url.QueryEscape("作者/书")+"&n=1", "cookie")
	if rec.Code != 409 || !strings.Contains(rec.Body.String(), publish.CodeChapterOffShelf) {
		t.Fatalf("off_shelf audio = %d %s", rec.Code, rec.Body.String())
	}
	// 恢复
	if rec := adminReq(t, s, auth, http.MethodPost, base+"/chapters/1/restore", "cookie"); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"state":"ready"`) {
		t.Fatalf("restore: %d %s", rec.Code, rec.Body.String())
	}
	if rec := adminReq(t, s, auth, http.MethodPost, base+"/chapters/1/restore", "cookie"); rec.Code != 409 {
		t.Fatalf("重复恢复应 409，得到 %d %s", rec.Code, rec.Body.String())
	}
	store.Load(filepath.Join(bookDir, "book.json"), &bj)
	if bj.TotalSeconds != 20 {
		t.Fatalf("恢复后总时长 = %v, want 20", bj.TotalSeconds)
	}
	rec = adminReq(t, s, auth, http.MethodGet, "/api/library", "cookie")
	if !strings.Contains(rec.Body.String(), "第一章") {
		t.Fatalf("恢复后 /api/library 应列出: %s", rec.Body.String())
	}
	// uploading 章下架/恢复 409；不存在 404
	if rec := adminReq(t, s, auth, http.MethodPost, base+"/chapters/3/off-shelf", "cookie"); rec.Code != 409 || !strings.Contains(rec.Body.String(), publish.CodeChapterUploading) {
		t.Fatalf("uploading off-shelf = %d %s", rec.Code, rec.Body.String())
	}
	if rec := adminReq(t, s, auth, http.MethodPost, base+"/chapters/3/restore", "cookie"); rec.Code != 409 {
		t.Fatalf("uploading restore = %d", rec.Code)
	}
	if rec := adminReq(t, s, auth, http.MethodDelete, base+"/chapters/9", "cookie"); rec.Code != 404 {
		t.Fatalf("absent delete = %d", rec.Code)
	}
	// 删除 uploading 章 409
	if rec := adminReq(t, s, auth, http.MethodDelete, base+"/chapters/3", "cookie"); rec.Code != 409 || !strings.Contains(rec.Body.String(), publish.CodeChapterUploading) {
		t.Fatalf("delete uploading = %d %s", rec.Code, rec.Body.String())
	}
	// 删除单章 1：文件删、总时长重算
	if rec := adminReq(t, s, auth, http.MethodDelete, base+"/chapters/1", "cookie"); rec.Code != 204 || rec.Body.Len() != 0 {
		t.Fatalf("delete ch1: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(ch1); !os.IsNotExist(err) {
		t.Fatalf("章节目录没删: %v", err)
	}
	if stTomb, ok := s.readStateLocked("作者", "书", 1); !ok || stTomb.State != publish.StateAbsent {
		t.Fatalf("删除单章应写 absent tombstone: %+v ok=%v", stTomb, ok)
	}
	store.Load(filepath.Join(bookDir, "book.json"), &bj)
	if bj.TotalSeconds != 8 {
		t.Fatalf("删章后总时长 = %v, want 8", bj.TotalSeconds)
	}
	// 删最后一章（先物理清除上传中的 03 状态，模拟只剩 02；clearStateLocked 仅测试清场，非回退 absent）→ 书一起清掉
	if err := s.clearStateLocked("作者", "书", 3); err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(ch3)
	rec = adminReq(t, s, auth, http.MethodDelete, base+"/chapters/2", "cookie")
	if rec.Code != 204 || rec.Body.Len() != 0 {
		t.Fatalf("删最后一章 = %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(bookDir); !os.IsNotExist(err) {
		t.Fatalf("空书目录应清理: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.cfg.DataDir, "state", "作者", "书")); !os.IsNotExist(err) {
		t.Fatalf("空书状态目录应清理: %v", err)
	}
}

func TestAdminDeleteBookAbortsUploads(t *testing.T) {
	s, auth, bookDir := testServer(t)
	m, _ := manifestDirFixture(t)
	sess, err := s.beginUpload("作者", "书", 1, m)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(s.stagingDir(sess.UploadID), "audio.mp3"), []byte("PARTIAL"))
	base := "/api/library/admin/books/" + url.PathEscape("作者") + "/" + url.PathEscape("书")
	rec := adminReq(t, s, auth, http.MethodDelete, base, "bearer")
	if rec.Code != 204 || rec.Body.Len() != 0 {
		t.Fatalf("delete book: %d %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(bookDir); !os.IsNotExist(err) {
		t.Fatalf("书目录没删: %v", err)
	}
	if _, err := os.Stat(s.sessionPath(sess.UploadID)); !os.IsNotExist(err) {
		t.Fatalf("上传 session 没清理: %v", err)
	}
	if _, err := os.Stat(s.stagingDir(sess.UploadID)); !os.IsNotExist(err) {
		t.Fatalf("暂存目录没清理: %v", err)
	}
	if _, err := os.Stat(filepath.Join(s.cfg.DataDir, "state", "作者", "书")); !os.IsNotExist(err) {
		t.Fatalf("状态目录没清理: %v", err)
	}
	rec = adminReq(t, s, auth, http.MethodDelete, base, "cookie")
	if rec.Code != 404 {
		t.Fatalf("再次删除应 404，得到 %d", rec.Code)
	}
}

func TestAdminRejectsInvalidSegments(t *testing.T) {
	s, auth, _ := testServer(t)
	cases := []string{
		"/api/library/admin/books/..%2Fetc/" + url.PathEscape("书"),
		"/api/library/admin/books/" + url.PathEscape("作者") + "/" + url.PathEscape("书") + "/chapters/0",
		"/api/library/admin/books/" + url.PathEscape("作者") + "/" + url.PathEscape("书") + "/chapters/abc/off-shelf",
	}
	for _, p := range cases {
		rec := adminReq(t, s, auth, http.MethodDelete, p, "cookie")
		if rec.Code != 422 {
			t.Fatalf("path %q status = %d, want 422 (%s)", p, rec.Code, rec.Body.String())
		}
	}
}
```

- [ ] **Step 2: 运行测试确认失败** — `go test ./internal/server/ -run 'TestAdmin|TestOffShelf'` → FAIL（路由/handler 未实现）。
- [ ] **Step 3: 实现认证与路由分发** `internal/server/server.go`：`Handler` 分发增加 admin 前缀（在 publish 分支之后、`withAuth` 之前）；实现 `withBrowserOrBearer`（Bearer 优先且严格，cookie/query token 其次，401 JSON）。注意保留 `/` 页面的 `?token=` 换 cookie 重定向逻辑不变。
- [ ] **Step 4: 实现维护接口** `internal/server/admin_api.go`：按 Interfaces 实现 `adminRouter`、列表、下架、恢复、删除整本、删除单章及 `recomputeBookTotalLocked` 调用；所有路径操作前校验 segment/章号；写操作全程持 `s.mu` 并在入口 `expireUploadsLocked(s.now())`。
- [ ] **Step 5: 跑测试确认通过** — `go test ./internal/server/ -run 'TestAdmin|TestOffShelf' -v` → PASS；`go test ./internal/server/` 全绿。
- [ ] **Step 6: 提交** — `git add internal/server && git commit -m "feat(server): 书库维护 API（列表/下架/恢复/删除）"`。

### Task 9: 播放页 `/` 去除生成/导入/维护入口，展示上传中禁用章

**Files:**
- Modify: `web/index.html:35-91`（删 `#import-btn`、`#import` 表单、`#regen-modal`）
- Modify: `web/app.js:104-252, 575-814`（删生成/重生/导入/删除/任务轮询；`loadLibrary` 按 `state` 渲染；保留播放/原文/主题/PWA）
- Modify: `web/style.css`（删导入/重生/任务进度/删除按钮样式；加禁用上传中样式）
- Create: `web/web_test.go`

**Interfaces:**
- Consumes: Task 7 的 `/api/library` 返回 `chapters[].state`（`ready|uploading`；`absent`/`off_shelf` 不返回）与 `ready`。
- Produces: 只读播放页：`/` 无任何写操作/生成/导入/维护控件；章按钮规则：
  - `ch.state === "uploading"`：`btn.disabled = true`、`aria-disabled="true"`、类名含 `uploading`，文案含 `上传中`，无 `onclick`；
  - `ch.state === "ready" && ch.ready`：可点 `openChapter(b.id, ch.num, btn)`，显示时长；
  - 其他（如 ready 但无音频）：`disabled`，显示 `暂无音频`，不可点。
  - 不显示 `absent`/`off_shelf` 章（服务端已过滤），不请求任何生成/维护接口。
- `web/index.html` 保留：`#theme-btn`、`#refresh`、`#open-list`、`#close-list`、`#titlebar`、`#view`、`#reload`、`#cover`、`#reader`、`#player`（`#subtitle`、`#play`、`#seek`、`#clock`、音量控件）、`manifest.webmanifest`、`icon.svg`、`/app.js`、`/style.css`。
- `web/app.js` 删除的符号与字符串：`startBuild`、`watchJob`、`openRegen`、`runBook`、`pollJobs`、`pollJobsSoon`、`fetchEngines`、`loadEngines`、`voiceList`、`fillVoiceSelect`、`pickedVoice`、`findBook`、`jobShort`、`progressText`、`PHASE_LABEL`、`activeJobIds`、`regenCtx`、`engineData` 以及所有对 `/api/engines`、`/api/build`、`/api/buildall`、`/api/regen`、`/api/jobs`、`/api/job`、`/api/books`、`/api/book`、`/api/library/admin` 的引用；删除 `import` 表单/按钮/`regen` 弹窗的事件绑定和 DOM 组装；`renderEmpty` 的空库提示与 tips 不含导入/生成入口（保留书库统计、主题换肤、播放提示、原文/插图、PWA）。
- `web/style.css`：删除 `#import`/`#regen-modal`/`.book-run`/`.book-del`/`.ch-regen`/`.progress` 等只服务已删功能的规则；新增：
  ```css
  .ch.uploading, .ch:disabled { opacity: .55; cursor: not-allowed; }
  .ch .dur { margin-left: auto; }
  ```
  （若现有 `.dur` 已定义，只补禁用态，不要重复定义破坏布局。）

- [ ] **Step 1: 写静态断言测试** `web/web_test.go`

```go
package web

import (
	"io/fs"
	"strings"
	"testing"
)

func mustRead(t *testing.T, name string) string {
	t.Helper()
	raw, err := fs.ReadFile(FS, name)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestPlayerPageHasNoGenerationOrMaintenanceUI(t *testing.T) {
	index := mustRead(t, "index.html")
	app := mustRead(t, "app.js")
	for _, s := range []string{`id="import-btn"`, `id="import"`, `id="regen-modal"`, `id="imp-file"`, `导入`, `重生`} {
		if strings.Contains(index, s) {
			t.Fatalf("播放页不应包含 %q", s)
		}
	}
	for _, s := range []string{"/api/engines", "/api/build", "/api/buildall", "/api/regen", "/api/jobs", "/api/job", "/api/books", "/api/book", "/api/library/admin", `href="/library"`} {
		if strings.Contains(index, s) || strings.Contains(app, s) {
			t.Fatalf("播放页资源不应包含 %q", s)
		}
	}
	for _, s := range []string{`id="player"`, `id="view"`, `id="theme-btn"`, `id="seek"`, `manifest.webmanifest`} {
		if !strings.Contains(index, s) {
			t.Fatalf("播放页缺少 %q", s)
		}
	}
	for _, s := range []string{"/api/library", "/api/chapter", "/api/audio", "uploading", "上传中", "THEMES"} {
		if !strings.Contains(app, s) {
			t.Fatalf("app.js 缺少 %q", s)
		}
	}
}
```

- [ ] **Step 2: 运行测试确认失败** — `go test ./web/` → FAIL（index 仍含 `import-btn`/`regen-modal`，app 仍含 `/api/engines` 等）。
- [ ] **Step 3: 改 `web/index.html`** — 删除 `#import-btn` 按钮、整个 `<form id="import">`、整个 `<div id="regen-modal">`；其余标签与顺序不变。
- [ ] **Step 4: 改 `web/app.js`** — 按 Interfaces 删函数与事件绑定；重写 `loadLibrary` 的章节渲染（只创建章按钮，按 `state` 三分支，不再创建 `.book-run`/`.book-del`/`.ch-regen`/`.progress`）；`renderEmpty` 去掉「＋ 导入」提示与「没生成过的章会先排队生成」等文案（空库显示「书库还是空的；用客户端上架章节后再来听。」，tips 只讲播放/原文/进度条/点句跳转）；`openChapter` 错误提示改为「这一章暂时没有音频」；删除启动链里的 `pollJobs()` 调用；保留 `loadLibrary` 后恢复上次章节（`openChapter(..., {autoplay:false})`）。
- [ ] **Step 5: 改 `web/style.css`** — 删除已删功能的规则，补 `.ch.uploading`/`.ch:disabled` 禁用态；检查浅色/深色主题下文字可读。
- [ ] **Step 6: 跑测试与 grep 断言** 
  - `go test ./web/ -v` → PASS。
  - `go test ./internal/server/` → PASS（路由与 `/api/library` 测试不回归）。
  - `! grep -nE 'import-btn|regen-modal|id="import"|imp-file' web/index.html` → 无输出、退出码 0。
  - `! grep -nE '/api/(engines|build|buildall|regen|jobs|job|books|book)(["?]|$)' web/app.js` → 无输出、退出码 0。
  - `make build` → 成功产出 `bin/tingshu`。
- [ ] **Step 7: 提交** — `git add web && git commit -m "refactor(web): 播放页只读化并禁用上传中章节"`。

---

### Task 10: 独立书库维护页 `/library`

**Files:**
- Create: `web/library.html`
- Create: `web/library.js`
- Modify: `web/embed.go:8`（`//go:embed` 增加 `library.html library.js`）
- Modify: `web/style.css`（追加维护页样式，复用变量与字体；不新增构建步骤）
- Modify: `internal/server/server.go`（`browserMux` 增加 `/library` 路由与 `handleLibraryPage`）
- Create: `web/library_test.go`（静态断言，或并入 `web_test.go`；本计划采用新文件）

**Interfaces:**
- Consumes: Task 8 的维护 API（cookie 认证，同源 fetch 自动带 cookie）：`GET /api/library/admin/books`、`DELETE /api/library/admin/books/{author}/{title}`、`DELETE /api/library/admin/books/{author}/{title}/chapters/{num}`、`POST .../chapters/{num}/off-shelf`、`POST .../chapters/{num}/restore`；响应结构 Task 8 的 `adminBooksReply`。
- Produces：
  - `GET /library`（现有 cookie/`?token=` 认证下）返回内嵌 `library.html`，`Content-Type: text/html; charset=utf-8`、`Cache-Control: no-store, must-revalidate`；未登录 401；`/library.js` 由现有静态资源路径返回（`web.FS` 已嵌入）。
  - `web/library.html`：独立维护页（不加载 `app.js`），含标题「书库维护」、返回播放页链接 `<a href="/">去听书</a>`、列表容器 `id="books"`、反馈区 `id="msg"`；无导入/生成/上传表单；引入 `/style.css` 与 `/library.js`。
  - `web/library.js`：
    - `load()` 调用 `fetch("/api/library/admin/books", {cache:"no-store"})`；失败显示 `error`；无书显示「书库是空的」。
    - 每本书显示 作者/书名/总时长；每章显示 章号、标题、状态标签（`ready`→「已上架」、`uploading`→「上传中」、`off_shelf`→「已下架」）与时长；使用 `textContent` 或 `esc()` 转义，不拼未转义 HTML。
    - 书本按钮「删除整本」：`confirm("删除《title》？会先中止未完成上传并删除全部文件，无法恢复。")` → `fetch("/api/library/admin/books/"+encodeURIComponent(author)+"/"+encodeURIComponent(title), {method:"DELETE"})`。
    - 章节按钮：
      - `ready`：显示「下架」与「删除本章」；下架 `POST .../chapters/{num}/off-shelf`（确认「下架后播放页不再展示，文件保留，可在本页恢复上架」）；删除本章 `DELETE .../chapters/{num}`（确认「删除第 N 章文件，无法恢复」）。
      - `off_shelf`：显示「恢复上架」与「删除本章」；恢复上架 `POST .../chapters/{num}/restore`。
      - `uploading`：只显示禁用的「上传中」按钮（无下架/删除按钮，`disabled`），状态标签「上传中」。
    - 每个操作成功后重新 `load()`；失败读取响应 JSON 的 `error` 显示在 `#msg`（例如 409 `chapter_uploading` 显示中文提示「上传中的章节不能下架/删除」）。
    - 所有 URL 段用 `encodeURIComponent`；不调用 `/api/publish/*`，不含任何生成/导入接口。

- [ ] **Step 1: 写静态断言测试** `web/library_test.go`

```go
package web

import (
	"strings"
	"testing"
)

func TestLibraryPageIsMaintenanceOnly(t *testing.T) {
	html := mustRead(t, "library.html")
	js := mustRead(t, "library.js")
	for _, s := range []string{`id="books"`, "书库维护", `/library.js`, `/style.css`, `href="/"`} {
		if !strings.Contains(html, s) {
			t.Fatalf("library.html 缺少 %q", s)
		}
	}
	for _, s := range []string{"/api/library/admin/books", "/off-shelf", "/restore", "DELETE", "confirm", "encodeURIComponent", "上传中", "已下架", "恢复上架", "删除整本"} {
		if !strings.Contains(js, s) {
			t.Fatalf("library.js 缺少 %q", s)
		}
	}
	for _, s := range []string{"/api/engines", "/api/build", "/api/buildall", "/api/regen", "/api/jobs", "/api/job", "/api/books", "/api/publish"} {
		if strings.Contains(js, s) || strings.Contains(html, s) {
			t.Fatalf("维护页不应包含 %q", s)
		}
	}
}
```

- [ ] **Step 2: 运行测试确认失败** — `go test ./web/ -run TestLibraryPageIsMaintenanceOnly` → FAIL（文件不存在）。
- [ ] **Step 3: 写 `web/library.html` 与 `web/library.js`** — 按 Interfaces 实现；`style.css` 追加居中容器、书籍卡片、状态色（ready/uploading/off_shelf 区分）、危险操作（删除）按钮样式；保持移动端可用（窄屏卡片纵向堆叠）。
- [ ] **Step 4: 嵌入与路由** — `web/embed.go` 的 `//go:embed` 列表加入 `library.html library.js`；`internal/server/server.go` 在 `browserMux` 注册 `/library` → `handleLibraryPage`（读取 `web.FS` 的 `library.html`，设置 no-store 与 html content-type，读取失败 500 `前端没打包进来`）。注意该路由在 `withAuth` 内，因此沿用 cookie/`?token=` 首次换 cookie。
- [ ] **Step 5: 增加路由测试** `internal/server/playback_test.go` 追加：

```go
func TestLibraryMaintenancePageRoute(t *testing.T) {
	s, auth, _ := testServer(t)
	webFS := fstest.MapFS{
		"index.html":   &fstest.MapFile{Data: []byte("<html>player</html>")},
		"library.html": &fstest.MapFile{Data: []byte(`<html><body><h1>书库维护</h1><div id="books"></div></body></html>`)},
		"library.js":   &fstest.MapFile{Data: []byte(`fetch("/api/library/admin/books")`)},
	}
	s.web = webFS // 或重建 Server；确保测试不依赖真实 web 资源
	// 未登录 401
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/library", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("未登录 /library = %d, want 401", rec.Code)
	}
	// cookie 可达且 no-store
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, withAuthCookie(s, auth, httptest.NewRequest(http.MethodGet, "/library", nil)))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "书库维护") || rec.Header().Get("Cache-Control") != "no-store, must-revalidate" {
		t.Fatalf("/library = %d cc=%q body=%s", rec.Code, rec.Header().Get("Cache-Control"), rec.Body.String())
	}
	// 静态 js 可达
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, withAuthCookie(s, auth, httptest.NewRequest(http.MethodGet, "/library.js", nil)))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "/api/library/admin/books") {
		t.Fatalf("/library.js = %d %s", rec.Code, rec.Body.String())
	}
}
```

- [ ] **Step 6: 跑测试与构建** — `go test ./web/ ./internal/server/ -run 'TestLibrary|TestPlayer' -v` → PASS；`go test ./web/ ./internal/server/` → PASS；`make build` → 成功。
- [ ] **Step 7: 提交** — `git add web internal/server && git commit -m "feat(web): 独立书库维护页 /library"`。

### Task 11: 配置样例与文档同步 + 最终整体验证

**Files:**
- Modify: `config.example.yaml`（精简为 serve 样例）
- Modify: `internal/config/config_test.go`（补最小 serve 配置与示例文件可加载测试）
- Modify: `README.md`
- Modify: `AGENTS.md`

**Interfaces:**
- Consumes: Task 1–10 的包、路由、页面与行为。
- Produces：
  - `config.example.yaml` 只保留服务端播放/维护所需配置：
    ```yaml
    # tingshu serve（sh 播放服务）配置样例。复制成 config.yaml 再改。
    addr: 127.0.0.1:3999
    data_dir: ./data

    auth:
      token: ""              # 留空 = 首次启动生成 data/.token 并打印在启动日志里
      cookie_ttl: 2160h      # 90 天
    ```
    注释说明：生成侧配置（llm/tts/asr/poppler/ffmpeg）由台式机客户端使用独立的 `studio.yaml`；`serve` 不读取这些字段，`add`/`rebuild` 等本地高级命令仍按自身需要配置。`internal/config/config.go` 的 `Config` 结构不改（保持 CLI/客户端共用、缺字段按默认值）；`config.Load` 对只含 `addr/data_dir/auth` 的文件必须成功。
  - `README.md` 更新为双角色事实：`tingshu serve` 只负责 sh 上的播放页 `/`、书库维护页 `/library`、发布 API `/api/publish/...`（Bearer）与维护 API `/api/library/admin/...`；生成由台式机 Windigo 客户端完成（客户端细节以客户端计划为准），`serve` 不再导入 PDF/生成/重生/排队/浏览器删除。补写：章状态 `absent/uploading/ready/off_shelf` 与旧数据按 `ready`；上传中/下架章播放接口 409 错误码；begin-update-commit-abort 流程与必需文件/内容哈希；`data/state/`、`data/uploads/`、`data/staging/` 目录；超时 10m/60m；最小配置；`/library` 操作规则；测试入口 `make test`（含 `internal/publish` 契约测试）、`make build`、`gofmt -l cmd internal web`；保留播放器/主题/PWA 说明，删除与现实现不符的网页导入/重生/任务进度/`/api/engines` 描述。
  - `AGENTS.md` 更新：常用命令中 `serve` 用最小配置；代码地图写 `internal/jobs`（由 server 抽出，客户端复用）、`internal/publish`（冻结契约类型/哈希/客户端，两端共用）、`internal/server`（播放/发布/维护 API + 状态机，无生成依赖）、`web/`（`/` 只读播放，`/library` 维护，无构建链），`newDeps` 只供 `add`/`rebuild`；把「任务队列（internal/server/jobs.go）」改为 `internal/jobs`；删除/改写 `/api/engines` 与任务进度轮询的旧前端约定为客户端侧；测试小节写明 `make test` 不联网、契约测试在 `internal/publish`、页面静态断言在 `web/*_test.go`；部署小节删去 serve 对 llm/tts/asr/poppler/ffmpeg 的依赖说明，保留 `.token`/`.secret` 与 HTTPS 说明。

- [ ] **Step 1: 补配置测试** `internal/config/config_test.go`

```go
func TestLoadMinimalServeConfig(t *testing.T) {
	p := writeTempConfig(t, "addr: 127.0.0.1:3999\ndata_dir: ./data\nauth:\n  cookie_ttl: 2160h\n")
	c, err := Load(p)
	if err != nil {
		t.Fatalf("serve 最小配置应能加载: %v", err)
	}
	if c.Addr != "127.0.0.1:3999" || c.DataDir != "./data" || time.Duration(c.Auth.CookieTTL) != 2160*time.Hour {
		t.Fatalf("minimal config = %+v", c)
	}
}

func TestExampleConfigLoads(t *testing.T) {
	c, err := Load(filepath.Join("..", "..", "config.example.yaml"))
	if err != nil {
		t.Fatalf("config.example.yaml 必须可加载: %v", err)
	}
	if c.Addr == "" || c.DataDir == "" {
		t.Fatalf("示例缺少 serve 必需默认字段: %+v", c)
	}
}

func TestExampleConfigIsServeOnly(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "config.example.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"llm:", "tts:", "asr:", "poppler:", "ffmpeg:"} {
		if strings.Contains(string(raw), field) {
			t.Fatalf("serve 示例不应包含生成配置 %q", field)
		}
	}
}
```

- [ ] **Step 2: 运行测试确认失败** — `go test ./internal/config/ -run 'TestLoadMinimalServeConfig|TestExampleConfigLoads|TestExampleConfigIsServeOnly'` → `TestExampleConfigIsServeOnly` FAIL（当前 `config.example.yaml` 仍含 `llm:`/`tts:` 等生成字段）；新增 `strings` import。
- [ ] **Step 3: 精简 `config.example.yaml`** — 替换为 Interfaces 中的最小样例加注释说明；不要删除 `internal/config/config.go` 结构体字段。
- [ ] **Step 4: 同步 `README.md` 与 `AGENTS.md`** — 按 Interfaces 逐节改写；用 `grep -n` 自查：`README.md`/`AGENTS.md` 不再把 serve 描述为带任务队列/网页生成；`AGENTS.md` 出现 `internal/jobs`、`internal/publish`；`README.md` 出现 `/api/publish`、`/library`、`internal/publish`。
- [ ] **Step 5: 全量格式化与测试** — `gofmt -l cmd internal web` → 无输出；`make test` → 全部 `ok`（含 `internal/jobs`、`internal/publish`、`internal/config`、`internal/server`、`web`）；`make build` → 退出码 0，产出 `bin/tingshu`。
- [ ] **Step 6: 最终 grep 验收** 
  - `grep -n "internal/jobs\|internal/publish\|/api/library/admin" AGENTS.md` → 有匹配。
  - `! grep -n "newDeps" cmd/tingshu/serve.go` → 无匹配。
  - `! grep -nE 'import-btn|regen-modal|id="import"|imp-file' web/index.html` → 无匹配。
  - `! grep -nE '/api/(engines|build|buildall|regen|jobs|job|books|book)(["?]|$)' web/app.js` → 无匹配。
  - `! grep -nE 'newDeps|server\.New.*deps' cmd/tingshu/serve.go` → 无匹配。
- [ ] **Step 7: 提交** — `git add config.example.yaml internal/config README.md AGENTS.md && git commit -m "docs: 同步 serve 精简配置、发布契约与书库维护说明"`。

---

## 自审记录（计划编写时）

- **Spec 覆盖**：独立契约文档 `docs/superpowers/specs/2026-12-21-publish-contract.md`（及设计文档 5.3 摘要）的全部发布端点/维护端点/清单完整性/哈希算法/状态与错误码落在 Task 2–8；契约文档第 6 节（设计文档 5.4）状态机、超时与启动清理落在 Task 4–6；设计文档 5.5 播放页与维护页分离落在 Task 9–10；5.7 文档与配置落在 Task 11；设计文档第 6 节/契约变更顺序的公共 base `internal/publish`（含 HTTP 客户端与黄金向量测试）落在 Task 2–3，共享 `internal/jobs` 落在 Task 1；Task 1–3 先合入 `main`，服务端分支再从该 `main` 起做 Task 4–11。
- **类型一致性**：`publish` 中常量/类型/方法签名在 Task 2–3 定义后，Task 4–8 只引用不改名；服务端内部 `chapterState`/`uploadSession`/`adminChapter`/`adminBook` 在 Task 4/5/8 定义并被后续任务复用。
- **Review Focus 测试归属**：5 条风险分别由 Task 4（超时/启动清理/回退/重开）、Task 5（commit 校验失败与旧文件保留/原子替换/总时长）、Task 2/5/6/8（路径与白名单）、Task 7/8（旧数据、下架/恢复/删除与总时长）覆盖。
- **契约对齐（状态码/提交恢复）**：非法书标识/章号/路径/白名单外文件名/哈希格式统一 422（`invalid_path`/`invalid_sha256` 等）；失效或超时 uploadId 统一 404 `upload_not_found`（移除 409 `upload_expired`）；abort 成功 200 返回 `{"state":"<回退后的状态>"}`（移除 204）；`uploading`/`off_shelf` 播放冲突仍为 409；维护 API 重复下架/恢复按契约返回 409，DELETE 整本/单章成功 204 无响应体。Task 5 落地 `data/staging/<uploadId>.old` 确定性备份与替换失败恢复，并扩展 `recoverUploading` 处理写 ready 前后崩溃；Task 4 注明该扩展由 Task 5 落地。回退到 `absent` 统一写显式 tombstone `{"state":"absent"}`（`effectiveStateLocked` 不回落 legacy `ready`），`recoverUploading` 从规范 `%02d.json` 文件名解析章号（不信任 JSON `num`/`meta.Num`），可解析的非规范状态文件名先写回规范状态再隔离到 `.invalid/`，无法解析的直接隔离。
