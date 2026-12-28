package medialib

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"panshelve/internal/core"
	"panshelve/internal/db"
	"panshelve/internal/drives"
	"panshelve/internal/matching"
	"panshelve/internal/metadata"
)

const sidecarName = metadata.SidecarName

var mediaExts = map[string]bool{
	".mkv": true, ".mp4": true, ".avi": true, ".mov": true, ".ts": true, ".wmv": true,
	".m4v": true, ".iso": true,
}

var genericFolder = map[string]bool{
	"extras": true, "sample": true, "samples": true,
	"subtitles": true, "字幕": true, "花絮": true,
}

var reTitleBracket = regexp.MustCompile(`[《【\[]([^》】\]]{2,60})[》】\]]`)

// Scan 扫描所有已绑定网盘账号的媒体根目录（与转存目录一致）：
// 优先读取媒体同目录的元数据 sidecar，仅对缺失缓存的条目执行在线搜刮，
// 并将结果持久化到本地媒体库与网盘媒体同目录。
func Scan(force bool) (ScanResult, error) {
	return ScanContext(context.Background(), force)
}

// ScanContext 支持请求取消的媒体库扫描，供 HTTP 处理器透传 r.Context()。
func ScanContext(ctx context.Context, force bool) (ScanResult, error) {
	return scanWith(ctx, scanOptions{Force: force, MaxFile: 400, MaxDeep: 5})
}

func scanWith(ctx context.Context, opt scanOptions) (ScanResult, error) {
	start := time.Now()
	res := ScanResult{Errors: []string{}}
	budget := 200
	opt.SidecarBudget = &budget
	opt.BudgetMu = &sync.Mutex{}
	accounts, err := drives.ListAccounts(true)
	if err != nil {
		return res, err
	}
	res.Accounts = len(accounts)
	core.Bus.Publish("medialib", map[string]any{"action": "scan_start", "accounts": len(accounts), "force": opt.Force})
	seen := map[string]bool{}     // 本次在当前媒体根目录下实际发现的缓存键
	prunable := map[string]bool{} // 成功完成列举的「账号:分类」，仅这些范围允许清理失效条目
	for _, acc := range accounts {
		if ctx.Err() != nil {
			break
		}
		adapter, ok := drives.GetAdapter(acc.Type)
		if !ok {
			continue
		}
		folders := drives.GetHubFolders(acc.ID)
		// 仅扫描与当前媒体根目录一致的目录映射；目录映射过期时先重建，
		// 重建失败则跳过该账号，避免媒体库扫描到与转存目录不一致的旧路径。
		if !folders.Valid() || !folders.MatchesSettings() {
			if acc.Credentials.Cookie() == "" {
				continue
			}
			f, ferr := drives.EnsureHubFolders(acc.ID)
			if ferr != nil {
				res.Errors = append(res.Errors, fmt.Sprintf("%s 媒体目录未就绪: %v", acc.Name, ferr))
				continue
			}
			folders = f
		}
		categories := []struct {
			cat  string
			dir  string
			root string
		}{
			{"movie", "movies", folders.Movie},
			{"tv", "tv", folders.TV},
		}
		for _, c := range categories {
			if c.dir == "" || c.root == "" {
				continue
			}
			files, ferr := collectMediaFiles(ctx, adapter, c.root, "", 0, opt, acc.Credentials)
			if ferr != nil {
				res.Errors = append(res.Errors, fmt.Sprintf("%s %s: %v", acc.Name, c.cat, ferr))
				continue
			}
			prunable[fmt.Sprintf("%d:%s", acc.ID, c.cat)] = true
			for _, group := range groupWorks(files) {
				if ctx.Err() != nil {
					break
				}
				// 已由用户从媒体库删除的条目直接跳过，避免重复在线搜刮与复活
				if IsHidden(groupCacheKey(acc.ID, c.cat, group)) {
					continue
				}
				item, src, serr := buildItem(acc, c.cat, group, opt.Force)
				if serr != nil {
					res.Errors = append(res.Errors, fmt.Sprintf("%s %s: %v", acc.Name, item.Title, serr))
					continue
				}
				if err := Upsert(item); err != nil {
					res.Errors = append(res.Errors, fmt.Sprintf("保存元数据失败 %s: %v", item.Title, err))
					continue
				}
				seen[item.CacheKey] = true
				res.Found++
				core.Bus.Publish("medialib", map[string]any{
					"action": "scan_progress", "found": res.Found, "scraped": res.Scraped,
					"sidecar": res.Sidecar, "kept": res.Kept, "title": item.Title,
				})
				switch src {
				case itemFromSidecar:
					res.Sidecar++
				case itemFromScrape:
					res.Scraped++
					writeSidecar(acc, item)
				case itemKeptOld:
					res.Kept++
				default:
					res.Cached++
				}
			}
		}
	}
	// 按当前媒体根目录扫描完成后，清理已不在扫描范围内的失效媒体库条目；
	// 请求被取消时不清理，避免仅扫描了一部分就误删未扫到的作品。
	if ctx.Err() == nil {
		res.Removed = pruneStaleItems(seen, prunable)
	}
	res.Elapsed = time.Since(start).Milliseconds()
	core.Bus.Publish("medialib", map[string]any{"action": "scan_complete", "result": res})
	return res, nil
}

