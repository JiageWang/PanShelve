package pipeline

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"panshelve/internal/core"
	"panshelve/internal/db"
	"panshelve/internal/drives"
	"panshelve/internal/matching"
	"panshelve/internal/metadata"
	"panshelve/internal/models"
	"panshelve/internal/sources"
)

var mediaExts = map[string]bool{
	".mkv": true, ".mp4": true, ".avi": true, ".mov": true, ".ts": true, ".wmv": true,
	".m4v": true, ".iso": true, ".zip": true,
}

func payloadStr(m map[string]any, key string) string {
	if v, ok := m[key]; ok && v != nil {
		return fmt.Sprint(v)
	}
	return ""
}

// resolveHubFolders 返回账号转存目录映射；缺失或根目录配置已变更时重建一次。
func resolveHubFolders(account *drives.Account) drives.HubFolders {
	if account == nil {
		return drives.HubFolders{}
	}
	folders := drives.GetHubFolders(account.ID)
	if folders.Valid() && folders.MatchesSettings() {
		return folders
	}
	built, err := drives.EnsureHubFolders(account.ID)
	if err != nil {
		return folders
	}
	return built
}

// resolveHubTempDir 返回账号暂存目录，作为转存落地的暂存目录。
func resolveHubTempDir(account *drives.Account) string {
	return resolveHubFolders(account).Temp
}

func payloadInt(m map[string]any, key string) int64 {
	if v, ok := m[key]; ok && v != nil {
		switch n := v.(type) {
		case float64:
			return int64(n)
		case int64:
			return n
		case int:
			return int64(n)
		case string:
			var x int64
			fmt.Sscanf(n, "%d", &x)
			return x
		}
	}
	return 0
}

func stringPtr(s string) *string { return &s }

const maxStageAttempts = 3

// retryStage 对转存做有限重试，含首次最多尝试 maxStageAttempts 次；
// 账号/配置类错误不做重试。
func retryStage[T any](label string, fn func() (T, error)) (T, error) {
	var out T
	var lastErr error
	attempts := 0
	for ; attempts < maxStageAttempts; attempts++ {
		out, lastErr = fn()
		if lastErr == nil {
			return out, nil
		}
		if isConfigOrAuthError(lastErr.Error()) || attempts+1 >= maxStageAttempts {
			break
		}
		core.LogWarn("Pipeline", fmt.Sprintf("%s 失败，第 %d/%d 次重试: %v", label, attempts+1, maxStageAttempts-1, lastErr))
		time.Sleep(time.Duration(attempts+1) * 400 * time.Millisecond)
	}
	var zero T
	return zero, fmt.Errorf("%s（已尝试 %d 次）: %w", label, attempts+1, lastErr)
}

