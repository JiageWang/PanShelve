package pipeline

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"panshelve/internal/core"
	"panshelve/internal/drives"
	"panshelve/internal/matching"
	"panshelve/internal/metadata"
	"panshelve/internal/models"
	"panshelve/internal/sources"
)

func selectionHasExplicitChoice(sel TransferSelection) bool {
	return sel.AllSeasons || len(sel.Seasons) > 0 || len(sel.SelectedFileIDs) > 0 || sel.ChosenFileID != ""
}

// executeBatchJob 处理多文件转存（剧集按季/全季等），四个阶段与单文件一致，
// 每个文件的落地、刮削、归位状态都写入检查点，可随时取消并从断点恢复。
func executeBatchJob(
	j Job, payload map[string]any, cp *JobCheckpoint, res *sources.Resource,
	adapter drives.Adapter, account *drives.Account, folders drives.HubFolders,
	tempDir string, loadInfo func() (*drives.ShareInfo, error),
) error {
	totalSize := int64(0)
	for i := range cp.Items {
		totalSize += cp.Items[i].Chosen.Size
	}

	// 阶段一：一次性把所选文件转存到 temp，再逐条定位网盘内的真实文件。
	if !stageAtLeast(cp.Stage, StageScraping) {
		if err := checkCancelled(j.ID); err != nil {
			return err
		}
		UpdateJob(j.ID, "running", StageTransferring, 0.05, 0, totalSize, nil, nil)
		pending := []*CheckpointItem{}
		for i := range cp.Items {
			if cp.Items[i].RemoteFile == nil {
				pending = append(pending, &cp.Items[i])
			}
		}
		if len(pending) > 0 && !cp.SaveAttempted {
			info, err := loadInfo()
			if err != nil {
				return err
			}
			ids := make([]string, 0, len(pending))
			for _, it := range pending {
				ids = append(ids, it.Chosen.ID)
			}
			if _, err := retryStage("批量转存", func() (any, error) {
				return adapter.SaveToDrive(info, ids, tempDir, account.Credentials)
			}); err != nil {
				return fmt.Errorf("转存失败: %w", err)
			}
			cp.SaveAttempted = true
			saveCheckpoint(j.ID, payload, *cp)
			// 转存响应可能滚动更新夸克 Cookie，重新读取账号凭据再定位文件。
			if latest := drives.ReloadAccount(account.ID); latest != nil {
				account = latest
			}
			core.LogInfo("Pipeline", "批量转存到 temp 成功", map[string]any{
				"jobId": j.ID, "title": res.Title, "count": len(ids), "tempDir": tempDir,
			})
		}
		if len(pending) > 0 {
			if err := checkCancelled(j.ID); err != nil {
				return err
			}
			locateBatchRemoteFiles(adapter, pending, tempDir, account.Credentials)
			missing := 0
			for _, it := range pending {
				if it.RemoteFile == nil {
					missing++
				}
			}
			if missing > 0 {
				saveCheckpoint(j.ID, payload, *cp)
				return fmt.Errorf("已转存到 temp，但仍有 %d 个文件暂未定位到落地文件，可在任务列表点击「恢复任务」重试定位", missing)
			}
			saveCheckpoint(j.ID, payload, *cp)
		}
		cp.Stage = StageScraping
		saveCheckpoint(j.ID, payload, *cp)
	}

	// 阶段二：TMDB 权威元数据刮削；同一作品只查询一次 TMDB，逐文件补齐季/集信息。
	if err := checkCancelled(j.ID); err != nil {
		return err
	}
	UpdateJob(j.ID, "running", StageScraping, 0.6, 0, totalSize, nil, nil)
	var base *metadata.OrganizeInput
	for i := range cp.Items {
		it := &cp.Items[i]
		if it.OrgInput != nil && it.OrgInput.TmdbOK {
			if base == nil {
				b := *it.OrgInput
				base = &b
			}
			continue
		}
		orgInput := buildBatchOrganizeInput(res, it.Chosen, base, cp.Selection)
		if base == nil && orgInput.TmdbOK {
			b := orgInput
			base = &b
		}
		it.OrgInput = &orgInput
	}
	if base == nil || !base.TmdbOK {
		core.LogWarn("Pipeline", "批量转存未从 TMDB 获取权威元数据，文件保留在 PanShelve/temp",
			map[string]any{"jobId": j.ID, "title": res.Title, "count": len(cp.Items)})
	}
	cp.Stage = StageRenaming
	saveCheckpoint(j.ID, payload, *cp)

	// 阶段三：按 Jellyfin 目录与命名模板重命名、创建目录、移动归位，并按目录写 sidecar。
	org, _ := adapter.(remoteOrganizerAdapter)
	writtenSidecars := map[string]bool{}
	doneBytes := int64(0)
	var lastPath string
	failed := 0
	for i := range cp.Items {
		it := &cp.Items[i]
		if err := checkCancelled(j.ID); err != nil {
			return err
		}
		if it.Done {
			// 修复历史残留：检查点记录了标准目标名，但网盘内实际仍是原始文件名（曾发生重命名失败）
			if org != nil && it.RemoteFile != nil && it.OrgInput != nil && it.OrgInput.TmdbOK {
				if _, expected, perr := metadata.BuildRemotePath(*it.OrgInput); perr == nil && expected != "" &&
					strings.HasSuffix(it.CloudPath, "/"+expected) && !strings.EqualFold(it.RemoteFile.Name, expected) {
					size := it.RemoteFile.Size
					if size <= 0 {
						size = it.Chosen.Size
					}
					probe := &drives.DriveFile{ID: it.RemoteFile.ID, Name: it.RemoteFile.Name, Size: size}
					if _, _, rerr := organizeRemoteFileWithResult(org, account, folders, probe, *it.OrgInput); rerr != nil {
						core.LogWarn("Pipeline", fmt.Sprintf("修复已完成文件命名失败（%s）: %v", it.RemoteFile.Name, rerr))
					} else {
						it.RemoteFile.Name = expected
						saveCheckpoint(j.ID, payload, *cp)
					}
				}
			}
			doneBytes += it.Chosen.Size
			if it.CloudPath != "" {
				lastPath = it.CloudPath
			}
			continue
		}
		tempPath := drives.TempPathFor(folders)
		cloudPath := drives.Label(account.Type) + "/" + tempPath + "/" + it.Chosen.Name
		if it.RemoteFile != nil {
			cloudPath = drives.Label(account.Type) + "/" + tempPath + "/" + it.RemoteFile.Name
		}
		if org != nil && it.RemoteFile != nil && it.OrgInput != nil && it.OrgInput.TmdbOK {
			var folderID string
			var oerr error
			cloudPath, folderID, oerr = organizeRemoteFileWithResult(org, account, folders, it.RemoteFile, *it.OrgInput)
			if oerr != nil {
				// 保留该条未完成状态：任务结束时返回错误，用户点击「恢复任务」只重试失败项
				failed++
				it.CloudPath = cloudPath
				core.LogWarn("Pipeline", fmt.Sprintf("文件 %s 重命名归位失败（已保留检查点，恢复任务可重试）: %v", it.Chosen.Name, oerr))
				saveCheckpoint(j.ID, payload, *cp)
				continue
			}
			if folderID != "" && !strings.Contains(cloudPath, "/"+drives.FolderTemp+"/") && !writtenSidecars[folderID] {
				writtenSidecars[folderID] = true
				sidecar := metadata.SidecarFromOrganizeInput(*it.OrgInput, string(res.MediaType))
				if b, serr := metadata.EncodeSidecar(sidecar); serr == nil {
					if werr := drives.WriteTextFileOverwrite(account.Type, folderID, metadata.SidecarName, string(b), account.Credentials); werr != nil {
						core.LogWarn("Pipeline", fmt.Sprintf("写入网盘同目录元数据失败 %s: %v", sidecar.Title, werr))
					}
				}
			}
		}
		it.CloudPath = cloudPath
		it.Done = true
		doneBytes += it.Chosen.Size
		lastPath = cloudPath
		saveCheckpoint(j.ID, payload, *cp)
		progress := 0.8 + 0.2*float64(i+1)/float64(len(cp.Items))
		UpdateJob(j.ID, "running", StageRenaming, progress, doneBytes, totalSize, nil, stringPtr(cloudPath))
	}
	if failed > 0 {
		saveCheckpoint(j.ID, payload, *cp)
		return fmt.Errorf("有 %d 个文件重命名或归位失败，已完成的文件已保存，点击「恢复任务」可仅重试失败项", failed)
	}

	cp.Stage = StageCompleted
	cp.CloudPath = lastPath
	saveCheckpoint(j.ID, payload, *cp)
	UpdateJob(j.ID, "completed", StageCompleted, 1, totalSize, totalSize, nil, stringPtr(lastPath))
	core.LogInfo("Pipeline", "批量资源已转存到网盘", map[string]any{
		"jobId": j.ID, "title": res.Title, "count": len(cp.Items), "path": lastPath,
	})
	return nil
}