// pruneStaleItems 清理扫描范围内已失效的媒体库记录（如切换媒体根目录后遗留的旧条目、
// 网盘上已被删除的作品）。仅删除本次成功列举的账号与分类下的条目，且只移除本地媒体库记录，
// 不触碰网盘中的任何文件；列举失败的分类会被排除，避免网络异常导致误删。
func pruneStaleItems(seen map[string]bool, prunable map[string]bool) int {
	if db.DB == nil || len(prunable) == 0 {
		return 0
	}
	rows, err := db.DB.Query("SELECT cache_key, account_id, category FROM media_library")
	if err != nil {
		return 0
	}
	var stale []string
	for rows.Next() {
		var key, category string
		var accountID int64
		if rows.Scan(&key, &accountID, &category) != nil {
			continue
		}
		if !prunable[fmt.Sprintf("%d:%s", accountID, category)] || seen[key] {
			continue
		}
		stale = append(stale, key)
	}
	_ = rows.Close()
	removed := 0
	for _, key := range stale {
		if _, err := db.DB.Exec("DELETE FROM media_library WHERE cache_key = ?", key); err == nil {
			removed++
		}
	}
	if removed > 0 {
		core.LogInfo("MediaLib", fmt.Sprintf("扫描完成，清理 %d 条失效媒体记录", removed))
		core.Bus.Publish("medialib", map[string]any{"action": "scan_progress", "removed": removed})
	}
	return removed
}

type collectedFile struct {
	ID       string
	Name     string
	Size     int64
	ParentID string
	RelDir   string            // 相对分类根目录的路径，如 "沙丘 (2021)/Season 01"
	Sidecar  *metadata.Sidecar // 所在文件夹内的元数据 sidecar（优先于本地缓存/在线刮削）
}

type workGroup struct {
	RelKey     string // 分组相对路径
	FolderName string
	ParentID   string
	Files      []collectedFile
}

var (
	reSeasonDir     = regexp.MustCompile(`(?i)(?:season|s)\s*(\d{1,2})`)
	reEpisodeTag    = regexp.MustCompile(`(?i)(?:^|[._\s-])s(\d{1,2})[._\s-]*e(\d{1,3})(?:[._\s-]|$)`)
	reAltEpisodeTag = regexp.MustCompile(`(?i)(?:^|[._\s-])(\d{1,2})x(\d{1,3})(?:[._\s-]|$)`)
)

type dirTask struct {
	dirID  string
	relDir string
	depth  int
}

