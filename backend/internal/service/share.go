package service

import (
	"context"
	"time"

	"github.com/lang/samba-web-platform/backend/internal/model"
	"github.com/lang/samba-web-platform/backend/internal/operator"
	"github.com/lang/samba-web-platform/backend/internal/repository"
)

// ShareService 共享列表业务: RBAC 改造(2026-12-11) — 用户可见共享 =
// 角色链授权(ListAccessibleShares) ∩ shares(active), 叠加 operator 实时探测。
type ShareService struct {
	shares   *repository.ShareRepo
	rbac     *RBACService
	mounter  *operator.Mounter
	probeTTL time.Duration
}

func NewShareService(shares *repository.ShareRepo, rbac *RBACService, mounter *operator.Mounter, probeTTL time.Duration) *ShareService {
	return &ShareService{shares: shares, rbac: rbac, mounter: mounter, probeTTL: probeTTL}
}

// ListForUser 返回用户可读的共享视图列表(RBAC 角色链解析)。
// 探测结果带短 TTL 缓存(避免每次列表请求都打 statfs)。
func (s *ShareService) ListForUser(ctx context.Context, userID string) ([]model.ShareView, error) {
	accessList, err := s.rbac.ListAccessibleShares(userID)
	if err != nil {
		return nil, err
	}
	allShares, err := s.shares.ListActive()
	if err != nil {
		return nil, err
	}
	// 建索引
	shareByID := make(map[string]model.Share, len(allShares))
	for _, sh := range allShares {
		shareByID[sh.ShareID] = sh
	}
	out := make([]model.ShareView, 0, len(accessList))
	for _, a := range accessList {
		sh, ok := shareByID[a.ShareID]
		if !ok {
			continue // 授权了但共享已下线/删除 → 不展示
		}
		out = append(out, model.ShareView{
			ShareID:     sh.ShareID,
			Name:        sh.Name,
			MountPoint:  sh.MountPoint,
			ReadOnly:    sh.ReadOnly,
			Online:      s.mounter.IsOnline(ctx, sh),
			CanWrite:    a.CanWrite && !sh.ReadOnly,
			StoragePool: sh.StoragePool,
			DiskUsage:   s.mounter.Usage(ctx, sh),
		})
	}
	return out, nil
}

// UsageForUser 轻量容量轮询(2026-12-13): 只返回 {share_id, disk_usage},
// 供前端每 5s 自动刷新容量条 — 不做全量 ShareView 组装、不写审计日志。
// 权限过滤与 ListForUser 同源(RBAC 角色链), 离线/探测失败的盘 usage=null,
// 单盘失败不阻断其他盘。容量采集全部走 mounter.Usage(singleflight+TTL 缓存
// +3s statfs 超时), 绝不裸调 unix.Statfs。
type ShareUsage struct {
	ShareID   string         `json:"share_id"`
	DiskUsage *model.DiskUsage `json:"disk_usage"`
}

func (s *ShareService) UsageForUser(ctx context.Context, userID string) ([]ShareUsage, error) {
	accessList, err := s.rbac.ListAccessibleShares(userID)
	if err != nil {
		return nil, err
	}
	allShares, err := s.shares.ListActive()
	if err != nil {
		return nil, err
	}
	shareByID := make(map[string]model.Share, len(allShares))
	for _, sh := range allShares {
		shareByID[sh.ShareID] = sh
	}
	out := make([]ShareUsage, 0, len(accessList))
	for _, a := range accessList {
		sh, ok := shareByID[a.ShareID]
		if !ok {
			continue // 授权了但共享已下线/删除 → 跳过
		}
		out = append(out, ShareUsage{ShareID: sh.ShareID, DiskUsage: s.mounter.Usage(ctx, sh)})
	}
	return out, nil
}

// ProbeDB 供 readyz 使用: 触发一次轻量 DB 读验证连通性。
func (s *ShareService) ProbeDB(ctx context.Context) ([]model.Share, error) {
	return s.shares.ListActive()
}

// MountProbe 单个共享的探测结果(readyz 用)。
type MountProbe struct {
	ShareID string
	Online  bool
}

// ProbeAllMounts 供 readyz 使用: 同步探测所有 active 共享的挂载点。
// 每个探测带超时(mounter 内部实现), 绝不阻塞超过 probeTTL+超时余量。
func (s *ShareService) ProbeAllMounts(ctx context.Context) []MountProbe {
	shares, err := s.shares.ListActive()
	if err != nil {
		return nil
	}
	out := make([]MountProbe, 0, len(shares))
	for _, sh := range shares {
		out = append(out, MountProbe{ShareID: sh.ShareID, Online: s.mounter.IsOnline(ctx, sh)})
	}
	return out
}