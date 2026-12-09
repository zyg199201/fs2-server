package fs2server

import (
	"fmt"
	"sync"
	"testing"
)

// shajie_selection_internal_test.go —— E4 前置选中项存储的 wire 无关守卫。
// 只测 Record/Get/Clear 的基本语义与并发安全，不依赖任何 handler/网络。

func TestShajieSelectionManagerRecordGetClear(t *testing.T) {
	var m ShajieSelectionManager // 零值可用

	if _, ok := m.Get(100001); ok {
		t.Fatal("空管理器 Get 应返回 false")
	}

	want := ShajieSelection{Name: "冰冻岐山", Diff: "困难", Step: 2}
	m.Record(100001, want)
	got, ok := m.Get(100001)
	if !ok || got != want {
		t.Fatalf("Record/Get=%+v/%v want=%+v/true", got, ok, want)
	}

	// 覆盖写：同一 uid 只保留最后一次选择，其他 uid 不受影响。
	want2 := ShajieSelection{Name: "崇城", Diff: "神话", Step: 3}
	m.Record(100001, want2)
	m.Record(100002, ShajieSelection{Name: "东海", Diff: "普通", Step: 1})
	got, ok = m.Get(100001)
	if !ok || got != want2 {
		t.Fatalf("覆盖后 Get=%+v/%v want=%+v/true", got, ok, want2)
	}
	got, ok = m.Get(100002)
	if !ok || got.Name != "东海" || got.Diff != "普通" || got.Step != 1 {
		t.Fatalf("其他 uid 被误改: Get=%+v/%v", got, ok)
	}

	// Clear 后查不到；重复 Clear 幂等；不影响其他 uid。
	m.Clear(100001)
	if _, ok := m.Get(100001); ok {
		t.Fatal("Clear 后 Get 应返回 false")
	}
	m.Clear(100001)
	got, ok = m.Get(100002)
	if !ok || got.Name != "东海" {
		t.Fatalf("Clear 误伤其他 uid: Get=%+v/%v", got, ok)
	}

	// nil 接收者不 panic（测试允许注入 nil 的场景）。
	var nilMgr *ShajieSelectionManager
	nilMgr.Record(1, want)
	if _, ok := nilMgr.Get(1); ok {
		t.Fatal("nil 管理器 Get 应返回 false")
	}
	nilMgr.Clear(1)
}

func TestShajieSelectionManagerConcurrentRecordGet(t *testing.T) {
	m := NewShajieSelectionManager()
	const (
		writers   = 8
		perWriter = 200
		uidBase   = uint32(200000)
		uidCount  = uint32(16)
	)

	var wg sync.WaitGroup
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < perWriter; i++ {
				uid := uidBase + uint32((w*perWriter+i)%int(uidCount))
				sel := testSelectionOf(uid)
				m.Record(uid, sel)
				// 同一 uid 的写入值恒定，读写交错时也必须读到一致快照。
				if got, ok := m.Get(uid); !ok || got != sel {
					t.Errorf("并发 Record 后 Get uid=%d: %+v/%v want=%+v", uid, got, ok, sel)
				}
			}
		}(w)
	}
	for r := 0; r < writers; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < perWriter; i++ {
				uid := uidBase + uint32(i%int(uidCount))
				if got, ok := m.Get(uid); ok && got != testSelectionOf(uid) {
					t.Errorf("并发 Get uid=%d: %+v want=%+v", uid, got, testSelectionOf(uid))
				}
			}
		}()
	}
	wg.Wait()

	for i := uint32(0); i < uidCount; i++ {
		uid := uidBase + i
		got, ok := m.Get(uid)
		if !ok || got != testSelectionOf(uid) {
			t.Fatalf("最终 Get uid=%d: %+v/%v want=%+v/true", uid, got, ok, testSelectionOf(uid))
		}
	}
}

// testSelectionOf 给同一 uid 恒定返回同一选择，便于并发读写时校验快照一致性。
func testSelectionOf(uid uint32) ShajieSelection {
	diffs := []string{"普通", "困难", "神话"}
	k := uid % 3
	return ShajieSelection{Name: fmt.Sprintf("副本-%d", k), Diff: diffs[k], Step: int32(k + 1)}
}