// takeSidecarBudget 并发安全地消费 sidecar 读取预算。
func takeSidecarBudget(opt scanOptions) bool {
	if opt.SidecarBudget == nil {
		return true
	}
	if opt.BudgetMu != nil {
		opt.BudgetMu.Lock()
		defer opt.BudgetMu.Unlock()
	}
	if *opt.SidecarBudget <= 0 {
		return false
	}
	*opt.SidecarBudget--
	return true
}

// collectMediaFiles 使用有界并发 BFS 列举网盘目录，替代原先串行 DFS 逐目录等待网络 I/O。
func collectMediaFiles(ctx context.Context, adapter drives.Adapter, dirID, relDir string, depth int,
	opt scanOptions, creds drives.Credentials) ([]collectedFile, error) {
	if ctx.Err() != nil || depth > opt.MaxDeep {
		return nil, nil
	}
	const maxDirWorkers = 6
	tasks := make(chan dirTask, maxDirWorkers*4)
	var (
		mu      sync.Mutex
		out     []collectedFile
		rootErr error
		pending atomic.Int32
		wg      sync.WaitGroup
	)
	pending.Store(1)
	tasks <- dirTask{dirID: dirID, relDir: relDir, depth: depth}

	for i := 0; i < maxDirWorkers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for task := range tasks {
				if ctx.Err() != nil {
					if pending.Add(-1) == 0 {
						close(tasks)
					}
					continue
				}
				list, err := adapter.ListFiles(task.dirID, creds)
				if err != nil {
					if task.depth == depth {
						mu.Lock()
						if rootErr == nil {
							rootErr = err
						}
						mu.Unlock()
					} else {
						core.LogWarn("MediaLib", fmt.Sprintf("列举目录 %s 失败: %v", task.relDir, err))
					}
					if pending.Add(-1) == 0 {
						close(tasks)
					}
					continue
				}
				// 优先读取同目录元数据 sidecar：转存归位时已把 TMDB 元数据写入媒体所在文件夹。
				// 新版 .panshelve-metadata.json 优先，历史 .cmh-metadata.json 作为兼容回退。
				sidecarByDir := map[string]*metadata.Sidecar{}
				var sidecars []drives.DriveFile
				for _, f := range list {
					if !f.IsDir && metadata.IsSidecarName(f.Name) {
						sidecars = append(sidecars, f)
					}
				}
				sort.SliceStable(sidecars, func(i, j int) bool {
					return sidecars[i].Name == metadata.SidecarName && sidecars[j].Name != metadata.SidecarName
				})
				for _, f := range sidecars {
					if !takeSidecarBudget(opt) {
						break
					}
					raw, rerr := drives.ReadTextFile(adapter.Type(), f.ID, creds)
					if rerr != nil {
						core.LogWarn("MediaLib", fmt.Sprintf("读取元数据文件 %s 失败: %v", f.Name, rerr))
						continue
					}
					if s, derr := metadata.DecodeSidecar([]byte(raw)); derr == nil && s.Valid() {
						sidecarByDir[task.dirID] = s
						break
					}
				}
				local := []collectedFile{}
				var childDirs []drives.DriveFile
				for _, f := range list {
					if f.IsDir {
						if strings.HasPrefix(f.Name, ".") || genericFolder[strings.ToLower(f.Name)] {
							continue
						}
						childDirs = append(childDirs, f)
						continue
					}
					if mediaExts[strings.ToLower(path.Ext(f.Name))] {
						local = append(local, collectedFile{
							ID: f.ID, Name: f.Name, Size: f.Size, ParentID: task.dirID, RelDir: task.relDir,
							Sidecar: sidecarByDir[task.dirID],
						})
					}
				}
				mu.Lock()
				out = append(out, local...)
				full := opt.MaxFile > 0 && len(out) >= opt.MaxFile
				mu.Unlock()

				var children []dirTask
				if !full && task.depth+1 <= opt.MaxDeep && ctx.Err() == nil {
					for _, d := range childDirs {
						children = append(children, dirTask{
							dirID: d.ID, relDir: path.Join(task.relDir, d.Name), depth: task.depth + 1,
						})
					}
				}
				for _, nt := range children {
					pending.Add(1)
					select {
					case tasks <- nt:
					case <-ctx.Done():
						pending.Add(-1)
					}
				}
				if pending.Add(-1) == 0 {
					close(tasks)
				}
			}
		}()
	}
	wg.Wait()
	return out, rootErr
}

