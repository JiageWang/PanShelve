package pipeline

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"panshelve/internal/core"
	"panshelve/internal/db"
)

// maxJobRetries 是单个任务允许的最大失败重试次数（含自动补位与手动重试）。
// 达到该次数后任务保持 failed 状态，不再自动或手动重排。
const maxJobRetries = 3

type Job struct {
	ID             int64          `json:"id"`
	Type           string         `json:"type"`
	ResourceID     *int64         `json:"resourceId"`
	DriveAccountID *int64         `json:"driveAccountId"`
	Status         string         `json:"status"`
	Stage          string         `json:"stage"`
	Progress       float64        `json:"progress"`
	BytesDone      int64          `json:"bytesDone"`
	BytesTotal     int64          `json:"bytesTotal"`
	SpeedBPS       int64          `json:"speedBps"`
	Error          *string        `json:"error"`
	RetryCount     int            `json:"retryCount"`
	Payload        map[string]any `json:"payload"`
	TargetPath     *string        `json:"targetPath"`
	CreatedAt      string         `json:"createdAt"`
	UpdatedAt      string         `json:"updatedAt"`
	StartedAt      *string        `json:"startedAt"`
	FinishedAt     *string        `json:"finishedAt"`
	Resumable      bool           `json:"resumable"`
	StageLabel     string         `json:"stageLabel"`
}

const jobCols = "id, type, resource_id, drive_account_id, status, stage, progress, bytes_done, bytes_total, speed_bps, error, retry_count, payload_json, target_path, created_at, updated_at, started_at, finished_at"

func scanJob(row interface{ Scan(...any) error }) (Job, error) {
	var j Job
	var resID, accID sql.NullInt64
	var errMsg, target, started, finished sql.NullString
	var payload string
	err := row.Scan(&j.ID, &j.Type, &resID, &accID, &j.Status, &j.Stage, &j.Progress,
		&j.BytesDone, &j.BytesTotal, &j.SpeedBPS, &errMsg, &j.RetryCount, &payload, &target,
		&j.CreatedAt, &j.UpdatedAt, &started, &finished)
	if err != nil {
		return j, err
	}
	if resID.Valid {
		v := resID.Int64
		j.ResourceID = &v
	}
	if accID.Valid {
		v := accID.Int64
		j.DriveAccountID = &v
	}
	if errMsg.Valid {
		j.Error = &errMsg.String
	}
	if target.Valid {
		j.TargetPath = &target.String
	}
	if started.Valid {
		j.StartedAt = &started.String
	}
	if finished.Valid {
		j.FinishedAt = &finished.String
	}
	j.Payload = map[string]any{}
	db.ParseJSON(payload, &j.Payload)
	// 本地下载任务通过磁盘上的完整/部分文件续传，不依赖转存检查点
	if j.Type == JobTypeLocalDownload && j.Status != "completed" {
		j.Resumable = true
	} else if cp := loadCheckpoint(j.Payload); cp.Stage != "" && cp.Stage != StageCompleted {
		j.Resumable = true
	}
	j.StageLabel = stageDisplayName(j.Stage)
	return j, nil
}

// stageDisplayName 返回四阶段中文名，供前端任务列表与 SSE 统一展示。
func stageDisplayName(stage string) string {
	switch stage {
	case StageDownloading:
		return "下载中"
	case StageTransferring:
		return "转存中"
	case StageScraping:
		return "刮削中"
	case StageRenaming:
		return "重命名"
	case StageCompleted:
		return "已完成"
	case "queued":
		return "排队中"
	case "failed":
		return "失败"
	case "interrupted":
		return "已中断"
	default:
		return stage
	}
}

func GetJob(id int64) (Job, error) {
	return scanJob(db.DB.QueryRow("SELECT "+jobCols+" FROM jobs WHERE id = ?", id))
}

