package fs2server

// home_effects_internal_test.go —— 科技效果叠加与时长折算。

import (
	"testing"
	"time"
)

func TestHomeEffectsTableLoaded(t *testing.T) {
	if err := LoadHomeConfig(); err != nil {
		t.Fatalf("加载配置失败: %v", err)
	}
	eff := HomeEffectsTable()
	if eff == nil {
		t.Fatal("科技效果表未加载")
	}
	if eff.BuildSpeedPct["S020"] != 50 || eff.BreedSpeedPct["S207"] != 60 {
		t.Fatalf("提速配置异常: %+v", eff)
	}
	if eff.ServantCapBonus["S208"] != 16 || eff.LingqiPerDay["S101"] != 25 {
		t.Fatalf("上限/灵气配置异常: %+v", eff)
	}
}

func TestHomeEffectStacking(t *testing.T) {
	st := newHomeTestState()
	st.Home.Learned = []string{"S018", "S019", "S020"}
	if got := st.HomeBuildSpeedPct(); got != 50 {
		t.Fatalf("建造提速取最高=%d want 50", got)
	}
	st.Home.Learned = []string{"S201", "S202", "S203", "S207"}
	if got := st.HomeBreedSpeedPct(); got != 60 {
		t.Fatalf("繁衍提速取最高=%d want 60", got)
	}
	st.Home.Learned = []string{"S101", "S102", "S103", "S107"}
	if got := st.HomeLingqiPerDay(); got != 100 {
		t.Fatalf("每日灵气累加=%d want 100", got)
	}
	st.Home.Learned = []string{"S204", "S205", "S206", "S208"}
	if got := st.HomeServantCapBonus(); got != 16 {
		t.Fatalf("妖仆上限取最高=%d want 16", got)
	}
	if got := st.HomeEffectiveServantCap(); got != HomeRule().ServantCap+16 {
		t.Fatalf("实际上限=%d", got)
	}
}

func TestHomeEffectsScaleDurations(t *testing.T) {
	st := newHomeTestState()
	st.Home.Learned = []string{"S020"} // 建造提速 50%
	now := time.Now().Unix()
	id, _, errMsg := st.HomePlace("B011", 1, 0, 0, 0, now)
	if errMsg != "" {
		t.Fatalf("放置 B011 失败: %s", errMsg)
	}
	task := st.HomeTaskOf(id, HomeTaskBuild)
	if task == nil {
		t.Fatal("缺少建造任务")
	}
	if got, want := task.FinishAt-task.StartAt, int64(259200*100/150); got != want {
		t.Fatalf("建造时长=%d want %d", got, want)
	}

	// 灵材种植提速 25%：8h -> 23040s。
	st2 := newHomeTestState()
	st2.Home.Learned = []string{"S301", "S304"}
	id2, _, errMsg := st2.HomePlace("L011", 2, 0, 0, 0, now)
	if errMsg != "" {
		t.Fatalf("放置 L011 失败: %s", errMsg)
	}
	plant := st2.HomeTaskOf(id2, HomeTaskPlant)
	if plant == nil {
		t.Fatal("缺少种植任务")
	}
	if got, want := plant.FinishAt-plant.StartAt, int64(28800*100/125); got != want {
		t.Fatalf("种植时长=%d want %d", got, want)
	}
}

func TestHomeBreedSpeedEffect(t *testing.T) {
	st := newHomeTestState()
	st.Home.Learned = []string{"S207"} // 繁衍提速 60%
	now := time.Now().Unix()
	id, _, errMsg := st.HomePlace("B001", 1, 0, 0, 0, now)
	if errMsg != "" {
		t.Fatalf("放置 B001 失败: %s", errMsg)
	}
	forceTaskDone(st, HomeTaskBuild)
	st.SettleHome(now)
	breed := st.HomeTaskOf(id, HomeTaskBreed)
	if breed == nil {
		t.Fatal("缺少繁衍任务")
	}
	if got, want := breed.FinishAt-breed.StartAt, int64(3600*100/160); got != want {
		t.Fatalf("繁衍周期=%d want %d", got, want)
	}
}

func TestHomeLingqiPerDayOnCrossDay(t *testing.T) {
	st := newHomeTestState()
	st.Home.Learned = []string{"S101", "S102"} // +50/天
	st.Home.Lingqi = 100
	st.Home.LingqiMax = 300
	st.Home.LingqiDay = "2000-01-01"
	st.NormalizeHome()
	if st.Home.Lingqi != 250 {
		t.Fatalf("跨天灵气=%d want 250（100 基础 + 50 科技）", st.Home.Lingqi)
	}
}

func TestHomeServantCapEffect(t *testing.T) {
	st := newHomeTestState()
	st.Home.Learned = []string{"S204", "S205", "S206"} // 取最高 +12
	_, _, _, cap := st.HomeCounts()
	if cap != HomeRule().ServantCap+12 {
		t.Fatalf("妖仆上限显示=%d want %d", cap, HomeRule().ServantCap+12)
	}
}

// ---- 点化灵气加成（§12）—— 红测先行 ----

func TestHomeDianhuaLingqiBonus(t *testing.T) {
	if err := LoadHomeConfig(); err != nil {
		t.Fatal(err)
	}
	st := newHomeTestState()
	if got := st.HomeDianhuaLingqiBonus(); got != 0 {
		t.Fatalf("无科技加成=%d want 0", got)
	}
	st.Home.Learned = []string{"S104"}
	if got := st.HomeDianhuaLingqiBonus(); got != 1 {
		t.Fatalf("S104 加成=%d want 1", got)
	}
	// 累加口径同 HomeLingqiPerDay：S104+S105+S106+S108 = 1+2+3+4 = 10。
	st.Home.Learned = []string{"S104", "S105", "S106", "S108"}
	if got := st.HomeDianhuaLingqiBonus(); got != 10 {
		t.Fatalf("多科技累加=%d want 10", got)
	}
	// 未学的高档科技不计入。
	st.Home.Learned = []string{"S107"}
	if got := st.HomeDianhuaLingqiBonus(); got != 0 {
		t.Fatalf("非点化科技加成=%d want 0", got)
	}
}

func TestHomeDianhuaBaseLingqiConfig(t *testing.T) {
	if err := LoadHomeConfig(); err != nil {
		t.Fatal(err)
	}
	r := HomeRule()
	if r == nil || r.DianhuaBaseLingqi != 5 {
		t.Fatalf("点化基础灵气=%v want 5", r)
	}
}
