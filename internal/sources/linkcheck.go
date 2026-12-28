package sources

import (
	"context"
	"sync"
	"time"

	"panshelve/internal/core"
	"panshelve/internal/db"
	"panshelve/internal/drives"
)

// 链接有效性缓存 TTL：失效链接较长（很少复活），有效链接适中（避免反复探测）。
const (
	linkValidTTL   = 12 * time.Hour
	linkDeadTTL    = 72 * time.Hour
	linkCheckSlots = 16              // 全局并发探测上限，避免冲击网盘接口
	linkCheckTO    = 8 * time.Second // 单条链接探测超时
	// maxLive < 0 表示不限制探测数量：所有未缓存的链接在展示前都必须完成有效性检测。
	unlimitedLiveChecks = -1
)

type linkCheckEntry struct {
	Valid   bool
	Dead    bool
	Checked time.Time
	Reason  string
}

var (
	linkCacheMu sync.RWMutex
	linkCache   = map[string]linkCheckEntry{}
	linkSem     = make(chan struct{}, linkCheckSlots)
	linkLoaded  bool
)

// InitLinkCache 在服务启动时从数据库加载链接有效性缓存。
// 必须在任何查询持有 SQLite 单连接之前调用，避免查询过程中二次占用连接导致死锁。
func InitLinkCache() {
	linkCacheMu.Lock()
	defer linkCacheMu.Unlock()
	if linkLoaded || db.DB == nil {
		return
	}
	linkLoaded = true
	rows, err := db.DB.Query("SELECT fingerprint, valid, reason, checked_at FROM link_checks")
	if err != nil {
		return
	}
	for rows.Next() {
		var fp, reason string
		var valid int
		var checked int64
		if err := rows.Scan(&fp, &valid, &reason, &checked); err != nil {
			continue
		}
		linkCache[fp] = linkCheckEntry{
			Valid: valid == 1, Dead: valid == 0,
			Checked: time.Unix(checked, 0), Reason: reason,
		}
	}
	_ = rows.Close()
}

func cacheLinkResult(fp string, result drives.LinkCheckResult) {
	if fp == "" || (!result.Valid && !result.Dead) {
		return // 不确定结果不写缓存
	}
	valid := 0
	if result.Valid {
		valid = 1
	}
	now := time.Now().Unix()
	linkCacheMu.Lock()
	linkCache[fp] = linkCheckEntry{Valid: result.Valid, Dead: result.Dead, Checked: time.Now(), Reason: result.Reason}
	linkCacheMu.Unlock()
	if db.DB != nil {
		_, _ = db.DB.Exec(`INSERT INTO link_checks (fingerprint, valid, reason, checked_at) VALUES (?, ?, ?, ?)
			ON CONFLICT(fingerprint) DO UPDATE SET valid = excluded.valid, reason = excluded.reason, checked_at = excluded.checked_at`,
			fp, valid, result.Reason, now)
	}
}

func cachedLinkState(fp string) (entry linkCheckEntry, hit bool) {
	linkCacheMu.RLock()
	e, ok := linkCache[fp]
	linkCacheMu.RUnlock()
	if !ok {
		return linkCheckEntry{}, false
	}
	ttl := linkValidTTL
	if e.Dead {
		ttl = linkDeadTTL
	}
	if time.Since(e.Checked) > ttl {
		return linkCheckEntry{}, false
	}
	return e, true
}

// IsDeadLinkCached 判断资源是否已被确认失效（用于本地索引过滤，无网络请求）。
func IsDeadLinkCached(fp string) bool {
	e, ok := cachedLinkState(fp)
	return ok && e.Dead
}

// MarkLinkDead 在转存解析确认链接失效时写入缓存，避免后续搜索再次展示。
func MarkLinkDead(fp, reason string) {
	if fp == "" || reason == "" {
		return
	}
	cacheLinkResult(fp, drives.LinkCheckResult{Dead: true, Reason: reason})
}

// MarkLinkAlive 在直读分享成功后刷新有效性缓存，清除此前可能存在的失效标记。
func MarkLinkAlive(fp string) {
	if fp == "" {
		return
	}
	cacheLinkResult(fp, drives.LinkCheckResult{Valid: true})
}

// FilterDeadLinksForDisplay 在结果展示前检测所有未缓存链接的有效性，仅保留有效或无法确认失效的资源。
func FilterDeadLinksForDisplay(ctx context.Context, items []*Resource) []*Resource {
	return FilterDeadLinks(ctx, items, unlimitedLiveChecks)
}