// ExecuteJob 执行转存链路，划分为「转存中 → 刮削中 → 重命名 → 已完成」四个阶段。
// 每完成一个阶段即把检查点写入 jobs.payload_json；任务中断后可通过「恢复任务」从上次阶段继续，
// 已落地的转存文件与已搜刮的 TMDB 元数据不会重复执行。仅转存，不下载到本地。
func ExecuteJob(j Job) error {
	if j.Type == JobTypeLocalDownload {
		return executeDownloadJob(j)
	}
	payload := j.Payload
	if payload == nil {
		payload = map[string]any{}
	}
	cp := loadCheckpoint(payload)

	var res *sources.Resource
	if j.ResourceID != nil && *j.ResourceID > 0 {
		r, err := sources.GetResource(*j.ResourceID)
		if err != nil {
			return err
		}
		res = &r
	}
	if res == nil {
		shareURL := payloadStr(payload, "shareUrl")
		if shareURL == "" {
			return fmt.Errorf("任务缺少资源链接")
		}
		var parsed *drives.ShareParseResult
		for _, a := range drives.AllAdapters() {
			if p := a.ParseShareUrl(shareURL); p != nil {
				parsed = p
				break
			}
		}
		if parsed == nil {
			return fmt.Errorf("无法识别网盘分享链接: %s", shareURL)
		}
		res = &sources.Resource{
			Title: payloadStr(payload, "title"), RawTitle: payloadStr(payload, "rawTitle"),
			MediaType: models.MediaType(firstNonEmpty(payloadStr(payload, "mediaType"), "movie")),
			DriveType: string(parsed.Drive), ShareURL: shareURL,
			ShareCode: parsed.ShareCode, Passcode: firstNonEmpty(parsed.Passcode, payloadStr(payload, "passcode")),
		}
	}
	if res.Title == "" {
		res.Title = res.RawTitle
	}
	if res.Title == "" {
		res.Title = res.ShareCode
	}
	// 用户在转存前可重新选择媒体类型（电影/剧集），覆盖索引中的猜测类型，
	// 从而决定是否按季分组及归位到 movies/tv。
	selection := selectionFromPayload(payload, res.MediaType)
	if validMediaType(selection.MediaType) {
		res.MediaType = models.MediaType(selection.MediaType)
	}
	// 用户在转存弹窗手动确认的标题 / TMDB ID 必须持久化到检查点，
	// 否则单文件（电影）在「刮削中」阶段会丢失覆盖信息，按原频道标题查询并落入 temp。
	if selection.ManualTitle != "" || selection.TmdbID > 0 || selectionHasExplicitChoice(selection) {
		if cp.Selection == nil || cp.Selection.ManualTitle == "" && cp.Selection.TmdbID == 0 {
			cp.Selection = &selection
		} else {
			if cp.Selection.ManualTitle == "" {
				cp.Selection.ManualTitle = selection.ManualTitle
			}
			if cp.Selection.TmdbID == 0 {
				cp.Selection.TmdbID = selection.TmdbID
			}
		}
	}

	driveType := drives.DriveType(res.DriveType)
	adapter, ok := drives.GetAdapter(driveType)
	if !ok {
		return fmt.Errorf("不支持的网盘类型: %s", res.DriveType)
	}
	var account *drives.Account
	if j.DriveAccountID != nil && *j.DriveAccountID > 0 {
		if a, err := drives.GetAccount(*j.DriveAccountID, true); err == nil {
			account = &a
		}
	}
	if account == nil || account.Type != driveType {
		account, _ = drives.FindAccountByType(driveType)
	}
	if account == nil {
		return fmt.Errorf("未配置 %s 账号，请先在「网盘授权」中添加并登录", drives.Label(driveType))
	}
	// 账号被更换后旧检查点中的 fid 不再有效，从头执行。
	if cp.AccountID > 0 && cp.AccountID != account.ID {
		cp = JobCheckpoint{}
		delete(payload, checkpointKey)
	}
	cp.AccountID = account.ID
	if err := checkCancelled(j.ID); err != nil {
		return err
	}

	folders := resolveHubFolders(account)
	tempDir := folders.Temp
	if tempDir == "" {
		tempDir = "panshelve/" + metadata.SanitizeFilename(res.Title)
	}
	if cp.TempDir == "" {
		cp.TempDir = tempDir
		saveCheckpoint(j.ID, payload, cp)
	}

	var shareInfo *drives.ShareInfo
	loadInfo := func() (*drives.ShareInfo, error) {
		if shareInfo != nil {
			return shareInfo, nil
		}
		share := drives.ParseShareFromURL(driveType, res.ShareURL, res.ShareCode, res.Passcode)
		info, err := adapter.GetShareInfo(share, account.Credentials)
		if err != nil {
			if reason := drives.DeadLinkReasonFromError(err); reason != "" {
				sources.MarkLinkDead(sources.LinkKey(*res), reason)
			}
			return nil, fmt.Errorf("解析分享链接失败（资源可能已失效）: %w", err)
		}
		if res.Stoken != "" {
			info.Stoken = res.Stoken
		}
		if len(info.Files) == 0 {
			return nil, fmt.Errorf("分享中没有可下载的文件")
		}
		shareInfo = info
		return info, nil
	}

	// 批量模式（剧集按季/全季）：解析一次选择并写入检查点，按文件维度推进阶段。
	// 仅 1 个文件时沿用单文件检查点，保持历史任务与断点恢复完全兼容。
	if len(cp.Items) == 0 && selectionHasExplicitChoice(selection) {
		info, err := loadInfo()
		if err != nil {
			return err
		}
		picked := selectTransferFiles(info, res, selection)
		if len(picked) > 1 {
			cp.Selection = &selection
			cp.Items = make([]CheckpointItem, 0, len(picked))
			for _, f := range picked {
				cp.Items = append(cp.Items, CheckpointItem{Chosen: f})
			}
			cp.TempDir = tempDir
			saveCheckpoint(j.ID, payload, cp)
		} else if len(picked) == 1 {
			cp.Chosen = picked[0]
			cp.TempDir = tempDir
			saveCheckpoint(j.ID, payload, cp)
		} else {
			return fmt.Errorf("所选范围内没有可转存的媒体文件")
		}
	}
	if len(cp.Items) > 0 {
		return executeBatchJob(j, payload, &cp, res, adapter, account, folders, tempDir, loadInfo)
	}

	// 阶段一：转存中（解析分享 → 评分择优 → 转存到 temp → 定位真实文件）
	if !stageAtLeast(cp.Stage, StageScraping) {
		if err := checkCancelled(j.ID); err != nil {
			return err
		}
		UpdateJob(j.ID, "running", StageTransferring, 0.05, 0, res.SizeBytes, nil, nil)
		if cp.Chosen.ID == "" {
			info, err := loadInfo()
			if err != nil {
				return err
			}
			// 若用户在转存前从候选文件中手动选择，则只转存该文件；否则按个性化规则择优一个。
			chosen := chosenFileFromPayload(payload)
			if chosen.ID != "" {
				for i := range info.Files {
					if info.Files[i].ID == chosen.ID {
						chosen = info.Files[i]
						break
					}
				}
			} else {
				chosen = pickBestMediaFile(info.Files, res.MediaType, res.Year)
			}
			if chosen.ID == "" {
				return fmt.Errorf("分享中没有可转存的媒体文件")
			}
			cp.Chosen = chosen
			cp.TempDir = tempDir
			saveCheckpoint(j.ID, payload, cp)
		}
		if cp.RemoteFile == nil {
			// 恢复时先检查 temp 中是否已落地该文件，避免重复转存
			remote := locateRemoteFile(adapter, cp.Chosen, cp.TempDir, account.Credentials)
			if remote == nil {
				info, err := loadInfo()
				if err != nil {
					return err
				}
				if err := checkCancelled(j.ID); err != nil {
					return err
				}
				if _, err := retryStage("转存", func() (any, error) {
					return adapter.SaveToDrive(info, []string{cp.Chosen.ID}, cp.TempDir, account.Credentials)
				}); err != nil {
					cp.SaveAttempted = true
					saveCheckpoint(j.ID, payload, cp)
					return fmt.Errorf("转存失败: %w", err)
				}
				cp.SaveAttempted = true
				saveCheckpoint(j.ID, payload, cp)
				// 转存响应可能已滚动更新夸克 Cookie，重新读取账号凭据再定位文件。
				if latest := drives.ReloadAccount(account.ID); latest != nil {
					account = latest
					shareInfo = nil
				}
				remote = locateRemoteFile(adapter, cp.Chosen, cp.TempDir, account.Credentials)
			}
			if remote == nil {
				return fmt.Errorf("已转存到 temp，但暂未定位到落地文件，可在任务列表点击「恢复任务」重试定位")
			}
			core.LogInfo("Pipeline", "转存成功", map[string]any{"jobId": j.ID, "title": res.Title, "file": cp.Chosen.Name, "tempDir": cp.TempDir})
			core.LogInfo("Pipeline", "已定位转存文件", map[string]any{"jobId": j.ID, "shareFid": cp.Chosen.ID, "myFid": remote.ID, "name": remote.Name})
			cp.RemoteFile = remote
		}
		UpdateJob(j.ID, "running", StageScraping, 0.5, 0, cp.Chosen.Size, nil, nil)
		cp.Stage = StageScraping
		saveCheckpoint(j.ID, payload, cp)
	}

	// 阶段二：刮削中（仅从 TMDB 拉取权威元数据）
	if err := checkCancelled(j.ID); err != nil {
		return err
	}
	UpdateJob(j.ID, "running", StageScraping, 0.6, 0, cp.Chosen.Size, nil, nil)
	needScrape := cp.OrgInput == nil || !cp.OrgInput.TmdbOK ||
		(cp.Selection != nil && cp.Selection.TmdbID > 0 && cp.OrgInput.TmdbID != cp.Selection.TmdbID)
	if needScrape {
		ext := strings.ToLower(filepath.Ext(cp.Chosen.Name))
		if ext == "" {
			ext = ".mkv"
		}
		sel := cp.Selection
		if sel == nil || sel.ManualTitle == "" && sel.TmdbID == 0 {
			// 兼容历史检查点：从任务 payload 中恢复用户手动确认的元数据
			s := selectionFromPayload(payload, res.MediaType)
			if cp.Selection == nil {
				cp.Selection = &s
			} else {
				cp.Selection.ManualTitle = firstNonEmpty(cp.Selection.ManualTitle, s.ManualTitle)
				if cp.Selection.TmdbID == 0 {
					cp.Selection.TmdbID = s.TmdbID
				}
			}
			sel = cp.Selection
		}
		orgInput := buildOrganizeInput(res, cp.Chosen.Name, ext, sel)
		if !orgInput.TmdbOK {
			core.LogWarn("Pipeline", fmt.Sprintf("未从 TMDB 获取到权威元数据，文件保留在 %s（请在设置中配置 TMDB API Key 后重新扫描/归位，不会根据文件名臆造目录）", drives.TempPathFor(folders)),
				map[string]any{"jobId": j.ID, "title": res.Title})
		}
		cp.OrgInput = &orgInput
	}
	UpdateJob(j.ID, "running", StageRenaming, 0.8, 0, cp.Chosen.Size, nil, nil)
	cp.Stage = StageRenaming
	saveCheckpoint(j.ID, payload, cp)

	// 阶段三：重命名（按命名模板重命名、创建目录、移动归位）
	if err := checkCancelled(j.ID); err != nil {
		return err
	}
	cloudPath := drives.Label(account.Type) + "/" + drives.TempPathFor(folders) + "/" + cp.RemoteFile.Name
	organized := false
	if cp.OrgInput != nil && cp.OrgInput.TmdbOK {
		if org, ok := adapter.(remoteOrganizerAdapter); ok {
			var folderID string
			var oerr error
			cloudPath, folderID, oerr = organizeRemoteFileWithResult(org, account, folders, cp.RemoteFile, *cp.OrgInput)
			if oerr != nil {
				return fmt.Errorf("云端重命名归位失败（文件已转存到 temp，点击「恢复任务」重试）: %w", oerr)
			}
			organized = folderID != "" && !strings.Contains(cloudPath, "/"+drives.FolderTemp+"/")
			// 转存归位后把刮削到的元数据一并写入对应文件夹，媒体库展示时优先读取该文件。
			if organized {
				sidecar := metadata.SidecarFromOrganizeInput(*cp.OrgInput, string(res.MediaType))
				if b, serr := metadata.EncodeSidecar(sidecar); serr == nil {
					if werr := drives.WriteTextFileOverwrite(account.Type, folderID, metadata.SidecarName, string(b), account.Credentials); werr != nil {
						core.LogWarn("Pipeline", fmt.Sprintf("写入网盘同目录元数据失败 %s: %v", sidecar.Title, werr))
					}
				}
			}
		}
	}

	if err := checkCancelled(j.ID); err != nil {
		return err
	}
	cp.CloudPath = cloudPath
	cp.Stage = StageCompleted
	saveCheckpoint(j.ID, payload, cp)
	UpdateJob(j.ID, "completed", StageCompleted, 1, cp.Chosen.Size, cp.Chosen.Size, nil, stringPtr(cloudPath))
	core.LogInfo("Pipeline", "资源已转存到网盘", map[string]any{"jobId": j.ID, "path": cloudPath, "file": cp.Chosen.Name})
	return nil
}

