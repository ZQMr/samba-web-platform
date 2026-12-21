// uploadservice_test.go — 分片上传服务测试(阶段 3): 幂等/并发/TTL/合并。
package service

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/lang/samba-web-platform/backend/internal/db"
	"github.com/lang/samba-web-platform/backend/internal/model"
)

// newUploadTestEnv 建临时 DB + 临时共享目录 + UploadService。
func newUploadTestEnv(t *testing.T) (string, *UploadService, *sql.DB) {
	t.Helper()
	root := t.TempDir()
	dbPath := filepath.Join(t.TempDir(), "test.db")
	bizDB, err := db.Open(dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { bizDB.Close() })

	// 种子数据: 用户 + 共享 + 访问映射
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err = bizDB.Exec(`INSERT INTO users(id,username,display_name,password_hash,auth_source,status,created_at,updated_at)
		VALUES('u1','alice','Alice','','local','active',?,?)`, now, now)
	if err != nil {
		t.Fatalf("seed user: %v", err)
	}
	_, err = bizDB.Exec(`INSERT INTO shares(share_id,name,samba_share,mount_point,read_only,description,status,created_at,updated_at)
		VALUES('testpub','pub','testpub',?,0,'','active',?,?)`, root, now, now)
	if err != nil {
		t.Fatalf("seed share: %v", err)
	}
	_, err = bizDB.Exec(`INSERT INTO user_share_access(user_id,share_id,can_read,can_write,synced_at)
		VALUES('u1','testpub',1,1,?)`, now)
	if err != nil {
		t.Fatalf("seed access: %v", err)
	}

	shareRepo := &mockShareRepo{shares: map[string]*model.Share{
		"testpub": {ShareID: "testpub", MountPoint: root, Status: "active"},
	}}
	accessRepo := &mockAccessRepo{access: map[string][]model.ShareAccess{
		"u1": {{UserID: "u1", ShareID: "testpub", CanRead: true, CanWrite: true}},
	}}
	uploadsDir := filepath.Join(t.TempDir(), "uploads")
	svc := NewUploadService(bizDB, &ShareRepoAdapter{Repo: shareRepo}, &AccessRepoAdapter{Resolver: accessRepo}, uploadsDir, nil)
	return root, svc, bizDB
}

func sha256hex(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func TestUploadService_FullFlow(t *testing.T) {
	root, svc, _ := newUploadTestEnv(t)

	// 2 片场景(2026-12-09 问题四: 分片 8MB→32MB): 用 33MB 文件 = 2 片(32MB + 1MB)
	data := make([]byte, 33*1024*1024)
	for i := range data {
		data[i] = byte(i % 251)
	}
	chunkSize := int64(ChunkSize)
	c0 := data[:chunkSize]
	c1 := data[chunkSize:]

	info, resumed, err := svc.Init("u1", "testpub", "big.bin", int64(len(data)), 2, false)
	if err != nil || resumed {
		t.Fatalf("init: %v resumed=%v", err, resumed)
	}

	// 传两片(带正确 hash)
	if _, err := svc.PutChunk("u1", info.UploadID, 0, bytes.NewReader(c0), sha256hex(c0)); err != nil {
		t.Fatalf("put chunk 0: %v", err)
	}
	if _, err := svc.PutChunk("u1", info.UploadID, 1, bytes.NewReader(c1), sha256hex(c1)); err != nil {
		t.Fatalf("put chunk 1: %v", err)
	}

	// complete(2026-12-09 review 修复: 异步化 — 返回 merging, 后台合并)
	done, err := svc.Complete("u1", info.UploadID)
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if done.State != "merging" {
		t.Errorf("state after Complete = %s, want merging (async)", done.State)
	}
	// 等后台合并收尾
	svc.WaitMerge(30 * time.Second)
	done, err = svc.Status("u1", info.UploadID)
	if err != nil {
		t.Fatalf("status after merge: %v", err)
	}
	if done.State != "completed" {
		t.Errorf("state = %s, want completed", done.State)
	}

	// 最终文件 SHA-256 与源一致
	got, err := os.ReadFile(filepath.Join(root, "big.bin"))
	if err != nil {
		t.Fatalf("read final: %v", err)
	}
	if sha256hex(got) != sha256hex(data) {
		t.Error("final file SHA-256 mismatch")
	}
	// 分片目录已清理
	if _, err := os.Stat(filepath.Join(svc.uploadsDir, info.UploadID)); !os.IsNotExist(err) {
		t.Error("chunk dir should be cleaned after complete")
	}
}

// TestUploadService_ConcurrentComplete 2026-12-09 review 修复: 并发 Complete
// 同一上传 → 条件更新占坑, 只有一个后台合并, 最终文件正确且只有一份。
func TestUploadService_ConcurrentComplete(t *testing.T) {
	root, svc, _ := newUploadTestEnv(t)
	data := bytes.Repeat([]byte("q"), 2*1024*1024)
	info, _, _ := svc.Init("u1", "testpub", "conc.bin", int64(len(data)), 1, false)
	if _, err := svc.PutChunk("u1", info.UploadID, 0, bytes.NewReader(data), sha256hex(data)); err != nil {
		t.Fatalf("put chunk: %v", err)
	}

	// 5 个并发 Complete: 全部应无错返回(一个占坑起合并, 其余拿 merging/completed)
	var wg sync.WaitGroup
	errs := make([]error, 5)
	for i := range 5 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			_, errs[i] = svc.Complete("u1", info.UploadID)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("concurrent complete %d: %v", i, err)
		}
	}
	svc.WaitMerge(30 * time.Second)
	st, _ := svc.Status("u1", info.UploadID)
	if st.State != "completed" {
		t.Errorf("final state = %s, want completed", st.State)
	}
	got, err := os.ReadFile(filepath.Join(root, "conc.bin"))
	if err != nil {
		t.Fatalf("read final: %v", err)
	}
	if sha256hex(got) != sha256hex(data) {
		t.Error("final file SHA-256 mismatch after concurrent complete")
	}
}

