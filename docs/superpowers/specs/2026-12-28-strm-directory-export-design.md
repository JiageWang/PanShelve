# 本地 STRM 映射目录导出与定时同步设计

> **历史文档（部分已作废）**：2026-12-29 参照 LitePan 模式恢复 `/api/strm/play` 播放网关（HMAC 签名 + Range 代理 + 直链缓存），`.strm` 内容写入带签名的稳定播放地址，播放地址自动取运行地址与端口（无需配置对外基址 / PUBLIC_BASE_URL）；M3U 播放列表、导出 ZIP、网盘发布与「网盘挂载根路径」已移除。现行说明以 `README.md` 为准。

日期：2026-12-28

## 意图与原因

现有 strm 常驻服务在设置页以 M3U 播放列表地址为主，媒体库详情的「保存到本地」走的是真实文件下载目录 `paths.localMovieRoot / localTVRoot`。用户明确**不需要再设置 M3U 地址**，只需要把 `.strm` 文件自动保存到本地目录，供 Emby / Jellyfin 直接挂载读取；同时希望「媒体根目录与本地映射」去掉示例预览框，降低视觉复杂度。

PanShelve 根据有效网盘扫描结果自动维护该本地目录，并把当前标准化目录与命名规范同步到 `.strm` 文件名上。`.strm` 文件内部仍写入带 HMAC 签名的 `/api/strm/play` 播放地址（该服务是本地 `.strm` 能播放的前提，但不再向用户展示 M3U 订阅地址）。

## 目标

1. 在设置页分别配置**电影、剧集两个独立本地 strm 目录**（`strm.localMovieRoot`、`strm.localTVRoot`），各自留空表示该类不导出；设置页**不再展示 M3U 播放列表地址、复制按钮、令牌重置**。
2. 以「有效网盘扫描得到的媒体库资源」为数据源，按当前目录规范与命名模板导出两棵 `.strm` 目录树：
   - `<localMovieRoot>/{片名 (年份)}/<当前电影命名模板>.strm`
   - `<localTVRoot>/{剧名 (年份)}/Season XX/<当前剧集命名模板>.strm`
3. 定时扫描更新：新增、改名、内容变化、删除失效条目；也支持设置变更与手动「立即同步」。
4. 安全：仅清理 PanShelve 生成的 `.strm`，不触碰用户自有文件；严格防止路径穿越与越界删除。
5. 设置页「媒体根目录与本地映射」移除示例预览输入框，只保留根目录输入与简短说明。

## 非目标 / 反目标

- 不下载真实视频文件，不改动网盘中的任何文件。
- 不改变 `paths.localMovieRoot / localTVRoot`（那是「保存到本地」真实文件下载用）。
- 不修改已签发 `.strm` 的 HMAC 签名协议与 `/api/strm/play` 播放链路；旧 M3U 接口保留兼容，但不再在界面中暴露。
- 不自动删除用户放进映射目录里的非 PanShelve 文件。

## 约束

- 本地目录必须由运行 PanShelve 的主机可写；Docker 部署需要挂载对应卷（设置页提示）。
- 命名模板只管文件名，目录层级固定由 Jellyfin 规范（`metadata.JellyfinFolderDirs`）生成。
- 媒体库条目可能来自多个网盘账号、且存在历史残留；「有效」必须有明确判定，不能把失效账号/旧根目录的条目导出成死链。
- 同步过程可能耗时（需列举网盘目录），必须防并发重入、单个作品失败不影响整批。

## 方案对比

| 方案 | 做法 | 取舍 |
|---|---|---|
| A 单一本地根目录 | 新增 `strm.localRoot`，其下 `movies/` + `tv/` 两个子根 | 字段少、与现有 ZIP 导出结构一致 |
| B 电影/剧集两个独立目录（**已选**） | 新增 `strm.localMovieRoot` + `strm.localTVRoot` | 分别对接 Emby/Jellyfin 的电影库与剧集库，可按类独立启停；与 `paths.localMovieRoot/localTVRoot` 同形态但职责分离 |
| C 复用 `paths.localMovieRoot/localTVRoot` | 不新增配置 | 与真实文件下载混在同一目录，用户文件与 `.strm` 互相污染 |

用户最终选择 B。`Entry.StrmPath` 统一为**相对分类根**的规范路径（不含 `movies/`、`tv/` 前缀）；ZIP 导出时前置 `movies/` 或 `tv/` 保持原有压缩包结构，本地同步时按分类选用对应根目录。

## 设计与实现要点

### 1. 配置与校验（`internal/db/db.go`）

- `StrmConfig` 新增 `LocalMovieRoot string `json:"localMovieRoot"``、`LocalTVRoot string `json:"localTVRoot"``、`SyncCron string `json:"syncCron"``。
- `DefaultSettings()`：两个本地目录均为 `""`，`SyncCron: "30 */2 * * *"`（排在默认频道扫描 `0 */2 * * *` 之后）。
- `db.SaveSettings` 中对两个本地目录复用 `CleanLocalPathRoot`（支持 POSIX `/media/strm` 与 Windows `D:/Media/strm`，拒绝相对路径、UNC、控制字符、文件系统根）。
- `Strm.SyncCron` 为空时回落默认值；非法 cron 由调度器记警告并跳过（沿用现有行为）。