// looksLikeTransferred 严格判断 temp 中的文件是否就是本次转存落地的文件。
// 绝不能因为目录里只有一个旧文件就把它当成新转存结果，否则会用历史文件冒充本次任务。
func looksLikeTransferred(chosen drives.ShareFile, got drives.DriveFile) bool {
	name := strings.ToLower(filepath.Base(got.Name))
	want := strings.ToLower(filepath.Base(chosen.Name))
	if name == "" || want == "" {
		return false
	}
	if chosen.Size > 0 && got.Size > 0 && got.Size != chosen.Size {
		return false // 转存不会改变媒体文件体积，体积不同即不是同一文件
	}
	if name == want {
		return true
	}
	wantExt := filepath.Ext(want)
	gotExt := filepath.Ext(name)
	wantStem := strings.TrimSuffix(want, wantExt)
	gotStem := strings.TrimSuffix(name, gotExt)
	// 网盘自动去重："xxx (1).mkv"
	if strings.HasPrefix(gotStem, wantStem+" (") && strings.HasSuffix(gotStem, ")") {
		return true
	}
	if chosen.Size <= 0 || got.Size != chosen.Size {
		return false
	}
	if strings.HasPrefix(gotStem, wantStem) || strings.HasPrefix(wantStem, gotStem) {
		return true
	}
	// 仅当扩展名一致且主名称前缀高度重合时才接受被网盘改名的同体积文件
	if gotExt == wantExt {
		n := min(len(wantStem), len(gotStem), 10)
		if n >= 4 && strings.EqualFold(wantStem[:n], gotStem[:n]) {
			return true
		}
	}
	return false
}