func TestUploadService_IdempotentInit(t *testing.T) {
	_, svc, _ := newUploadTestEnv(t)

	i1, r1, err := svc.Init("u1", "testpub", "a.bin", 1024, 1, false)
	if err != nil || r1 {
		t.Fatalf("first init: %v %v", err, r1)
	}
	// 同参数重复 init → 同一 uploadId, resumed=true
	i2, r2, err := svc.Init("u1", "testpub", "a.bin", 1024, 1, false)
	if err != nil {
		t.Fatalf("dup init: %v", err)
	}
	if !r2 || i2.UploadID != i1.UploadID {
		t.Errorf("dup init should resume same upload: resumed=%v id2=%s id1=%s", r2, i2.UploadID, i1.UploadID)
	}
	// 不同参数 → 409 conflict
	_, _, err = svc.Init("u1", "testpub", "a.bin", 2048, 1, false)
	if err == nil {
		t.Error("different params should conflict")
	}
}

func TestUploadService_ChunkIdempotent(t *testing.T) {
	_, svc, bizDB := newUploadTestEnv(t)
	data := bytes.Repeat([]byte("x"), 1024)

	info, _, _ := svc.Init("u1", "testpub", "c.bin", 1024, 1, false)
	// 同一片传两次
	if _, err := svc.PutChunk("u1", info.UploadID, 0, bytes.NewReader(data), sha256hex(data)); err != nil {
		t.Fatalf("put 1: %v", err)
	}
	if _, err := svc.PutChunk("u1", info.UploadID, 0, bytes.NewReader(data), sha256hex(data)); err != nil {
		t.Fatalf("put 2: %v", err)
	}
	// 元数据只有一行(不重复计)
	var cnt int
	bizDB.QueryRow(`SELECT COUNT(*) FROM upload_chunks WHERE upload_id=?`, info.UploadID).Scan(&cnt)
	if cnt != 1 {
		t.Errorf("chunk rows = %d, want 1", cnt)
	}
	st, _ := svc.Status("u1", info.UploadID)
	if len(st.Received) != 1 || len(st.Missing) != 0 {
		t.Errorf("received=%v missing=%v", st.Received, st.Missing)
	}
}

func TestUploadService_ChunkMismatch(t *testing.T) {
	_, svc, _ := newUploadTestEnv(t)
	data := bytes.Repeat([]byte("y"), 1024)

	info, _, _ := svc.Init("u1", "testpub", "m.bin", 1024, 1, false)
	_, err := svc.PutChunk("u1", info.UploadID, 0, bytes.NewReader(data), sha256hex([]byte("wrong")))
	if err == nil {
		t.Fatal("mismatch should fail")
	}
	// 该片不落盘
	st, _ := svc.Status("u1", info.UploadID)
	if len(st.Missing) != 1 {
		t.Errorf("chunk should not be recorded: missing=%v", st.Missing)
	}
}

