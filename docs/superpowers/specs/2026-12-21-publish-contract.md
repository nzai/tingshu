# 发布契约（serve 服务端 ↔ Windigo 台式机客户端）

日期：2026-12-21
状态：**冻结**。本文件是服务端（sh 上的 `tingshu serve`）与台式机客户端（Windigo 桌面应用）之间唯一的协议事实来源。

- 本契约的可执行形式是共享 Go 包 `internal/publish`：wire 类型与常量（`State*`、`Code*`、`RequiredFiles`、`FileEntry`、`ChapterManifest`、`BeginResponse`、`ChapterStatus`、`BookStatus`、`CommitResponse`、`ErrorResponse`）、`IsAllowedFile`、`ContentHash`、`ValidateManifest`、`BuildManifest`、`APIError`，以及 HTTP 客户端 `NewClient`/`BookStatus`/`Begin`/`UploadFile`/`Commit`/`Abort`。另有共享 `internal/jobs`（从 `internal/server/jobs.go` 原样抽出的单 worker 队列，API/语义不变）。这两个包先实现并合入 `main`，服务端分支与客户端分支都从该 `main` 建分支并 import 它们，不各自复制实现协议类型/哈希/校验。
- 契约变更顺序：先改本文件（错误码、字段、状态、超时与黄金测试向量）→ 改共享包 `internal/publish` 与契约测试 → 两端再适配。禁止绕开共享包自行解释或私自扩展协议。
- 本文件只写冻结语义。目录命名、状态文件格式、暂存区布局、重试退避、界面呈现等实现细节不在契约内，由两端各自决定。

## 1. 认证

### 1.1 发布接口

- 发布接口只接受 `Authorization: Bearer <token>`，`<token>` 即服务端 `data/.token` 的值。
- 发布接口不依赖 cookie；缺失、格式错误或 token 不匹配返回 **401**。
- 客户端配置保存 `server.url` 与 `server.token`；客户端只主动外连服务端。

### 1.2 播放接口与页面

- 播放接口（`/api/library`、`/api/chapter`、`/api/audio`）与播放页 `/`、书库维护页 `/library` 使用现有浏览器认证：签名 cookie 或 `?token=`。
- 服务端继续支持首次带 `?token=` 换取签名 cookie。
- 未认证返回 **401**。

### 1.3 书库维护 API

- `/api/library/admin/...` 接受浏览器认证（cookie 或 `?token=`），**也接受** `Authorization: Bearer <token>`（token 即服务端 `data/.token` 的值）。
- 认证可于发布接口分开配置；缺失或无效认证返回 **401**。

## 2. 书标识与路径安全

