// trash_test.go — 回收站服务测试(Soft Delete, 2026-12-12)。
package service

import (
	"crypto/sha256"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lang/samba-web-platform/backend/internal/db"
	"github.com/lang/samba-web-platform/backend/internal/model"
)

// mockAdminChecker 模拟 admin 判定(测试可控名单)。
type mockAdminChecker struct {
	admins map[string]bool
}

func (m *mockAdminChecker) IsAdmin(userID string) bool { return m.admins[userID] }

// newTrashTestEnv 建临时共享目录 + 真 SQLite(db.Open 跑全套 migration)+ 服务。
// 注意: trash_items 有 FK(share_id→shares, deleted_by_user_id→users),
// 测试环境必须先灌 shares/users 行, 否则 _foreign_keys=on 直接拒插。
func newTrashTestEnv(t *testing.T) (string, *sql.DB, *TrashService, *WriteService, *FileService, *mockAdminChecker) {
	t.Helper()
	root := t.TempDir()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	bizDB, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { bizDB.Close() })
	nowStr := time.Now().UTC().Format(time.RFC3339Nano)
	for _, uid := range []string{"user1", "user2", "admin1"} {
		if _, err := bizDB.Exec(`INSERT INTO users(id,username,display_name,password_hash,auth_source,status,created_at,updated_at)
			VALUES(?,?,?,?,?,?,?,?)`, uid, uid, uid, "x", "local", "active", nowStr, nowStr); err != nil {
			t.Fatalf("seed user %s: %v", uid, err)
		}
	}
	if _, err := bizDB.Exec(`INSERT INTO shares(share_id,name,samba_share,mount_point,read_only,description,status,created_at,updated_at)
		VALUES('testshare','test','test',?,0,'','active',?,?)`, root, nowStr, nowStr); err != nil {
		t.Fatalf("seed share: %v", err)
	}

	shareRepo := &mockShareRepo{
		shares: map[string]*model.Share{
			"testshare": {ShareID: "testshare", MountPoint: root, Status: "active"},
		},
	}
	accessRepo := &mockAccessRepo{
		access: map[string][]model.ShareAccess{
			"user1": {{UserID: "user1", ShareID: "testshare", CanRead: true, CanWrite: true}},
			"user2": {{UserID: "user2", ShareID: "testshare", CanRead: true, CanWrite: true}},
		},
	}
	admins := &mockAdminChecker{admins: map[string]bool{"admin1": true}}
	trashSvc := NewTrashService(bizDB, &ShareRepoAdapter{Repo: shareRepo},
		&AccessRepoAdapter{Resolver: accessRepo}, admins, 30*24*time.Hour)
	writeSvc := NewWriteService(&ShareRepoAdapter{Repo: shareRepo}, &AccessRepoAdapter{Resolver: accessRepo})
	writeSvc.SetTrash(trashSvc)
	fileSvc := NewFileService(&ShareRepoAdapter{Repo: shareRepo}, &AccessRepoAdapter{Resolver: accessRepo}, nil)
	return root, bizDB, trashSvc, writeSvc, fileSvc, admins
}

func sha256File(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	sum := sha256.Sum256(data)
	return fmtHex(sum[:])
}

func fmtHex(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, 0, len(b)*2)
	for _, c := range b {
		out = append(out, digits[c>>4], digits[c&0xf])
	}
	return string(out)
}