// groupWorks 按分类根下的首层作品目录聚合媒体文件；
// 直接散落在分类根目录的文件各自成一条作品。
func groupWorks(files []collectedFile) []workGroup {
	groups := map[string]*workGroup{}
	order := []string{}
	for _, f := range files {
		segs := []string{}
		if strings.TrimSpace(f.RelDir) != "" {
			for _, s := range strings.Split(f.RelDir, "/") {
				if s != "" && !genericFolder[strings.ToLower(s)] {
					segs = append(segs, s)
				}
			}
		}
		key := ""
		if len(segs) >= 1 {
			key = segs[0]
		} else {
			key = "\x00file:" + f.ID
		}
		g, ok := groups[key]
		if !ok {
			g = &workGroup{RelKey: key}
			groups[key] = g
			order = append(order, key)
		}
		g.Files = append(g.Files, f)
	}
	out := make([]workGroup, 0, len(order))
	for _, key := range order {
		g := groups[key]
		best := g.Files[0]
		for _, f := range g.Files {
			if f.Size > best.Size {
				best = f
			}
		}
		g.ParentID = best.ParentID
		if strings.HasPrefix(key, "\x00file:") {
			g.FolderName = ""
			g.RelKey = ""
		} else {
			g.FolderName = path.Base(key)
		}
		out = append(out, *g)
	}
	return out
}

type itemSource string

const (
	itemFromSidecar itemSource = "sidecar"   // 读取媒体同目录元数据
	itemFromScrape  itemSource = "scraped"   // 在线刮削获得新元数据
	itemFromCache   itemSource = "cached"    // 复用本地缓存
	itemKeptOld     itemSource = "kept"      // 重刮未拿到新元数据，保留原版本
	itemUnscraped   itemSource = "unscraped" // 首次刮削未成功
)

// refreshFileStats 仅刷新文件位置/体积/数量等物理信息，绝不改动已刮削的元数据字段。
func refreshFileStats(cached, fresh MediaItem) MediaItem {
	cached.ParentID = fresh.ParentID
	cached.FileID = fresh.FileID
	cached.FileName = fresh.FileName
	cached.FolderName = fresh.FolderName
	cached.FolderPath = fresh.FolderPath
	cached.Size = fresh.Size
	cached.FileCount = fresh.FileCount
	cached.UpdatedAt = fresh.UpdatedAt
	return cached
}

func applySidecar(item *MediaItem, s *metadata.Sidecar) {
	item.Title = s.Title
	item.OriginalName = s.OriginalName
	item.Year = s.Year
	item.Overview = s.Overview
	item.PosterPath = s.PosterPath
	item.Rating = s.Rating
	item.Genre = s.Genre
	item.Resolution = firstNonEmpty(s.Resolution, item.Resolution)
	item.Source = firstNonEmpty(s.Source, item.Source)
	item.TmdbID = s.TmdbID
	item.Scraped = true
}

func groupSidecar(g workGroup) *metadata.Sidecar {
	for _, f := range g.Files {
		if f.Sidecar.Valid() {
			return f.Sidecar
		}
	}
	return nil
}

