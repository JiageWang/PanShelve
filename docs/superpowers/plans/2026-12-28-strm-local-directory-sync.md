# STRM 本地双目录导出与定时同步 Implementation Plan

> **历史计划（部分已作废）**：2026-12-29 参照 LitePan 模式恢复播放网关，`.strm` 内容写入带签名的稳定播放地址（自动取运行地址与端口，无需配置对外基址）；M3U 与网盘挂载根路径相关步骤已失效，详见 `README.md`。

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 用电影/剧集两个独立本地目录导出媒体库有效资源的 `.strm` 文件树（按当前 Jellyfin 目录与命名模板），定时同步更新，并在设置页移除 M3U 地址、移除媒体根目录示例框。

**Architecture:** 统一 `strm.BuildPlan` 作为唯一数据源（有效网盘扫描 + 模板渲染），`strm.SyncLocal` 负责原子写入与 fail-safe 清理，`main.go` 的 cron 与事件总线驱动自动同步，API + React 设置页提供手动同步与状态展示。

**Tech Stack:** Go 1.x / SQLite / `robfig/cron/v3` / React + TypeScript + Vite + Tailwind CSS.

**Spec:** `docs/superpowers/specs/2026-12-28-strm-directory-export-design.md`

## Global Constraints

- `Strm.LocalMovieRoot` / `Strm.LocalTVRoot` 均使用 `db.CleanLocalPathRoot` 清洗；空字符串表示该类不导出。
- `Strm.SyncCron` 空值回落 `"30 */2 * * *"`；`strm.enabled == false` 时停止本地同步，不自动删除已导出文件。
- 本地导出只写 `.strm` 文本文件与必要目录；只删除内容含 `/api/strm/play?` 的 PanShelve 生成文件；禁止路径穿越。
- 任一网盘目录列举失败 → 本轮写入已成功枚举条目但**跳过删除清理**，错误记录在 `SyncResult.Errors`。
- 前端改动后必须执行 `npm run build` 才能通过 `go run .` 看到新界面（`main.go` 使用 `//go:embed all:web/dist`）。
- 所有 Go 文件保持 `gofmt` 格式；测试先行（红→绿）；每任务结束运行相关包测试。

## Review Focus

- 网盘接口瞬时失败时不能把暂时列举失败的作品原有 `.strm` 删除 → Task 3 测试 `TestSyncLocalSkipsCleanupOnListError`。
- 无效账号 / 旧网盘根目录的媒体库残留不能导出成死链 → Task 2 测试 `TestBuildPlanFiltersInvalidItems`。
- 渲染文件名冲突（同一目录多版本、改名模板后撞名）不能互相覆盖 → Task 2 测试 `TestBuildPlanStandardNamingAndCollision`。
- 剧集季/集号解析失败不能产出 `S01E` 畸形文件名 → Task 2 测试 `TestBuildPlanStandardNamingAndCollision` 覆盖。
- 本地目录中的用户自有 `.strm` 与路径穿越输入不能被误删或越界写入 → Task 3 测试 `TestSyncLocalWritesUpdatesAndCleansStale`。

---

### Task 1: 配置字段与 BaseURL nil 安全

**Files:**
- Modify: `internal/db/db.go`
- Modify: `internal/strm/strm.go`
- Test: `internal/strm/sync_test.go`（新增，先写配置相关用例）

**Interfaces:**
- Consumes: `db.CleanLocalPathRoot(string) string`, `db.DefaultSettings()`, `db.SaveSettings(Settings) error`
- Produces: `db.StrmConfig.LocalMovieRoot`, `LocalTVRoot`, `SyncCron`；`strm.BaseURL(*http.Request) string`（支持 `r == nil`）

- [ ] **Step 1: 写失败测试**

