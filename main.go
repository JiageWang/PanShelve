package main

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/robfig/cron/v3"
	"panshelve/internal/api"
	"panshelve/internal/auth"
	"panshelve/internal/config"
	"panshelve/internal/core"
	"panshelve/internal/db"
	"panshelve/internal/drives"
	"panshelve/internal/medialib"
	"panshelve/internal/pipeline"
	"panshelve/internal/sources"
	"panshelve/internal/strm"
)

//go:embed all:web/dist
var webDist embed.FS

func main() {
	config.Load()
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))
	if err := config.Validate(); err != nil {
		slog.Error("安全配置校验失败", "error", err)
		os.Exit(1)
	}
	core.InitCrypto()

	if err := db.Init(); err != nil {
		slog.Error("初始化数据库失败", "error", err)
		os.Exit(1)
	}
	if err := auth.InitAdmin(); err != nil {
		slog.Error("初始化管理员失败", "error", err)
		os.Exit(1)
	}
	db.UpgradeLegacyNaming()
	db.UpgradeLegacyPaths()
	sources.RepairResourceLinks()
	sources.MigrateDedupResources()
	sources.InitLinkCache()
	pipeline.Q.SetConcurrency(db.GetSettings().Scheduler.MaxConcurrentDownload)
	pipeline.Q.ResumePending()
	startScheduler()

	staticFS, err := fs.Sub(webDist, "web/dist")
	if err != nil {
		slog.Error("加载内嵌前端失败", "error", err)
		os.Exit(1)
	}

	addr := config.C.Host + ":" + strconv.Itoa(config.C.Port)
	server := &http.Server{
		Addr:              addr,
		Handler:           api.NewHandler(staticFS),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		slog.Info("PanShelve 已启动", "addr", addr, "dataDir", config.C.DataDir)
		if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("HTTP 服务异常", "error", err)
			os.Exit(1)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = server.Shutdown(ctx)
	core.FlushLogs()
	if conn := db.GetDB(); conn != nil {
		_ = conn.Close()
	}
	slog.Info("服务已停止")
}

// runStrmLocalSync 由定时任务与事件触发调用，播放地址自动取运行时地址与端口。
func runStrmLocalSync() {
	_, _ = strm.SyncLocal(strm.BaseURL(nil))
}