func buildItem(acc drives.Account, category string, g workGroup, force bool) (MediaItem, itemSource, error) {
	best := g.Files[0]
	for _, f := range g.Files {
		if f.Size > best.Size {
			best = f
		}
	}
	key := groupCacheKey(acc.ID, category, g)
	item := MediaItem{
		CacheKey:    key,
		AccountID:   acc.ID,
		AccountName: acc.Name,
		DriveType:   string(acc.Type),
		Category:    category,
		ParentID:    g.ParentID,
		FileID:      best.ID,
		FileName:    best.Name,
		FolderName:  g.FolderName,
		FolderPath:  path.Join(drives.CategoryRootForAccount(acc.ID, category), g.RelKey),
		Size:        sumSize(g.Files),
		FileCount:   len(g.Files),
		UpdatedAt:   time.Now().Format("2006-01-02 15:04:05"),
	}
	cached, err := Get(key)
	if err != nil {
		return item, "", err
	}

	// 优先级 1：文件夹内的元数据 sidecar（转存归位时写入），一律以其为准展示，不重复在线搜刮。
	if s := groupSidecar(g); s != nil {
		applySidecar(&item, s)
		if category == "tv" {
			item.Seasons = buildSeasons(item, g)
		}
		return item, itemFromSidecar, nil
	}

	// 优先级 2：未强制重新刮削时复用已刮削的本地缓存。
	if cached != nil && !force && cached.Scraped {
		return refreshFileStats(*cached, item), itemFromCache, nil
	}

	scrapeText := strings.TrimSpace(g.FolderName + " " + best.Name)
	parsed := matching.ParseMediaTitle(scrapeText)
	candidates := titleCandidates(g.FolderName, best.Name, parsed.CleanTitle)
	// 目录名/文件名剥离年份与规格后的干净片名仅作无元数据时的兜底，权威元数据一律取自 TMDB
	item.Title = firstNonEmpty(candidates...)
	item.Year = parsed.Year
	if item.Year == 0 {
		item.Year = folderYear(g.FolderName)
	}
	item.Resolution = parsed.Tags.Resolution
	item.Source = parsed.Tags.Source

	// 优先级 3：在线刮削（仅在拿到新元数据时才允许覆盖已有版本）。
	// 所有元数据统一从 TMDB 拉取，不使用文件名解析结果或豆瓣降级，保持风格统一。
	if category == "movie" || category == "tv" {
		if tmdb := searchTmdbBest(candidates, category, item.Year); tmdb != nil {
			item.Title = tmdb.Title
			item.OriginalName = tmdb.OriginalName
			item.Year = tmdb.Year
			item.Overview = tmdb.Overview
			item.PosterPath = tmdb.PosterPath
			item.Rating = tmdb.VoteAverage
			item.TmdbID = tmdb.ID
			item.Scraped = true
		}
	}
	if category == "tv" {
		item.Seasons = buildSeasons(item, g)
	}
	if !item.Scraped {
		// 重新刮削未拉到新元数据时，绝不覆盖原来的已刮削版本（含本地缓存与网盘 sidecar）。
		if cached != nil && cached.Scraped {
			return refreshFileStats(*cached, item), itemKeptOld, nil
		}
		return item, itemUnscraped, nil
	}
	return item, itemFromScrape, nil
}

// parseEpisodeNo 从媒体文件名中提取集号，兼容 S01E01 / 1x01 等常见命名。
func parseEpisodeNo(name string) int {
	if m := reEpisodeTag.FindStringSubmatch(name); len(m) >= 3 {
		var ep int
		if _, err := fmt.Sscanf(m[2], "%d", &ep); err == nil {
			return ep
		}
	}
	if m := reAltEpisodeTag.FindStringSubmatch(name); len(m) >= 3 {
		var ep int
		if _, err := fmt.Sscanf(m[2], "%d", &ep); err == nil {
			return ep
		}
	}
	return 0
}

