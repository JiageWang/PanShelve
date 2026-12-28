package core

import (
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"panshelve/internal/db"
)

type EventBus struct {
	mu      sync.RWMutex
	subs    map[string][]func(any)
	clients map[chan []byte]struct{}
}

var Bus = &EventBus{subs: map[string][]func(any){}, clients: map[chan []byte]struct{}{}}

func (b *EventBus) Subscribe(topic string, fn func(any)) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.subs[topic] = append(b.subs[topic], fn)
}

func (b *EventBus) Publish(topic string, data any) {
	b.mu.RLock()
	handlers := append([]func(any){}, b.subs[topic]...)
	clients := make([]chan []byte, 0, len(b.clients))
	for ch := range b.clients {
		clients = append(clients, ch)
	}
	b.mu.RUnlock()

	// 同步顺序执行订阅回调：当前订阅者数量很少，避免高频日志事件下为每条消息
	// 为每个订阅者创建 goroutine 造成调度风暴；单个回调 panic 不影响其他订阅者或发布者。
	for _, fn := range handlers {
		func() {
			defer func() {
				if v := recover(); v != nil {
					slog.Error("event subscriber panic", "topic", topic, "panic", v)
				}
			}()
			fn(data)
		}()
	}
	payload, err := json.Marshal(data)
	if err != nil {
		return
	}
	frame := append([]byte("event: "+topic+"\ndata: "), payload...)
	frame = append(frame, '\n', '\n')
	for _, ch := range clients {
		select {
		case ch <- frame:
		default:
		}
	}
}

func (b *EventBus) AddClient() (chan []byte, func()) {
	ch := make(chan []byte, 64)
	b.mu.Lock()
	b.clients[ch] = struct{}{}
	b.mu.Unlock()
	return ch, func() {
		// 只从注册表移除，不关闭 ch：Publish 可能已持有旧快照，
		// 并发 close 会导致 send on closed channel panic。SSE 循环靠
		// r.Context().Done() 退出，channel 随后由 GC 回收。
		b.mu.Lock()
		delete(b.clients, ch)
		b.mu.Unlock()
	}
}

func (b *EventBus) ClientCount() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.clients)
}

func LogInfo(module, msg string, detail ...any)  { Log("info", module, msg, detail...) }
func LogWarn(module, msg string, detail ...any)  { Log("warn", module, msg, detail...) }
func LogError(module, msg string, detail ...any) { Log("error", module, msg, detail...) }
func LogDebug(module, msg string, detail ...any) { Log("debug", module, msg, detail...) }

type logEntry struct {
	level, module, msg string
	detail             *string
}

const (
	logBufferSize = 2048
	logBatchSize  = 64
	logKeepRows   = 500
)

var (
	logOnce  sync.Once
	logQueue = make(chan logEntry, logBufferSize)
	logFlush = make(chan chan struct{})
)

func startLogWriter() {
	logOnce.Do(func() {
		go func() {
			batch := make([]logEntry, 0, logBatchSize)
			ticker := time.NewTicker(200 * time.Millisecond)
			defer ticker.Stop()
			lastPrune := time.Time{}
			flush := func() {
				conn := db.GetDB()
				if len(batch) == 0 || conn == nil {
					return
				}
				tx, err := conn.Begin()
				if err != nil {
					return
				}
				if stmt, serr := tx.Prepare(`INSERT INTO logs (level, module, message, detail_json) VALUES (?, ?, ?, ?)`); serr == nil {
					for _, e := range batch {
						_, _ = stmt.Exec(e.level, e.module, e.msg, e.detail)
					}
					_ = stmt.Close()
				}
				_ = tx.Commit()
				batch = batch[:0]
			}
			prune := func() {
				conn := db.GetDB()
				if conn == nil || time.Since(lastPrune) < 10*time.Second {
					return
				}
				// 按自增 id 阈值删除，避免每条日志都做全表 NOT IN 子查询
				_, _ = conn.Exec(`DELETE FROM logs WHERE id <= COALESCE((SELECT MAX(id) FROM logs) - ?, 0)`, logKeepRows)
				lastPrune = time.Now()
			}
			for {
				select {
				case e := <-logQueue:
					batch = append(batch, e)
					if len(batch) >= logBatchSize {
						flush()
						prune()
					}
				case <-ticker.C:
					flush()
					prune()
				case ack := <-logFlush:
					flush()
					prune()
					close(ack)
				}
			}
		}()
	})
}

// FlushLogs 等待在途日志全部落库，供日志查询与进程退出前保证读写一致。
func FlushLogs() {
	startLogWriter()
	ack := make(chan struct{})
	select {
	case logFlush <- ack:
		<-ack
	case <-time.After(3 * time.Second):
	}
}

func insertLogSync(e logEntry) {
	conn := db.GetDB()
	if conn == nil {
		return
	}
	_, _ = conn.Exec(`INSERT INTO logs (level, module, message, detail_json) VALUES (?, ?, ?, ?)`,
		e.level, e.module, e.msg, e.detail)
}

func Log(level, module, msg string, detail ...any) {
	var detailStr *string
	if len(detail) > 0 {
		s := db.ToJSON(detail[0])
		detailStr = &s
	}
	switch level {
	case "error":
		slog.Error(msg, "module", module)
	case "warn":
		slog.Warn(msg, "module", module)
	case "debug":
		slog.Debug(msg, "module", module)
	default:
		slog.Info(msg, "module", module)
	}
	e := logEntry{level: level, module: module, msg: msg, detail: detailStr}
	if db.GetDB() != nil {
		startLogWriter()
		select {
		case logQueue <- e:
		default:
			// 缓冲已满：仅丢弃 debug，其余同步写入，保证重要日志不丢
			if level != "debug" {
				insertLogSync(e)
			}
		}
	}
	Bus.Publish("log", map[string]any{
		"level": level, "module": module, "message": msg,
		"createdAt": nowISO(),
	})
}
