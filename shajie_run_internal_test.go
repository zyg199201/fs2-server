package fs2server

import (
	"sync"
	"testing"
	"time"
)

// TestShajieRunLifecycle 覆盖 Begin → Get → AddKill/AddDie/SetCopyID → Finish
// 全流程，并断言 Finish 后从表中移除、重复 Finish 返回 false。
func TestShajieRunLifecycle(t *testing.T) {
	base := time.Date(2026, 12, 4, 20, 0, 0, 0, time.UTC)
	now := base
	m := NewShajieRunManager()
	m.now = func() time.Time { return now }

	start := m.Begin(7, "冰冻岐山", 1, "困难")
	if start == nil || start.UID != 7 || start.CopyName != "冰冻岐山" || start.Step != 1 || start.Difficulty != "困难" {
		t.Fatalf("Begin 快照异常: %+v", start)
	}
	if !start.StartTime.Equal(base) {
		t.Fatalf("StartTime=%v want %v", start.StartTime, base)
	}
	if _, ok := m.Get(999); ok {
		t.Fatal("未 Begin 的 uid 不应 Get 成功")
	}

	m.AddKill(7)
	m.AddKill(7)
	m.AddKill(7)
	m.AddDie(7)
	m.AddDie(7)
	if !m.SetCopyID(7, 102) {
		t.Fatal("SetCopyID 对进行中的局应返回 true")
	}
	// 不存在的 uid 写入必须静默忽略，不臆造一局。
	m.AddKill(999)
	m.AddDie(999)
	if m.SetCopyID(999, 1) {
		t.Fatal("SetCopyID 对不存在的局应返回 false")
	}

	mid, ok := m.Get(7)
	if !ok || mid.KillAmount != 3 || mid.DieTimes != 2 || mid.CopyID != 102 {
		t.Fatalf("Get 快照异常: ok=%v run=%+v", ok, mid)
	}

	// 65 秒 → 向下取整 1 分钟；时钟回拨时 minutesBetween 钳 0。
	now = base.Add(65 * time.Second)
	finished, ok := m.Finish(7)
	if !ok || finished == nil {
		t.Fatal("第一次 Finish 应成功")
	}
	if finished.TimeMinutes != 1 || finished.KillAmount != 3 || finished.DieTimes != 2 || finished.CopyID != 102 {
		t.Fatalf("Finish 快照异常: %+v", finished)
	}
	if _, ok := m.Get(7); ok {
		t.Fatal("Finish 后应从表中移除")
	}
	if again, ok := m.Finish(7); ok || again != nil {
		t.Fatalf("重复 Finish 应返回 (nil,false)，得到 (%+v,%v)", again, ok)
	}
}

// TestShajieRunConcurrentCounters 并发 AddKill/AddDie 不丢计数
// （正式 -race 由 team-lead 统一跑；这里同时校验普通模式结果值）。
func TestShajieRunConcurrentCounters(t *testing.T) {
	m := NewShajieRunManager()
	m.Begin(11, "东海", 2, "普通")

	const (
		workers    = 32
		perWorker  = 50
		wantKills  = workers * perWorker
		wantDeaths = workers * perWorker
	)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < perWorker; j++ {
				m.AddKill(11)
				m.AddDie(11)
			}
		}()
	}
	wg.Wait()

	got, ok := m.Finish(11)
	if !ok {
		t.Fatal("并发写入后 Finish 失败")
	}
	if got.KillAmount != wantKills || got.DieTimes != wantDeaths {
		t.Fatalf("并发计数丢失: kill=%d want=%d, die=%d want=%d",
			got.KillAmount, wantKills, got.DieTimes, wantDeaths)
	}
	if got.TimeMinutes < 0 {
		t.Fatalf("TimeMinutes 不应为负: %d", got.TimeMinutes)
	}
}

// TestShajieRunMinutesGuard 校验零 StartTime / 时钟回拨 / 即时 NowMinutes 的边界。
func TestShajieRunMinutesGuard(t *testing.T) {
	if got := minutesBetween(time.Time{}, time.Now()); got != 0 {
		t.Fatalf("零 StartTime 应为 0，得到 %d", got)
	}
	if got := minutesBetween(time.Now().Add(time.Hour), time.Now()); got != 0 {
		t.Fatalf("时钟回拨应为 0，得到 %d", got)
	}
	var nilRun *ShajieRun
	if got := nilRun.NowMinutes(); got != 0 {
		t.Fatalf("nil NowMinutes 应为 0，得到 %d", got)
	}
	r := &ShajieRun{StartTime: time.Now().Add(-3 * time.Minute)}
	if got := r.NowMinutes(); got < 2 {
		t.Fatalf("3 分钟前开局的 NowMinutes 应 >=2，得到 %d", got)
	}
}

// TestShajieRunExpFromShajieData 校验经验只查 shajie_data.json，不硬编码：
// 冰冻岐山第 1 关「困难」权威值 120000（embed/data/shajie_data.json:77-81）。
func TestShajieRunExpFromShajieData(t *testing.T) {
	data, err := LoadShajieData()
	if err != nil {
		t.Fatalf("LoadShajieData: %v", err)
	}
	r := &ShajieRun{CopyName: "冰冻岐山", Step: 1, Difficulty: "困难"}
	exp, ok := r.Exp(data)
	if !ok || exp != 120000 {
		t.Fatalf("Exp=%d ok=%v want 120000/true", exp, ok)
	}
	// 非法关卡 / 难度必须返回 false，不能用 0 之外的值兜底。
	for _, bad := range []*ShajieRun{
		{CopyName: "冰冻岐山", Step: 0, Difficulty: "困难"},
		{CopyName: "冰冻岐山", Step: 1, Difficulty: "不存在"},
		{CopyName: "不存在的副本", Step: 1, Difficulty: "困难"},
	} {
		if exp, ok := bad.Exp(data); ok || exp != 0 {
			t.Fatalf("非法参数应返回 (0,false)，得到 (%d,%v)", exp, ok)
		}
	}
	var nilRun *ShajieRun
	if _, ok := nilRun.Exp(data); ok {
		t.Fatal("nil run 不应查到经验")
	}
}