### 2. 有效资源判定与 STRM 计划统一（`internal/strm/plan.go`）

引入统一的 `BuildPlan` 输出规则，供播放列表、TREE、ZIP、本地目录导出共用：

- 数据源：`medialib.ListWith(category, "", true)`（仅已刮削，具备 TMDB 标题/年份/季集元数据）。
- 有效性过滤（对每个条目）：
  1. `drives.GetAccount(it.AccountID, true)` 成功且账号 `Status` 为 `ok`（或凭据非空且未禁用），适配器存在；
  2. `drives.StripCategoryRoot(it.FolderPath, drives.GetHubFolders(it.AccountID))` 成功且返回分类与 `it.Category` 一致，防止旧根目录/越界条目混入；
  3. `!medialib.IsHidden(it.CacheKey)`；
  4. 实时列举对应网盘目录，仅保留 `strmMediaExts` 媒体文件，跳过 `extras/sample/subtitles/字幕/花絮` 等通用非正片目录（与 `medialib.collectMediaFiles` 一致）。列举失败的记录到错误列表并跳过该条目，不中断整批。
- 目录与文件名渲染：
  - 用 `matching.ParseMediaTitle(fileName)` 解析网盘文件名得到 `Tags`（分辨率/片源/编码/音频/HDR）与 `Season/Episode`；对剧集，季号优先取季目录 `s.Season`，集号取解析结果（无法解析时回退 `SeasonInfo.Episodes[].FileName` 匹配）；`EpisodeTitle` 从 `SeasonInfo.Episodes` 取官方集名。
  - 以 `metadata.RenderNamingTemplate(mt, namingTemplate, OrganizeInput)` 渲染文件名，去掉视频扩展名后追加 `.strm`。电影用 `settings.Naming.Movie`，剧集用 `settings.Naming.TV`。
  - 目录由 `metadata.JellyfinFolderDirs` 渲染（电影 `{title} ({year})`，剧集 `{title} ({year})/Season XX`），不带 `movies/` / `tv/` 前缀；当 `RenderNamingTemplate` 产生的目录段与当前 `it.FolderPath` 相对段不一致时，以当前规范为准。
  - 同一目录内渲染名冲突时追加 `_2`、`_3` 短后缀（按网盘文件 ID 排序保证确定性），避免覆盖不同文件。
  - `Entry` 增加/保留 `AccountID`、`Category`，供本地导出识别与播放列表复用；`StrmPath` 从原来的网盘绝对路径（`/PanShelve/movies/...`）统一改为**相对分类根的规范路径**（`沙丘 (2024)/沙丘.2024.2160p.strm`）。ZIP 导出时前置 `movies/` 或 `tv/` 保持既有结构；TREE、播放列表同步受益；`Publish` 仍用 `FolderID + StrmName` 写网盘。
  - 保留 `StrmName(fileName)` 纯工具函数以兼容旧调用/测试，但 `BuildPlan` 不再直接以网盘原文件名作为 `.strm` 名。

### 3. 本地目录同步引擎（新增 `internal/strm/sync.go`）

- `SyncResult`：`Added / Updated / Removed / Scanned / Errors []string / ElapsedMs`。
- `SyncLocal(baseURL string) (SyncResult, error)`：
  1. 读取 `db.GetSettings().Strm.LocalMovieRoot` 与 `LocalTVRoot`；两者皆空返回明确错误「未配置本地 strm 映射目录」；仅配置一类时只同步该类。
  2. 互斥锁 `syncMu` 防重入（定时、设置变更、手动按钮并发触发时安全跳过或排队）。
  3. 枚举全部有效 `Entry`，按 `e.Category` 选取对应根目录，计算 `SafeJoinLocal(root, e.StrmPath)`；校验每一段不含非法字符/`..`/NUL，绝不写出根目录之外。
  4. 内容 = `e.URL + "\n"`；若目标文件已存在且内容一致则跳过；否则 `os.MkdirAll` + `writeFileAtomic` 写入（复用现有原子写）。
  5. 清理阶段：对每个已配置的根目录，遍历其下所有 `.strm` 文件，凡不在本次目标集合内且内容为 PanShelve 生成（含 `/api/strm/play?`）的文件删除；随后自底向上删除变空的目录（仅删导出子目录，不删根目录本身）。用户自有 `.strm`（不含签名播放地址）保留。**若本轮存在列举失败，整批跳过清理**（见审查决定 1）。
  6. 单个条目错误累积到 `Errors`，不中断其余条目；记录最后一次同步结果（时间、数量、错误摘要）到内存，供设置页展示。
- `SyncStatus()` 返回内存状态；`ClearServiceCache()` 在媒体库/账号变更时仍负责播放列表缓存失效。