// TestTrash_SoftDeleteMovesFile 删除单文件 → 物理移入 .trash 且 DB 有记录。
func TestTrash_SoftDeleteMovesFile(t *testing.T) {
	root, bizDB, _, writeSvc, _, _ := newTrashTestEnv(t)
	content := []byte("trash-me-payload")
	if err := os.WriteFile(filepath.Join(root, "doc.txt"), content, 0644); err != nil {
		t.Fatal(err)
	}
	if err := writeSvc.Delete("user1", "testshare", "doc.txt", false, true); err != nil {
		t.Fatalf("delete failed: %v", err)
	}
	// 原路径消失
	if _, err := os.Lstat(filepath.Join(root, "doc.txt")); !os.IsNotExist(err) {
		t.Error("original file should be gone")
	}
	// .trash 内有实体(名字带时间戳后缀)
	entries, err := os.ReadDir(filepath.Join(root, ".trash"))
	if err != nil || len(entries) != 1 {
		t.Fatalf(".trash should hold exactly 1 entry, got %d (err=%v)", len(entries), err)
	}
	if entries[0].Name() == "doc.txt" {
		t.Error("trash name should carry unique suffix")
	}
	// DB 记录
	var origPath, trashRel, byUser string
	var size int64
	row := bizDB.QueryRow(`SELECT original_path,trash_rel,deleted_by_user_id,size FROM trash_items`)
	if err := row.Scan(&origPath, &trashRel, &byUser, &size); err != nil {
		t.Fatalf("trash_items record missing: %v", err)
	}
	if origPath != "doc.txt" || byUser != "user1" || size != int64(len(content)) {
		t.Errorf("bad record: path=%q user=%q size=%d", origPath, byUser, size)
	}
}

// TestTrash_SoftDeleteDir 删除文件夹(递归) → 整目录移入 .trash。
func TestTrash_SoftDeleteDir(t *testing.T) {
	root, bizDB, _, writeSvc, _, _ := newTrashTestEnv(t)
	os.MkdirAll(filepath.Join(root, "mydir/inner"), 0755)
	os.WriteFile(filepath.Join(root, "mydir/a.txt"), []byte("a"), 0644)
	os.WriteFile(filepath.Join(root, "mydir/inner/b.txt"), []byte("b"), 0644)

	if err := writeSvc.Delete("user1", "testshare", "mydir", true, true); err != nil {
		t.Fatalf("recursive delete failed: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, "mydir")); !os.IsNotExist(err) {
		t.Error("dir should be gone from original location")
	}
	var isDir int
	var trashRel string
	err := bizDB.QueryRow(`SELECT trash_rel,is_dir FROM trash_items WHERE original_path='mydir'`).Scan(&trashRel, &isDir)
	if err != nil {
		t.Fatalf("record missing: %v", err)
	}
	if isDir != 1 {
		t.Error("is_dir should be 1")
	}
	// .trash 内目录实体完整(子文件都在)
	if _, err := os.Stat(filepath.Join(root, ".trash", trashRel, "inner", "b.txt")); err != nil {
		t.Errorf("trashed dir content missing: %v", err)
	}
}

// TestTrash_ListDirHidesTrash 浏览列表 → .trash 强制不可见。
func TestTrash_ListDirHidesTrash(t *testing.T) {
	root, _, _, writeSvc, fileSvc, _ := newTrashTestEnv(t)
	os.WriteFile(filepath.Join(root, "visible.txt"), []byte("v"), 0644)
	os.MkdirAll(filepath.Join(root, ".trash"), 0755)
	os.WriteFile(filepath.Join(root, ".trash", "hidden.txt"), []byte("h"), 0644)

	listing, err := fileSvc.ListDir("user1", "testshare", "")
	if err != nil {
		t.Fatalf("ListDir failed: %v", err)
	}
	for _, e := range listing.Entries {
		if e.Name == ".trash" {
			t.Fatal(".trash must never appear in listings")
		}
	}
	if len(listing.Entries) != 1 || listing.Entries[0].Name != "visible.txt" {
		t.Errorf("unexpected entries: %+v", listing.Entries)
	}
	_ = root
	_ = writeSvc
}

// TestTrash_RestoreRestoresContent 恢复 → 文件回原目录且内容 SHA256 一致。
func TestTrash_RestoreRestoresContent(t *testing.T) {
	root, bizDB, trashSvc, writeSvc, _, _ := newTrashTestEnv(t)
	content := []byte("restore-me-exact-bytes")
	os.WriteFile(filepath.Join(root, "precious.bin"), content, 0644)
	wantSum := sha256File(t, filepath.Join(root, "precious.bin"))

	if err := writeSvc.Delete("user1", "testshare", "precious.bin", false, true); err != nil {
		t.Fatalf("delete failed: %v", err)
	}
	var itemID string
	if err := bizDB.QueryRow(`SELECT id FROM trash_items`).Scan(&itemID); err != nil {
		t.Fatalf("no record: %v", err)
	}
	if _, err := trashSvc.Restore("user1", itemID); err != nil {
		t.Fatalf("restore failed: %v", err)
	}
	gotSum := sha256File(t, filepath.Join(root, "precious.bin"))
	if gotSum != wantSum {
		t.Errorf("content mismatch after restore: %s != %s", gotSum, wantSum)
	}
	// DB 记录已清
	var n int
	bizDB.QueryRow(`SELECT COUNT(*) FROM trash_items`).Scan(&n)
	if n != 0 {
		t.Error("trash record should be deleted after restore")
	}
}

// TestTrash_RestoreOccupiedTarget409 恢复时原路径被占用 → ErrTrashTargetOccupied。
func TestTrash_RestoreOccupiedTarget409(t *testing.T) {
	root, bizDB, trashSvc, writeSvc, _, _ := newTrashTestEnv(t)
	os.WriteFile(filepath.Join(root, "f.txt"), []byte("old"), 0644)
	if err := writeSvc.Delete("user1", "testshare", "f.txt", false, true); err != nil {
		t.Fatal(err)
	}
	// 占坑: 原路径放了个新文件
	os.WriteFile(filepath.Join(root, "f.txt"), []byte("new occupant"), 0644)

	var itemID string
	bizDB.QueryRow(`SELECT id FROM trash_items`).Scan(&itemID)
	_, err := trashSvc.Restore("user1", itemID)
	if err != ErrTrashTargetOccupied {
		t.Errorf("want ErrTrashTargetOccupied, got %v", err)
	}
	// 占用者完好无损
	data, _ := os.ReadFile(filepath.Join(root, "f.txt"))
	if string(data) != "new occupant" {
		t.Error("occupant file was clobbered!")
	}
}

// TestTrash_CrossUserInvisible 越权: 用户 B 看不到/恢复不了用户 A 删的文件(统一 404)。
func TestTrash_CrossUserInvisible(t *testing.T) {
	root, bizDB, trashSvc, writeSvc, _, _ := newTrashTestEnv(t)
	os.WriteFile(filepath.Join(root, "a-private.txt"), []byte("A only"), 0644)
	if err := writeSvc.Delete("user1", "testshare", "a-private.txt", false, true); err != nil {
		t.Fatal(err)
	}
	var itemID string
	bizDB.QueryRow(`SELECT id FROM trash_items`).Scan(&itemID)

	// user2 的列表里没有
	items, err := trashSvc.ListTrash("user2")
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		if it.ID == itemID {
			t.Fatal("user2 must not see user1's trash item")
		}
	}
	// user2 恢复 → 404(与不存在统一, 防探测)
	if _, err := trashSvc.Restore("user2", itemID); err != ErrTrashItemNotFound {
		t.Errorf("cross-user restore should be ErrTrashItemNotFound, got %v", err)
	}
	// user2 彻底删除 → 同样拒绝, 文件还在 .trash
	if err := trashSvc.Purge("user2", itemID); err != ErrTrashItemNotFound {
		t.Errorf("cross-user purge should be ErrTrashItemNotFound, got %v", err)
	}
	entries, _ := os.ReadDir(filepath.Join(root, ".trash"))
	if len(entries) != 1 {
		t.Error("file should still be in .trash")
	}
}