// sortEpisodes 按集号升序排列，集号无法识别的排在末尾，同集号按文件名排序。
func sortEpisodes(eps []EpisodeInfo) []EpisodeInfo {
	sort.SliceStable(eps, func(i, j int) bool {
		a, b := eps[i], eps[j]
		if a.Episode != b.Episode {
			if a.Episode == 0 {
				return false
			}
			if b.Episode == 0 {
				return true
			}
			return a.Episode < b.Episode
		}
		return a.FileName < b.FileName
	})
	return eps
}

// sortSeasons 按季序号升序排列（无法识别季号归到末尾），并同步排序每季的集列表。
func sortSeasons(seasons []SeasonInfo) []SeasonInfo {
	for i := range seasons {
		seasons[i].Episodes = sortEpisodes(seasons[i].Episodes)
	}
	sort.SliceStable(seasons, func(i, j int) bool {
		a, b := seasons[i], seasons[j]
		if a.Season != b.Season {
			if a.Season == 0 {
				return false
			}
			if b.Season == 0 {
				return true
			}
			return a.Season < b.Season
		}
		return a.FolderName < b.FolderName
	})
	return seasons
}

// buildSeasons 按剧集目录结构聚合每一季及其所有集，并从 TMDB 补齐季/集元信息。
// 剧集目录遵循 Jellyfin 规范：tv/{title} ({year})/Season XX/{title} SXXEXX.{ext}
func buildSeasons(item MediaItem, g workGroup) []SeasonInfo {
	type seasonAcc struct {
		info     SeasonInfo
		episodes []EpisodeInfo
	}
	acc := map[string]*seasonAcc{}
	order := []string{}
	for _, f := range g.Files {
		segs := []string{}
		for _, s := range strings.Split(f.RelDir, "/") {
			if s != "" {
				segs = append(segs, s)
			}
		}
		folderName := "根目录"
		folderPath := item.FolderPath
		folderID := f.ParentID
		if len(segs) >= 2 {
			folderName = segs[1]
			folderPath = path.Join(drives.CategoryRootForAccount(item.AccountID, "tv"), segs[0], segs[1])
			if f.RelDir == path.Join(segs[0], segs[1]) {
				folderID = f.ParentID
			}
		}
		a, ok := acc[folderName]
		if !ok {
			seasonNo := 0
			if m := reSeasonDir.FindStringSubmatch(folderName); len(m) >= 2 {
				fmt.Sscanf(m[1], "%d", &seasonNo)
			}
			a = &seasonAcc{info: SeasonInfo{
				Season: seasonNo, FolderName: folderName, FolderPath: folderPath, FolderID: folderID,
			}}
			acc[folderName] = a
			order = append(order, folderName)
		}
		a.info.FileCount++
		a.info.Size += f.Size
		if a.info.FolderID == "" {
			a.info.FolderID = f.ParentID
		}
		a.episodes = append(a.episodes, EpisodeInfo{
			Episode: parseEpisodeNo(f.Name), FileName: f.Name, Size: f.Size,
		})
	}
	out := make([]SeasonInfo, 0, len(order))
	for _, name := range order {
		s := acc[name].info
		s.Episodes = acc[name].episodes
		if s.Season > 0 && item.TmdbID > 0 {
			if tmdbS := metadata.GetTmdbSeason(item.TmdbID, s.Season); tmdbS != nil {
				s.Name = tmdbS.Name
				s.Overview = tmdbS.Overview
				s.PosterPath = tmdbS.PosterPath
				s.AirDate = tmdbS.AirDate
				s.EpisodeCount = tmdbS.EpisodeCount
				byNo := make(map[int]metadata.TmdbEpisode, len(tmdbS.Episodes))
				for _, e := range tmdbS.Episodes {
					byNo[e.EpisodeNumber] = e
				}
				for i := range s.Episodes {
					if e, ok := byNo[s.Episodes[i].Episode]; ok {
						s.Episodes[i].Name = e.Name
						s.Episodes[i].AirDate = e.AirDate
					}
				}
			}
		}
		if s.Name == "" {
			s.Name = s.FolderName
		}
		out = append(out, s)
	}
	return sortSeasons(out)
}