func ListJobs(status string, limit int) ([]Job, error) {
	args := []any{}
	where := ""
	if status != "" && status != "all" {
		where = " WHERE status = ?"
		args = append(args, status)
	}
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	args = append(args, limit)
	rows, err := db.DB.Query("SELECT "+jobCols+" FROM jobs"+where+" ORDER BY id DESC LIMIT ?", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Job{}
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, nil
}

// findExistingJob 按资源 ID 查找已存在的任务记录。
// 保证「一个任务始终一条记录」，重试/再次入队只改状态而不新增记录。
func findExistingJob(resourceID int64) (*Job, error) {
	if resourceID <= 0 {
		return nil, nil
	}
	row := db.DB.QueryRow("SELECT "+jobCols+" FROM jobs WHERE resource_id = ? ORDER BY id DESC LIMIT 1", resourceID)
	j, err := scanJob(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &j, nil
}

// findExistingLocalJob 按「key + season」或本地目录查找已有本地下载任务，
// 弥补本地下载 resource_id 恒为 0 导致无法去重的问题。
func findExistingLocalJob(payload map[string]any) (*Job, error) {
	key := payloadStr(payload, "key")
	season := payloadInt(payload, "season")
	localPath := payloadStr(payload, "localPath")
	if key == "" && localPath == "" {
		return nil, nil
	}
	rows, err := db.DB.Query("SELECT "+jobCols+" FROM jobs WHERE type = ? ORDER BY id DESC", JobTypeLocalDownload)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			continue
		}
		if key != "" && payloadStr(j.Payload, "key") == key && payloadInt(j.Payload, "season") == season {
			return &j, nil
		}
		if key == "" && localPath != "" && payloadStr(j.Payload, "localPath") == localPath {
			return &j, nil
		}
	}
	return nil, rows.Err()
}

// resetJob 复用既有任务记录，仅重置状态/进度并重新入队，不新建记录。
func resetJob(id int64, typ string, resourceID, accountID int64, payload map[string]any, bumpRetry bool) (Job, error) {
	if payload == nil {
		payload = map[string]any{}
	}
	retryExpr := "retry_count"
	if bumpRetry {
		retryExpr = "retry_count + 1"
	}
	args := []any{typ}
	resExpr := "resource_id"
	if resourceID > 0 {
		resExpr = "?"
		args = append(args, resourceID)
	}
	accExpr := "drive_account_id"
	if accountID > 0 {
		accExpr = "?"
		args = append(args, accountID)
	}
	// 重试/恢复保留检查点以便从中断阶段继续；仅在切换到替代资源时清空旧检查点。
	old, oldErr := GetJob(id)
	if oldErr == nil {
		if cp := loadCheckpoint(old.Payload); cp.Stage != "" && cp.Stage != StageCompleted {
			if resourceID <= 0 || old.ResourceID == nil || *old.ResourceID == resourceID {
				if _, ok := payload[checkpointKey]; !ok {
					payload[checkpointKey] = cp
				}
			}
		}
	}
	stage := "queued"
	progress := 0.0
	// 本地下载重试时保留已下载进度（执行时会按磁盘实际文件重新校准），避免进度条瞬间归零。
	keepLocalProgress := typ == JobTypeLocalDownload && oldErr == nil && old.Type == JobTypeLocalDownload
	progressExpr, doneExpr, totalExpr := "?", "0", "0"
	if keepLocalProgress {
		stage = StageDownloading
		progressExpr, doneExpr, totalExpr = "progress", "bytes_done", "bytes_total"
	} else if cp := loadCheckpoint(payload); stageAtLeast(cp.Stage, StageScraping) {
		stage = cp.Stage
		progress = progressForStage(cp.Stage)
	}
	updateArgs := append([]any{}, args...)
	updateArgs = append(updateArgs, stage)
	if !keepLocalProgress {
		updateArgs = append(updateArgs, progress)
	}
	updateArgs = append(updateArgs, db.ToJSON(payload), id)
	_, err := db.DB.Exec(`UPDATE jobs SET type = ?, resource_id = `+resExpr+`, drive_account_id = `+accExpr+`,
		status = 'queued', stage = ?, progress = `+progressExpr+`, bytes_done = `+doneExpr+`, bytes_total = `+totalExpr+`,
		error = NULL, target_path = NULL, finished_at = NULL, updated_at = datetime('now'),
		retry_count = `+retryExpr+`, payload_json = ? WHERE id = ?`, updateArgs...)
	if err != nil {
		return Job{}, err
	}
	j, err := GetJob(id)
	if err == nil {
		core.Bus.Publish("job", map[string]any{"action": "updated", "job": j})
		submitJob(j.ID)
	}
	return j, err
}