在 `internal/strm/sync_test.go` 中新增 `TestStrmLocalConfigNormalization`：
- 设置 `Strm.LocalMovieRoot = "D:\\Media\\strm\\movies\\"`, `LocalTVRoot = "/media/strm/tv/"`, `SyncCron = ""`；
- `db.SaveSettings` 后断言 `LocalMovieRoot == "D:/Media/strm/movies"`、`LocalTVRoot == "/media/strm/tv"`、`SyncCron == "30 */2 * * *"`；
- 设置相对路径 `"relative/dir"` 与 UNC `"//server/share"` 后断言清洗为 `""`；
- `BaseURL(nil)` 在 `config.C.PublicBaseURL = "http://10.0.0.5:9090"` 时返回该地址，空值时返回 `http://127.0.0.1:<port>`。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test -count=1 ./internal/strm -run TestStrmLocalConfigNormalization`
Expected: 编译失败（字段不存在）或断言失败。

- [ ] **Step 3: 实现配置与 BaseURL**

在 `db.StrmConfig` 增加三字段及 json tag；`DefaultSettings()` 填充 `SyncCron: "30 */2 * * *"`；`SaveSettings`（及 `GetSettings` 读取路径）对两个本地目录调用 `CleanLocalPathRoot`、空 `SyncCron` 回落默认值；`strm.BaseURL` 在 `r == nil` 时跳过请求相关读取直接进入回退地址。

- [ ] **Step 4: 运行测试确认通过**

Run: `go test -count=1 ./internal/strm ./internal/db`
Expected: PASS

- [ ] **Step 5: 提交**

`git add internal/db/db.go internal/strm/strm.go internal/strm/sync_test.go && git commit -m "config: add strm local movie/tv roots and sync cron"`

---

### Task 2: 统一 BuildPlan 有效资源过滤与规范命名

**Files:**
- Modify: `internal/strm/plan.go`
- Modify: `internal/medialib/scan.go`
- Test: `internal/strm/plan_test.go`（新增）

**Interfaces:**
- Consumes: `matching.ParseMediaTitle(string) matching.ParsedTitle`, `metadata.RenderNamingTemplate(models.MediaType, string, metadata.OrganizeInput) ([]string, string)`, `metadata.JellyfinFolderDirs(metadata.OrganizeInput) []string`, `drives.StripCategoryRoot`, `medialib.IsHidden`
- Produces:
  - `strm.Entry` 新增 `AccountID int64`、`Category string`；`StrmPath` 改为相对分类根路径（无 `movies/`、`tv/` 前缀）；`StrmName` 为按当前模板渲染的规范 `.strm` 文件名。
  - `strm.BuildPlan(cacheKey string, season int, baseURL string) ([]Entry, error)` 保持签名。
  - `strm.BuildAllEntries(baseURL string) (entries []Entry, errs []string, err error)` 枚举全部有效媒体库条目；`errs` 非空表示存在列举失败（供 Task 3 fail-safe）。
  - `strm.CollectEntries(items []medialib.MediaItem, baseURL string) ([]Entry, []string)` 供单测注入。

- [ ] **Step 1: 写失败测试**

`internal/strm/plan_test.go` 新增：
1. `TestBuildPlanStandardNamingAndCollision`：
   - 电影 `沙丘 (2024)`，网盘文件 `沙丘.2024.2160p.BluRay.mkv` + `poster.jpg`，默认模板 `{title}.{year}.{resolution}` → `StrmPath = "沙丘 (2024)/沙丘.2024.2160p.strm"`、`StrmName = "沙丘.2024.2160p.strm"`；
   - 两个不同 ID 但同模板渲染结果的文件 → 第二个后缀 `_2`，不覆盖；
   - 剧集 `怪奇物语 (2016)` Season 01，文件 `怪奇物语.2160p.S01E01.mkv` + `怪奇物语.2160p.S01E02.mkv`， seasons_json 含 `episodes` 官方集名 → `StrmPath = "怪奇物语 (2016)/Season 01/怪奇物语.2160p.S01E01.strm"`；
   - 无法解析季/集的文件不生成 `.strm`。
2. `TestBuildPlanFiltersInvalidItems`：
   - 构造无效账号状态的条目、旧根目录（不在 `StripCategoryRoot` 范围）条目、隐藏条目、正常条目各一；
   - `BuildAllEntries` 仅返回正常条目；且列举失败时 `errs` 非空。
3. `TestExportZipKeepsCategoryPrefix`：ZIP 内文件名仍以 `movies/`、`tv/` 开头。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test -count=1 ./internal/strm -run 'TestBuildPlan|TestExportZip'`
Expected: FAIL