// locateBatchRemoteFiles 在 temp 中按文件名与大小匹配本轮转存的多个文件，避免重复占用同一 fid。
func locateBatchRemoteFiles(adapter drives.Adapter, pending []*CheckpointItem, targetDir string, creds drives.Credentials) {
	for attempt := 0; attempt < 6; attempt++ {
		if attempt > 0 {
			time.Sleep(time.Duration(attempt) * 700 * time.Millisecond)
		}
		files, err := adapter.ListFiles(targetDir, creds)
		if err != nil {
			core.LogWarn("Pipeline", fmt.Sprintf("列举批量转存目录失败（第 %d 次）: %v", attempt+1, err))
			continue
		}
		used := map[string]bool{}
		for _, it := range pending {
			if it.RemoteFile != nil {
				used[it.RemoteFile.ID] = true
			}
		}
		found := 0
		for _, it := range pending {
			if it.RemoteFile != nil {
				found++
				continue
			}
			for k := range files {
				cand := &files[k]
				if cand.IsDir || used[cand.ID] {
					continue
				}
				if looksLikeTransferred(it.Chosen, *cand) {
					copy := *cand
					it.RemoteFile = &copy
					used[cand.ID] = true
					found++
					break
				}
			}
		}
		if found == len(pending) {
			return
		}
	}
}