func EnqueueJob(typ string, resourceID, accountID int64, payload map[string]any) (Job, error) {
	if payload == nil {
		payload = map[string]any{}
	}
	// 已有同资源任务时只改状态，不新建记录；正在执行的任务直接返回。
	// 本地下载 resourceID 恒为 0，改按 payload 中的作品 key + 季号去重。
	var existing *Job
	var err error
	if resourceID > 0 {
		existing, err = findExistingJob(resourceID)
	} else {
		existing, err = findExistingLocalJob(payload)
	}
	if err != nil {
		return Job{}, err
	}
	if existing != nil {
		if existing.Status == "running" {
			return *existing, nil
		}
		// 已完成的资源被用户主动再次转存，视为一轮新执行，重置失败计数；
		// 失败/排队中复用则保留累计失败次数，最多重试 maxJobRetries 次。
		return resetJob(existing.ID, typ, resourceID, accountID, payload, false)
	}
	var r, a any
	if resourceID > 0 {
		r = resourceID
	}
	if accountID > 0 {
		a = accountID
	}
	res, err := db.DB.Exec(`INSERT INTO jobs (type, resource_id, drive_account_id, payload_json)
		VALUES (?, ?, ?, ?)`, typ, r, a, db.ToJSON(payload))
	if err != nil {
		return Job{}, err
	}
	id, _ := res.LastInsertId()
	j, err := GetJob(id)
	if err == nil {
		core.Bus.Publish("job", map[string]any{"action": "created", "job": j})
		submitJob(j.ID)
	}
	return j, err
}

// RetryJob 手动重试既有任务：仅将状态改回排队并累计失败次数，不新建记录。
// 失败次数达到 maxJobRetries 时终止重试。
func RetryJob(id int64) (Job, error) {
	j, err := GetJob(id)
	if err != nil {
		return Job{}, err
	}
	if j.Status == "running" {
		return Job{}, fmt.Errorf("任务正在执行中，请稍候")
	}
	if j.RetryCount >= maxJobRetries {
		return Job{}, fmt.Errorf("任务已失败 %d 次，达到最大重试次数（%d 次），已终止重试", j.RetryCount, maxJobRetries)
	}
	return resetJob(j.ID, j.Type, nullInt64Ptr(j.ResourceID), nullInt64Ptr(j.DriveAccountID), j.Payload, true)
}

// ResumeJob 恢复已中断/失败的任务：保留检查点并从上次完成的阶段继续执行，
// 不新建记录、不累计失败次数（与「重试」区分）。
func ResumeJob(id int64) (Job, error) {
	j, err := GetJob(id)
	if err != nil {
		return Job{}, err
	}
	switch j.Status {
	case "running":
		return Job{}, fmt.Errorf("任务正在执行中，请稍候")
	case "completed":
		return Job{}, fmt.Errorf("任务已完成，无需恢复")
	case "failed", "interrupted", "queued":
	default:
		return Job{}, fmt.Errorf("当前状态（%s）不可恢复", j.Status)
	}
	payload := map[string]any{}
	for k, v := range j.Payload {
		payload[k] = v
	}
	cp := loadCheckpoint(payload)
	stage := "queued"
	progress := 0.0
	if j.Type == JobTypeLocalDownload {
		stage = StageDownloading
		// 保留已下载进度，避免恢复瞬间进度条归零；执行时会按磁盘实际文件重新校准
		progress = j.Progress
	} else if stageAtLeast(cp.Stage, StageScraping) {
		stage = cp.Stage
		progress = progressForStage(cp.Stage)
	} else {
		stage = StageTransferring
		progress = progressForStage(StageTransferring)
	}
	_, err = db.DB.Exec(`UPDATE jobs SET status = 'queued', stage = ?, progress = ?, speed_bps = 0,
		error = NULL, finished_at = NULL, payload_json = ?, updated_at = datetime('now') WHERE id = ?`,
		stage, progress, db.ToJSON(payload), id)
	if err != nil {
		return Job{}, err
	}
	j, err = GetJob(id)
	if err == nil {
		core.Bus.Publish("job", map[string]any{"action": "updated", "job": j})
		submitJob(j.ID)
	}
	return j, err
}

