// Command server 是 Samba Web 平台后端入口。
package main

import (
	"context"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/lang/samba-web-platform/backend/internal/audit"
	"github.com/lang/samba-web-platform/backend/internal/auth"
	"github.com/lang/samba-web-platform/backend/internal/config"
	"github.com/lang/samba-web-platform/backend/internal/db"
	"github.com/lang/samba-web-platform/backend/internal/handler"
	"github.com/lang/samba-web-platform/backend/internal/middleware"
	"github.com/lang/samba-web-platform/backend/internal/operator"
	"github.com/lang/samba-web-platform/backend/internal/repository"
	"github.com/lang/samba-web-platform/backend/internal/service"
	"github.com/lang/samba-web-platform/backend/internal/streamaudit"
)

func main() {
	cfgPath := flag.String("config", "", "YAML 配置文件路径(可选; 敏感项必须走环境变量)")
	flag.Parse()

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		logger.Error("load config", "err", err)
		os.Exit(1)
	}

	// DB(业务库 + 独立审计库)
	bizDB, err := db.Open(cfg.DB.ResolveDSN())
	if err != nil {
		logger.Error("open biz db", "err", err)
		os.Exit(1)
	}
	auditDB, err := db.OpenAudit(cfg.Audit.DBPath)
	if err != nil {
		logger.Error("open audit db", "err", err)
		os.Exit(1)
	}

	// 仓储
	userRepo := repository.NewUserRepo(bizDB)
	sessionRepo := repository.NewSessionRepo(bizDB)
	shareRepo := repository.NewShareRepo(bizDB)
	roleRepo := repository.NewRoleRepo(bizDB)
	roleAccessRepo := repository.NewRoleAccessRepo(bizDB)
	userRoleRepo := repository.NewUserRoleRepo(bizDB)

	// 服务
	auditLogger := audit.NewLogger(auditDB, logger, cfg.Audit.RetentionDays)
	sessionSvc := service.NewSessionService(sessionRepo, cfg.Server.SessionTTL, logger)
	mounter := operator.NewMounter(cfg.Mounts.BaseDir, cfg.Server.ReadyzProbeTTL, logger)
	rbacSvc := service.NewRBACService(roleRepo, roleAccessRepo, userRoleRepo, shareRepo)
	shareSvc := service.NewShareService(shareRepo, rbacSvc, mounter, cfg.Server.ReadyzProbeTTL)

	// 文件服务(阶段 2a: 只读浏览+下载)
	// 2026-12-09 review 修复: ShareRepoAdapter 改走 ShareRepo.GetByID 单条查询
	// (旧版 ListActive 全表扫+线性找); FileService 注入 mounter(容量探测带超时)。
	// RBAC 改造(2026-12-11): AccessRepoAdapter.Resolver = RBACService,
	// 权限解析全部走 User→Role→RoleShareAccess→Share 链(fail-closed)。
	// 目录级 ACL(2026-12-11): ResolveUserAccess 带 userPath — 授权前缀
	// (role_share_access.allowed_path)不覆盖目标路径即拒绝; FileService
	// 另挂 ACLResolver 做 ListDir 兄弟条目过滤。
	shareRepoAdapter := &service.ShareRepoAdapter{Repo: shareRepo}
	accessRepoAdapter := &service.AccessRepoAdapter{Resolver: rbacSvc}
	fileSvc := service.NewFileService(shareRepoAdapter, accessRepoAdapter, mounter)
	fileSvc.SetACLResolver(rbacSvc) // *RBACService.UserACLs 满足 aclFilter 接口

	// 写服务(阶段 2b: mkdir/rename/delete)
	writeSvc := service.NewWriteService(shareRepoAdapter, accessRepoAdapter)

	// 回收站服务(Soft Delete, 2026-12-12): 删除改为移入共享根下 .trash/
	// (同挂载点原子 rename), trash_items 表跟踪; 30 天自动清理(可配置)。
	trashSvc := service.NewTrashService(bizDB, shareRepoAdapter, accessRepoAdapter, rbacSvc, cfg.Server.TrashRetention)
	writeSvc.SetTrash(trashSvc)

	// 上传服务(阶段 3: 分片上传; 分片暂存在容器本地盘 /app/data/uploads)
	// 2026-12-09 review 修复: 注入 mounter(Init 容量校验走带超时探测, 不裸调 statfs);
	// Complete 异步化后, 优雅退出前等后台合并收尾(WaitMerge)。
	uploadSvc := service.NewUploadService(bizDB, shareRepoAdapter, accessRepoAdapter,
		filepath.Join("/app/data", "uploads"), mounter)
	// 2026-12-13: 合并终态审计注入(doMerge 成功/失败写 audit.db — slog 随容器
	// 重启蒸发, 56GB 悬案后补的证据链)。adapter 把 service 层接口调到 audit.Logger。
	uploadSvc.SetMergeAuditor(&mergeAuditorAdapter{logger: auditLogger})

	// 阶段3: 上传中路径拦截 — 有活跃上传的路径禁止下载/写操作(409)
	guard := func(shareID, userPath string) bool { return uploadSvc.HasActiveUploadOnPath(shareID, userPath) }
	fileSvc.SetUploadGuard(guard)
	writeSvc.SetUploadGuard(guard)

	// 移动/复制服务(2026-12-16): 同共享移动同步 rename(handler 直接走
	// writeSvc.Rename); 复制/跨共享移动走 transfer_tasks 异步任务。
	// 权限读侧复用 AccessRepoAdapter.CanRead, 写侧 CanWrite; uploadGuard
	// 复用上传活跃路径拦截(与 mkdir/rename/delete 同语义)。
	transferSvc := service.NewTransferService(bizDB, shareRepoAdapter, accessRepoAdapter,
		accessRepoAdapter, guard, logger)
	transferSvc.SetTransferAuditor(&transferAuditorAdapter{logger: auditLogger})

	// 网页播放进度记忆/断点续播(2026-12-16): 按用户隔离的播放位置表
	// playback_progress。权限读侧复用 AccessRepoAdapter.CanRead(只读用户
	// 也可记进度); 路径安全/存在性在 ProgressService 内部走 fsafe 全链。
	progressSvc := service.NewProgressService(bizDB, shareRepoAdapter, accessRepoAdapter)

	// 文件/目录名搜索(2026-12-21): 实时有限扫描, 无索引无后台任务。
	// 依赖三件套: ShareRepo(共享元数据) + RBACService(可读共享列表/目录级
	// ACL/命中复核, fail-closed) + Mounter(IsOnline 预检, 离线共享不扫描
	// — 僵死 CIFS 上 ReadDir 会 hang 在内核态)。
	searchSvc := service.NewSearchService(shareRepo, rbacSvc, mounter)

	// 认证 provider(可插拔)
	provider, err := auth.NewProvider(cfg.Auth.Provider, userRepo, cfg.Auth.BcryptCost)
	if err != nil {
		logger.Error("init auth provider", "err", err)
		os.Exit(1)
	}

	// CSRF 密钥: 复用 cookie secret 派生(独立子密钥, 防混用)
	csrfSec := deriveCSRFKey([]byte(cfg.Auth.SecretKey))
	// stream-token 签名子密钥: 同样从 cookie secret 派生, 域分隔串隔离
	// (2026-12-11 新增: 本地播放器临时直链鉴权)。
	// 用 handler.DeriveStreamKey(与校验端同一实现), 防两份实现漂移。
	streamSec := handler.DeriveStreamKey([]byte(cfg.Auth.SecretKey))

	api := &handler.API{
		Cfg:         cfg,
		Provider:    provider,
		Users:       userRepo,
		Sessions:    sessionSvc,
		Shares:      shareSvc,
		Files:       fileSvc,
		Writes:      writeSvc,
		Trash:       trashSvc,
		Transfers:   transferSvc,
		Progress:    progressSvc,
		Search:      searchSvc,
		Uploads:     uploadSvc,
		Audit:       auditLogger,
		CSRFSec:     csrfSec,
		StreamSec:   streamSec,
		StreamAudit: streamaudit.New(streamaudit.DefaultWindow),
		RBAC:        rbacSvc,
		Roles:       roleRepo,
		RoleAccess:  roleAccessRepo,
		UserRoles:   userRoleRepo,
		Logger:      logger,
	}

	mux := http.NewServeMux()
	api.Register(mux)

	// 静态文件(前端构建产物); 开发模式由 Vite dev server 代理, 此处生产用
	if st, err := os.Stat(cfg.Server.StaticDir); err == nil && st.IsDir() {
		// SPA fallback: serve index.html for unknown paths (React Router)
		mux.Handle("/", spaFileServer(cfg.Server.StaticDir))
	} else {
		mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, `{"error":"frontend not built"}`, http.StatusNotFound)
		})
		logger.Warn("static dir not found, serving API only", "dir", cfg.Server.StaticDir)
	}

	// 中间件链: Recover > Log > mux
	root := middleware.Recover(logger)(middleware.Log(logger)(mux))

	srv := &http.Server{
		Addr:              cfg.Server.Addr,
		Handler:           root,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      300 * time.Second, // 大文件下载预留; 阶段2细化
		IdleTimeout:       120 * time.Second,
	}

	// 后台任务: 审计 worker + 会话清理 + 上传 TTL 清理
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	auditLogger.StartWorker(ctx)
	go func() {
		ticker := time.NewTicker(10 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				sessionSvc.PurgeExpired()
			}
		}
	}()
	// 上传 TTL 清理: 每小时扫一次过期未完成上传(判活依据=最后一片到达时间)
	go func() {
		ticker := time.NewTicker(1 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if n, err := uploadSvc.PurgeExpired(); err != nil {
					logger.Error("upload ttl purge", "err", err)
				} else if n > 0 {
					logger.Info("upload ttl purged", "count", n)
				}
			}
		}
	}()
	// 回收站自动清理(Soft Delete, 2026-12-12): 启动时跑一次 + 每 24h 一轮,
	// 物理删除超过 TrashRetention(默认 30 天)的 .trash 实体与 DB 记录(防爆盘)。
	go func() {
		runOnce := func() {
			if n, err := trashSvc.PurgeExpired(); err != nil {
				logger.Error("trash purge", "err", err)
			} else if n > 0 {
				logger.Info("trash purged", "count", n)
			}
		}
		runOnce()
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				runOnce()
			}
		}
	}()

	// 优雅退出
	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
		<-sig
		logger.Info("shutting down")
		cancel()
		// 2026-12-09 review 修复: 等后台上传合并 goroutine 收尾(最多 30s),
		// 防合并中途进程退出留下 merging 僵尸状态与半截临时文件。
		uploadSvc.WaitMerge(30 * time.Second)
		shutdownCtx, c := context.WithTimeout(context.Background(), cfg.Server.ShutdownTimeout)
		defer c()
		_ = srv.Shutdown(shutdownCtx)
	}()

	logger.Info("server starting", "addr", cfg.Server.Addr, "auth_provider", cfg.Auth.Provider)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		logger.Error("server error", "err", err)
		os.Exit(1)
	}
}