func TestUploadService_CompleteIdempotent(t *testing.T) {
	root, svc, _ := newUploadTestEnv(t)
	data := bytes.Repeat([]byte("z"), 2048)

	info, _, _ := svc.Init("u1", "testpub", "d.bin", 2048, 1, false)
	svc.PutChunk("u1", info.UploadID, 0, bytes.NewReader(data), sha256hex(data))
	// 2026-12-09 review 修复: Complete 异步化 — 第一次返回 merging, 等收尾后 completed
	d1, err := svc.Complete("u1", info.UploadID)
	if err != nil {
		t.Fatalf("complete 1: %v", err)
	}
	if d1.State != "merging" {
		t.Errorf("complete 1 state = %s, want merging", d1.State)
	}
	svc.WaitMerge(30 * time.Second)
	// 重复 complete → 幂等返回 completed, 不报错不重复合并
	d2, err := svc.Complete("u1", info.UploadID)
	if err != nil {
		t.Fatalf("complete 2 (idempotent): %v", err)
	}
	if d2.UploadID != d1.UploadID || d2.State != "completed" {
		t.Error("idempotent complete should return same result")
	}
	// 文件只有一份
	if _, err := os.Stat(filepath.Join(root, "d.bin")); err != nil {
		t.Error("final file missing")
	}
}

func TestUploadService_ResumeFlow(t *testing.T) {
	root, svc, _ := newUploadTestEnv(t)
	// 3 片文件, 只传 0 和 2, 缺 1
	data := bytes.Repeat([]byte("r"), 3*ChunkSize)
	info, _, _ := svc.Init("u1", "testpub", "e.bin", int64(len(data)), 3, false)
	svc.PutChunk("u1", info.UploadID, 0, bytes.NewReader(data[:ChunkSize]), sha256hex(data[:ChunkSize]))
	svc.PutChunk("u1", info.UploadID, 2, bytes.NewReader(data[2*ChunkSize:]), sha256hex(data[2*ChunkSize:]))

	st, _ := svc.Status("u1", info.UploadID)
	if len(st.Missing) != 1 || st.Missing[0] != 1 {
		t.Fatalf("missing should be [1], got %v", st.Missing)
	}
	// 缺片时 complete → 409
	_, err := svc.Complete("u1", info.UploadID)
	if err == nil {
		t.Fatal("complete with missing chunks should fail")
	}
	// 补传片 1 → complete 成功(2026-12-09 review 修复: 异步, 等后台合并收尾)
	svc.PutChunk("u1", info.UploadID, 1, bytes.NewReader(data[ChunkSize:2*ChunkSize]), sha256hex(data[ChunkSize:2*ChunkSize]))
	if _, err := svc.Complete("u1", info.UploadID); err != nil {
		t.Fatalf("complete after resume: %v", err)
	}
	svc.WaitMerge(30 * time.Second)
	got, _ := os.ReadFile(filepath.Join(root, "e.bin"))
	if sha256hex(got) != sha256hex(data) {
		t.Error("resumed file SHA mismatch")
	}
}

func TestUploadService_TTL(t *testing.T) {
	_, svc, bizDB := newUploadTestEnv(t)
	info, _, _ := svc.Init("u1", "testpub", "ttl.bin", 1024, 1, false)
	svc.PutChunk("u1", info.UploadID, 0, bytes.NewReader(bytes.Repeat([]byte("t"), 1024)), "")

	// 把 updated_at 改到 25 小时前(模拟过期)
	old := time.Now().Add(-25 * time.Hour).UTC().Format(time.RFC3339Nano)
	bizDB.Exec(`UPDATE uploads SET updated_at=? WHERE id=?`, old, info.UploadID)

	n, err := svc.PurgeExpired()
	if err != nil || n != 1 {
		t.Fatalf("purge: n=%d err=%v", n, err)
	}
	// 元数据标 expired
	var state string
	bizDB.QueryRow(`SELECT state FROM uploads WHERE id=?`, info.UploadID).Scan(&state)
	if state != "expired" {
		t.Errorf("state = %s, want expired", state)
	}
	// 分片目录已删
	if _, err := os.Stat(filepath.Join(svc.uploadsDir, info.UploadID)); !os.IsNotExist(err) {
		t.Error("chunk dir should be removed by purge")
	}
}