- [ ] **Step 3: 实现计划统一渲染**

`BuildPlan` / `CollectEntries` / `BuildAllEntries`：
- 过滤：`medialib.ListWith("all", "", true)`、`!medialib.IsHidden`、`drives.GetAccount(it.AccountID, true)` 成功且 `Status == "ok"`、`drives.StripCategoryRoot(it.FolderPath, drives.GetHubFolders(it.AccountID))` 返回分类与 `it.Category` 一致、适配器存在。
- 列举目标目录：剧集按 `it.Seasons`（`s.FolderID`，`s.Season` 升序），电影按 `it.ParentID`；过滤 `f.IsDir`、`strmMediaExts`、`genericFolder` 目录段。
- 每文件：`matching.ParseMediaTitle(f.Name)` 得 Tags/Season/Episode；剧集季号取季目录 `s.Season`，集号取解析值，找不到时按 `SeasonInfo.Episodes[].FileName` 反查；`EpisodeTitle` 取官方集名；季节/集号均 ≤0 时跳过并记录错误。
- `metadata.RenderNamingTemplate(mt, tpl, in)` 渲染文件名（`.mkv` → `.strm`）；`metadata.JellyfinFolderDirs(in)` 渲染目录段，拼 `StrmPath = path.Join(dirs..., strmName)`；同目录内重名追加 `_2`、`_3`（按 `f.ID` 排序确定顺序）。
- `ExportZip` 写 `e.Category + "/" + e.StrmPath`。
- `medialib.ScanContext` 结束前发布 `core.Bus.Publish("medialib", map[string]any{"action": "scan_complete", "result": res})`（仅在实际执行扫描后发布一次；避免与 API handler 重复触发无妨，同步有防抖）。

- [ ] **Step 4: 运行测试确认通过**

Run: `go test -count=1 ./internal/strm ./internal/medialib`
Expected: PASS（并按需更新既有测试断言）

- [ ] **Step 5: 提交**

`git add internal/strm/plan.go internal/strm/plan_test.go internal/medialib/scan.go && git commit -m "strm: standardize naming and filter invalid media entries"`

---

### Task 3: 本地双目录同步引擎

**Files:**
- Create: `internal/strm/sync.go`
- Test: `internal/strm/sync_test.go`

**Interfaces:**
- Consumes: `strm.BuildAllEntries(baseURL)`, `strm.SafeJoinLocal(root, rel)`, `writeFileAtomic`, `db.GetSettings().Strm`
- Produces:
  - `type SyncResult struct { Added, Updated, Removed, Scanned int; Errors []string; ElapsedMs int64 }`
  - `func SyncLocal(baseURL string) (SyncResult, error)`
  - `func SyncStatus() map[string]any`（含 `lastSyncAt`, `lastResult`）

- [ ] **Step 1: 写失败测试**

`internal/strm/sync_test.go` 新增：
1. `TestSyncLocalWritesUpdatesAndCleansStale`：
   - 分别配置 `LocalMovieRoot`、`LocalTVRoot` 到 `t.TempDir()`；
   - 首次同步断言电影与剧集 `.strm` 落在各自根目录的规范路径下，内容为 `PlayURL`；
   - 修改网盘文件名/命名模板再同步 → 旧规范名 `.strm` 删除、新文件生成；
   - 在电影目录放入用户自有 `.strm`（不含 `/api/strm/play?`）→ 同步后仍存在；
   - 尝试非法 `StrmPath`（含 `..`）→ 拒绝写入根目录之外。