// mergeResourceTags 把资源级技术标签补到单文件解析结果中。
func mergeResourceTags(tags, resTags models.MediaTags) models.MediaTags {
	if tags.Resolution == "" {
		tags.Resolution = resTags.Resolution
	}
	if tags.Source == "" {
		tags.Source = resTags.Source
	}
	if tags.Codec == "" {
		tags.Codec = resTags.Codec
	}
	if tags.Audio == "" {
		tags.Audio = resTags.Audio
	}
	if tags.HDR == "" {
		tags.HDR = resTags.HDR
	}
	if tags.Language == "" {
		tags.Language = resTags.Language
	}
	return tags
}

// buildBatchOrganizeInput 为批量中的每个文件构造归位输入：
// 首条完整查询 TMDB，其余复用同一作品元数据，仅按文件名/路径补齐季集与规格标签。
func buildBatchOrganizeInput(res *sources.Resource, chosen drives.ShareFile, base *metadata.OrganizeInput, sel *TransferSelection) metadata.OrganizeInput {
	ext := strings.ToLower(filepath.Ext(chosen.Name))
	if ext == "" {
		ext = ".mkv"
	}
	parsed := matching.ParseMediaTitle(firstNonEmpty(chosen.Name, res.RawTitle, res.Title))
	season, episode := detectSeasonEpisode(chosen.Name, chosen.Path)
	if season <= 0 {
		season = parsed.Tags.Season
	}
	if season <= 0 {
		season = 1
	}
	if episode <= 0 {
		episode = parsed.Tags.Episode
	}
	if episode <= 0 {
		episode = 1
	}
	if base != nil && base.TmdbOK && base.MediaType == res.MediaType {
		in := *base
		in.Season, in.Episode = season, episode
		in.Tags = mergeResourceTags(parsed.Tags, res.Tags)
		in.Extension = ext
		if in.MediaType == models.TV {
			if s := metadata.GetTmdbSeason(in.TmdbID, in.Season); s != nil {
				in.SeasonName = s.Name
			}
			in.EpisodeTitle = metadata.GetSeasonEpisodeName(in.TmdbID, in.Season, in.Episode)
		}
		return in
	}
	in := buildOrganizeInput(res, chosen.Name, ext, sel)
	in.Season, in.Episode = season, episode
	if in.TmdbOK && in.MediaType == models.TV {
		if s := metadata.GetTmdbSeason(in.TmdbID, in.Season); s != nil {
			in.SeasonName = s.Name
		}
		in.EpisodeTitle = metadata.GetSeasonEpisodeName(in.TmdbID, in.Season, in.Episode)
	}
	return in
}