// PauseJob 主动中断运行中的任务并保留已落地的完整/部分文件，
// 用户随后可通过 ResumeJob 从断点继续，而不是删除重建任务。
func PauseJob(id int64) (Job, error) {
	j, err := GetJob(id)
	if err != nil {
		return Job{}, err
	}
	if j.Status != "running" {
		return Job{}, fmt.Errorf("仅运行中的任务可以暂停")
	}
	Q.Cancel(id)
	deadline := time.Now().Add(5 * time.Second)
	for Q.IsRunning(id) && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if Q.IsRunning(id) {
		// 撤销取消标记，避免任务在下一个阶段边界静默退出而状态滞留 running。
		Q.Uncancel(id)
		return Job{}, fmt.Errorf("任务仍在收尾，请稍候再试")
	}
	stage := j.Stage
	if j.Type == JobTypeLocalDownload {
		stage = StageDownloading
	}
	msg := "任务已暂停，点击「继续下载」从已下载部分续传"
	if j.Type != JobTypeLocalDownload {
		msg = "任务已暂停，点击「恢复」从上次阶段继续"
	}
	// 条件更新：等待期间任务可能已完成或失败，不能把终态覆写成 interrupted。
	res, err := db.DB.Exec(`UPDATE jobs SET status = 'interrupted', stage = ?, speed_bps = 0, error = ?,
		finished_at = datetime('now'), updated_at = datetime('now') WHERE id = ? AND status = 'running'`, stage, msg, id)
	if err != nil {
		return Job{}, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return GetJob(id)
	}
	j, err = GetJob(id)
	if err == nil {
		core.Bus.Publish("job", map[string]any{"action": "updated", "job": j})
	}
	return j, err
}

// MarkStaleRunningInterrupted 将服务重启后残留的 running 任务标记为「已中断」，
// 保留其阶段与检查点，用户可在任务列表点击「恢复任务」从断点继续。
func MarkStaleRunningInterrupted() int {
	rows, err := db.DB.Query("SELECT " + jobCols + " FROM jobs WHERE status = 'running'")
	if err != nil {
		return 0
	}
	stale := []Job{}
	for rows.Next() {
		if j, err := scanJob(rows); err == nil {
			stale = append(stale, j)
		}
	}
	_ = rows.Close()
	msg := "任务因服务重启或进程退出而中断，点击「恢复任务」从上次阶段继续"
	for _, j := range stale {
		_, _ = db.DB.Exec("UPDATE jobs SET status = 'interrupted', speed_bps = 0, error = ?, finished_at = datetime('now'), updated_at = datetime('now') WHERE id = ?", msg, j.ID)
		if updated, err := GetJob(j.ID); err == nil {
			core.Bus.Publish("job", map[string]any{"action": "updated", "job": updated})
		}
	}
	return len(stale)
}

func UpdateJob(id int64, status, stage string, progress float64, done, total int64, errMsg *string, targetPath *string) {
	UpdateJobWithSpeed(id, status, stage, progress, done, total, 0, errMsg, targetPath)
}

// UpdateJobWithSpeed 在更新任务进度的同时写入实时下载速率（字节/秒），
// 供任务管理展示「下载速度」，非下载任务或终态传 0 即可。
func UpdateJobWithSpeed(id int64, status, stage string, progress float64, done, total, speedBPS int64,
	errMsg *string, targetPath *string) {
	if speedBPS < 0 {
		speedBPS = 0
	}
	_, _ = db.DB.Exec(`UPDATE jobs SET status = ?, stage = ?, progress = ?, bytes_done = ?, bytes_total = ?,
		speed_bps = ?, error = ?, target_path = COALESCE(?, target_path), updated_at = datetime('now'),
		started_at = CASE WHEN started_at IS NULL THEN datetime('now') ELSE started_at END,
		finished_at = CASE WHEN ? IN ('completed', 'failed') THEN datetime('now') ELSE NULL END
		WHERE id = ?`, status, stage, progress, done, total, speedBPS, errMsg, targetPath, status, id)
	if j, err := GetJob(id); err == nil {
		core.Bus.Publish("job", map[string]any{"action": "updated", "job": j})
	}
}