- 发布接口书标识：`/api/publish/books/{author}/{title}`。
- 维护 API 书标识：`/api/library/admin/books/{author}/{title}`。
- `{author}` 与 `{title}` 两段分别做 URL 转义；服务端必须对两段分别 URL 解码后校验。
- 解码后的每一段必须是单个相对路径段：非空，不是 `.` 或 `..`，不含 `/`、`\`、NUL 或控制字符，不是绝对路径（含根路径、Windows 盘符路径），不得通过任何形式穿越到书库目录之外。
- 章节 `{num}` 为正整数；不合法书标识、章节号或文件路径一律拒绝（**422**），且不得在 `data/library` 之外写入或删除任何文件。
- 文件路径只允许第 5 节白名单中的**单个 ASCII 文件名**（不含目录分隔符）；绝对路径、`..`、编码后的穿越段与白名单外文件名一律拒绝（**422**）。

## 3. 通用错误体与状态码

所有错误响应使用统一 JSON 错误体：

```json
{"error":"<错误码>","detail":["<补充说明>"]}
```

- `detail` 为补充说明数组，元素文案不冻结。
- 错误码冻结值：
  - `chapter_uploading`：章节处于 `uploading`，不允许播放、下架或删除单章。
  - `chapter_off_shelf`：章节处于 `off_shelf`，不允许播放。
  - `missing_required_files`：章清单缺少任一必需文件。
- 其他错误码可由实现定义，但必须保持上述错误体结构。
- 状态码语义：
  - **200**：成功并返回 JSON 响应体（GET 状态、begin、PUT 文件、commit、abort、维护页查询、下架、恢复）。
  - **204**：成功且无响应体（DELETE 整本、DELETE 单章）。
  - **401**：认证缺失或无效。
  - **404**：书、章节或上传会话不存在（已失效的 `uploadId` 也按不存在处理）。
  - **409**：状态冲突（`uploading` 章节的播放、下架或删除单章；`off_shelf` 章节的播放）。
  - **422**：请求内容校验失败，包括缺少必需文件、清单/大小/哈希不符、内容哈希不符、非法标识、路径穿越、白名单外文件名，以及非法状态转换。

## 4. 发布接口（客户端 → 服务端）

客户端发布 API 只包含以下 5 个接口。除 `PUT` 文件为原始字节外，请求与响应均为 JSON。

### 4.1 `GET /api/publish/books/{author}/{title}`

查询整本书各章的已持久化状态与内容哈希。

请求：无请求体。

响应 `200`：

```json
{
  "author": "作者",
  "title": "书名",
  "chapters": [
    {"num": 1, "state": "ready", "hash": "304711686ed3d8eb2b1426fd7774188d4e765abef14676dfd1578080db9fbcc0"},
    {"num": 2, "state": "uploading", "hash": "4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945"},
    {"num": 3, "state": "off_shelf", "hash": "3e23e8160039594a33894f6564e1b1348bbd7a0088d42c4acb73eeaed59c009d"}
  ]
}
```

- `state` 取值为 `uploading`、`ready`、`off_shelf`。
- `absent`（未上架）的章节不出现在 `chapters` 中；`off_shelf` 章节出现并保留其内容哈希。
- 服务端既无该书书库目录也无任何章节状态记录时返回 **404**；只要存在 `uploading`/`ready`/`off_shelf` 状态就返回 **200** 列表；认证失败返回 **401**。

### 4.2 `POST /api/publish/books/{author}/{title}/chapters/{num}/begin`

开始或重开某章上传。

请求体：

```json
{
  "hash": "304711686ed3d8eb2b1426fd7774188d4e765abef14676dfd1578080db9fbcc0",
  "files": [
    {"path": "meta.json", "sha256": "ca978112ca1bbdcafac231b39a23dc4da786eff8147c4e72b9807785afee48bb", "size": 1},
    {"path": "audio.mp3", "sha256": "3e23e8160039594a33894f6564e1b1348bbd7a0088d42c4acb73eeaed59c009d", "size": 1}
  ]
}
```

响应 `200`：

```json
{"uploadId": "<随机且不可猜测的会话标识>", "state": "uploading"}
```

- `hash` 为该章按第 8 节算法计算的内容哈希（64 位小写十六进制）。
- `files` 为完整清单：每个条目的 `path` 必须是第 5 节白名单文件名，`sha256` 为 64 位小写十六进制，`size` 为非负整数；同一章清单内 `path` 不得重复。
- 服务端在该接口返回前**立即持久化** `state=uploading` 并创建暂存会话。该章此前若为 `ready`、`off_shelf` 或 `absent`，都记录为“上一个稳定状态”，供失败/abort/超时回退。
- 同一章再次 `begin` 视为重开：创建新 `uploadId`，旧 `uploadId` 立即失效；旧会话的后续调用按 **404** 拒绝，且不得影响新会话。
- 清单缺少必需文件时可在此拒绝，也可在 commit 最终校验拒绝；两种情况下都必须返回 **422** `{"error":"missing_required_files","detail":[...]}`，且该章**永远不能 commit 成 `ready`**。
- 不完整清单若在 begin 被接受，则状态仍为 `uploading`，等待后续补齐或失败/abort；不能仅凭 begin 进入 `ready`。
- 非法清单/哈希/路径返回 **422**；认证失败返回 **401**。

### 4.3 `PUT /api/publish/uploads/{uploadId}/files/{path}?sha256=<hex>`

上传或覆盖暂存区中的单个文件。

请求：原始文件字节（非 JSON）。

```text
PUT /api/publish/uploads/up-123/files/audio.mp3?sha256=3e23e8160039594a33894f6564e1b1348bbd7a0088d42c4acb73eeaed59c009d
Content-Type: application/octet-stream
<文件原始字节>
```

响应 `200`：

```json
{"path": "audio.mp3", "sha256": "3e23e8160039594a33894f6564e1b1348bbd7a0088d42c4acb73eeaed59c009d", "size": 1}
```

- `{path}` 为 URL 转义的单个白名单文件名，必须已出现在该 `uploadId` 的 begin 清单中。
- `sha256` 查询参数必须为 64 位小写十六进制，且等于收到字节的实际 SHA-256，并等于清单中该文件的 `sha256`；大小也必须等于清单中的 `size`。
- 允许重试与覆盖同一路径（幂等重传）；成功返回给请求方直到校验通过为止。服务端校验失败时不得保留不匹配的文件作为可提交状态。
- 白名单外名称、路径穿越、哈希或大小不符返回 **422**；`uploadId` 不存在或已失效返回 **404**；认证失败返回 **401**。

### 4.4 `POST /api/publish/uploads/{uploadId}/commit`

校验整个暂存会话并提交章节。

请求：无请求体。

响应 `200`：

```json
{"state": "ready", "hash": "304711686ed3d8eb2b1426fd7774188d4e765abef14676dfd1578080db9fbcc0"}
```

提交校验必须全部通过：

1. `uploadId` 有效且属于当前最近一次 begin；
2. 清单中每个文件都已上传存在，实际大小与 SHA-256 均与清单一致；
3. 按第 8 节算法、使用 begin 时清单与哈希重算出的内容哈希等于 begin 的 `hash`；
4. 清单包含第 5 节全部必需文件；缺少任一必需文件返回 **422** `{"error":"missing_required_files","detail":[...]}`；
5. 所有文件名都在白名单内，路径安全。

- 校验失败返回 **422**（缺必需文件用 `missing_required_files`；其他校验失败使用实现定义的错误码），章节**回退到上一个稳定状态**（原 `ready` → `ready`，原 `off_shelf` → `off_shelf`，原 `absent` → `absent`），旧文件不得被破坏。
- 校验通过后，服务端将暂存结果**原子替换**到书库中该章目录，状态置 `ready`，并重算该书 `book.json`（见第 7 节）。
- 孤立或失效的 `uploadId` 返回 **404**；认证失败返回 **401**。

### 4.5 `POST /api/publish/uploads/{uploadId}/abort`

主动中止上传会话。

请求：无请求体。

响应 `200`：

```json
{"state": "ready"}
```

- 清理该会话暂存内容，章节回退到上一个稳定状态（`ready`、`off_shelf` 或 `absent`），并在响应 `state` 中返回回退后的状态。
- 不改变旧版本文件；若旧文件存在，旧版本继续处于原状态。
- `uploadId` 不存在或已失效返回 **404**；认证失败返回 **401**。

## 5. 文件白名单与必需文件

白名单文件（仅限单个 ASCII 文件名）：

| 文件 | 必需 | 说明 |
| --- | --- | --- |
| `meta.json` | 是 | 章节元数据 |
| `audio.mp3` | 是 | 章节音频 |
| `cues.json` | 是 | 字幕时间轴 |
| `script.txt` | 是 | 朗读稿 |
| `source.json` | 否 | 原文段落与插图引用 |
| `align.json` | 否 | 句子与段落对齐 |
| `fig-*.png` | 否 | 插图；文件名以 `fig-` 开头、`.png` 结尾 |

- 必需文件集合固定为：`meta.json`、`audio.mp3`、`cues.json`、`script.txt`。
- 缺少任一必需文件，begin 或 commit 必须返回 **422** `{"error":"missing_required_files","detail":[...]}`；不完整章节不可能提交为 `ready`。
- `source.json`、`align.json`、`fig-*.png` 可选：本地存在就进入清单上传，不存在仍可提交为 `ready`。
- 白名单外文件、子目录、绝对路径与路径穿越一律拒绝（**422**）。

## 6. 章节状态机

服务端为每章持久化一个状态，取值固定为：

- `absent`：未上架（服务端无该章可播版本，不在状态查询与书库列表中列出）。
- `uploading`：上传中（begin 后持久化；不可播）。
- `ready`：已上架（可播）。
- `off_shelf`：已下架（文件保留、不可播、不出现在播放页书库列表、可在维护页恢复为 `ready`）。

转换规则：

1. `begin` 立即持久化 `uploading`，并记住上一个稳定状态：此前无上架版本记 `absent`；此前为 `ready` 记 `ready`；此前为 `off_shelf` 记 `off_shelf`。
2. `commit` 全部校验通过后才置 `ready`（上传完成即上架可播）。
3. `abort`、提交失败与超时都回退到上一个稳定状态：`ready` → `ready`、`off_shelf` → `off_shelf`、`absent` → `absent`。旧版本文件在 commit 成功前保持不变。
4. 同一章重传按哈希覆盖；`uploading` 期间旧版本也**不可播**。
5. 超时缺省：**无活动 10 分钟**、**会话总时限 60 分钟**（常量可调，无活动中止与超时回退的语义固定）。超时与过期清理可惰性触发，也可后台定时执行。
6. 服务端启动时必须清理残留的 `uploading` 状态（进程消失后会话已不存在），按失败/超时回退到上一个稳定状态。
7. 旧数据兼容：历史已有书没有状态记录时一律按 `ready` 对待，可播。
8. 下架/恢复只由服务端书库维护页/维护 API 触发：`ready` → `off_shelf`，`off_shelf` → `ready`。
9. `uploading` 章节不允许下架、不允许删除单章，维护 API 返回 **409** `{"error":"chapter_uploading","detail":[...]}`。
10. 删除整本会先中止该书所有未完成上传，再删除整本目录；删除单章会删除该章文件并重算 `book.json`。

播放侧行为（冻结）：

- `/api/library` 返回的书库列表中：`absent` 与 `off_shelf` 章节不列出；`uploading` 章节**列出但禁用**并标注“上传中”，不可点击播放。
- `/api/chapter` 与 `/api/audio` 对 `uploading` 章节返回 **409** `{"error":"chapter_uploading","detail":[...]}`，不提供音频或正文内容。
- `/api/chapter` 与 `/api/audio` 对 `off_shelf` 章节返回 **409** `{"error":"chapter_off_shelf","detail":[...]}`。
- `ready` 章节正常可播。

## 7. 暂存、原子替换与 `book.json`

- 暂存区必须与书库位于**同一文件系统**，以便 commit 时原子替换章节目录；暂存目录命名与布局由实现决定。
- begin/PUT/commit 期间旧章节文件保持不变；只有校验全部通过才原子替换该章目录。任何失败、abort 或超时都不得破坏旧版本，旧版本继续可播或保持下架/缺失状态。
- 服务端必须校验清单路径与文件名，禁止写到书库之外；暂存与书库隔离，仅 commit 时移入。
- `book.json` 由**服务端**从各章 `meta.json` 推导并重算（按 `state=ready` 的章节聚合；`absent`、`uploading`、`off_shelf` 章节不计入）。重算时机包括：commit、删除整本、删除单章、下架、恢复上架。
- 客户端**不单独上传 `book.json`**；客户端只上传白名单章节产物，书级元数据与总时长由服务端推导维护。

## 8. 章内容哈希算法与黄金测试向量

### 8.1 算法

给定章清单 `files`（每项含 `path`、`sha256`、`size`）：

1. 将 `files` 按 `path` 的 ASCII/字典序**升序**排列。
2. 输出**紧凑 JSON 数组**（无空白、无换行、无尾随空格），每个元素字段顺序固定为：
   `{"path":"<字符串>","sha256":"<64位小写十六进制>","size":<非负整数>}`
3. 对该 JSON 字符串的 UTF-8 字节求 SHA-256，输出 64 位小写十六进制字符串，即章内容哈希。

- 参与哈希的文件名只限第 5 节白名单中的 ASCII 名。
- `ContentHash` 由共享包 `internal/publish` 实现；**共享包的契约测试必须断言下面两个黄金向量**，两端 import 同一实现，不各自实现。

### 8.2 黄金测试向量

**向量 0：空清单**

输入：

```json
[]
```

规范化字符串：

```text
[]
```

哈希：

```text
4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945
```

**向量 1：乱序两个文件**

输入（注意顺序与规范化后不同）：

```json
[{"path":"b.txt","sha256":"3e23e8160039594a33894f6564e1b1348bbd7a0088d42c4acb73eeaed59c009d","size":1},{"path":"a.txt","sha256":"ca978112ca1bbdcafac231b39a23dc4da786eff8147c4e72b9807785afee48bb","size":1}]
```

规范化字符串：

```text
[{"path":"a.txt","sha256":"ca978112ca1bbdcafac231b39a23dc4da786eff8147c4e72b9807785afee48bb","size":1},{"path":"b.txt","sha256":"3e23e8160039594a33894f6564e1b1348bbd7a0088d42c4acb73eeaed59c009d","size":1}]
```

哈希：

```text
304711686ed3d8eb2b1426fd7774188d4e765abef14676dfd1578080db9fbcc0
```

## 9. 服务端书库维护 API（维护页 / 维护调用方 → 服务端）

维护 API 供服务端 `/library` 维护页及具备认证的维护调用方使用，使用浏览器认证或 Bearer token（见 1.3）。删除、下架、恢复**不由客户端发起**。

### 9.1 `GET /api/library/admin/books`

列出服务端书库中的所有书与章（含章节状态）。

请求：无请求体。

响应 `200`：

```json
{
  "books": [
    {
      "author": "作者",
      "title": "书名",
      "chapters": [
        {"num": 1, "title": "第一章", "state": "ready", "hash": "304711686ed3d8eb2b1426fd7774188d4e765abef14676dfd1578080db9fbcc0"},
        {"num": 2, "title": "第二章", "state": "uploading", "hash": "4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945"},
        {"num": 3, "title": "第三章", "state": "off_shelf", "hash": "3e23e8160039594a33894f6564e1b1348bbd7a0088d42c4acb73eeaed59c009d"}
      ]
    }
  ]
}
```

- 列出服务端所有已有书与章（含状态为 `uploading`/`ready`/`off_shelf` 的章；`absent` 章不列出）。
- 认证失败返回 **401**。

### 9.2 `POST /api/library/admin/books/{author}/{title}/chapters/{num}/off-shelf`

下架可播章节。请求无请求体。

响应 `200`：

```json
{"state": "off_shelf"}
```

- `ready` → `off_shelf`：文件保留、不可播、不出现在播放页书库列表、可在维护页恢复。
- `uploading` 章节返回 **409** `{"error":"chapter_uploading","detail":[...]}`。
- 书或章节不存在返回 **404**；章节不是 `ready`（且非 `uploading`）时返回 **409**（错误码实现定义）；认证失败 **401**。

### 9.3 `POST /api/library/admin/books/{author}/{title}/chapters/{num}/restore`

恢复已下架章节。请求无请求体。

响应 `200`：

```json
{"state": "ready"}
```

- `off_shelf` → `ready`，并重算 `book.json`。
- 书或章节不存在返回 **404**；章节不是 `off_shelf` 时返回 **409**（其中 `uploading` 使用 `chapter_uploading`，其余错误码实现定义）；认证失败 **401**。

### 9.4 `DELETE /api/library/admin/books/{author}/{title}`

删除整本书。请求无请求体。

成功响应：**204 No Content**（无响应体）。

- 先中止并清理该书所有未完成上传，再删除整本书目录。
- 书不存在返回 **404**；认证失败返回 **401**。

### 9.5 `DELETE /api/library/admin/books/{author}/{title}/chapters/{num}`

删除单章。请求无请求体。

成功响应：**204 No Content**（无响应体）。

- 删除该章文件，章节回到 `absent`，并重算 `book.json`。
- `uploading` 章节返回 **409** `{"error":"chapter_uploading","detail":[...]}`。
- 书或章节不存在返回 **404**；认证失败返回 **401**。

## 10. 按章增量与整本上架规则

- 客户端先调用 `GET /api/publish/books/{author}/{title}` 获取服务端各章状态与哈希，再与本地每章按第 8 节计算的内容哈希比较。
- **按章增量**：只对服务端不存在（`absent`）或内容哈希发生变化的章节发起 `begin` → `PUT` → `commit`；哈希未变化的章节跳过。
- 哈希未变化的 `off_shelf` 章节跳过并**保持 `off_shelf`**，不得因为上架操作恢复上架。
- 新增章节，以及哈希发生变化的章节（包括当前为 `off_shelf` 但内容变化的章节），上传并 commit 通过后状态为 `ready`。
- **整本上架**是由客户端用户显式触发的整本确认动作，不是自动后台同步。客户端只上传满足以下两个条件的章节：
  1. 该章本地四个必需文件（`meta.json`、`audio.mp3`、`cues.json`、`script.txt`）齐全；
  2. 该章当前没有本地生成任务在跑。
- 未生成、生成不完整、生成中或失败且不满足上述条件的章节跳过；服务端保持原状（`absent`、`ready` 或 `off_shelf` 不变）。
- 点击整本上架前，客户端必须先展示可上架/跳过章数摘要（例如“可上架 7/10 章，跳过 3 章”）并等待用户确认；不要求整本全部章节生成完才能上架。
- 上传完成前，服务端状态与播放拒绝行为以本契约第 6 节为准；客户端可在上传结束后重新查询服务端状态。