2. `TestSyncLocalSkipsCleanupOnListError`：
   - fakeAdapter 对某一作品返回列举错误；
   - 在该作品目录预置一个由 PanShelve 生成的 `.strm`；
   - 同步后断言 `len(result.Errors) > 0` 且该 `.strm` **未被删除**，其余正常作品文件已写入。
3. `TestSyncLocalRequiresRoot`：两个目录皆空时返回明确错误。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test -count=1 ./internal/strm -run TestSyncLocal`
Expected: FAIL

- [ ] **Step 3: 实现同步引擎**

`SyncLocal`：
- 检查 `Enabled()`（关闭则返回错误/提示），两个根目录皆空返回错误；
- `syncMu.TryLock()` 防重入（占用中返回明确结果）；
- 调 `BuildAllEntries(baseURL)`，按 `Category` 选根目录并用 `SafeJoinLocal` 计算目标路径；内容相等跳过，否则 `MkdirAll` + `writeFileAtomic`；
- 仅当 `len(errs) == 0` 时执行清理：遍历两个已配置根目录的 `.strm`，不在目标集且含 `/api/strm/play?` 则删除；自底向上删空目录（不删根目录本身）；
- 记录 `SyncStatus` 内存快照；错误写 `core.LogWarn("Strm", ...)`。

- [ ] **Step 4: 运行测试确认通过**

Run: `go test -count=1 ./internal/strm`
Expected: PASS

- [ ] **Step 5: 提交**

`git add internal/strm/sync.go internal/strm/sync_test.go && git commit -m "strm: add local movie/tv directory sync with fail-safe cleanup"`

---

### Task 4: 定时与事件触发

**Files:**
- Modify: `main.go`
- Test: `internal/strm/sync_test.go`（触发条件可通过配置与状态验证；手动运行 `go vet ./...` 编译验证）

**Interfaces:**
- Consumes: `strm.SyncLocal`, `strm.SyncStatus`, `strm.BaseURL`, `strm.Enabled`, `db.GetSettings().Strm`
- Produces: `startScheduler()` 注册 `strmSync` 任务，启动补跑一次，设置/`medialib.scan_complete` 事件 2 秒防抖触发。

- [ ] **Step 1: 写失败测试**

在 `internal/strm/sync_test.go` 新增 `TestSyncTriggerEligibility`：
- 提取纯函数 `strm.SyncNeeded(s db.Settings) bool`（`s.Scheduler.Enabled && s.Strm.Enabled && (LocalMovieRoot != "" || LocalTVRoot != "")`）；
- 断言：双目录空→false；仅电影目录→true；`Strm.Enabled=false`→false；`Scheduler.Enabled=false`→false。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test -count=1 ./internal/strm -run TestSyncTriggerEligibility`
Expected: FAIL

- [ ] **Step 3: 实现定时与事件接线**

`main.go startScheduler()`：`desired["strmSync"] = s.Strm.SyncCron`（仅 `strm.SyncNeeded(s)` 为真时注册）；`jobs["strmSync"] = func() { _, _ = strm.SyncLocal(strm.BaseURL(nil)) }`；`startScheduler` 末尾若 `SyncNeeded` 则 `go strm.SyncLocal(strm.BaseURL(nil))`；`core.Bus.Subscribe("settings", ...)` 与 `core.Bus.Subscribe("medialib", func(e any) { if action=="scan_complete" { scheduleSync() } })`，`scheduleSync` 用 2 秒防抖 + 异步执行。

- [ ] **Step 4: 运行测试与静态检查**

Run: `go test -count=1 ./internal/strm && go vet ./...`
Expected: PASS

- [ ] **Step 5: 提交**

`git add main.go internal/strm/sync.go internal/strm/sync_test.go && git commit -m "scheduler: run strm local sync on cron and scan completion"`

---

### Task 5: API 与设置页改造

