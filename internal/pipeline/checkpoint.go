package pipeline

import (
	"encoding/json"

	"panshelve/internal/db"
	"panshelve/internal/drives"
	"panshelve/internal/metadata"
)

// 转存任务对外展示的四个阶段（与前端步骤条保持一致）。
const (
	StageTransferring = "transferring" // 转存中：解析分享、择优、转存到 temp、定位真实文件
	StageScraping     = "scraping"     // 刮削中：从 TMDB 拉取权威元数据
	StageRenaming     = "renaming"     // 重命名：按命名模板重命名、建目录、移动归位
	StageCompleted    = "completed"    // 已完成
)

const checkpointKey = "checkpoint"

// JobCheckpoint 持久化在 jobs.payload_json 中，用于任务中断后从上次完成的阶段继续执行。
// 每个阶段完成后立即落盘；阶段内重试保持幂等（转存前先检查 temp 中是否已有目标文件）。
type JobCheckpoint struct {
	Stage         string                  `json:"stage"`
	Chosen        drives.ShareFile        `json:"chosen"`
	TempDir       string                  `json:"tempDir"`
	AccountID     int64                   `json:"accountId"`
	RemoteFile    *drives.DriveFile       `json:"remoteFile,omitempty"`
	SaveAttempted bool                    `json:"saveAttempted,omitempty"`
	OrgInput      *metadata.OrganizeInput `json:"orgInput,omitempty"`
	CloudPath     string                  `json:"cloudPath,omitempty"`
	// 批量转存（剧集按季/全季）时逐文件保存进度，支持中断恢复与幂等跳过。
	Selection *TransferSelection `json:"selection,omitempty"`
	Items     []CheckpointItem   `json:"items,omitempty"`
}

// CheckpointItem 记录批量转存中单个文件的落地与归位状态。
type CheckpointItem struct {
	Chosen     drives.ShareFile        `json:"chosen"`
	RemoteFile *drives.DriveFile       `json:"remoteFile,omitempty"`
	OrgInput   *metadata.OrganizeInput `json:"orgInput,omitempty"`
	CloudPath  string                  `json:"cloudPath,omitempty"`
	Done       bool                    `json:"done,omitempty"`
}

// progressForStage 返回各阶段对应的进度值与目标路径（用于中断后恢复时还原展示）。
func progressForStage(stage string) float64 {
	switch stage {
	case StageTransferring:
		return 0.15
	case StageScraping:
		return 0.55
	case StageRenaming:
		return 0.8
	case StageCompleted:
		return 1
	default:
		return 0
	}
}

func loadCheckpoint(payload map[string]any) JobCheckpoint {
	var cp JobCheckpoint
	raw, ok := payload[checkpointKey]
	if !ok || raw == nil {
		return cp
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return cp
	}
	_ = json.Unmarshal(b, &cp)
	return cp
}

// saveCheckpoint 把检查点写回任务 payload 并同步刷新内存中的任务对象，避免后续阶段使用旧 payload 覆盖。
func saveCheckpoint(jobID int64, payload map[string]any, cp JobCheckpoint) {
	payload[checkpointKey] = cp
	_, _ = db.DB.Exec("UPDATE jobs SET payload_json = ?, updated_at = datetime('now') WHERE id = ?", db.ToJSON(payload), jobID)
}

// stageAtLeast 判断检查点是否已到达指定阶段（用于恢复时跳过已完成阶段）。
func stageAtLeast(stage, target string) bool {
	order := map[string]int{
		"":                0,
		StageTransferring: 1,
		StageScraping:     2,
		StageRenaming:     3,
		StageCompleted:    4,
	}
	return order[stage] >= order[target]
}
