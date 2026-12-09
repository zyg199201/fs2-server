package fs2server

// home_state_internal_test.go —— 家园数据迁移、惰性结算与操作校验。

import (
	"testing"
	"time"
)

func newHomeTestState() *PlayerState {
	st := &PlayerState{UID: 90001, Name: "家园测试", Level: 60}
	st.NormalizeHome()
	return st
}

func forceTaskDone(st *PlayerState, kind string) {
	for i := range st.Home.Tasks {
		if st.Home.Tasks[i].Kind == kind {
			st.Home.Tasks[i].FinishAt = time.Now().Unix() - 1
		}
	}
}

// TestHomeNormalizeInit 新档初始化与跨天灵气恢复。
func TestHomeNormalizeInit(t *testing.T) {
	st := newHomeTestState()
	if st.Home.Grade != 1 || st.Home.Lingqi != 100 || st.Home.Servants != 3 {
		t.Fatalf("初始化异常: grade=%d lingqi=%d servants=%d", st.Home.Grade, st.Home.Lingqi, st.Home.Servants)
	}
	if st.Home.Name != "家园测试的家园" {
		t.Fatalf("家园名=%q", st.Home.Name)
	}
	if st.Home.LingqiDay == "" {
		t.Fatal("灵气恢复日期未写入")
	}

	// 跨天恢复：150 + 100 上限 200。
	st.Home.Lingqi = 150
	st.Home.LingqiMax = 200
	st.Home.LingqiDay = "2000-01-01"
	st.Home.TodayGather = 5
	st.NormalizeHome()
	if st.Home.Lingqi != 200 {
		t.Fatalf("跨天恢复后灵气=%d want 200", st.Home.Lingqi)
	}
	if st.Home.TodayGather != 0 {
		t.Fatalf("跨天今日采集未清零: %d", st.Home.TodayGather)
	}
}

// TestHomeCleanInvalid 清理未知类型建筑。
func TestHomeCleanInvalid(t *testing.T) {
	st := newHomeTestState()
	st.Home.Buildings = append(st.Home.Buildings, HomeBuilding{ID: 77, Type: "ZZZ", ZoneID: 1})
	st.Home.NextBuildID = 78
	st.NormalizeHome()
	for _, b := range st.Home.Buildings {
		if b.Type == "ZZZ" {
			t.Fatal("未知建筑未被清理")
		}
	}
}

// TestHomeBuildAndResearch 建造完成、研究完成与经验成长。
func TestHomeBuildAndResearch(t *testing.T) {
	st := newHomeTestState()
	now := time.Now().Unix()
	id, state, errMsg := st.HomePlace("B011", 1, 100, 200, 0, now)
	if errMsg != "" {
		t.Fatalf("放置 B011 失败: %s", errMsg)
	}
	if state != 1 || st.HomeBuildingByID(id).State != 1 {
		t.Fatal("B011 应处于建造中")
	}
	if st.Home.Lingqi != 90 {
		t.Fatalf("建造扣灵气后=%d want 90", st.Home.Lingqi)
	}

	forceTaskDone(st, HomeTaskBuild)
	st.SettleHome(now)
	if st.HomeBuildingByID(id).State != 0 {
		t.Fatal("建造完成后状态应为 0")
	}
	if st.Home.Exp != HomeRule().BuildExp {
		t.Fatalf("建造经验=%d", st.Home.Exp)
	}

	if errMsg := st.HomeStartResearch(id, "S001", now); errMsg != "" {
		t.Fatalf("开始研究失败: %s", errMsg)
	}
	if st.Home.Lingqi != 80 {
		t.Fatalf("研究扣灵气后=%d want 80", st.Home.Lingqi)
	}
	forceTaskDone(st, HomeTaskResearch)
	st.SettleHome(now)
	if !st.HomeLearned("S001") {
		t.Fatal("研究完成后未写入已学科技")
	}
	if st.Home.Exp != HomeRule().BuildExp+HomeRule().ResearchExp {
		t.Fatalf("研究经验累计异常: %d", st.Home.Exp)
	}
}