// mergeAuditorAdapter 把 service.MergeAuditor 接到 *audit.Logger(2026-12-13)。
// doMerge 在后台 goroutine 跑, 无 http.Request → IP 留空; username 由 Logger
// 侧按 userID 反查? 不 — audit.Event.Username 允许空(历史事件同样可空),
// resource/detail 已携带定位信息(uploadID 兜底路径 + size/sha256)。
type mergeAuditorAdapter struct{ logger *audit.Logger }

func (a mergeAuditorAdapter) LogMergeEvent(userID, action, resource, detail string, ok bool) {
	a.logger.Log(audit.Event{
		UserID:   userID,
		Action:   action,
		Resource: resource,
		Detail:   detail,
		Success:  ok,
	})
}

// transferAuditorAdapter 把 service.TransferAuditor 接到 *audit.Logger
// (2026-12-16 移动/复制异步任务终态审计; 与 mergeAuditorAdapter 同构 —
// 后台 goroutine 无 http.Request, IP 留空, username 由 audit 侧按 userID 反查可空)。
type transferAuditorAdapter struct{ logger *audit.Logger }

func (a transferAuditorAdapter) LogTransferEvent(userID, action, resource, detail string, ok bool) {
	a.logger.Log(audit.Event{
		UserID:   userID,
		Action:   action,
		Resource: resource,
		Detail:   detail,
		Success:  ok,
	})
}
