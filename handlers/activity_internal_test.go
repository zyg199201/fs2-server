package handlers

// handlers/activity_internal_test.go —— 897 活动任务次数 → 882 的协议级测试。

import (
	"encoding/binary"
	"testing"
	"time"

	"fs2server"
	"fs2server/internal/protocol"
)

type activityFixture struct {
	cfg      *proto.RpcConfig
	st       *fs2server.PlayerState
	actor    *fs2server.PlayerActor
	dispatch map[int]Handler
}

func activityTodayForTest() string {
	return time.Now().In(time.FixedZone("CST", 8*3600)).Format("2006-01-02")
}

func newActivityFixture(t *testing.T) *activityFixture {
	t.Helper()
	cfg := loadNeidanCfg(t)
	st := &fs2server.PlayerState{
		UID:  95001,
		Name: "activity-test",
		// 今日已完成：无极玄关 2 层、灵兽炼妖 10 次（后者不在本次请求里也应为 0）。
		ActivityState: fs2server.ActivityState{
			ActivityDaily:     map[int32]int32{19: 2, 78: 10},
			ActivityDailyDate: activityTodayForTest(),
		},
	}
	a := &fs2server.PlayerActor{
		UID:   st.UID,
		State: st,
		In:    make(chan fs2server.Msg, 16),
		Out:   make(chan []byte, 256),
	}
	d := map[int]Handler{}
	RegisterActivityHandlers(d, cfg)
	return &activityFixture{cfg: cfg, st: st, actor: a, dispatch: d}
}

func (f *activityFixture) invoke(t *testing.T, fid int, values []interface{}) {
	t.Helper()
	h := f.dispatch[fid]
	if h == nil {
		t.Fatalf("dispatch 表缺 fid %d", fid)
	}
	pak, err := proto.PackCall(f.cfg, fid, values)
	if err != nil {
		t.Fatalf("PackCall(%d): %v", fid, err)
	}
	p, err := proto.ParseFPacket(pak.Bytes())
	if err != nil {
		t.Fatalf("ParseFPacket(%d): %v", fid, err)
	}
	args, err := proto.UnpackCall(f.cfg, fid, p)
	if err != nil {
		t.Fatalf("UnpackCall(%d): %v", fid, err)
	}
	h.Handle(f.actor, args)
}

func (f *activityFixture) drain() map[int][]interface{} {
	res := map[int][]interface{}{}
	for {
		select {
		case raw := <-f.actor.Out:
			if len(raw) < 4 {
				continue
			}
			pid := int(binary.LittleEndian.Uint32(raw[:4]))
			p, err := proto.ParseFPacket(raw)
			if err != nil {
				continue
			}
			vals, err := proto.UnpackCall(f.cfg, pid, p)
			if err != nil {
				continue
			}
			res[pid] = vals
		default:
			return res
		}
	}
}