func startScheduler() {
	c := cron.New()
	var mu sync.Mutex
	registered := map[string]cron.EntryID{}
	specs := map[string]string{}

	reload := func() {
		settings := db.GetSettings()
		s := settings.Scheduler
		pipeline.Q.SetConcurrency(s.MaxConcurrentDownload)
		mu.Lock()
		defer mu.Unlock()
		desired := map[string]string{}
		if s.Enabled {
			desired["scan"] = s.ScanCron
			desired["selfHeal"] = s.SelfHealCron
			desired["refresh"] = s.RefreshDriveCron
			// 主动滚动续签夸克/百度/阿里云盘登录态，避免 access_token / STOKEN / __puus 到期
			desired["keepAlive"] = "*/15 * * * *"
			// 阿里云盘 access_token 有效期更短，额外每 5 分钟单独续签一次
			desired["keepAliveAliyun"] = "*/5 * * * *"
			// 本地 strm 目录定时同步（需配置至少一个本地导出目录）
			if strm.SyncNeeded(settings) {
				desired["strmSync"] = settings.Strm.SyncCron
			}
		}
		jobs := map[string]func(){
			"scan":            func() { _, _, _ = sources.ScanAllChannels() },
			"selfHeal":        selfHealFailed,
			"refresh":         drives.CheckAllAccounts,
			"keepAlive":       drives.KeepAliveAccounts,
			"keepAliveAliyun": drives.KeepAliveAliyunAccounts,
			"strmSync":        runStrmLocalSync,
		}
		// 先注册新任务再移除旧任务，保证未变更的定时任务在设置重载时无调度空窗
		for name, spec := range desired {
			if spec0, ok := specs[name]; ok && spec0 == spec {
				continue
			}
			id, err := c.AddFunc(spec, jobs[name])
			if err != nil {
				core.LogWarn("Scheduler", fmt.Sprintf("定时任务 %s 的表达式无效 (%s): %v", name, spec, err))
				continue
			}
			if old, ok := registered[name]; ok {
				c.Remove(old)
			}
			registered[name] = id
			specs[name] = spec
		}
		for name, old := range registered {
			if _, ok := desired[name]; !ok {
				c.Remove(old)
				delete(registered, name)
				delete(specs, name)
			}
		}
	}
	reload()
	c.Start()

	var syncTimerMu sync.Mutex
	var syncTimer *time.Timer
	scheduleStrmSync := func() {
		syncTimerMu.Lock()
		defer syncTimerMu.Unlock()
		if syncTimer != nil {
			syncTimer.Stop()
		}
		syncTimer = time.AfterFunc(2*time.Second, func() {
			if !strm.SyncNeeded(db.GetSettings()) {
				return
			}
			runStrmLocalSync()
		})
	}
	core.Bus.Subscribe("settings", func(any) {
		reload()
		go drives.RefreshHubFoldersForAllAccounts()
		scheduleStrmSync()
	})
	core.Bus.Subscribe("medialib", func(e any) {
		if m, ok := e.(map[string]any); ok {
			switch m["action"] {
			case "scan_complete", "deleted", "season_deleted":
				scheduleStrmSync()
			}
		}
	})
	// 转存任务完成后自动扫描网盘并刮削，串行执行避免并发重入
	var scanTimerMu sync.Mutex
	var scanTimer *time.Timer
	autoScanCh := make(chan struct{}, 1)
	go func() {
		for range autoScanCh {
			for len(autoScanCh) > 0 {
				<-autoScanCh
			}
			// 网盘目录存在最终一致性延迟：首次未发现新资源或扫描出错时，延迟补扫一次
			for attempt := 0; attempt < 2; attempt++ {
				if attempt > 0 {
					time.Sleep(6 * time.Second)
				}
				core.LogInfo("Scheduler", "转存完成后自动扫描网盘并刮削", map[string]any{"attempt": attempt + 1})
				res, err := medialib.ScanContext(context.Background(), false)
				if err != nil {
					core.LogWarn("Scheduler", "转存后自动扫描失败", map[string]any{"error": err.Error()})
					continue
				}
				if res.Found > 0 && len(res.Errors) == 0 {
					break
				}
			}
		}
	}()
	core.Bus.Subscribe("job", func(e any) {
		m, ok := e.(map[string]any)
		if !ok || m["action"] != "updated" {
			return
		}
		j, ok := m["job"].(pipeline.Job)
		if !ok || j.Type != "download" || j.Status != "completed" {
			return
		}
		scanTimerMu.Lock()
		if scanTimer != nil {
			scanTimer.Stop()
		}
		scanTimer = time.AfterFunc(3*time.Second, func() {
			select {
			case autoScanCh <- struct{}{}:
			default:
			}
		})
		scanTimerMu.Unlock()
	})
	// 启动即续签阿里云盘；随后 shortly 再对全部网盘保活一次，避免等满周期才发现 token 过期
	go func() {
		drives.KeepAliveAliyunAccounts()
		time.Sleep(20 * time.Second)
		drives.KeepAliveAccounts()
	}()
	if strm.SyncNeeded(db.GetSettings()) {
		go runStrmLocalSync()
	}
	core.LogInfo("Scheduler", "定时任务已启动")
}

func selfHealFailed() {
	jobs, err := pipeline.ListJobs("failed", 30)
	if err != nil {
		return
	}
	limit := db.GetSettings().Scheduler.AutoRetryLimit
	if limit > 3 {
		limit = 3
	}
	for _, j := range jobs {
		if j.RetryCount >= limit {
			continue
		}
		if j.StartedAt != nil {
			t, err := time.Parse("2006-01-02 15:04:05", *j.StartedAt)
			if err == nil && time.Since(t) > 24*time.Hour {
				continue
			}
		}
		pipeline.TrySelfHeal(j)
	}
}
