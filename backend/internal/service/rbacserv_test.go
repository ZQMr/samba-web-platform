// rbacserv_test.go — RBAC 事务保护测试(2026-12-11 review P1/P2)。
// P1: 最后一个 admin 保护的 TOCTOU — 并发 unassign 不能删光 admin。
// P2: SetRoleShareAccess 全量覆盖的原子性 — 失败不留中间态。
package service

import (
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/lang/samba-web-platform/backend/internal/db"
	"github.com/lang/samba-web-platform/backend/internal/model"
	"github.com/lang/samba-web-platform/backend/internal/repository"
)

// newRBACTestEnv 建临时 DB + 真 repo + RBACService(走真实 SQL 路径, 不用 mock)。
func newRBACTestEnv(t *testing.T) (*RBACService, *sql.DB) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "rbac.db")
	bizDB, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { bizDB.Close() })
	now := time.Now().UTC().Format(time.RFC3339Nano)
	// 共享一条(授权目标)
	if _, err := bizDB.Exec(`INSERT INTO shares(share_id,name,samba_share,mount_point,read_only,description,status,created_at,updated_at)
		VALUES('sh1','s1','s1','/tmp',0,'','active',?,?)`, now, now); err != nil {
		t.Fatalf("seed share: %v", err)
	}
	svc := NewRBACService(
		repository.NewRoleRepo(bizDB),
		repository.NewRoleAccessRepo(bizDB),
		repository.NewUserRoleRepo(bizDB),
		repository.NewShareRepo(bizDB),
	)
	return svc, bizDB
}

func seedUser(t *testing.T, dbx *sql.DB, id, name string) {
	t.Helper()
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := dbx.Exec(`INSERT INTO users(id,username,display_name,password_hash,auth_source,status,created_at,updated_at)
		VALUES(?,?,?,'','local','active',?,?)`, id, name, name, now, now); err != nil {
		t.Fatalf("seed user %s: %v", id, err)
	}
}

// TestUnassignRole_LastAdminProtection 顺序路径: 最后一个 admin 摘不掉,
// 第二个 admin 在时可以摘。
func TestUnassignRole_LastAdminProtection(t *testing.T) {
	svc, dbx := newRBACTestEnv(t)
	seedUser(t, dbx, "a1", "admin1")
	seedUser(t, dbx, "a2", "admin2")

	adminRole, err := svc.roles.GetByName(model.AdminRoleName)
	if err != nil {
		// 测试库没有预置 admin 角色(initdb 才建) → 手动建
		rl, cerr := svc.CreateRole(model.AdminRoleName, "管理员", "builtin")
		if cerr != nil {
			t.Fatalf("create admin role: %v", cerr)
		}
		adminRole = rl
	}

	if err := svc.AssignRole("a1", adminRole.ID); err != nil {
		t.Fatalf("assign a1: %v", err)
	}
	// 只有一个 admin → 摘除必须被拒
	if err := svc.UnassignRole("a1", adminRole.ID); !errors.Is(err, ErrLastAdmin) {
		t.Errorf("unassign last admin: err=%v, want ErrLastAdmin", err)
	}
	// 加第二个 admin → 可以摘一个
	if err := svc.AssignRole("a2", adminRole.ID); err != nil {
		t.Fatalf("assign a2: %v", err)
	}
	if err := svc.UnassignRole("a1", adminRole.ID); err != nil {
		t.Errorf("unassign with 2 admins: %v", err)
	}
	n, _ := svc.userRoles.CountUsersWithRole(adminRole.ID)
	if n != 1 {
		t.Errorf("remaining admins = %d, want 1", n)
	}
}

// TestUnassignRole_ConcurrentLastAdmin P1 核心: 两个并发 unassign 同时打
// 最后一个 admin — 旧代码(TOCTOU)可能双双通过 count 检查把 admin 删光;
// 新代码(BEGIN IMMEDIATE 事务)必须恰好一个成功或都失败, 系统至少剩一个 admin。
func TestUnassignRole_ConcurrentLastAdmin(t *testing.T) {
	svc, dbx := newRBACTestEnv(t)
	seedUser(t, dbx, "solo", "solo-admin")

	adminRole, err := svc.roles.GetByName(model.AdminRoleName)
	if err != nil {
		// 测试库没有预置 admin 角色(initdb 才建) → 手动建
		rl, cerr := svc.CreateRole(model.AdminRoleName, "管理员", "builtin")
		if cerr != nil {
			t.Fatalf("create admin role: %v", cerr)
		}
		adminRole = rl
	}
	if err := svc.AssignRole("solo", adminRole.ID); err != nil {
		t.Fatalf("assign: %v", err)
	}

	// 并发: 同用户重复 unassign x8(模拟两个管理员窗口期同时点"移除")
	var wg sync.WaitGroup
	errs := make([]error, 8)
	for i := range 8 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = svc.UnassignRole("solo", adminRole.ID)
		}(i)
	}
	wg.Wait()

	// 无论几个成功, 最后必须还有 admin 或者全部被 ErrLastAdmin 拒绝 —
	// 绝不允许出现"count 检查通过但实际删光"的竞态。
	n, _ := svc.userRoles.CountUsersWithRole(adminRole.ID)
	lastAdminErrs := 0
	for _, e := range errs {
		if errors.Is(e, ErrLastAdmin) {
			lastAdminErrs++
		} else if e != nil {
			t.Errorf("unexpected err: %v", e)
		}
	}
	// solo 是唯一 admin: 要么全拒(n=1), 要么…不可能有成功的(只有一个用户)
	if n != 1 || lastAdminErrs != 8 {
		t.Errorf("TOCTOU leak: remaining=%d lastAdminErrs=%d/8 (want 1 and 8/8)", n, lastAdminErrs)
	}
}