// locateRemoteFile 在转存目标目录中列举并严格匹配本次转存落地的真实文件（轮询等待异步落盘最终一致性）。
// 只有在拿到自己网盘内的 fid 后才允许调用 GetDownloadUrl。
func locateRemoteFile(adapter drives.Adapter, chosen drives.ShareFile, targetDir string, creds drives.Credentials) *drives.DriveFile {
	for attempt := 0; attempt < 6; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * 700 * time.Millisecond)
		}
		files, err := adapter.ListFiles(targetDir, creds)
		if err != nil {
			core.LogWarn("Pipeline", fmt.Sprintf("列举转存目录失败（第 %d 次）: %v", attempt+1, err))
			continue
		}
		for i := range files {
			if files[i].IsDir {
				continue
			}
			if looksLikeTransferred(chosen, files[i]) {
				return &files[i]
			}
		}
	}
	core.LogWarn("Pipeline", "转存目录中未定位到与本次选择匹配的文件", map[string]any{
		"chosenName": chosen.Name, "chosenSize": chosen.Size, "tempDir": targetDir,
	})
	return nil
}

// buildOrganizeInput 以 TMDB 为唯一权威元数据来源构造归位输入。
// 标题、年份、原名、季名、集名全部来自 TMDB；季/集号仅用于定位 TMDB 季集信息，
// 音视频技术标签（分辨率/片源/编码等）仅作为模板可选变量，不参与作品命名风格。
// 未命中 TMDB 时 TmdbOK=false，调用方应把文件保留在 temp，不根据文件名臆造目录。
func buildOrganizeInput(res *sources.Resource, chosenName, ext string, overrides ...*TransferSelection) metadata.OrganizeInput {
	var sel *TransferSelection
	if len(overrides) > 0 {
		sel = overrides[0]
	}
	manualTitle := ""
	if sel != nil {
		manualTitle = strings.TrimSpace(sel.ManualTitle)
	}
	parsed := matching.ParseMediaTitle(firstNonEmpty(chosenName, res.RawTitle, res.Title))
	tags := parsed.Tags
	if tags.Resolution == "" {
		tags.Resolution = res.Tags.Resolution
	}
	if tags.Source == "" {
		tags.Source = res.Tags.Source
	}
	if tags.Codec == "" {
		tags.Codec = res.Tags.Codec
	}
	if tags.Audio == "" {
		tags.Audio = res.Tags.Audio
	}
	if tags.HDR == "" {
		tags.HDR = res.Tags.HDR
	}
	if tags.Language == "" {
		tags.Language = res.Tags.Language
	}
	season, episode := parsed.Tags.Season, parsed.Tags.Episode
	if season <= 0 {
		season = 1
	}
	if episode <= 0 {
		episode = 1
	}
	in := metadata.OrganizeInput{
		MediaType: res.MediaType, Title: firstNonEmpty(res.Title, parsed.CleanTitle),
		Year: res.Year, Season: season, Episode: episode,
		Tags: tags, Extension: ext,
	}
	if in.Year == 0 {
		in.Year = parsed.Year
	}
	// 频道文案常为「名称：XXX 描述：...」或带书名号/方括号，先提取干净的标题候选再向 TMDB 查询。
	candidates := organizeTitleCandidates(firstNonEmpty(res.RawTitle, res.Title), chosenName, parsed.CleanTitle, in.Title)
	if manualTitle != "" {
		in.Title = manualTitle
		candidates = append([]string{manualTitle}, candidates...)
	}
	scrapeTMDB := func(typ string) {
		// 用户已确认具体 TMDB 作品时直接按 ID 拉取权威元数据，不再做模糊匹配。
		if sel != nil && sel.TmdbID > 0 {
			if tmdb := metadata.GetTmdbByID(sel.TmdbID, typ); tmdb != nil {
				applyTmdbToInput(&in, tmdb)
			}
			return
		}
		for i, cand := range candidates {
			if cand == "" || len([]rune(cand)) > 60 {
				continue
			}
			if tmdb := metadata.SearchTmdb(cand, typ, in.Year); tmdb != nil {
				applyTmdbToInput(&in, tmdb)
				return
			}
			if i >= 2 {
				break
			}
		}
	}
	switch res.MediaType {
	case models.Movie:
		scrapeTMDB("movie")
	case models.TV:
		scrapeTMDB("tv")
		if in.TmdbOK {
			if s := metadata.GetTmdbSeason(in.TmdbID, in.Season); s != nil {
				in.SeasonName = s.Name
			}
			in.EpisodeTitle = metadata.GetSeasonEpisodeName(in.TmdbID, in.Season, in.Episode)
		}
	}
	return in
}

