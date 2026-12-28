package sources

import (
	"testing"

	"panshelve/internal/models"
)

func TestMatchTagFiltersAndSort(t *testing.T) {
	items := []Resource{
		{ID: 1, Score: 75, SizeBytes: 8 << 30, DriveType: "quark", Tags: models.MediaTags{Resolution: "2160p", Source: "WEB-DL", Language: "国语"}},
		{ID: 2, Score: 90, SizeBytes: 2 << 30, DriveType: "pan115", Tags: models.MediaTags{Resolution: "1080p", Source: "BluRay", Language: "英语"}},
		{ID: 3, Score: 60, SizeBytes: 20 << 30, DriveType: "baidu", Tags: models.MediaTags{Resolution: "720p", Source: "WEB-DL", Language: "双语"}},
	}
	keep := []Resource{}
	for _, r := range items {
		if matchTagFilters(r, SearchParams{Resolutions: []string{"2160p", "1080p"}, Sources: []string{"WEB-DL"}}) {
			keep = append(keep, r)
		}
	}
	if len(keep) != 1 || keep[0].ID != 1 {
		t.Fatalf("标签组合筛选失败: %+v", keep)
	}
	sortResources(items, "size_desc")
	if items[0].ID != 3 {
		t.Fatalf("体积降序排序失败: %+v", items)
	}
	sortResources(items, "size_asc")
	if items[0].ID != 2 {
		t.Fatalf("体积升序排序失败: %+v", items)
	}
	sortResources(items, "score")
	if items[0].ID != 2 {
		t.Fatalf("匹配度排序失败: %+v", items)
	}
}
