package fs2server

import (
	"strconv"
	"testing"
	"time"

	"fs2server/internal/assets"
	proto "fs2server/internal/protocol"
)

// entergame_internal_test.go —— 进图全量下发的帧序守卫（M2）。

func TestEnterGameFrameOrder(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := captureSession(t, srv)
	st := &PlayerState{
		UID: 100001, UMS: "tester", Name: "测试号", Icon: 10001,
		Level: 60, JIngjie: 3, School: 1,
		HPMax: 12800, MPMax: 6400, ExpNext: 3700, Cash: 9999, SceneState: SceneState{SceneID: 1002, PosX: 483, PosY: 330}, Skills: []uint32{1110103, 1110203},
		Attrs: map[string]uint64{"iAttack": 307},
	}
	srv.Login().sendEnterGame(sess, st, false)

	// 收齐所有帧（无超时则读通道直到空）
	got := []uint32{}
	for {
		select {
		case p := <-ch:
			got = append(got, payloadPID(p))
		case <-time.After(50 * time.Millisecond):
			goto done
		}
	}
done:
	// 期望序列（新号有技能，无宠物；普通页为空不发 620）：
	// 28/284/290/17/284/497/620/471/467/482/82/495/491/300/472
	// 620 之前不再发 293：293 只填空格，会破坏玩家拖拽后留的空位。
	want := []uint32{28, 284, 290, 17, 284, 497, 620, 471, 467, 482, 82, 495, 491, 300, 472}
	if len(got) != len(want) {
		t.Fatalf("进图帧数 %d，期望 %d；实得 %v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("第 %d 帧 pid=%d，期望 %d；全序列 %v", i+1, got[i], want[i], got)
		}
	}
}

// 真机修复 #1：登录 rebind 后必须有每个灵兽一条 406（宠物栏空根因）。
func TestEnterGameSendsSummonInfo406(t *testing.T) {
	raw, err := assets.EmbedAll.ReadFile("embed/rpc.cfg")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := proto.LoadRpcCfg(raw)
	if err != nil {
		t.Fatal(err)
	}
	srv := NewServer(nil)
	srv.RpcCfg = cfg
	srv.DisableNPCPush = true
	sess, ch := captureSession(t, srv)
	st := &PlayerState{
		UID: 100001, Name: "测试号", Icon: 10001, Level: 60, SceneState: SceneState{SceneID: 1001, PosX: 100, PosY: 100}, Skills: []uint32{1110103}, Attrs: map[string]uint64{},
	}
	for i := 0; i < 4; i++ {
		su := NewSummonInstance(uint32(2001+i), 11011)
		su.Name = "pet" + strconv.Itoa(i)
		su.Resid = uint32(24001 + i)
		su.Skills = []string{"4625", "4645"}
		st.Summons = append(st.Summons, su)
	}
	srv.Login().sendEnterGame(sess, st, false)
	frames := drainFrames(ch, 80*time.Millisecond)

	seq := []uint32{}
	for _, p := range frames {
		seq = append(seq, payloadPID(p))
	}
	idx := func(pid uint32) int {
		for i, p := range seq {
			if p == pid {
				return i
			}
		}
		return -1
	}
	rebind, first406, first497 := idx(284), -1, idx(497)
	for i, p := range seq {
		if p == 406 && first406 < 0 {
			first406 = i
		}
	}
	if rebind < 0 || first406 < 0 || first497 < 0 || !(rebind < first406 && first406 < first497) {
		t.Fatalf("406 必须在 284 rebind 与 497 之间：284@%d 406@%d 497@%d，序列 %v",
			rebind, first406, first497, seq)
	}

	got := map[int32]bool{}
	for _, p := range frames {
		if payloadPID(p) != 406 {
			continue
		}
		pak, err := proto.ParseFPacket(p)
		if err != nil {
			t.Fatalf("ParseFPacket(406): %v", err)
		}
		vals, err := proto.UnpackCall(cfg, 406, pak)
		if err != nil {
			t.Fatalf("UnpackCall(406): %v", err)
		}
		if len(vals) != 3 {
			t.Fatalf("406 应有 3 个上线值（summon_t/summon_skill_t/effect_list），实得 %d", len(vals))
		}
		summon, ok := vals[0].(map[string]interface{})
		if !ok {
			t.Fatalf("406 第一值应为 summon_t，实得 %T", vals[0])
		}
		id, ok := summon["summid"].(int32)
		if !ok {
			t.Fatalf("406 summid 类型应为 int32，实得 %T", summon["summid"])
		}
		got[id] = true
		if name, _ := summon["name"].(string); name == "" {
			t.Errorf("406 summid=%d 的 name 不应为空", id)
		}
	}
	for i := 0; i < 4; i++ {
		want := int32(2001 + i)
		if !got[want] {
			t.Errorf("缺 406 帧 summid=%d；实得 %v", want, got)
		}
	}
	if len(got) != 4 {
		t.Fatalf("406 帧数应为 4，实得 %d：%v", len(got), got)
	}
}

func TestEnterGameNoGoto(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := captureSession(t, srv)
	st := &PlayerState{UID: 1, Name: "n", Icon: 10001, SceneState: SceneState{SceneID: 1001, PosX: 100, PosY: 100}}
	srv.Login().sendEnterGame(sess, st, false)
	for i := 0; i < 15; i++ {
		select {
		case p := <-ch:
			if pid := payloadPID(p); pid == 29 {
				t.Fatal("进图不应推 goto(29)：会让角色漂移、名字消失")
			}
		case <-time.After(50 * time.Millisecond):
			return
		}
	}
}