func applyTmdbToInput(in *metadata.OrganizeInput, tmdb *metadata.TmdbMedia) {
	in.Title, in.OriginalName, in.Year, in.TmdbID, in.TmdbOK = tmdb.Title, tmdb.OriginalName, tmdb.Year, tmdb.ID, true
	in.Overview, in.PosterPath, in.Rating = tmdb.Overview, tmdb.PosterPath, tmdb.VoteAverage
}

var (
	organizeNameField = regexp.MustCompile(`(?:名称|片名|标题)\s*[:：]\s*([^，。,\s描述剧情简介]{2,60})`)
	organizeBookTitle = regexp.MustCompile(`《([^》]{2,60})》`)
	organizeBracket   = regexp.MustCompile(`[【\[]([^】\]]{2,60})[】\]]`)
)

func organizeTitleCandidates(raws ...string) []string {
	out := []string{}
	seen := map[string]bool{}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	// 优先「名称：」字段与书名号《》，其次主标题清洗结果，最后方括号/【】标签
	for _, raw := range raws {
		for _, m := range organizeNameField.FindAllStringSubmatch(raw, -1) {
			add(m[1])
		}
		for _, m := range organizeBookTitle.FindAllStringSubmatch(raw, -1) {
			add(m[1])
		}
	}
	for _, raw := range raws {
		for _, m := range organizeBracket.FindAllStringSubmatch(raw, -1) {
			add(m[1])
		}
	}
	for _, raw := range raws {
		if pt := matching.PrimaryTitle(raw); pt != "" {
			add(pt)
		}
		add(strings.TrimSpace(raw))
	}
	return out
}