func writeSidecar(acc drives.Account, item MediaItem) {
	if !drives.SupportsTextUpload(acc.Type) || item.ParentID == "" {
		return
	}
	s := metadata.SidecarFromMediaItem(metadata.MediaItemSnapshot{
		Category: item.Category, Title: item.Title, OriginalName: item.OriginalName,
		Year: item.Year, Overview: item.Overview, PosterPath: item.PosterPath,
		Rating: item.Rating, Genre: item.Genre,
		Resolution: item.Resolution, Source: item.Source, TmdbID: item.TmdbID, Scraped: item.Scraped,
	})
	b, err := metadata.EncodeSidecar(s)
	if err != nil {
		return
	}
	if err := drives.WriteTextFileOverwrite(acc.Type, item.ParentID, sidecarName, string(b), acc.Credentials); err != nil {
		core.LogWarn("MediaLib", fmt.Sprintf("写入网盘同目录元数据失败 %s: %v", item.Title, err))
	}
}

// groupCacheKey 计算作品分组的稳定缓存键，与 buildItem 保持一致。
func groupCacheKey(accountID int64, category string, g workGroup) string {
	rel := g.RelKey
	if rel == "" && len(g.Files) > 0 {
		// 分类根目录散落文件以自身 fileID 区分，避免多个文件共用同一缓存键
		best := g.Files[0]
		for _, f := range g.Files {
			if f.Size > best.Size {
				best = f
			}
		}
		rel = "\x00file:" + best.ID
	}
	return cacheKey(accountID, category, g.ParentID, rel)
}

func cacheKey(accountID int64, category, parentID, relKey string) string {
	sum := sha1.Sum([]byte(fmt.Sprintf("%d|%s|%s|%s", accountID, category, parentID, relKey)))
	return hex.EncodeToString(sum[:])
}