// TestSetRoleShareAccess_Atomic P2: 授权覆盖中途失败(grants 里掺一个不存在的
// share)→ 整体拒绝且旧授权原封不动(校验在事务前, 不该动库);
// 再验证正常覆盖后授权恰好等于新集合。
func TestSetRoleShareAccess_Atomic(t *testing.T) {
	svc, dbx := newRBACTestEnv(t)
	seedUser(t, dbx, "u1", "u1")
	rl, err := svc.CreateRole("editor", "编辑", "")
	if err != nil {
		t.Fatalf("create role: %v", err)
	}

	// 先给一条正常授权
	if err := svc.SetRoleShareAccess(rl.ID, []model.RoleShareAccess{
		{RoleID: rl.ID, ShareID: "sh1", CanRead: true, CanWrite: true},
	}); err != nil {
		t.Fatalf("initial grant: %v", err)
	}

	// 掺假 share 的覆盖 → ErrShareNotFound, 且旧授权还在(校验先行, 库未动)
	err = svc.SetRoleShareAccess(rl.ID, []model.RoleShareAccess{
		{RoleID: rl.ID, ShareID: "ghost-share", CanRead: true},
	})
	if !errors.Is(err, ErrShareNotFound) {
		t.Errorf("grant with unknown share: err=%v, want ErrShareNotFound", err)
	}
	accs, _ := svc.roleAccess.ListByRole(rl.ID)
	if len(accs) != 1 || accs[0].ShareID != "sh1" {
		t.Errorf("old grants damaged by failed overwrite: %+v", accs)
	}

	// 正常覆盖: 换成只读 → 恰好一条只读
	if err := svc.SetRoleShareAccess(rl.ID, []model.RoleShareAccess{
		{RoleID: rl.ID, ShareID: "sh1", CanRead: true, CanWrite: false},
	}); err != nil {
		t.Fatalf("overwrite: %v", err)
	}
	accs, _ = svc.roleAccess.ListByRole(rl.ID)
	if len(accs) != 1 || !accs[0].CanRead || accs[0].CanWrite {
		t.Errorf("after overwrite: %+v (want exactly one read-only sh1)", accs)
	}

	// 空覆盖 → 全清(事务内删旧灌新, 零授权也是合法终态)
	if err := svc.SetRoleShareAccess(rl.ID, nil); err != nil {
		t.Fatalf("empty overwrite: %v", err)
	}
	accs, _ = svc.roleAccess.ListByRole(rl.ID)
	if len(accs) != 0 {
		t.Errorf("after empty overwrite: %+v, want none", accs)
	}
	_ = dbx
}

// TestDeleteRole_CascadeAtomic P2: 级联删角色后绑定与授权都不残留。
func TestDeleteRole_CascadeAtomic(t *testing.T) {
	svc, dbx := newRBACTestEnv(t)
	seedUser(t, dbx, "u1", "u1")
	rl, err := svc.CreateRole("temp-role", "临时", "")
	if err != nil {
		t.Fatalf("create role: %v", err)
	}
	if err := svc.AssignRole("u1", rl.ID); err != nil {
		t.Fatalf("assign: %v", err)
	}
	if err := svc.SetRoleShareAccess(rl.ID, []model.RoleShareAccess{
		{RoleID: rl.ID, ShareID: "sh1", CanRead: true},
	}); err != nil {
		t.Fatalf("grant: %v", err)
	}
	if err := svc.DeleteRole(rl.ID); err != nil {
		t.Fatalf("delete role: %v", err)
	}
	// 绑定清零
	var nb int
	dbx.QueryRow(`SELECT COUNT(*) FROM user_roles WHERE role_id=?`, rl.ID).Scan(&nb)
	if nb != 0 {
		t.Errorf("user_roles residue = %d", nb)
	}
	// 授权清零
	var na int
	dbx.QueryRow(`SELECT COUNT(*) FROM role_share_access WHERE role_id=?`, rl.ID).Scan(&na)
	if na != 0 {
		t.Errorf("role_share_access residue = %d", na)
	}
	// 角色本体没了
	if _, err := svc.roles.GetByID(rl.ID); !errors.Is(err, ErrRoleNotFound) && err == nil {
		t.Error("role still exists after delete")
	}
}