// organizeRemoteFile 按 Jellyfin 规范与用户配置的标准化命名模板渲染实际路径：
// 1) 在 temp 内按模板文件名重命名；2) 在分类根目录（movies/tv）下逐级创建模板目录；
// 3) 把文件移动到最终目录。重命名或移动失败只记录告警，不阻断转存完成；fid 保持不变。
// 仅当元数据确实来自 TMDB（TmdbOK）时才归位，保证风格统一。
// 返回最终可供展示的网盘路径。
// remoteOrganizerAdapter 组合网盘列举与重命名/移动能力，便于断点恢复时判断文件是否已归位。
type remoteOrganizerAdapter interface {
	drives.RemoteOrganizer
	ListFiles(dirID string, creds drives.Credentials) ([]drives.DriveFile, error)
}

// folderEnsurer 供单测注入目录创建行为；生产适配器走 drives.EnsureFolderIn。
type folderEnsurer interface {
	EnsureFolder(name, parentID string, creds drives.Credentials) (string, error)
}

func organizeRemoteFile(org remoteOrganizerAdapter, account *drives.Account, folders drives.HubFolders, remote *drives.DriveFile, in metadata.OrganizeInput) string {
	cloudPath, _ := organizeRemoteFileWithSidecar(org, account, folders, remote, in)
	return cloudPath
}

// organizeRemoteFileWithSidecar 在 organizeRemoteFile 基础上额外返回归位后的网盘目录 ID，
// 供转存流程把元数据 sidecar 写入媒体同目录。
func organizeRemoteFileWithSidecar(org remoteOrganizerAdapter, account *drives.Account, folders drives.HubFolders, remote *drives.DriveFile, in metadata.OrganizeInput) (string, string) {
	cloudPath, folderID, err := organizeRemoteFileWithResult(org, account, folders, remote, in)
	if err != nil {
		core.LogWarn("Pipeline", fmt.Sprintf("云端重命名归位失败（文件保留在 temp，可在任务列表点击「恢复任务」重试）: %v", err))
	}
	return cloudPath, folderID
}

// organizeRemoteFileWithResult 执行重命名与归位，并把失败原因返回给调用方：
// 重命名失败时绝不移动文件，避免以原始文件名污染最终季目录；
// 若目标目录已有同体积但名称未规范的文件（历史重命名失败残留），就地补重命名完成自愈。
func organizeRemoteFileWithResult(org remoteOrganizerAdapter, account *drives.Account, folders drives.HubFolders, remote *drives.DriveFile, in metadata.OrganizeInput) (string, string, error) {
	tempPath := drives.TempPathFor(folders)
	cloudPath := func(name string) string {
		return drives.Label(account.Type) + "/" + tempPath + "/" + name
	}
	if !in.TmdbOK {
		return cloudPath(remote.Name), "", nil
	}
	dirs, newName, err := metadata.BuildRemotePath(in)
	if err != nil || newName == "" {
		if err != nil {
			core.LogWarn("Pipeline", fmt.Sprintf("命名模板渲染失败（保留在 temp）: %v", err))
		}
		return cloudPath(remote.Name), "", nil
	}
	// 1) 在对应分类根目录下按 Jellyfin 规范逐级创建作品/季文件夹
	parent := folders.FolderForMedia(string(in.MediaType))
	if parent == "" || parent == folders.Temp {
		parent = folders.Root
	}
	for _, seg := range dirs {
		if seg == "" {
			continue
		}
		var next string
		var err error
		if fe, ok := org.(folderEnsurer); ok {
			next, err = fe.EnsureFolder(seg, parent, account.Credentials)
		} else {
			next, err = drives.EnsureFolderIn(account.Type, seg, parent, account.Credentials)
		}
		if err != nil {
			return cloudPath(remote.Name), "", fmt.Errorf("创建网盘归位目录 %s 失败: %w", seg, err)
		}
		parent = next
	}
	categoryDir := folders.CategoryRoot(string(in.MediaType))
	rel := strings.Join(append(append([]string{}, dirs...), newName), "/")
	finalPath := drives.Label(account.Type) + "/" + categoryDir + "/" + rel

	// 断点恢复幂等 + 历史残留自愈：检查目标目录
	if files, err := org.ListFiles(parent, account.Credentials); err == nil {
		for i := range files {
			if files[i].IsDir {
				continue
			}
			if strings.EqualFold(files[i].Name, newName) {
				core.LogInfo("Pipeline", "目标文件已归位（断点恢复跳过重复移动）", map[string]any{"fid": files[i].ID, "path": finalPath})
				return finalPath, parent, nil
			}
		}
		// 历史重命名失败会把原名文件直接移动到季目录，这里按同体积 + 同扩展名就地补重命名
		for i := range files {
			if files[i].IsDir || !strings.EqualFold(filepath.Ext(files[i].Name), filepath.Ext(newName)) {
				continue
			}
			if remote.Size > 0 && files[i].Size == remote.Size {
				if err := org.RenameFile(files[i].ID, newName, account.Credentials); err != nil {
					return cloudPath(remote.Name), "", fmt.Errorf("修复已归位文件名称失败: %w", err)
				}
				core.LogInfo("Pipeline", "已修复历史未规范命名的已归位文件", map[string]any{"fid": files[i].ID, "name": newName})
				return finalPath, parent, nil
			}
		}
	}

	// 2) 在 temp 目录内按模板文件名重命名；若 temp 已有同名同体积的规范命名文件（重复转存/历史残留），
	// 直接归位那份，避免夸克持续返回 HTTP 400 "file is doloading[存在同名文件]" 导致永远重试失败。
	if adopted, aerr := adoptTempNameConflict(org, account, folders, newName, remote.Size, parent, finalPath, remote.ID); adopted {
		return finalPath, parent, nil
	} else if aerr != nil {
		return cloudPath(remote.Name), "", fmt.Errorf("网盘文件移动归位失败: %w", aerr)
	}
	if !strings.EqualFold(newName, remote.Name) {
		if err := org.RenameFile(remote.ID, newName, account.Credentials); err != nil {
			// 异步落盘可能在列举后才出现同名文件，再检查一次并直接归位已规范命名的那份
			if adopted, aerr := adoptTempNameConflict(org, account, folders, newName, remote.Size, parent, finalPath, remote.ID); adopted {
				return finalPath, parent, nil
			} else if aerr != nil {
				return cloudPath(remote.Name), "", fmt.Errorf("网盘文件移动归位失败: %w", aerr)
			}
			return cloudPath(remote.Name), "", fmt.Errorf("网盘文件重命名失败: %w", err)
		}
		remote.Name = newName
	}
	// 3) 从 temp 移动到最终目录（模板无目录段时移动到分类根目录）
	if err := org.MoveFile(remote.ID, parent, account.Credentials); err != nil {
		return cloudPath(remote.Name), "", fmt.Errorf("网盘文件移动归位失败: %w", err)
	}
	core.LogInfo("Pipeline", "云端文件已按命名模板重命名归位", map[string]any{"fid": remote.ID, "name": remote.Name, "dir": categoryDir + "/" + strings.Join(dirs, "/")})
	return finalPath, parent, nil
}