func TestUploadService_ConcurrentInitSamePath(t *testing.T) {
	_, svc, _ := newUploadTestEnv(t)

	var wg sync.WaitGroup
	results := make([]*UploadInfo, 2)
	resumed := make([]bool, 2)
	errs := make([]error, 2)
	for i := range 2 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i], resumed[i], errs[i] = svc.Init("u1", "testpub", "race.bin", 4096, 1, false)
		}(i)
	}
	wg.Wait()

	// 策略: 恰好一个新建(resumed=false), 另一个拿到同一 uploadId(resumed=true);
	// 或两个都 resumed=false 但 uploadId 不同 = bug
	okCount := 0
	for i := range 2 {
		if errs[i] != nil {
			t.Errorf("concurrent init %d: unexpected err %v", i, errs[i])
			continue
		}
		if !resumed[i] {
			okCount++
		}
	}
	if okCount != 1 {
		t.Errorf("exactly one fresh init expected, got %d", okCount)
	}
	if results[0].UploadID != results[1].UploadID {
		t.Errorf("both should get same uploadId: %s vs %s", results[0].UploadID, results[1].UploadID)
	}
}

func TestUploadService_SizeLimit(t *testing.T) {
	_, svc, _ := newUploadTestEnv(t)
	_, _, err := svc.Init("u1", "testpub", "huge.bin", MaxUploadSize+1, 1000, false)
	if err == nil {
		t.Error("oversize should be rejected")
	}
}

func TestUploadService_TargetExistsConflict(t *testing.T) {
	root, svc, _ := newUploadTestEnv(t)
	os.WriteFile(filepath.Join(root, "taken.bin"), []byte("old"), 0644)
	data := bytes.Repeat([]byte("n"), 1024)
	info, _, _ := svc.Init("u1", "testpub", "taken.bin", 1024, 1, false)
	svc.PutChunk("u1", info.UploadID, 0, bytes.NewReader(data), sha256hex(data))
	// 2026-12-09 review 修复: Complete 异步化 — 目标已存在的冲突在后台合并里
	// 判定, Complete 本身返回 merging(202); 等收尾后状态应为 merge_failed,
	// 且原文件未被覆盖。
	if _, err := svc.Complete("u1", info.UploadID); err != nil {
		t.Fatalf("complete (async accept): %v", err)
	}
	svc.WaitMerge(30 * time.Second)
	st, err := svc.Status("u1", info.UploadID)
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if st.State != "merge_failed" {
		t.Errorf("state = %s, want merge_failed (target exists)", st.State)
	}
	// 原文件未被覆盖
	got, _ := os.ReadFile(filepath.Join(root, "taken.bin"))
	if string(got) != "old" {
		t.Error("existing target was overwritten!")
	}
}

// ---------------------------------------------------------------------------
// 2026-12-11 review P0: 上传归属与权限二次校验
// ---------------------------------------------------------------------------

