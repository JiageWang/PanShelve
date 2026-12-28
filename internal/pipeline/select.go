package pipeline

import (
	"path/filepath"
	"strings"

	"panshelve/internal/drives"
	"panshelve/internal/matching"
	"panshelve/internal/models"
)

var videoExts = map[string]bool{
	".mkv": true, ".mp4": true, ".avi": true, ".mov": true, ".ts": true, ".wmv": true,
	".m4v": true, ".iso": true,
}

// 明显非正片的文件（样例、预告、花絮、封面图等），评分时降权或直接排除。
var sampleHints = []string{
	"sample", "预览", "预告", "trailer", "花絮", "extra", "bonus", "封面", "poster",
	"sample.mkv", "sample.mp4", "00:00", "字幕包", "font",
}

func isSampleName(name string) bool {
	low := strings.ToLower(name)
	for _, hint := range sampleHints {
		if strings.Contains(low, hint) {
			return true
		}
	}
	return false
}

// pickBestMediaFile 在分享文件（含递归展开的子目录文件）中按固定规格质量与体积择优，
// 只挑选最优的一个视频文件转存；无可用评分候选时回退为体积最大的非样例视频。
func pickBestMediaFile(files []drives.ShareFile, mediaType models.MediaType, year int) drives.ShareFile {
	var candidates []drives.ShareFile
	for _, f := range files {
		if f.IsDir || f.Size <= 0 {
			continue
		}
		ext := strings.ToLower(filepath.Ext(f.Name))
		if videoExts[ext] {
			candidates = append(candidates, f)
		}
	}
	// 没有视频文件时退回到任意可处理的媒体/压缩包文件
	if len(candidates) == 0 {
		for _, f := range files {
			if !f.IsDir && mediaExts[strings.ToLower(filepath.Ext(f.Name))] {
				candidates = append(candidates, f)
			}
		}
	}
	if len(candidates) == 0 {
		return drives.ShareFile{}
	}
	if len(candidates) == 1 {
		return candidates[0]
	}

	type scored struct {
		file  drives.ShareFile
		score int
	}
	best := -1
	bestScore := -1
	fallback := -1
	fallbackSize := int64(-1)
	for i, f := range candidates {
		if isSampleName(f.Name) {
			continue
		}
		sr := matching.ScoreResource(f.Name, "", mediaType, year)
		if sr.Rejected {
			continue
		}
		score := sr.Score
		// 体积更大者优先（同分区分码率与完整度）
		if f.Size > 0 {
			gb := float64(f.Size) / (1024 * 1024 * 1024)
			switch {
			case gb >= 20:
				score += 8
			case gb >= 8:
				score += 5
			case gb >= 2:
				score += 2
			}
		}
		if score > 100 {
			score = 100
		}
		if score > bestScore || (score == bestScore && f.Size > candidates[best].Size) {
			best, bestScore = i, score
		}
	}
	if best >= 0 {
		return candidates[best]
	}
	// 无可评分候选时，至少选体积最大的非样例文件，保证转存流程仍可继续
	for i, f := range candidates {
		if isSampleName(f.Name) {
			continue
		}
		if f.Size > fallbackSize {
			fallback, fallbackSize = i, f.Size
		}
	}
	if fallback >= 0 {
		return candidates[fallback]
	}
	return candidates[0]
}