// JobQueue 使用条件变量控制并发上限，支持运行时动态调低/调高 limit，
// 不会像替换信号量通道那样让运行中 goroutine 释放到旧通道导致上限失效。
type JobQueue struct {
	mu        sync.Mutex
	cond      *sync.Cond
	limit     int
	active    int
	running   map[int64]bool
	cancelled map[int64]bool
}

var Q = &JobQueue{
	limit:     2,
	running:   map[int64]bool{},
	cancelled: map[int64]bool{},
}

func init() {
	Q.cond = sync.NewCond(&Q.mu)
}

func (q *JobQueue) acquire() {
	q.mu.Lock()
	for q.active >= q.limit {
		q.cond.Wait()
	}
	q.active++
	q.mu.Unlock()
}

func (q *JobQueue) release() {
	q.mu.Lock()
	q.active--
	q.cond.Signal()
	q.mu.Unlock()
}

// Cancel 标记任务已取消，使执行中的 ExecuteJob 在下一个阶段边界退出。
func (q *JobQueue) Cancel(id int64) {
	q.mu.Lock()
	q.cancelled[id] = true
	q.mu.Unlock()
}

// Uncancel 撤销尚未生效的取消标记，供暂停等待超时后恢复任务正常运行。
func (q *JobQueue) Uncancel(id int64) {
	q.mu.Lock()
	delete(q.cancelled, id)
	q.mu.Unlock()
}

func (q *JobQueue) IsCancelled(id int64) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.cancelled[id]
}

func (q *JobQueue) IsRunning(id int64) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.running[id]
}

func (q *JobQueue) clearCancelled(id int64) {
	q.mu.Lock()
	delete(q.cancelled, id)
	q.mu.Unlock()
}

// submitJob 供测试注入以隔离实际执行；生产环境始终走 Q.Submit。
// 在 init 中赋值以避免与 Q.Submit 形成包级变量初始化环。
var submitJob func(int64)

func init() { submitJob = func(id int64) { Q.Submit(id) } }

func (q *JobQueue) SetConcurrency(n int) {
	if n < 1 {
		n = 1
	}
	if n > 8 {
		n = 8
	}
	q.mu.Lock()
	q.limit = n
	q.cond.Broadcast()
	q.mu.Unlock()
}

func (q *JobQueue) Concurrency() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.limit
}

func (q *JobQueue) Submit(id int64) {
	q.mu.Lock()
	if q.running[id] {
		q.mu.Unlock()
		return
	}
	q.running[id] = true
	q.mu.Unlock()

	go func() {
		defer func() {
			q.mu.Lock()
			delete(q.running, id)
			q.mu.Unlock()
			q.clearCancelled(id)
		}()
		q.acquire()
		defer q.release()
		if q.IsCancelled(id) {
			return
		}
		j, err := GetJob(id)
		if err != nil || j.Status == "completed" {
			return
		}
		if err := ExecuteJob(j); err != nil {
			if err == errJobCancelled {
				return
			}
			msg := err.Error()
			core.LogError("Pipeline", "任务失败", map[string]any{"jobId": id, "error": msg})
			failStage := j.Stage
			if cp := loadCheckpoint(j.Payload); cp.Stage != "" && cp.Stage != StageCompleted {
				failStage = cp.Stage
			}
			if failStage == "" {
				failStage = "failed"
			}
			UpdateJob(id, "failed", failStage, j.Progress, j.BytesDone, j.BytesTotal, &msg, nil)
			j.Error = &msg
			if j.RetryCount >= maxJobRetries {
				core.LogWarn("Pipeline", "任务失败已达最大重试次数，终止重试",
					map[string]any{"jobId": id, "retryCount": j.RetryCount})
				return
			}
			// 本地下载任务只需重试同一份网盘文件，不做在线资源自动补位
			if j.Type != JobTypeLocalDownload {
				go TrySelfHeal(j)
			}
		}
	}()
}

