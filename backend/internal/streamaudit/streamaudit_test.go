package streamaudit

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

var t0 = time.Unix(1700000000, 0)

// 1) 窗口内首条放行, 重复请求全部拦截。
func TestAllowFirstThenDedup(t *testing.T) {
	th := New(5 * time.Minute)
	if !th.Allow("k", t0) {
		t.Fatal("first Allow must pass")
	}
	for i := 1; i <= 20; i++ {
		if th.Allow("k", t0.Add(time.Duration(i)*time.Second)) {
			t.Fatalf("dup Allow at +%ds must be suppressed", i)
		}
	}
}

// 2) 窗口过期后重新放行并重新锚定(长播放每窗口最多一条);
//    边界语义: now-prev == window 视为过期(条件是 < window)。
func TestAllowAfterWindowReanchors(t *testing.T) {
	th := New(10 * time.Second)
	if !th.Allow("k", t0) {
		t.Fatal("first must pass")
	}
	if th.Allow("k", t0.Add(9*time.Second)) {
		t.Fatal("within window must be suppressed")
	}
	if !th.Allow("k", t0.Add(10*time.Second)) {
		t.Fatal("at exactly window must pass (re-anchor)")
	}
	if th.Allow("k", t0.Add(19*time.Second)) {
		t.Fatal("within new window must be suppressed")
	}
	if !th.Allow("k", t0.Add(20*time.Second)) {
		t.Fatal("after new window must pass")
	}
}

// 3) 不同 key 互不影响(用户/共享/路径/动作任一不同即独立)。
func TestKeyIndependence(t *testing.T) {
	th := New(time.Minute)
	if !th.Allow("a", t0) {
		t.Fatal("a first must pass")
	}
	if th.Allow("a", t0.Add(time.Second)) {
		t.Fatal("dup of a must be suppressed")
	}
	if !th.Allow("b", t0.Add(time.Second)) {
		t.Fatal("b first must pass even while a is throttled")
	}
	if th.Allow("b", t0.Add(2*time.Second)) {
		t.Fatal("dup of b must be suppressed")
	}
}

// 4) 并发安全: N 个 goroutine 同一时刻打同一 key, 恰好放行 1 条。
func TestConcurrentAllowExactlyOne(t *testing.T) {
	th := New(5 * time.Minute)
	const n = 64
	ch := make(chan bool, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ch <- th.Allow("hot", t0)
		}()
	}
	wg.Wait()
	close(ch)
	pass := 0
	for v := range ch {
		if v {
			pass++
		}
	}
	if pass != 1 {
		t.Fatalf("concurrent Allow must pass exactly once, got %d", pass)
	}
}

// 5) 惰性清理: map 超过阈值时过期条目被清掉, 防无界增长。
func TestSweepShrinksMap(t *testing.T) {
	th := New(time.Minute)
	old := t0.Add(-time.Hour) // 远超 2*window, 必被清
	for i := 0; i < sweepThreshold+100; i++ {
		th.last[fmt.Sprintf("old-%d", i)] = old
	}
	if !th.Allow("fresh", t0) {
		t.Fatal("fresh key must pass")
	}
	if len(th.last) != 1 {
		t.Fatalf("sweep must leave only fresh entry, got %d", len(th.last))
	}
}