func sumSize(files []collectedFile) int64 {
	var total int64
	for _, f := range files {
		total += f.Size
	}
	return total
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

var (
	reTechTail   = regexp.MustCompile(`(?i)[\s._-]+(2160p|1080p|720p|4k|uhd|bluray|blu-ray|web-dl|remux|h\.?26[45]|hevc|x26[45]|av1|truehd|atmos|dts[a-z-]*|aac|flac|hdr10?\+?|dolby[\s-]vision|\d+\.\d|chs|eng|中字|国语|双语|bobo|mkv|mp4|avi|ts)$`)
	reBundleTail = regexp.MustCompile(`\s*\d+\s*部?\s*(合集|全集|系列)?\s*$`)
	// Jellyfin 规范目录/文件名中的年份后缀："{title} (2025)"、"{title} [2008]"、"{title}.2025.1080p"、"{title} 2025"
	reYearTail = regexp.MustCompile(`(?i)[\s._-]*[\[\(（]\s*(?:18|19|20)\d{2}\s*[\]\)）]?\s*$|[\s._-]+(?:18|19|20)\d{2}\s*$`)
)

// dedupLeadingPhrase 处理目录名+文件名拼接产生的 "片名 片名 2025 mkv"，提取重复的片名前缀。
func dedupLeadingPhrase(clean string) string {
	words := strings.Fields(clean)
	for n := 1; n <= len(words)/2; n++ {
		if strings.EqualFold(strings.Join(words[:n], " "), strings.Join(words[n:2*n], " ")) {
			return strings.Join(words[:n], " ")
		}
	}
	return ""
}

// stripTechAndYear 循环剥离末尾的发布规格与年份后缀，得到干净的片名主干。
func stripTechAndYear(raw string) string {
	c := strings.TrimSuffix(strings.TrimSpace(raw), path.Ext(raw))
	for i := 0; i < 8; i++ {
		next := reTechTail.ReplaceAllString(c, "")
		next = reYearTail.ReplaceAllString(next, "")
		next = strings.Trim(strings.TrimSpace(next), " ._-")
		if next == c {
			break
		}
		c = next
	}
	return strings.TrimSpace(c)
}

// titleCandidates 按搜刮命中率从高到低返回候选标题：
// Jellyfin 规范目录/文件名剥离年份与规格后的干净片名 → 中文书名号/方括号片名 → 去重复拼接头 → 目录名 → 文件名。
// 存量媒体目录形如 "楼上的人们 (2025)"，TMDB 搜索带 "(2025)" 的 query 会返回空，
// 必须优先提供剥离年份后的纯片名，才能在线刮削到元数据。
func titleCandidates(folderName, fileName, clean string) []string {
	out := []string{}
	seen := map[string]bool{}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	// 优先级 1：目录名/文件名剥离年份与规格后的干净片名（存量 Jellyfin 目录的关键候选）
	for _, raw := range []string{folderName, fileName, clean} {
		stem := stripTechAndYear(raw)
		if raw == clean {
			if dedup := dedupLeadingPhrase(stem); dedup != "" {
				stem = dedup
			}
		}
		if stem != "" {
			add(stem)
		}
	}
	brackets := []string{}
	for _, raw := range []string{folderName, fileName, clean} {
		if m := reTitleBracket.FindStringSubmatch(raw); len(m) >= 2 {
			add(strings.TrimSpace(m[1]))
			brackets = append(brackets, strings.TrimSpace(m[1]))
		}
	}
	// 目录名+文件名拼接产生的 "片名 片名 2025 mkv" 去重后重试
	add(dedupLeadingPhrase(clean))
	add(clean)
	for _, raw := range []string{folderName, clean} {
		c := strings.TrimSuffix(raw, path.Ext(raw))
		for i := 0; i < 6; i++ {
			next := reTechTail.ReplaceAllString(c, "")
			if next == c {
				break
			}
			c = strings.TrimSpace(next)
		}
		add(c)
	}
	// "生化危机6部" 这类合集名去掉数量尾缀后再试一次，便于命中正片元数据
	for _, b := range brackets {
		add(strings.TrimSpace(reBundleTail.ReplaceAllString(b, "")))
	}
	add(folderName)
	add(strings.TrimSuffix(fileName, path.Ext(fileName)))
	if len(out) == 0 {
		out = append(out, "未命名")
	}
	return out
}

// folderYear 从 Jellyfin 规范目录名 "{title} ({year})" 提取年份，作为解析年份缺失时的兜底。
func folderYear(folderName string) int {
	m := reYearTail.FindString(folderName)
	if m == "" {
		return 0
	}
	var y int
	for _, r := range m {
		if r >= '0' && r <= '9' {
			y = y*10 + int(r-'0')
		}
	}
	if y >= 1800 && y <= 2100 {
		return y
	}
	return 0
}

// searchTmdbBest 依次尝试候选标题；带年份未命中时再去掉年份兜底一次，
// 兼容目录年份与 TMDB 记录略有出入的存量媒体，仍受标题相似度阈值约束避免误命中。
func searchTmdbBest(candidates []string, category string, year int) *metadata.TmdbMedia {
	for _, c := range candidates {
		if c == "" || len([]rune(c)) > 60 {
			continue
		}
		if tmdb := metadata.SearchTmdb(c, category, year); tmdb != nil {
			return tmdb
		}
	}
	if year > 0 {
		for _, c := range candidates {
			if c == "" || len([]rune(c)) > 60 {
				continue
			}
			if tmdb := metadata.SearchTmdb(c, category, 0); tmdb != nil {
				return tmdb
			}
		}
	}
	return nil
}

// PosterPath 供海报代理读取缓存中的 TMDB 海报路径。
func PosterPath(cacheKey string) (string, error) {
	it, err := Get(cacheKey)
	if err != nil {
		return "", err
	}
	if it == nil {
		return "", nil
	}
	return it.PosterPath, nil
}
