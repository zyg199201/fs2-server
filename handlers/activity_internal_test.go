package handlers

// handlers/activity_internal_test.go —— 897 活动任务次数 → 882 的协议级测试。

import (
	"encoding/binary"
	"testing"
	"time"

	"fs2server"
	"fs2server/proto"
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
		ActivityDaily:     map[int32]int32{19: 2, 78: 10},
		ActivityDailyDate: activityTodayForTest(),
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
