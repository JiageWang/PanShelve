package sources

import (
	"strings"
	"testing"

	"panshelve/internal/config"
	"panshelve/internal/db"
)

func TestParseChannelImportJSON(t *testing.T) {
	items, err := ParseChannelImportJSON(`[
  {
    "name": "115网盘资源分享频道",
    "id": "Lsp115"
  }
]`)
	if err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if len(items) != 1 || items[0].Name != "115网盘资源分享频道" || items[0].ID != "Lsp115" {
		t.Fatalf("解析结果不符合预期: %+v", items)
	}
}

func TestParseChannelImportJSONTolerant(t *testing.T) {
	src := "\ufeff[\n  // 频道列表\n  {\"name\":\"A\",\"id\":\"chan_a\"},\n  {\"name\":\"B\",\"id\":\"chan_b\"},\n]"
	items, err := ParseChannelImportJSON(src)
	if err != nil {
		t.Fatalf("容错解析失败: %v", err)
	}
	if len(items) != 2 || items[0].ID != "chan_a" || items[1].ID != "chan_b" {
		t.Fatalf("容错解析结果不符合预期: %+v", items)
	}
	wrapped, err := ParseChannelImportJSON(`{"channels":[{"name":"C","id":"chan_c"}]}`)
	if err != nil || len(wrapped) != 1 || wrapped[0].Name != "C" {
		t.Fatalf("包装格式解析失败: %v %+v", err, wrapped)
	}
	if _, err := ParseChannelImportJSON(`[{"name":"A", "id":}]`); err == nil {
		t.Fatal("非法 JSON 应当报错")
	}
}

func TestImportChannelsDedupeAndErrors(t *testing.T) {
	config.C.DataDir = t.TempDir()
	if err := db.Init(); err != nil {
		t.Fatalf("初始化数据库失败: %v", err)
	}
	defer db.DB.Close()

	content := `[
		{"name": "115网盘资源分享频道", "id": "Lsp115"},
		{"name": "115 重复", "id": "https://t.me/s/lsp115"},
		{"name": "夸克频道", "id": "quark_share"},
		{"name": "带旧 type 字段", "id": "old_type_chan", "type": "rss"},
		{"id": ""}
	]`
	res, err := ImportChannels(content)
	if err != nil {
		t.Fatalf("导入失败: %v", err)
	}
	if res.Total != 5 || res.Imported != 3 || res.Skipped != 1 || len(res.Errors) != 1 {
		t.Fatalf("导入统计不符合预期: %+v", res)
	}
	if res.Channels[0].URL != "https://t.me/s/Lsp115" {
		t.Fatalf("Telegram URL 规范化失败: %s", res.Channels[0].URL)
	}
	for _, ch := range res.Channels {
		if ch.Type != Telegram {
			t.Fatalf("所有导入频道都应为 Telegram: %+v", ch)
		}
	}
	// 再次导入同一批，应全部跳过
	again, err := ImportChannels(content)
	if err != nil || again.Imported != 0 || again.Skipped != 4 {
		t.Fatalf("重复导入未正确去重: %+v %v", again, err)
	}
	if !strings.Contains(res.Errors[0], "缺少 id 或 url") {
		t.Fatalf("错误信息不符合预期: %v", res.Errors)
	}
}
