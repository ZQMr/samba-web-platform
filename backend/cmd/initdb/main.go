// Command initdb 初始化管理数据(RBAC 版, 2026-12-11 重写):
//   - 只初始化一个超级管理员账号, 绑定保留 admin 角色;
//   - admin 角色拥有全部共享的读写权限(role_share_access);
//   - 废弃的用户级 user_share_access 数据清空(权限只走角色链)。
// 用法: initdb -config config.yaml -admin-user admin -admin-pass '...' [-extra-shares ...]
// 密码只从命令行/环境变量传入, 绝不写入配置文件。
package main

import (
	"flag"
	"log"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/lang/samba-web-platform/backend/internal/auth"
	"github.com/lang/samba-web-platform/backend/internal/config"
	"github.com/lang/samba-web-platform/backend/internal/db"
	"github.com/lang/samba-web-platform/backend/internal/model"
	"github.com/lang/samba-web-platform/backend/internal/repository"
	"golang.org/x/term"
)

func main() {
	cfgPath := flag.String("config", "", "YAML 配置文件路径")
	adminUser := flag.String("admin-user", "admin", "管理员用户名")
	adminPass := flag.String("admin-pass", "", "管理员密码(留空则交互式输入, 不回显)")
	// 额外共享录入, 格式 "id|名称|samba共享|挂载点" 可重复(分号分隔)。
	extraShares := flag.String("extra-shares", "", "额外共享 id|name|samba_share|mount_point, 分号分隔(可多个)")
	flag.Parse()

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		log.Fatalf("load config: %v", err)
	}

	pass := *adminPass
	if pass == "" {
		fmtPrint("输入管理员密码(不回显): ")
		b, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmtPrint("\n")
		if err != nil {
			log.Fatalf("read password: %v", err)
		}
		pass = string(b)
		fmtPrint("确认密码(不回显): ")
		b2, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmtPrint("\n")
		if err != nil {
			log.Fatalf("read password: %v", err)
		}
		if pass != string(b2) {
			log.Fatal("两次密码不一致")
		}
	}
	if len(pass) < 8 {
		log.Fatal("密码至少 8 位")
	}

	bizDB, err := db.Open(cfg.DB.ResolveDSN())
	if err != nil {
		log.Fatalf("open db: %v", err)
	}
	auditDB, err := db.OpenAudit(cfg.Audit.DBPath)
	if err != nil {
		log.Fatalf("open audit db: %v", err)
	}
	_ = auditDB // 触发审计库 migration

	userRepo := repository.NewUserRepo(bizDB)
	shareRepo := repository.NewShareRepo(bizDB)
	roleRepo := repository.NewRoleRepo(bizDB)
	roleAccessRepo := repository.NewRoleAccessRepo(bizDB)
	userRoleRepo := repository.NewUserRoleRepo(bizDB)

	now := time.Now().UTC()
	nowStr := now.Format(time.RFC3339Nano)

	// 1. 保留 admin 角色(is_builtin=1): 幂等创建
	adminRole, err := roleRepo.GetByName(model.AdminRoleName)
	if err == nil {
		log.Printf("admin 角色已存在: %s", adminRole.ID)
	} else {
		adminRole = &model.Role{
			ID: uuid.NewString(), Name: model.AdminRoleName,
			DisplayName: "超级管理员", Description: "内置保留角色: 全部权限, 不可删除",
			IsBuiltin: true, CreatedAt: now, UpdatedAt: now,
		}
		if err := roleRepo.Create(adminRole); err != nil {
			log.Fatalf("create admin role: %v", err)
		}
		log.Printf("admin 角色已创建: %s (%s)", adminRole.Name, adminRole.ID)
	}

	// 2. 管理员账号(幂等: 已存在跳过创建)。
	//    默认密码强制修改(2026-12-11): initdb 创建的账号 must_change_password=1,
	//    首次登录前端强制引导改密; 管理员经管理接口重置密码后标记自动清除。
	hash, err := auth.HashPassword(pass, cfg.Auth.BcryptCost)
	if err != nil {
		log.Fatalf("hash password: %v", err)
	}
	if _, err := userRepo.GetByUsername(*adminUser); err == nil {
		log.Printf("管理员账号已存在, 跳过创建: %s", *adminUser)
	} else {
		admin := &model.User{
			ID:                 uuid.NewString(),
			Username:           *adminUser,
			DisplayName:        "Administrator",
			PasswordHash:       hash,
			AuthSource:         "local",
			Status:             "active",
			MustChangePassword: true,
			CreatedAt:          now,
			UpdatedAt:          now,
		}
		if err := userRepo.Create(admin); err != nil {
			log.Fatalf("create admin: %v", err)
		}
		log.Printf("管理员账号已创建: %s", *adminUser)
	}
	adminRow, err := userRepo.GetByUsername(*adminUser)
	if err != nil {
		log.Fatalf("lookup admin: %v", err)
	}
	// 🔴 幂等清标记(2026-12-12 死循环弹窗根因修复): initdb 被回归脚本/运维反复调用,
	// "账号已存在跳过创建"分支不会碰 must_change_password → 老标记一直挂着,
	// 用户改完密再跑一次回归又被弹回"首次登录必须改密"死循环。
	// initdb 的语义是"保证管理员可用", 因此无条件清零该标记(密码 hash 原样保留)。
	if adminRow.MustChangePassword {
		if err := userRepo.UpdatePassword(adminRow.ID, adminRow.PasswordHash, now, false); err != nil {
			log.Fatalf("clear must_change_password: %v", err)
		}
		log.Printf("已清除 %s 的 must_change_password 标记(initdb 幂等兜底)", *adminUser)
		adminRow.MustChangePassword = false
	}

	// 3. 用户→admin 角色绑定(幂等)
	if err := userRoleRepo.Assign(adminRow.ID, adminRole.ID, nowStr); err != nil {
		log.Fatalf("assign admin role: %v", err)
	}
	log.Printf("用户 %s 已绑定 admin 角色", *adminUser)

	// 4. 共享录入(testpub/testpriv 示例 + --extra-shares 真实共享)
	base := cfg.Mounts.BaseDir
	shares := []model.Share{
		{
			ShareID: "testpub", Name: "公共测试共享", SambaShare: "testpub",
			MountPoint: base + "/testpub", ReadOnly: false,
			Description: "所有人可读写(示例)", Status: "active",
			CreatedAt: now, UpdatedAt: now,
		},
		{
			ShareID: "testpriv", Name: "私有测试共享", SambaShare: "testpriv",
			MountPoint: base + "/testpriv", ReadOnly: false,
			Description: "仅授权用户可见(示例)", Status: "active",
			CreatedAt: now, UpdatedAt: now,
		},
	}
	if *extraShares != "" {
		for _, spec := range strings.Split(*extraShares, ";") {
			spec = strings.TrimSpace(spec)
			if spec == "" {
				continue
			}
			f := strings.Split(spec, "|")
			if len(f) != 4 {
				log.Fatalf("extra-shares 格式错误(需 id|name|samba_share|mount_point): %q", spec)
			}
			shares = append(shares, model.Share{
				ShareID: f[0], Name: f[1], SambaShare: f[2],
				MountPoint: f[3], ReadOnly: false,
				Description: "运维录入", Status: "active",
				CreatedAt: now, UpdatedAt: now,
			})
		}
	}
	for i := range shares {
		if err := shareRepo.Upsert(&shares[i]); err != nil {
			log.Fatalf("upsert share %s: %v", shares[i].ShareID, err)
		}
	}
	log.Printf("共享已录入(Upsert 幂等): %d 个", len(shares))

	// admin 角色 → 全部共享读写(role_share_access; allowed_path="/" 整盘)
	for _, s := range shares {
		if err := roleAccessRepo.Grant(adminRole.ID, s.ShareID, true, true, "/", nowStr); err != nil {
			log.Fatalf("grant role share %s: %v", s.ShareID, err)
		}
	}
	log.Printf("admin 角色授权完成: %d 个共享(读+写)", len(shares))

	// 6. 清空废弃的用户级授权表(RBAC 后权限只走角色链;
	//    表保留在 schema 但不再被任何代码读取 — fail-closed 由解析链保证)
	if _, err := bizDB.Exec(`DELETE FROM user_share_access`); err != nil {
		log.Printf("WARN: 清理 user_share_access 失败(不影响运行): %v", err)
	} else {
		log.Println("已清空废弃的 user_share_access(权限现在只走 RBAC 角色链)")
	}

	log.Println("初始化完成(RBAC)")
}

func fmtPrint(s string) { _, _ = os.Stdout.WriteString(s) }