// TestTrash_AdminSeesAll admin 看全部回收项并可操作。
func TestTrash_AdminSeesAll(t *testing.T) {
	root, bizDB, trashSvc, writeSvc, _, _ := newTrashTestEnv(t)
	os.WriteFile(filepath.Join(root, "u1.txt"), []byte("x"), 0644)
	if err := writeSvc.Delete("user1", "testshare", "u1.txt", false, true); err != nil {
		t.Fatal(err)
	}
	var itemID string
	bizDB.QueryRow(`SELECT id FROM trash_items`).Scan(&itemID)

	items, err := trashSvc.ListTrash("admin1")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, it := range items {
		if it.ID == itemID {
			found = true
		}
	}
	if !found {
		t.Fatal("admin must see all trash items")
	}
	// admin 可彻底删除
	if err := trashSvc.Purge("admin1", itemID); err != nil {
		t.Fatalf("admin purge failed: %v", err)
	}
	entries, _ := os.ReadDir(filepath.Join(root, ".trash"))
	if len(entries) != 0 {
		t.Error(".trash should be empty after purge")
	}
	var n int
	bizDB.QueryRow(`SELECT COUNT(*) FROM trash_items`).Scan(&n)
	if n != 0 {
		t.Error("DB record should be gone after purge")
	}
}