**Files:**
- Modify: `internal/api/server.go`
- Modify: `internal/api/handlers_strm.go`
- Modify: `web/src/pages/Settings.tsx`
- Test: `internal/api/handlers_strm_test.go`（新增）

**Interfaces:**
- Consumes: `strm.SyncLocal`, `strm.SyncStatus`, `strm.BaseURL`
- Produces: `POST /api/strm/sync`（guard）、`GET /api/strm/sync/status`（guard）。

- [ ] **Step 1: 写失败测试**

`internal/api/handlers_strm_test.go` 新增 `TestStrmSyncEndpoints`：
- 未登录访问两个接口返回 401；
- 已登录（或按现有测试 helper）调用 `POST /api/strm/sync` 在未配置目录时返回 400，配置后返回 `added/updated/removed` 字段；
- `GET /api/strm/sync/status` 返回 `lastSyncAt` / `localMovieRoot` / `localTVRoot`。

- [ ] **Step 2: 运行测试确认失败**

Run: `go test -count=1 ./internal/api -run TestStrmSyncEndpoints`
Expected: FAIL

- [ ] **Step 3: 实现 API**

`server.go` 注册两条路由（均 `guard`）；`handleStrmSync` 调 `strm.SyncLocal(strm.BaseURL(r))`，错误用 `errResponse`；`handleStrmSyncStatus` 返回 `strm.SyncStatus()` + 当前两个目录。

- [ ] **Step 4: 改造设置页**

`web/src/pages/Settings.tsx`：
- 「媒体根目录与本地映射」删除 `mappingPreview` 调用与示例框 div，`LOCAL_MAPPINGS` 去掉 `example` 字段；
- 「strm 常驻服务」改为「strm 本地目录」：删除 `serviceInfo`/`copiedService`/`resettingToken`/`confirmReset`/`copyServiceUrl`/`resetPlaylistToken`/`ConfirmDialog` 相关 M3U 地址卡片、复制按钮、令牌重置与警告；加入 `strmSyncBusy`、`strmSyncStatus` state 与 `loadSyncStatus`、`syncNow`；
- 保留精简开关 `strm.enabled`（说明 `.strm` 文件播放依赖此服务）；两列输入 `strm.localMovieRoot` / `strm.localTVRoot`（placeholder `/media/movies`、`/media/tv`）；`strm.syncCron` 输入 +「立即同步」按钮 + 上次同步摘要；折叠高级项保留 `strm.baseUrl` 输入（说明写入 `.strm` 的播放服务地址）；
- 移除文件顶部未使用的 import（`Link2`、`KeyRound`、`ShieldAlert`、`ConfirmDialog` 等按实际保留）。

- [ ] **Step 5: 验证 API 与前端构建**

Run: `go test -count=1 ./internal/api && npm run build && npm run typecheck`
Expected: PASS

- [ ] **Step 6: 提交**

`git add internal/api/server.go internal/api/handlers_strm.go internal/api/handlers_strm_test.go web/src/pages/Settings.tsx && git commit -m "ui: replace m3u settings with local strm directory sync"`

---

### Task 6: 全量验证与真实配置回归

**Files:** 无新增源码；验证 `web/dist` 产物与真实 `data/app.db` 副本。

- [ ] **Step 1: 全量检查**

Run: `go vet ./... && go test -count=1 ./... && npm run build && npm run typecheck`
Expected: 全部通过；`gofmt` 无真实差异（排除 CRLF）。

- [ ] **Step 2: 真实页面与同步验证**

用真实 `data/app.db` 副本启动临时服务（独立端口与临时数据目录，绝不修改真实库），通过 API 设置两个本地 strm 目录到临时目录，调用 `POST /api/strm/sync`，检查生成的 `.strm` 目录树、命名、内容与播放签名；用 Chrome headless 检查设置页无 M3U 地址、无示例框、390px 无横向溢出。

- [ ] **Step 3: 提交构建产物（若 `web/dist` 纳入版本控制）**

仅当 `git status` 显示 `web/dist` 被跟踪时提交更新，否则跳过。