// TestTaskFinishTimesFrame 897 请求 [19,38,77,1,999,38]：
//   - 19 无极玄关：已完成 2 层 → cnt=2 max=90；
//   - 38 斩妖（递减类）：未完成 → cnt=20 max=20；
//   - 77 装备强化：未完成 → cnt=0 max=3；
//   - 1（限时活动）/ 999（不存在）不下发；重复 id 只回一条。
func TestTaskFinishTimesFrame(t *testing.T) {
	f := newActivityFixture(t)
	serverID := f.cfg.ByName(fnServerTaskFinishTimes).ID
	f.invoke(t, serverID, []interface{}{
		[]interface{}{int32(19), int32(38), int32(77), int32(1), int32(999), int32(38)},
	})
	frames := f.drain()

	clientID := f.cfg.ByName(fnClientTaskFinishTimes).ID
	got, ok := frames[clientID]
	if !ok || len(got) != 2 {
		t.Fatalf("897 应回 882（server_time + 数组 2 值），实得 %v", frames)
	}
	if st, _ := got[0].(int32); st <= 0 {
		t.Fatalf("882 server_time 应为正数，实得 %d", st)
	}
	rows, _ := got[1].([]interface{})
	if len(rows) != 3 {
		t.Fatalf("应回 3 条 finish_task_t，实得 %d：%v", len(rows), rows)
	}

	byID := map[int32]map[string]interface{}{}
	for _, r := range rows {
		m, _ := r.(map[string]interface{})
		id, _ := m["taskid"].(int32)
		byID[id] = m
	}
	check := func(id int32, cnt, max int32) {
		t.Helper()
		m, ok := byID[id]
		if !ok {
			t.Fatalf("缺 taskid=%d", id)
		}
		if gotCnt, _ := m["cnt"].(int32); gotCnt != cnt {
			t.Fatalf("taskid=%d cnt 应为 %d，实得 %d", id, cnt, gotCnt)
		}
		if gotMax, _ := m["max"].(int32); gotMax != max {
			t.Fatalf("taskid=%d max 应为 %d，实得 %d", id, max, gotMax)
		}
		if gotMin, _ := m["min"].(int32); gotMin != 0 {
			t.Fatalf("taskid=%d min 应为 0，实得 %d", id, gotMin)
		}
	}
	check(19, 2, 90)
	check(38, 20, 20)
	check(77, 0, 3)
	if _, ok := byID[1]; ok {
		t.Fatalf("限时活动 id=1 不应下发")
	}
}

// TestTaskFinishTimesDownCount 递减类活动做完后 cnt 不得为负。
func TestTaskFinishTimesDownCount(t *testing.T) {
	f := newActivityFixture(t)
	// 斩妖当日已做 25 次（超过上限 20），剩余应为 0 而不是 -5。
	f.st.ActivityDaily[38] = 25
	f.invoke(t, f.cfg.ByName(fnServerTaskFinishTimes).ID,
		[]interface{}{[]interface{}{int32(38)}})
	frames := f.drain()
	got := frames[f.cfg.ByName(fnClientTaskFinishTimes).ID]
	if len(got) != 2 {
		t.Fatalf("897 应回 882，实得 %v", frames)
	}
	rows, _ := got[1].([]interface{})
	if len(rows) != 1 {
		t.Fatalf("应回 1 条，实得 %d", len(rows))
	}
	m, _ := rows[0].(map[string]interface{})
	if cnt, _ := m["cnt"].(int32); cnt != 0 {
		t.Fatalf("剩余次数应钳到 0，实得 %d", cnt)
	}
}

// ---- 赏金闭环（887 / 899 / 901 / 898） ----

func asInt32Slice(v interface{}) []int32 {
	switch x := v.(type) {
	case []int32:
		return x
	case []interface{}:
		out := make([]int32, 0, len(x))
		for _, e := range x {
			if n, ok := e.(int32); ok {
				out = append(out, n)
			}
		}
		return out
	}
	return nil
}

// TestLiliangInfoFrame 887 必须是 (今日赏金, 已领档位[], 服务器时间)：
// 第三参传 160 会让客户端面板时钟停在 1970 年。
func TestLiliangInfoFrame(t *testing.T) {
	f := newActivityFixture(t)
	f.st.LiliangToday = 40
	f.st.LiliangDate = activityTodayForTest()
	f.invoke(t, f.cfg.ByName(fnServerTaskFinishTimes).ID,
		[]interface{}{[]interface{}{int32(19)}})
	frames := f.drain()

	got, ok := frames[f.cfg.ByName(fnClientLiliangInfo).ID]
	if !ok || len(got) != 3 {
		t.Fatalf("887 应为 3 个值，实得 %v", frames)
	}
	if day, _ := got[0].(int32); day != 40 {
		t.Fatalf("今日赏金应为 40，实得 %v", got[0])
	}
	if step := asInt32Slice(got[1]); len(step) != 0 {
		t.Fatalf("未领档位时应为空数组，实得 %v", step)
	}
	if itime, _ := got[2].(int32); int64(itime) < 1600000000 {
		t.Fatalf("第三参应是 unix 秒，实得 %v", got[2])
	}
}

