package sources

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"panshelve/internal/core"
	"panshelve/internal/db"
)

// StreamChunk 是实时搜索 SSE 推送的增量数据帧。
// type: start | local | channel | done
type StreamChunk struct {
	Type        string     `json:"type"`
	Items       []Resource `json:"items,omitempty"`
	Channel     string     `json:"channel,omitempty"`
	Succeeded   int        `json:"succeeded,omitempty"`
	Failed      int        `json:"failed,omitempty"`
	Total       int        `json:"total,omitempty"`
	ChannelsOK  int        `json:"channelsOk,omitempty"`
	ChannelsBad int        `json:"channelsBad,omitempty"`
	TimedOut    bool       `json:"timedOut,omitempty"`
	Stopped     bool       `json:"stopped,omitempty"`
	Message     string     `json:"message,omitempty"`
}

// StreamSearch 实时推送搜索结果：先立即推送本地索引，再并发抓取在线频道，
// 每完成一个频道即推送该频道的新资源；客户端取消 ctx（点「停止搜索」或断连）时立即中断在途请求。
func StreamSearch(ctx context.Context, p SearchParams, emit func(StreamChunk)) error {
	keyword := NormalizeSearchKeyword(p.Keyword)

	// 1) 本地索引先出，保证首屏立即可见
	local, err := queryLocalResources(p, keyword)
	if err != nil {
		return err
	}
	// 展示前检测本地索引中每条链接是否仍有效，剔除已确认失效的资源；
	// 并再次按全部筛选条件与分享链接去重，确保首屏与后续频道帧口径一致。
	local = FilterResourcesForDisplay(ctx, local)
	filteredLocal := make([]Resource, 0, len(local))
	for _, it := range local {
		if MatchesSearchFilters(&it, p, keyword) {
			filteredLocal = append(filteredLocal, it)
		}
	}
	filteredLocal = DedupByLink(filteredLocal)
	maxEmit := p.Limit
	if maxEmit <= 0 || maxEmit > 500 {
		maxEmit = 200
	}
	if len(filteredLocal) > maxEmit {
		filteredLocal = filteredLocal[:maxEmit]
	}
	emit(StreamChunk{Type: "local", Items: filteredLocal})

	// 跨本地与所有在线频道统一按分享链接去重，同一链接只推送一次
	var seenMu sync.Mutex
	seenLinks := map[string]bool{}
	emitted := 0
	for _, it := range filteredLocal {
		seenLinks[LinkKey(it)] = true
		emitted++
	}

	if !p.Online {
		emit(StreamChunk{Type: "done", Message: ""})
		return nil
	}

	searchCtx, cancel := context.WithTimeout(ctx, OnlineSearchTimeout)
	defer cancel()
	channels, err := ListChannels()
	if err != nil {
		return err
	}
	active := []Channel{}
	for _, c := range channels {
		if c.Enabled && (p.ChannelID == 0 || c.ID == p.ChannelID) {
			active = append(active, c)
		}
	}
	emit(StreamChunk{Type: "start", Total: len(active)})

	ch := make(chan StreamChunk, 64)
	var wg sync.WaitGroup
	for _, c := range active {
		if searchCtx.Err() != nil {
			break
		}
		wg.Add(1)
		go func(chChannel Channel) {
			defer wg.Done()
			if err := acquireChannelSlotCtx(searchCtx); err != nil {
				return
			}
			defer releaseChannelSlot()
			items, _, ferr := fetchChannel(searchCtx, chChannel, keyword, keyword, p.MediaType, 0)
			if searchCtx.Err() != nil {
				// 客户端主动停止或整体超时：不写频道错误，也不推送该批结果
				return
			}
			if ferr != nil {
				msg := chChannel.Name + ": " + core.FriendlyNetError(ferr)
				_, _ = db.DB.Exec("UPDATE channels SET error = ? WHERE id = ?", msg, chChannel.ID)
				select {
				case ch <- StreamChunk{Type: "channel", Channel: chChannel.Name, Failed: 1}:
				case <-searchCtx.Done():
				}
				return
			}
			// 严格按主标题相关性 + 全部筛选条件过滤，并按分享链接去重，再落库并推送带真实 ID 的记录
			filtered := make([]*Resource, 0, len(items))
			channelSeen := map[string]bool{}
			for _, it := range items {
				key := LinkKey(*it)
				if channelSeen[key] {
					continue
				}
				if !MatchesSearchFilters(it, p, keyword) {
					continue
				}
				channelSeen[key] = true
				filtered = append(filtered, it)
			}
			SaveResources(filtered)
			keys := make([]string, 0, len(filtered))
			for _, it := range filtered {
				keys = append(keys, LinkKey(*it))
			}
			byKey := LoadResourcesByLinkKeys(keys)
			got := make([]Resource, 0, len(filtered))
			for _, it := range filtered {
				key := LinkKey(*it)
				saved, ok := byKey[key]
				if !ok {
					var gerr error
					if saved, gerr = GetResourceByFingerprint(it.Fingerprint); gerr != nil {
						continue
					}
					key = LinkKey(saved)
				}
				if !MatchesSearchFilters(&saved, p, keyword) {
					continue
				}
				seenMu.Lock()
				if seenLinks[key] || emitted >= maxEmit {
					seenMu.Unlock()
					continue
				}
				seenLinks[key] = true
				emitted++
				seenMu.Unlock()
				got = append(got, saved)
			}
			select {
			case ch <- StreamChunk{Type: "channel", Channel: chChannel.Name, Succeeded: 1, Items: got}:
			case <-searchCtx.Done():
			}
		}(c)
	}

	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()

	succeeded, failed := 0, 0
	handle := func(frame StreamChunk) {
		succeeded += frame.Succeeded
		failed += frame.Failed
		frame.ChannelsOK, frame.ChannelsBad = succeeded, failed
		frame.Total = len(active)
		emit(frame)
	}
	for {
		select {
		case <-ctx.Done():
			// 用户主动停止
			cancel()
			emit(StreamChunk{Type: "done", Stopped: true, ChannelsOK: succeeded, ChannelsBad: failed,
				Message: "已停止搜索，保留已获取的结果"})
			return nil
		case <-searchCtx.Done():
			// 先排空已完成频道的结果，避免丢失最后一帧
			for {
				select {
				case frame := <-ch:
					handle(frame)
				default:
					goto finishTimeout
				}
			}
		finishTimeout:
			stopped := ctx.Err() != nil
			timedOut := !stopped && errors.Is(searchCtx.Err(), context.DeadlineExceeded)
			msg := ""
			if timedOut {
				msg = fmt.Sprintf("搜索超时（超过 %d 秒），已返回已获取的结果；可检查网络或代理配置",
					int(OnlineSearchTimeout.Seconds()))
				core.LogWarn("Sources", msg)
			} else if stopped {
				msg = "已停止搜索，保留已获取的结果"
			}
			emit(StreamChunk{Type: "done", Stopped: stopped, TimedOut: timedOut, ChannelsOK: succeeded, ChannelsBad: failed, Message: msg})
			return nil
		case frame := <-ch:
			handle(frame)
		case <-done:
			// 排空剩余帧后再结束
			for {
				select {
				case frame := <-ch:
					handle(frame)
				default:
					goto finishDone
				}
			}
		finishDone:
			msg := ""
			if len(active) > 0 && failed == len(active) {
				msg = fmt.Sprintf("全部 %d 个订阅频道均无法访问（通常是网络无法直连 Telegram 或未配置代理）。请在「设置」中启用并填写可用代理，或关闭「在线抓取订阅频道」仅查本地索引。", len(active))
			}
			emit(StreamChunk{Type: "done", ChannelsOK: succeeded, ChannelsBad: failed, Message: msg})
			return nil
		}
	}
}