// TestUploadService_CrossUserOwnership 用户 A 的 uploadID 被用户 B 拿来
// put-chunk / status / complete / abort → 全部 ErrUploadOwnership(403),
// 且分片不落盘、状态不变、文件不合并。
func TestUploadService_CrossUserOwnership(t *testing.T) {
	root, svc, bizDB := newUploadTestEnv(t)
	// 第二个用户 u2, 对 testpub 有读写权限(排除"无共享权限"干扰, 专测归属)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := bizDB.Exec(`INSERT INTO users(id,username,display_name,password_hash,auth_source,status,created_at,updated_at)
		VALUES('u2','bob','Bob','','local','active',?,?)`, now, now); err != nil {
		t.Fatalf("seed u2: %v", err)
	}

	data := bytes.Repeat([]byte("o"), 1024)
	info, _, err := svc.Init("u1", "testpub", "own.bin", 1024, 1, false)
	if err != nil {
		t.Fatalf("init as u1: %v", err)
	}

	// B 传片 → 403 归属错误
	_, err = svc.PutChunk("u2", info.UploadID, 0, bytes.NewReader(data), sha256hex(data))
	if !errors.Is(err, ErrUploadOwnership) {
		t.Errorf("cross-user PutChunk: err=%v, want ErrUploadOwnership", err)
	}
	// B 查状态 → 403(不泄露缺几片)
	_, err = svc.Status("u2", info.UploadID)
	if !errors.Is(err, ErrUploadOwnership) {
		t.Errorf("cross-user Status: err=%v, want ErrUploadOwnership", err)
	}
	// B 触发合并 → 403
	_, err = svc.Complete("u2", info.UploadID)
	if !errors.Is(err, ErrUploadOwnership) {
		t.Errorf("cross-user Complete: err=%v, want ErrUploadOwnership", err)
	}
	// B abort → 403
	err = svc.Abort("u2", info.UploadID)
	if !errors.Is(err, ErrUploadOwnership) {
		t.Errorf("cross-user Abort: err=%v, want ErrUploadOwnership", err)
	}
	// 分片确实没落盘(B 的 PUT 被归属校验挡在写盘之前)
	st, _ := svc.Status("u1", info.UploadID)
	if len(st.Received) != 0 {
		t.Errorf("cross-user chunk leaked into upload: received=%v", st.Received)
	}
	// 状态仍是 uploading(没被 B 搞乱)
	if st.State != "uploading" {
		t.Errorf("state = %s, want uploading", st.State)
	}
	// 属主自己操作依然正常(修复不伤合法路径)
	if _, err := svc.PutChunk("u1", info.UploadID, 0, bytes.NewReader(data), sha256hex(data)); err != nil {
		t.Fatalf("owner put chunk: %v", err)
	}
	if _, err := svc.Complete("u1", info.UploadID); err != nil {
		t.Fatalf("owner complete: %v", err)
	}
	svc.WaitMerge(30 * time.Second)
	if _, err := os.Stat(filepath.Join(root, "own.bin")); err != nil {
		t.Error("owner file missing after legitimate flow")
	}
}

// TestUploadService_CompleteRechecksWriteAccess init 之后写权限被撤销 →
// Complete 拒绝(ErrForbidden), 不落 merging、不合并文件; doMerge 内的
// 第二道复查同样生效(直接构造 merging 状态模拟窗口期撤权)。
func TestUploadService_CompleteRechecksWriteAccess(t *testing.T) {
	root, svc, _ := newUploadTestEnv(t)
	data := bytes.Repeat([]byte("w"), 1024)
	info, _, err := svc.Init("u1", "testpub", "revoked.bin", 1024, 1, false)
	if err != nil {
		t.Fatalf("init: %v", err)
	}
	if _, err := svc.PutChunk("u1", info.UploadID, 0, bytes.NewReader(data), sha256hex(data)); err != nil {
		t.Fatalf("put chunk: %v", err)
	}

	// 撤权: mock resolver 把 u1 对 testpub 的授权清掉(模拟管理员收权)
	svc.accessRepo.(*AccessRepoAdapter).Resolver.(*mockAccessRepo).access = map[string][]model.ShareAccess{}

	// Complete → ErrForbidden(403), 而不是闷头合并
	_, err = svc.Complete("u1", info.UploadID)
	if !errors.Is(err, ErrForbidden) {
		t.Errorf("complete after revoke: err=%v, want ErrForbidden", err)
	}
	// 状态没进 merging(占坑被权限复查挡在前面)
	st, _ := svc.Status("u1", info.UploadID)
	if st.State != "uploading" {
		t.Errorf("state = %s, want uploading (merge must not start)", st.State)
	}
	// 文件没落盘
	if _, err := os.Stat(filepath.Join(root, "revoked.bin")); !os.IsNotExist(err) {
		t.Error("file merged despite revoked access!")
	}

	// doMerge 第二道复查: 手动把状态置为 merging 再调 doMerge(模拟
	// "占坑成功后、IO 开始前"窗口内撤权) → merge_failed, 不落文件。
	nowStr := time.Now().UTC().Format(time.RFC3339Nano)
	svc.db.Exec(`UPDATE uploads SET state='merging', updated_at=? WHERE id=?`, nowStr, info.UploadID)
	svc.doMerge(info.UploadID)
	st, _ = svc.Status("u1", info.UploadID)
	if st.State != "merge_failed" {
		t.Errorf("doMerge state = %s, want merge_failed (revoked mid-window)", st.State)
	}
	if _, err := os.Stat(filepath.Join(root, "revoked.bin")); !os.IsNotExist(err) {
		t.Error("file merged by doMerge despite revoked access!")
	}
}