// TestHomeBreedServant 妖仆之屋繁衍与上限。
func TestHomeBreedServant(t *testing.T) {
	st := newHomeTestState()
	now := time.Now().Unix()
	id, _, errMsg := st.HomePlace("B001", 1, 0, 0, 0, now)
	if errMsg != "" {
		t.Fatalf("放置 B001 失败: %s", errMsg)
	}
	forceTaskDone(st, HomeTaskBuild)
	st.SettleHome(now)
	if st.HomeTaskOf(id, HomeTaskBreed) == nil {
		t.Fatal("妖仆之屋建成后未创建繁衍任务")
	}
	forceTaskDone(st, HomeTaskBreed)
	st.SettleHome(now)
	if st.Home.Servants != 4 {
		t.Fatalf("繁衍后妖仆=%d want 4", st.Home.Servants)
	}
}

// TestHomePlantGather 灵材种植、成熟、采集与补种。
func TestHomePlantGather(t *testing.T) {
	st := newHomeTestState()
	st.Home.Learned = append(st.Home.Learned, "S301")
	now := time.Now().Unix()
	id, state, errMsg := st.HomePlace("L011", 2, 10, 20, 0, now)
	if errMsg != "" {
		t.Fatalf("放置 L011 失败: %s", errMsg)
	}
	if state != 0 {
		t.Fatal("灵材地块放置后不应处于建造中")
	}
	if st.HomeTaskOf(id, HomeTaskPlant) == nil {
		t.Fatal("灵材地块未创建种植任务")
	}
	// 灵植加速：必须有价格，且按项目独立给每日次数。
	plantTask := st.HomeTaskOf(id, HomeTaskPlant)
	if price := st.HomeAccelPrice(plantTask, now); price <= 0 {
		t.Fatalf("灵植加速价格=%d want >0", price)
	}
	if left := st.HomeTaskAccelRemaining(plantTask); left != 3 {
		t.Fatalf("灵植每日加速次数=%d want 3", left)
	}
	forceTaskDone(st, HomeTaskPlant)
	st.SettleHome(now)
	if len(st.HomeRipeBuildings(now)) != 1 {
		t.Fatal("成熟灵材未识别")
	}

	item, count, errMsg := st.HomeGatherPreview(id, now)
	if errMsg != "" || item != "ZH00103" || count != 84 {
		t.Fatalf("采集预检 item=%q count=%d err=%q", item, count, errMsg)
	}
	before := st.Home.Lingqi
	st.HomeGatherCommit(id, now)
	if st.Home.Lingqi != before-8 {
		t.Fatalf("采集补种扣灵气=%d want %d", st.Home.Lingqi, before-8)
	}
	if task := st.HomeTaskOf(id, HomeTaskPlant); task == nil || task.Ripe || task.FinishAt <= now {
		t.Fatal("采集后未重置下一轮生长")
	}
}

// TestHomeSameZoneDifferentSpot 同一 zone 内只要像素位置不重叠，建筑与灵材可以共存；
// 只有几乎同一坐标才提示“该位置已有建筑”。
func TestHomeSameZoneDifferentSpot(t *testing.T) {
	st := newHomeTestState()
	st.Home.Learned = append(st.Home.Learned, "S301")
	st.Home.Lingqi = 200
	now := time.Now().Unix()

	if _, _, errMsg := st.HomePlace("B011", 1, 100, 100, 0, now); errMsg != "" {
		t.Fatalf("放置 B011 失败: %s", errMsg)
	}
	if _, _, errMsg := st.HomePlace("L011", 1, 400, 400, 0, now); errMsg != "" {
		t.Fatalf("同 zone 不同位置放灵材失败: %s", errMsg)
	}
	if _, _, errMsg := st.HomePlace("L011", 1, 400, 400, 0, now); errMsg == "" {
		t.Fatal("同一坐标应提示已有建筑")
	}
}

// TestHomeMirrorZone 基础 zone 与镜像 zone 是两块不同的地，可各放一座。
func TestHomeMirrorZone(t *testing.T) {
	st := newHomeTestState()
	now := time.Now().Unix()
	if _, _, errMsg := st.HomePlace("B001", 6, 0, 0, 0, now); errMsg != "" {
		t.Fatalf("zone 6 放置失败: %s", errMsg)
	}
	if _, _, errMsg := st.HomePlace("B001", 1006, 0, 0, 0, now); errMsg != "" {
		t.Fatalf("镜像 zone 1006 放置失败: %s", errMsg)
	}
	if _, _, errMsg := st.HomePlace("B001", 1006, 0, 0, 0, now); errMsg == "" {
		t.Fatal("同一镜像 zone 重复放置应被拒绝")
	}
}