// TestGetLiliangReward 899：达档可领、重复领被拒。
func TestGetLiliangReward(t *testing.T) {
	f := newActivityFixture(t)
	f.st.LiliangToday = 40
	f.st.LiliangDate = activityTodayForTest()
	f.st.LiliangTotal = 40

	f.invoke(t, f.cfg.ByName(fnServerGetLiliangReward).ID, []interface{}{int32(1)})
	frames := f.drain()
	if _, ok := frames[f.cfg.ByName(fnClientLiliangInfo).ID]; !ok {
		t.Fatalf("领取后应回 887 刷新，实得 %v", frames)
	}
	if got := f.st.Items["ZH00414"]; got < 1 {
		t.Fatalf("40 档应发千里土行符，实得 %d", got)
	}
	if len(f.st.LiliangClaimed) != 1 || f.st.LiliangClaimed[0] != 1 {
		t.Fatalf("已领档位应记为 [1]，实得 %v", f.st.LiliangClaimed)
	}

	// 重复领取：不应再发物品，档位仍只有 1。
	itemBefore := f.st.Items["ZH00414"]
	f.invoke(t, f.cfg.ByName(fnServerGetLiliangReward).ID, []interface{}{int32(1)})
	_ = f.drain()
	if f.st.Items["ZH00414"] != itemBefore {
		t.Fatalf("重复领取不应再发物品，%d -> %d", itemBefore, f.st.Items["ZH00414"])
	}

	// 赏金不足档位：不发货、不记档位。
	f.st.LiliangToday = 10
	f.invoke(t, f.cfg.ByName(fnServerGetLiliangReward).ID, []interface{}{int32(3)})
	_ = f.drain()
	if len(f.st.LiliangClaimed) != 1 {
		t.Fatalf("赏金不足不应记档位，实得 %v", f.st.LiliangClaimed)
	}
}

// TestBuyLiliangItem 898：扣累计赏金、发物品；余额不足时一分不扣。
func TestBuyLiliangItem(t *testing.T) {
	f := newActivityFixture(t)
	f.st.LiliangTotal = 30
	f.st.Items = map[string]uint32{}

	f.invoke(t, f.cfg.ByName(fnServerBuyItem).ID, []interface{}{"ZH00004", int32(1)})
	frames := f.drain()
	if got := f.st.Items["ZH00004"]; got != 1 {
		t.Fatalf("应得 1 个炼妖石，实得 %d（frames=%v）", got, frames)
	}
	if f.st.LiliangTotal != 0 {
		t.Fatalf("应扣 30 赏金，实得余额 %d", f.st.LiliangTotal)
	}
	if _, ok := frames[f.cfg.ByName(fnClientOpenShop).ID]; !ok {
		t.Fatalf("兑换后应回 888 余额，实得 %v", frames)
	}

	// 余额不足：不扣、不发。
	f.invoke(t, f.cfg.ByName(fnServerBuyItem).ID, []interface{}{"ZH00004", int32(1)})
	_ = f.drain()
	if f.st.Items["ZH00004"] != 1 || f.st.LiliangTotal != 0 {
		t.Fatalf("余额不足不应改状态，items=%d total=%d", f.st.Items["ZH00004"], f.st.LiliangTotal)
	}
}

// TestOpenLiliangShop 901：打开商店只回余额，不改状态。
func TestOpenLiliangShop(t *testing.T) {
	f := newActivityFixture(t)
	f.st.LiliangTotal = 120
	f.invoke(t, f.cfg.ByName(fnServerOpenShop).ID, nil)
	frames := f.drain()
	got, ok := frames[f.cfg.ByName(fnClientOpenShop).ID]
	if !ok || len(got) != 1 {
		t.Fatalf("901 应回 888 一个值，实得 %v", frames)
	}
	if v, _ := got[0].(int32); v != 120 {
		t.Fatalf("余额应为 120，实得 %v", got[0])
	}
}