// ---------------------------------------------------------------------------
// 目录级路径 ACL(2026-12-11): allowed_path 归一化落库 + 路径级权限解析
// ---------------------------------------------------------------------------

// TestSetRoleShareAccess_AllowedPathNormalization allowed_path 写入归一化:
// "MUSIC"→"/MUSIC", ""→"/", "/a/b/"→"/a/b"; 非法值(".."/空字节/反斜杠)拒收。
func TestSetRoleShareAccess_AllowedPathNormalization(t *testing.T) {
	svc, _ := newRBACTestEnv(t)
	rl, err := svc.CreateRole("pathacl", "路径ACL", "")
	if err != nil {
		t.Fatalf("create role: %v", err)
	}
	// 合法写入: "MUSIC/" → 归一化 "/MUSIC"
	if err := svc.SetRoleShareAccess(rl.ID, []model.RoleShareAccess{
		{RoleID: rl.ID, ShareID: "sh1", CanRead: true, CanWrite: true, AllowedPath: "MUSIC/"},
	}); err != nil {
		t.Fatalf("grant normalized: %v", err)
	}
	accs, _ := svc.roleAccess.ListByRole(rl.ID)
	if len(accs) != 1 || accs[0].AllowedPath != "/MUSIC" {
		t.Errorf("allowed_path not normalized: %+v (want /MUSIC)", accs)
	}
	// 非法 ACL 拒收且旧授权不动
	err = svc.SetRoleShareAccess(rl.ID, []model.RoleShareAccess{
		{RoleID: rl.ID, ShareID: "sh1", CanRead: true, AllowedPath: "../evil"},
	})
	if err == nil {
		t.Error("illegal allowed_path '..' should be rejected")
	}
	accs, _ = svc.roleAccess.ListByRole(rl.ID)
	if len(accs) != 1 || accs[0].AllowedPath != "/MUSIC" {
		t.Errorf("old grant damaged after rejected overwrite: %+v", accs)
	}
	// 空串归一化为 "/"(整盘)
	if err := svc.SetRoleShareAccess(rl.ID, []model.RoleShareAccess{
		{RoleID: rl.ID, ShareID: "sh1", CanRead: true},
	}); err != nil {
		t.Fatalf("grant empty acl: %v", err)
	}
	accs, _ = svc.roleAccess.ListByRole(rl.ID)
	if len(accs) != 1 || accs[0].AllowedPath != "/" {
		t.Errorf("empty allowed_path should normalize to '/': %+v", accs)
	}
}