// TestHomeLevelUp 经验达标连续升级。
func TestHomeLevelUp(t *testing.T) {
	st := newHomeTestState()
	st.Home.Exp = HomeRule().GradeExpBase // 1 级升 2 级
	st.SettleHome(time.Now().Unix())
	if st.Home.Grade != 2 || st.Home.Exp != 0 {
		t.Fatalf("升级后 grade=%d exp=%d", st.Home.Grade, st.Home.Exp)
	}
}

// TestHomeResearchRowsTickDomain 验证 1176 进度字段是「相对任务起点」的 tick 域。
//
// 客户端三处用途（_offline/exported/game/character/home_data_mgr.lua.dec:98-127）：
//   - 进度条：pgr_exp:set_range(finish_tick) + pos_to(pass_tick)  → 需 0..finish
//   - 倒计时文本：all_sec = (finish_tick - pass_tick)/tick_per_sec → 需等于剩余秒
//   - 每帧推进：pass_tick += tick_per_sec*0.99（每秒约 33 帧 = 1 秒）
//
// 因此 pass_tick 必须是「已过秒」、finish_tick 是「总秒」，不能用 unix 绝对秒
// （否则进度条恒满且 2038 溢出）。此测试锁死该契约。
func TestHomeResearchRowsTickDomain(t *testing.T) {
	st := newHomeTestState()
	const start int64 = 1_700_000_000
	const total int64 = 7200 // 2 小时
	st.Home.Tasks = []HomeTask{{
		Kind: HomeTaskResearch, BuildingID: 7, BuildingType: "B011",
		Research: "S001", StartAt: start, FinishAt: start + total,
	}}
	now := start + 1800 // 过了半小时

	rows := st.HomeResearchRows(now)
	if len(rows) != 1 {
		t.Fatalf("行数=%d want 1", len(rows))
	}
	row, ok := rows[0].(map[string]interface{})
	if !ok {
		t.Fatalf("行类型=%T want map", rows[0])
	}
	pass, ok1 := row["pass_tick"].(int32)
	finish, ok2 := row["finish_tick"].(int32)
	tick, ok3 := row["tick_per_sec"].(int32)
	if !ok1 || !ok2 || !ok3 {
		t.Fatalf("字段类型非 int32: %+v", row)
	}
	if pass != int32(now-start) {
		t.Errorf("pass_tick=%d want %d（已过秒）", pass, now-start)
	}
	if finish != int32(total) {
		t.Errorf("finish_tick=%d want %d（总秒）", finish, total)
	}
	if tick != 1 {
		t.Errorf("tick_per_sec=%d want 1", tick)
	}
	// 倒计时文本契约：(finish-pass)/tick == 剩余秒
	if got := (int64(finish) - int64(pass)) / int64(tick); got != total-(now-start) {
		t.Errorf("客户端可算剩余秒=%d want %d", got, total-(now-start))
	}
}

// TestHomeResearchRowsTickNoOverflow 即便 StartAt 逼近 int32 上限，下发的也是相对值，不溢出。
func TestHomeResearchRowsTickNoOverflow(t *testing.T) {
	st := newHomeTestState()
	const start int64 = 1 << 31 // 超过 int32 上限
	st.Home.Tasks = []HomeTask{{
		Kind: HomeTaskBuild, BuildingID: 8, BuildingType: "B001",
		Research: "B001", StartAt: start, FinishAt: start + 90,
	}}
	rows := st.HomeResearchRows(start + 45)
	row := rows[0].(map[string]interface{})
	if pass := row["pass_tick"].(int32); pass != 45 {
		t.Fatalf("pass_tick=%d want 45（相对值不可溢出）", pass)
	}
	if finish := row["finish_tick"].(int32); finish != 90 {
		t.Fatalf("finish_tick=%d want 90", finish)
	}
}
