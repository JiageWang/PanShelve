package core

import (
	"sync"
	"testing"
)

// TestEventBusPublishConcurrentRemove 验证客户端并发断连时 Publish 不会向已关闭 channel 发送。
func TestEventBusPublishConcurrentRemove(t *testing.T) {
	bus := &EventBus{subs: map[string][]func(any){}, clients: map[chan []byte]struct{}{}}
	var wg sync.WaitGroup
	stop := make(chan struct{})

	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					_, remove := bus.AddClient()
					bus.Publish("log", map[string]any{"msg": "hello"})
					remove()
				}
			}
		}()
	}
	// 给足调度时间覆盖 Publish 持有快照与 remove 交错的路径
	for i := 0; i < 200; i++ {
		bus.Publish("log", map[string]any{"msg": "tick", "i": i})
	}
	close(stop)
	wg.Wait()
}