// adoptTempNameConflict 检查 temp 中是否已存在与目标命名完全一致且体积相同的文件。
// 重复转存或上次中断恢复会在共享 temp 目录留下同一作品的多个副本；夸克对同目录同名文件
// 重命名会返回 HTTP 400 "file is doloading[存在同名文件]"，此时直接归位已规范命名的那份即可。
// 返回 (true, nil) 表示已归位，(false, err) 表示移动失败，其余情况为 (false, nil)。
func adoptTempNameConflict(org remoteOrganizerAdapter, account *drives.Account, folders drives.HubFolders,
	newName string, size int64, parent, finalPath, duplicateID string) (bool, error) {
	if folders.Temp == "" || parent == "" {
		return false, nil
	}
	files, err := org.ListFiles(folders.Temp, account.Credentials)
	if err != nil {
		return false, nil
	}
	for i := range files {
		f := files[i]
		if f.IsDir || !strings.EqualFold(f.Name, newName) {
			continue
		}
		if size > 0 && f.Size > 0 && f.Size != size {
			continue
		}
		if err := org.MoveFile(f.ID, parent, account.Credentials); err != nil {
			return false, err
		}
		core.LogInfo("Pipeline", "temp 目录已存在同名同体积文件，直接归位已规范命名的文件（多余副本保留在 temp）", map[string]any{
			"fid": f.ID, "name": f.Name, "dir": finalPath, "duplicate": duplicateID,
		})
		return true, nil
	}
	return false, nil
}

func nullInt64(p *int64) any {
	if p == nil {
		return nil
	}
	return *p
}

func extractLargestMedia(zipPath, destDir string) (string, error) {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return "", err
	}
	defer r.Close()
	var best *zip.File
	for _, f := range r.File {
		if f.FileInfo().IsDir() || !mediaExts[strings.ToLower(filepath.Ext(f.Name))] {
			continue
		}
		if best == nil || f.UncompressedSize64 > best.UncompressedSize64 {
			best = f
		}
	}
	if best == nil {
		return "", fmt.Errorf("压缩包内未找到媒体文件")
	}
	name := metadata.SanitizeFilename(filepath.Base(best.Name))
	out := filepath.Join(destDir, "extracted_"+name)
	rc, err := best.Open()
	if err != nil {
		return "", err
	}
	defer rc.Close()
	f, err := os.Create(out)
	if err != nil {
		return "", err
	}
	defer f.Close()
	_, err = io.Copy(f, rc)
	return out, err
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// isConfigOrAuthError 判断失败是否属于账号/配置/凭据问题。
// 这类错误换任何资源都不会成功，必须跳过自愈，否则会无限拉新任务并冲击在线频道。
func isConfigOrAuthError(errText string) bool {
	s := strings.ToLower(errText)
	for _, kw := range []string{
		"未配置", "请先", "请登录", "授权", "登录态", "凭据", "cookie", "token",
		"账号失效", "账号无效", "不支持的网盘", "api key", "媒体库路径", "permission denied", "unauthorized",
	} {
		if strings.Contains(s, kw) {
			return true
		}
	}
	return false
}