### 4. 定时与事件触发（`main.go`）

- 不新增 `SchedulerConfig` 字段：复用 `StrmConfig.SyncCron`，由 `main.go startScheduler()` 的 `reload()` 读取 `db.GetSettings().Strm.SyncCron`。
- `desired["strmSync"] = s.SyncCron`，仅在 `scheduler.Enabled && strm.Enabled() && (s.Strm.LocalMovieRoot != "" || s.Strm.LocalTVRoot != "")` 时注册；任务函数 `func() { _, _ = strm.SyncLocal(strm.BaseURL(nil)) }`（`BaseURL(nil)` 在有 `BaseURL`/`PUBLIC_BASE_URL` 时正确；若无自定义地址，需要允许 `BaseURL` 接受 nil 请求并回退 `127.0.0.1:<port>`）。
- 订阅 `core.Bus` 的 `settings` 与 `medialib.scan_complete` 事件：设置或媒体库扫描完成后异步触发一次同步（带 2 秒防抖），使更改即时生效，而不必等到 Cron。
- 服务启动时若已配置任一本地目录，异步执行一次同步，避免重启后目录滞后。

### 5. API 与设置页（`internal/api/handlers_strm.go`、`web/src/pages/Settings.tsx`）

- `POST /api/strm/sync`（需登录 guard）：手动触发同步，返回 `SyncResult`。
- `GET /api/strm/sync/status`（需登录 guard）：返回上次同步时间、文件数、错误数、当前两个本地目录。
- 设置页将原「strm 常驻服务」改为「**strm 本地目录**」区块，移除 M3U 地址卡片、复制按钮、令牌重置按钮与令牌安全警告；保留一个精简的播放服务开关与折叠的「自定义访问地址」（仅用于写入 `.strm` 文件，Docker/反代场景）。新区块结构：
  - 顶部说明：自动将媒体库有效资源导出为本地 `.strm` 文件树，供 Emby / Jellyfin 直接挂载；
  - 两列「本地电影 strm 目录」「本地剧集 strm 目录」输入框（placeholder `/media/movies`、`/media/tv`），一行简短说明各自留空即不导出该类、Docker 需挂载卷；
  - 「同步周期 Cron」输入框（默认 `30 */2 * * *`）+「立即同步」按钮 + 上次同步结果摘要；
  - 折叠高级项「自定义访问地址」（即 `strm.baseUrl`，说明它是写入 `.strm` 的播放服务地址）。
- 设置页「媒体根目录与本地映射」区块：删除本地根目录下的「示例：...」预览框（及其 `mappingPreview` 辅助函数与 `example` 字段），只保留网盘根目录、本地根目录输入与简短提示文字，减少视觉层次。
- 保持设置页简洁风格，不新增二级菜单或弹窗。

### 6. 测试（测试先行）

- `internal/strm/plan_test.go` / `sync_test.go`：
  - 命名模板渲染与目录规范（含剧集季集、重名避让、非视频过滤、无效账号/旧根目录过滤）；
  - 本地目录新增/更新/清理失效、用户自有 `.strm` 保留、路径穿越拒绝、未配置目录报错；
  - 单条目网盘列举失败不影响其余条目。
- 更新既有 `TestServiceInfoPlaylistAndSwitch`、`TestLocalMappingAndSave` 等断言以匹配新的 `StrmPath` 与命名规则。

## 独立审查补充决定（实现者明确取以下默认）

1. **列举部分失败 → 整批跳过清理（fail-safe）**：只要本轮有任意账号/作品目录列举失败，仍写入已成功枚举的 `.strm`，但**不执行删除清理**，并把失败记入 `Errors`。避免网盘接口抖动导致有效条目被误删。
2. **事件触发只听完成事件**：只订阅 `medialib` 的 `scan_complete`（`scan_progress` 不触发，避免半更新状态同步）；在 `medialib.ScanContext` 完成时补发 `scan_complete`，覆盖定时/API 所有扫描入口。
3. **`Entry.StrmName` 统一为渲染后的规范名**：`Publish` / `SaveLocal` / `/api/strm/file` 也随之使用规范名（网盘内 `.strm` 同样遵循当前命名模板），不再保留原网盘文件名；重名避让后缀保证确定性。
4. **`strm.enabled=false` 时停止本地同步**：总开关优先；已导出的 `.strm` 不自动删除以免误删，设置页提示「关闭期间已导出文件无法播放」。
5. **无自定义 `BaseURL` / `PUBLIC_BASE_URL`**：手动同步按当前请求 Host 推导；定时同步回退 `127.0.0.1:<port>` 并记录一次警告，提示配置可访问的对外地址。
6. **剧集季/集号均无法解析**：跳过该媒体文件并记录警告，不生成 `S01E` 之类畸形名称。

## 留给实现者的自由裁量

- `BaseURL(nil)` 的 nil 处理与内部缓存键细节。
- 同步触发防抖的具体毫秒数（建议 2s）与错误日志格式。
- 前端摘要文案与图标，遵循现有设计令牌与组件风格。