// DedupeJobs 清理历史遗留的重复任务记录：同一资源只保留最新一条，
// 并把组内最大失败次数合并到保留记录，保证「一个任务始终一条记录」。
func DedupeJobs() {
	rows, err := db.DB.Query("SELECT " + jobCols + " FROM jobs ORDER BY id ASC")
	if err != nil {
		return
	}
	defer rows.Close()
	all := []Job{}
	for rows.Next() {
		if j, err := scanJob(rows); err == nil {
			all = append(all, j)
		}
	}
	_ = rows.Close() // 先关闭查询结果集，再执行写入（SQLite 连接池上限为 4）

	type group struct {
		keepID     int64
		running    bool
		maxRetries int
	}
	groups := map[string]*group{}
	for _, j := range all {
		var key string
		if j.ResourceID != nil && *j.ResourceID > 0 {
			key = fmt.Sprintf("res:%d", *j.ResourceID)
		} else if j.Type == JobTypeLocalDownload {
			if k := payloadStr(j.Payload, "key"); k != "" {
				key = fmt.Sprintf("local:%s:%d", k, payloadInt(j.Payload, "season"))
			}
		}
		if key == "" {
			continue
		}
		g := groups[key]
		if g == nil {
			groups[key] = &group{keepID: j.ID, running: j.Status == "running", maxRetries: j.RetryCount}
			continue
		}
		if j.RetryCount > g.maxRetries {
			g.maxRetries = j.RetryCount
		}
		if g.running && j.Status != "running" {
			// 绝不能删除正在执行的任务记录
			_, _ = db.DB.Exec("DELETE FROM jobs WHERE id = ?", j.ID)
			continue
		}
		if res, err := db.DB.Exec("DELETE FROM jobs WHERE id = ?", g.keepID); err == nil {
			if n, _ := res.RowsAffected(); n > 0 {
				g.keepID = j.ID
				g.running = j.Status == "running"
			}
		}
	}
	for _, g := range groups {
		_, _ = db.DB.Exec("UPDATE jobs SET retry_count = ? WHERE id = ? AND retry_count < ?", g.maxRetries, g.keepID, g.maxRetries)
	}
}

// MigrateLegacyLocalDownloadJobs 修正早期以 "download" 类型创建的本地下载任务。
// 这类任务 payload 含 localRoot/key/files，但类型与转存任务相同，恢复时会被误当作
// 网盘转存执行并因缺少 shareUrl 失败；仅迁移未完成任务，避免改动历史转存记录。
func MigrateLegacyLocalDownloadJobs() int {
	rows, err := db.DB.Query("SELECT id, payload_json FROM jobs WHERE type = ? AND status != ?", "download", "completed")
	if err != nil {
		return 0
	}
	ids := []int64{}
	for rows.Next() {
		var id int64
		var raw string
		if err := rows.Scan(&id, &raw); err != nil {
			continue
		}
		var p map[string]any
		if json.Unmarshal([]byte(raw), &p) != nil {
			continue
		}
		if payloadStr(p, "localRoot") != "" && payloadStr(p, "key") != "" && p["files"] != nil {
			ids = append(ids, id)
		}
	}
	_ = rows.Close()
	for _, id := range ids {
		_, _ = db.DB.Exec("UPDATE jobs SET type = ? WHERE id = ? AND type = ?", JobTypeLocalDownload, id, "download")
	}
	return len(ids)
}

func (q *JobQueue) ResumePending() {
	MigrateLegacyLocalDownloadJobs()
	DedupeJobs()
	MarkStaleRunningInterrupted()
	jobs, err := ListJobs("queued", 100)
	if err != nil {
		return
	}
	for _, j := range jobs {
		submitJob(j.ID)
	}
}