// TrySelfHeal 在资源失效/转存或下载失败时，自动搜索评分最高的可用替代资源
func TrySelfHeal(failed Job) {
	settings := db.GetSettings()
	if !settings.Scheduler.Enabled {
		return
	}
	errText := ""
	if failed.Error != nil {
		errText = *failed.Error
	}
	if isConfigOrAuthError(errText) {
		core.LogWarn("SelfHeal", "失败原因为账号或配置问题，跳过自动重选", map[string]any{"jobId": failed.ID, "error": errText})
		return
	}
	limit := settings.Scheduler.AutoRetryLimit
	if limit > maxJobRetries {
		limit = maxJobRetries
	}
	if limit < 0 {
		limit = 0
	}
	depth := int(payloadInt(failed.Payload, "healDepth"))
	if failed.RetryCount >= limit || depth >= limit {
		core.LogWarn("SelfHeal", "达到最大自动重试次数，停止重选", map[string]any{"jobId": failed.ID, "retryCount": failed.RetryCount, "depth": depth})
		return
	}
	keyword := payloadStr(failed.Payload, "query")
	mediaType := models.MediaType(payloadStr(failed.Payload, "mediaType"))
	originTitle := keyword
	originYear := 0
	if failed.ResourceID != nil {
		if r, err := sources.GetResource(*failed.ResourceID); err == nil {
			if keyword == "" {
				keyword = r.Title
			}
			if r.Title != "" {
				originTitle = r.Title
			}
			originYear = r.Year
			if mediaType == "" {
				mediaType = r.MediaType
			}
		}
	}
	keyword = sources.NormalizeSearchKeyword(keyword)
	if keyword == "" {
		return
	}
	if originTitle == "" {
		originTitle = keyword
	}
	items, err := sources.SearchResources(sources.SearchParams{
		Keyword: keyword, MediaType: mediaType, Online: true, Limit: 30,
	})
	if err != nil {
		core.LogWarn("SelfHeal", "重选资源搜索失败: "+err.Error())
		return
	}
	// 必须与原作品同类型、标题高度相关且年份接近，绝不静默切换成别的作品。
	var candidate *models.Resource
	bestRel := 0.0
	for i := range items {
		if failed.ResourceID != nil && items[i].ID == *failed.ResourceID {
			continue
		}
		if mediaType != "" && items[i].MediaType != mediaType {
			continue
		}
		rel := matching.TitleRelevance(originTitle, items[i].RawTitle)
		if rel < 0.75 {
			continue
		}
		if originYear > 0 && items[i].Year > 0 && (items[i].Year-originYear > 1 || originYear-items[i].Year > 1) {
			continue
		}
		if candidate == nil || rel > bestRel || (rel == bestRel && items[i].Score > candidate.Score) {
			candidate = &items[i]
			bestRel = rel
		}
	}
	if candidate == nil {
		core.LogWarn("SelfHeal", "未找到与原作品匹配的替代资源，跳过自动切换", map[string]any{"keyword": keyword, "originTitle": originTitle})
		return
	}
	// 自愈不新建任务：复用原记录，仅切换替代资源与状态并累计失败次数，
	// 保证「一个任务始终一条记录」，保留用户手动标题、TMDB ID 与选集等字段。
	payload := map[string]any{
		"query": keyword, "mediaType": string(mediaType), "autoHealedFrom": failed.ID,
		"healDepth": depth + 1,
	}
	for _, k := range []string{"title", "tmdbId", "season", "episode", "preview", "selectedFiles", "localRoot", "localPath", "accountId"} {
		if v, ok := failed.Payload[k]; ok {
			payload[k] = v
		}
	}
	if _, err := resetJob(failed.ID, failed.Type, candidate.ID, nullInt64Ptr(failed.DriveAccountID), payload, true); err != nil {
		core.LogError("SelfHeal", "自动切换替代资源失败: "+err.Error())
		return
	}
	core.LogInfo("SelfHeal", "已自动切换替代资源并重试原任务", map[string]any{"jobId": failed.ID, "resource": candidate.RawTitle, "relevance": bestRel})
}

func nullInt64Ptr(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}
