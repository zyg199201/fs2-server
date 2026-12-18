package handlers

// 全量成就（524/523/525）的协议级测试。

import (
	"encoding/binary"
	"testing"

	"fs2server"
	"fs2server/internal/protocol"
)

type achieveFixture struct {
	cfg      *proto.RpcConfig
	st       *fs2server.PlayerState
	actor    *fs2server.PlayerActor
	dispatch map[int]Handler
}

func newAchieveFixture(t *testing.T, cash uint64, friends int) *achieveFixture {
	t.Helper()
	cfg := loadNeidanCfg(t)
	st := &fs2server.PlayerState{
		UID:         94001,
		Name:        "achieve-test",
		Cash:        cash,
		FriendState: fs2server.FriendState{Friends: map[uint32]string{}},
	}
	for i := 0; i < friends; i++ {
		st.Friends[uint32(i+1)] = "f"
	}
	a := &fs2server.PlayerActor{
		UID:   st.UID,
		State: st,
		In:    make(chan fs2server.Msg, 16),
		Out:   make(chan []byte, 256),
	}
	d := map[int]Handler{}
	RegisterAchieveAllHandlers(d, cfg)
	return &achieveFixture{cfg: cfg, st: st, actor: a, dispatch: d}
}

func (f *achieveFixture) invoke(t *testing.T, fid int, values []interface{}) {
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
	for {
		select {
		case m := <-f.actor.In:
			if _, ok := m.(fs2server.SaveMsg); ok {
				continue
			}
			m.Apply(f.st, f.actor)
		default:
			return
		}
	}
}

func (f *achieveFixture) drain() map[int][]interface{} {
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

// TestAchieveLastByCashAndFriends 金钱 1 万 + 1 个好友时应达成 11003/11001，518 倒序返回。
func TestAchieveLastByCashAndFriends(t *testing.T) {
	f := newAchieveFixture(t, 10000, 1)
	lastID := f.cfg.ByName(fnServerAchieveLast).ID
	f.invoke(t, lastID, nil)
	frames := f.drain()

	clientID := f.cfg.ByName(fnClientAchieveLast).ID
	got, ok := frames[clientID]
	if !ok || len(got) == 0 {
		t.Fatalf("524 未回 518：%v", frames)
	}
	rows, ok := got[0].([]interface{})
	if !ok {
		t.Fatalf("518 参数应为数组，实际 %T", got[0])
	}
	ids := map[int32]bool{}
	for _, r := range rows {
		m, _ := r.(map[string]interface{})
		ach, _ := m["achieve"].(map[string]interface{})
		if id, ok := ach["event"].(int32); ok {
			ids[id] = true
		}
	}
	if !ids[11003] {
		t.Fatalf("现金 1 万应达成 11003，实得 %v", ids)
	}
	if !ids[11001] {
		t.Fatalf("1 个好友应达成 11001，实得 %v", ids)
	}
	if ids[11004] {
		t.Fatalf("现金不足 10 万不应达成 11004")
	}

	// 完成记录已落存档。
	if _, ok := f.st.AchieveDone[11003]; !ok {
		t.Fatalf("11003 应写入 AchieveDone")
	}
	if _, ok := f.st.AchieveDone[11001]; !ok {
		t.Fatalf("11001 应写入 AchieveDone")
	}
}

// TestAchieveProgressFrame 525 回 520，普通分类完成数 >= 2。
func TestAchieveProgressFrame(t *testing.T) {
	f := newAchieveFixture(t, 10000, 1)
	f.invoke(t, f.cfg.ByName(fnServerAchieveProgress).ID, nil)
	frames := f.drain()

	clientID := f.cfg.ByName(fnClientAchieveProgress).ID
	got, ok := frames[clientID]
	if !ok || len(got) == 0 {
		t.Fatalf("525 未回 520：%v", frames)
	}
	rows, _ := got[0].([]interface{})
	if len(rows) == 0 {
		t.Fatalf("520 分类列表为空")
	}
	found := false
	for _, r := range rows {
		m, _ := r.(map[string]interface{})
		if typ, _ := m["type"].(string); typ == "普通" {
			found = true
			if cnt, _ := m["finish_cnt"].(int32); cnt < 2 {
				t.Fatalf("普通分类完成数应 >= 2，实际 %d", cnt)
			}
		}
	}
	if !found {
		t.Fatalf("520 缺「普通」分类：%v", rows)
	}
}

// TestAchieveGetFrame 523 回 517，普通分类含完成记录与成就点。
func TestAchieveGetFrame(t *testing.T) {
	f := newAchieveFixture(t, 10000, 1)
	f.invoke(t, f.cfg.ByName(fnServerAchieveGet).ID, []interface{}{int32(0), "普通", int32(94001)})
	frames := f.drain()

	clientID := f.cfg.ByName(fnClientAchieveGet).ID
	got, ok := frames[clientID]
	if !ok || len(got) != 3 {
		t.Fatalf("523 应回 517（3 值），实得 %v", frames)
	}
	point, _ := got[1].(int32)
	if point < 20 {
		t.Fatalf("普通分类成就点应 >= 20（11001+11003），实际 %d", point)
	}
	arg, _ := got[2].(map[string]interface{})
	if typ, _ := arg["type"].(string); typ != "普通" {
		t.Fatalf("517 type 应为「普通」，实际 %q", typ)
	}
	achieves, _ := arg["achieve"].([]interface{})
	if len(achieves) < 2 {
		t.Fatalf("517 完成列表应 >= 2，实际 %d", len(achieves))
	}

	// 522 statslimit 同时补发。
	if _, ok := frames[f.cfg.ByName(fnClientUpdateStats).ID]; !ok {
		t.Fatalf("517 后应补发 522")
	}
}