// TestResolveUserAccess_PathLevel 路径级权限解析(真 DB + 真 RBACService):
// 角色只有 sh1 的 /MUSIC 读写 → MUSIC 子树内放行, 兄弟目录/根/穿越全拒。
func TestResolveUserAccess_PathLevel(t *testing.T) {
	svc, dbx := newRBACTestEnv(t)
	seedUser(t, dbx, "p1", "path-user")
	rl, err := svc.CreateRole("music-editor", "音乐编辑", "")
	if err != nil {
		t.Fatalf("create role: %v", err)
	}
	if err := svc.AssignRole("p1", rl.ID); err != nil {
		t.Fatalf("assign: %v", err)
	}
	if err := svc.SetRoleShareAccess(rl.ID, []model.RoleShareAccess{
		{RoleID: rl.ID, ShareID: "sh1", CanRead: true, CanWrite: true, AllowedPath: "/MUSIC"},
	}); err != nil {
		t.Fatalf("grant: %v", err)
	}

	type tc struct {
		path             string
		wantRead, wantW  bool
	}
	cases := []tc{
		{"MUSIC", true, true},                      // ACL 根本身
		{"MUSIC/song.mp3", true, true},             // 子树内文件
		{"MUSIC/a/b.flac", true, true},             // 深层子树
		{"Wechat-Backup", false, false},            // 兄弟目录
		{"Wechat-Backup/2024/x.jpg", false, false}, // 兄弟目录深处
		{"", true, false},                          // 共享根: 可读(导航入口)不可写(根例外语义)
		{"other/file.txt", false, false},           // 其他路径
		{"MUSICS/x", false, false},                 // 同名前缀防穿越
		{"../etc/passwd", false, false},            // ".." 穿越
		{"MUSIC/../../etc", false, false},          // 子树内起步再逃出
	}
	for _, c := range cases {
		cr, cw, err := svc.ResolveUserAccess("p1", "sh1", c.path)
		if err != nil {
			t.Errorf("ResolveUserAccess(%q): unexpected err %v", c.path, err)
			continue
		}
		if cr != c.wantRead || cw != c.wantW {
			t.Errorf("ResolveUserAccess(%q) = (%v,%v); want (%v,%v)", c.path, cr, cw, c.wantRead, c.wantW)
		}
	}

	// UserACLs: 只返回非 "/" 的可读授权根
	roots, err := svc.UserACLs("p1", "sh1")
	if err != nil || len(roots) != 1 || roots[0] != "/MUSIC" {
		t.Errorf("UserACLs = %v, %v; want [/MUSIC]", roots, err)
	}

	// 多角色并集: 再加一个整盘只读角色 → 根可读但不可写(写仍只在 /MUSIC)
	rl2, err := svc.CreateRole("ro-all", "全盘访客", "")
	if err != nil {
		t.Fatalf("create role2: %v", err)
	}
	if err := svc.AssignRole("p1", rl2.ID); err != nil {
		t.Fatalf("assign role2: %v", err)
	}
	if err := svc.SetRoleShareAccess(rl2.ID, []model.RoleShareAccess{
		{RoleID: rl2.ID, ShareID: "sh1", CanRead: true, AllowedPath: "/"},
	}); err != nil {
		t.Fatalf("grant role2: %v", err)
	}
	cr, cw, _ := svc.ResolveUserAccess("p1", "sh1", "Wechat-Backup/x.jpg")
	if !cr || cw {
		t.Errorf("union read-only: (%v,%v); want (true,false)", cr, cw)
	}
	cr, cw, _ = svc.ResolveUserAccess("p1", "sh1", "MUSIC/x.mp3")
	if !cr || !cw {
		t.Errorf("union write subtree: (%v,%v); want (true,true)", cr, cw)
	}
	// UserACLs 并集后: /MUSIC 与 "/" → ACLRoots 剔除 "/" 剩 [/MUSIC]
	roots, _ = svc.UserACLs("p1", "sh1")
	if len(roots) != 1 || roots[0] != "/MUSIC" {
		t.Errorf("UserACLs after union = %v; want [/MUSIC]", roots)
	}
}

// TestResolveUserAccess_FailClosed 解析链任何一环出错都拒绝(fail-closed):
// 无角色用户 / 无授权角色 / 非法 ACL 值(直接 SQL 塞库里模拟脏数据)。
func TestResolveUserAccess_FailClosed(t *testing.T) {
	svc, dbx := newRBACTestEnv(t)
	seedUser(t, dbx, "fc1", "fail-closed-user")

	// 无角色 → 拒
	cr, cw, err := svc.ResolveUserAccess("fc1", "sh1", "anything")
	if err != nil || cr || cw {
		t.Errorf("no-role user: (%v,%v,%v); want (false,false,nil)", cr, cw, err)
	}

	// 有角色但零授权 → 拒
	rl, err := svc.CreateRole("zero-auth", "", "")
	if err != nil {
		t.Fatalf("create role: %v", err)
	}
	if err := svc.AssignRole("fc1", rl.ID); err != nil {
		t.Fatalf("assign: %v", err)
	}
	cr, cw, err = svc.ResolveUserAccess("fc1", "sh1", "anything")
	if err != nil || cr || cw {
		t.Errorf("zero-auth role: (%v,%v,%v); want (false,false,nil)", cr, cw, err)
	}

	// 脏数据: 直接 SQL 塞非法 allowed_path("..") → WithinACL fail-closed 拒绝
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := dbx.Exec(`INSERT INTO role_share_access(role_id,share_id,can_read,can_write,allowed_path,updated_at)
		VALUES(?,'sh1',1,1,'../evil',?)`, rl.ID, now); err != nil {
		t.Fatalf("seed dirty acl: %v", err)
	}
	cr, cw, err = svc.ResolveUserAccess("fc1", "sh1", "anything")
	if err != nil || cr || cw {
		t.Errorf("dirty acl '../evil': (%v,%v,%v); want (false,false,nil) — fail-closed", cr, cw, err)
	}
	// 脏 ACL 也不许匹配任何路径(包括它自己看起来"像"的子树)
	cr, cw, _ = svc.ResolveUserAccess("fc1", "sh1", "../evil/x")
	if cr || cw {
		t.Errorf("dirty acl matched traversal path: (%v,%v)", cr, cw)
	}
}