// FilterResourcesForDisplay 是值切片的展示前有效性过滤封装。
func FilterResourcesForDisplay(ctx context.Context, items []Resource) []Resource {
	ptrs := make([]*Resource, 0, len(items))
	for i := range items {
		ptrs = append(ptrs, &items[i])
	}
	kept := FilterDeadLinksForDisplay(ctx, ptrs)
	out := make([]Resource, 0, len(kept))
	for _, p := range kept {
		out = append(out, *p)
	}
	return out
}

type linkCheckPending struct {
	item *Resource
	fp   string
}

// FilterDeadLinks 实时过滤失效链接：命中缓存的确认失效项直接剔除，未缓存项做轻量探测。
// 探测采用固定 worker pool，结果先汇总到 map，最后由单线程 O(n) 判定保留，
// 消除原先每条结果线性扫全数组且并发写 keep 的 O(n²) 与数据竞争。
// maxLive < 0 表示探测全部未缓存项；仅当网盘明确返回失效（过期/删除/提取码错误）时剔除；
// 网络或账号类错误不误杀。
func FilterDeadLinks(ctx context.Context, items []*Resource, maxLive int) []*Resource {
	if len(items) == 0 {
		return items
	}
	keep := make([]bool, len(items))
	queue := []linkCheckPending{}
	seen := map[string]bool{}
	liveChecks := 0
	for i, it := range items {
		if it == nil {
			continue
		}
		linkKey := LinkKey(*it)
		if e, ok := cachedLinkState(linkKey); ok {
			if e.Dead {
				continue
			}
			keep[i] = true // 确认有效，无需探测
			continue
		}
		if e, ok := cachedLinkState(it.Fingerprint); ok {
			if e.Dead {
				continue
			}
			keep[i] = true
			continue
		}
		fp := linkKey
		if fp == "url:" || fp == ":" {
			fp = it.Fingerprint
		}
		if fp == "" {
			fp = it.ShareURL
		}
		if seen[fp] {
			continue
		}
		seen[fp] = true
		if maxLive < 0 || liveChecks < maxLive {
			liveChecks++
			queue = append(queue, linkCheckPending{item: it, fp: fp})
		} else {
			keep[i] = true // 超出本次探测预算，保留并等待下次搜索校验
		}
	}

	keptKeys := map[string]bool{}
	if len(queue) > 0 && ctx.Err() == nil {
		jobs := make(chan linkCheckPending)
		results := make(chan string, len(queue)*2+1)
		workers := linkCheckSlots
		if workers > len(queue) {
			workers = len(queue)
		}
		var wg sync.WaitGroup
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for p := range jobs {
					if ctx.Err() != nil {
						results <- p.fp
						continue
					}
					select {
					case linkSem <- struct{}{}:
					case <-ctx.Done():
						results <- p.fp
						continue
					}
					checkCtx, cancel := context.WithTimeout(ctx, linkCheckTO)
					res := checkOneLinkFn(checkCtx, p.item)
					cancel()
					<-linkSem
					cacheLinkResult(p.fp, res)
					if !res.Dead {
						// 有效或不确定：同时记录探测指纹与代表资源的指纹
						results <- p.fp
						results <- p.item.Fingerprint
					}
				}
			}()
		}
		go func() {
		feed:
			for _, p := range queue {
				select {
				case jobs <- p:
				case <-ctx.Done():
					break feed
				}
			}
			close(jobs)
			wg.Wait()
			close(results)
		}()
		for key := range results {
			keptKeys[key] = true
		}
	}

	out := make([]*Resource, 0, len(items))
	for i, it := range items {
		if it == nil {
			continue
		}
		if !keep[i] &&
			!keptKeys[LinkKey(*it)] && !keptKeys[it.Fingerprint] && !keptKeys[it.ShareURL] {
			continue
		}
		out = append(out, it)
	}
	return out
}

var checkOneLinkFn = checkOneLink

func checkOneLink(ctx context.Context, r *Resource) drives.LinkCheckResult {
	share := drives.ParseByType(drives.DriveType(r.DriveType), r.ShareURL)
	if share == nil {
		return drives.LinkCheckResult{Dead: true, Reason: "无法识别分享链接"}
	}
	if share.Passcode == "" {
		share.Passcode = r.Passcode
	}
	// 轻量校验使用空凭据（分享 token 接口本身公开），避免强依赖已登录账号；
	// 同时传递 ctx 使搜索停止/超时能立即中断在途探测。
	return drives.CheckShareLinkCtx(ctx, share, nil)
}

func logLinkFilterDropped(dropped int) {
	if dropped > 0 {
		core.LogDebug("Sources", "已过滤失效分享链接", map[string]any{"dropped": dropped})
	}
}