// TestTrash_PurgeRemovesPhysically 彻底删除 → 物理文件消失 + DB 记录消失。
func TestTrash_PurgeRemovesPhysically(t *testing.T) {
	root, bizDB, trashSvc, writeSvc, _, _ := newTrashTestEnv(t)
	os.WriteFile(filepath.Join(root, "doomed.txt"), []byte("bye"), 0644)
	if err := writeSvc.Delete("user1", "testshare", "doomed.txt", false, true); err != nil {
		t.Fatal(err)
	}
	var itemID string
	bizDB.QueryRow(`SELECT id FROM trash_items`).Scan(&itemID)

	if err := trashSvc.Purge("user1", itemID); err != nil {
		t.Fatalf("purge failed: %v", err)
	}
	entries, _ := os.ReadDir(filepath.Join(root, ".trash"))
	if len(entries) != 0 {
		t.Errorf(".trash not empty: %+v", entries)
	}
	var n int
	bizDB.QueryRow(`SELECT COUNT(*) FROM trash_items`).Scan(&n)
	if n != 0 {
		t.Error("record still in DB")
	}
}

// TestTrash_PurgeExpired 超期条目自动清理(物理+DB), 未超期的保留。
func TestTrash_PurgeExpired(t *testing.T) {
	root, bizDB, trashSvc, writeSvc, _, _ := newTrashTestEnv(t)
	os.WriteFile(filepath.Join(root, "old.txt"), []byte("o"), 0644)
	os.WriteFile(filepath.Join(root, "fresh.txt"), []byte("f"), 0644)
	if err := writeSvc.Delete("user1", "testshare", "old.txt", false, true); err != nil {
		t.Fatal(err)
	}
	if err := writeSvc.Delete("user1", "testshare", "fresh.txt", false, true); err != nil {
		t.Fatal(err)
	}
	// 把 old 的记录时间改到 31 天前
	if _, err := bizDB.Exec(`UPDATE trash_items SET deleted_at=? WHERE original_path='old.txt'`,
		time.Now().UTC().Add(-31*24*time.Hour).Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	n, err := trashSvc.PurgeExpired()
	if err != nil {
		t.Fatalf("PurgeExpired: %v", err)
	}
	if n != 1 {
		t.Errorf("want 1 purged, got %d", n)
	}
	var remain int
	bizDB.QueryRow(`SELECT COUNT(*) FROM trash_items`).Scan(&remain)
	if remain != 1 {
		t.Error("fresh item must survive")
	}
	entries, _ := os.ReadDir(filepath.Join(root, ".trash"))
	if len(entries) != 1 {
		t.Errorf(".trash should hold only the fresh item, got %d", len(entries))
	}
}

// TestTrash_RestoreRevokedPermission 撤权后恢复 → ErrForbidden(fail-closed)。
func TestTrash_RestoreRevokedPermission(t *testing.T) {
	root, bizDB, trashSvc, writeSvc, _, _ := newTrashTestEnv(t)

	os.WriteFile(filepath.Join(root, "f.txt"), []byte("x"), 0644)
	if err := writeSvc.Delete("user1", "testshare", "f.txt", false, true); err != nil {
		t.Fatal(err)
	}
	var itemID string
	bizDB.QueryRow(`SELECT id FROM trash_items`).Scan(&itemID)

	// 撤权(模拟 ACL 收窄/角色解绑)
	accessRepo := trashSvc.accessRepo.(*AccessRepoAdapter)
	mock := accessRepo.Resolver.(*mockAccessRepo)
	mock.access["user1"] = []model.ShareAccess{{UserID: "user1", ShareID: "testshare", CanRead: true, CanWrite: false}}

	if _, err := trashSvc.Restore("user1", itemID); err != ErrForbidden {
		t.Errorf("want ErrForbidden after revocation, got %v", err)
	}
}