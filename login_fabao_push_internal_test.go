package fs2server

import (
	"fs2server/internal/config"
	proto "fs2server/internal/protocol"
	"testing"
	"time"
)

// login_fabao_push_internal_test.go —— 登录/回城法宝栏推送守卫。
// 客户端不主动发 1106，入口按钮依赖 1098 事件，因此这里必须验证每件法宝的
// 四种回包都上线，且 1098 的 id 等于配置 TypeID。

func TestPushFabaoBarFrames(t *testing.T) {
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	srv.RpcCfg = loadRPCForReloginTest(t)
	sess, ch := captureSession(t, srv)

	f1 := NewFabaoInstance(101)
	f1.FabaoID, f1.Pos, f1.Name, f1.Jingjie = 101, 1, "定海法阵", 2
	f1.Fazhen = []FazhenSlot{NewFazhenSlot(1)}
	f1.Fazhen[0].Props[1] = 7
	f2 := NewFabaoInstance(102)
	f2.FabaoID, f2.Pos, f2.Jingjie = 102, 2, 2 // Name 为空：不发 1096
	st := &PlayerState{UID: 9001, JIngjie: 2, FabaoState: FabaoState{FabaoList: []FabaoInstance{f1, f2}}}

	srv.Login().pushFabaoBar(sess, st)

	// f1：1098/1099/1096/1097；f2：1098/1099 + 补 1/2/3 三个空槽 1097。
	want := []uint32{1098, 1099, 1096, 1097, 1098, 1099, 1097, 1097, 1097}
	for i, wantPID := range want {
		var payload []byte
		select {
		case payload = <-ch:
		case <-time.After(2 * time.Second):
			t.Fatalf("第 %d 帧超时（期望 pid=%d）", i, wantPID)
		}
		if got := payloadPID(payload); got != wantPID {
			t.Fatalf("第 %d 帧 pid=%d want=%d", i, got, wantPID)
		}
		p, err := proto.ParseFPacket(payload)
		if err != nil {
			t.Fatalf("第 %d 帧解析失败: %v", i, err)
		}
		args, err := proto.UnpackCall(srv.RpcCfg, int(wantPID), p)
		if err != nil {
			t.Fatalf("第 %d 帧解包失败: %v", i, err)
		}
		switch wantPID {
		case 1098:
			wantID := int32(101)
			if i > 0 {
				wantID = 102
			}
			if args[0] != wantID {
				t.Fatalf("1098 fabao_id=%v want=%d（必须等于 TypeID）", args[0], wantID)
			}
		case 1099:
			pairs, ok := args[1].([]interface{})
			if !ok {
				t.Fatalf("1099 属性数组类型=%T", args[1])
			}
			keys := map[int32]bool{}
			for _, item := range pairs {
				m := item.(map[string]interface{})
				keys[m["iKey"].(int32)] = true
			}
			for _, name := range []string{"iPos", "iJingjie", "iFightPoint"} {
				if key := FabaoPropNameToID(name); key > 0 && !keys[key] {
					t.Fatalf("1099 缺 %s(key=%d)：%v", name, key, keys)
				}
			}
		}
	}
}

func TestPushFabaoBarFightMark(t *testing.T) {
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	srv.RpcCfg = loadRPCForReloginTest(t)
	sess, ch := captureSession(t, srv)

	f := NewFabaoInstance(101)
	f.FabaoID, f.Pos, f.Jingjie = 101, 1, 4 // Name 为空、Fazhen 为空 → 不发 1096、补 3 槽
	st := &PlayerState{UID: 9003, JIngjie: 4, FabaoState: FabaoState{FightFabaoID: 101, FabaoList: []FabaoInstance{f}}}
	srv.Login().pushFabaoBar(sess, st)

	// 1098 + 1099 + 3×1097 + 1102（出战标记必须重推，否则重新登录勾选丢失）。
	want := []uint32{1098, 1099, 1097, 1097, 1097, 1102}
	for i, wantPID := range want {
		var payload []byte
		select {
		case payload = <-ch:
		case <-time.After(2 * time.Second):
			t.Fatalf("第 %d 帧超时（期望 pid=%d）", i, wantPID)
		}
		if got := payloadPID(payload); got != wantPID {
			t.Fatalf("第 %d 帧 pid=%d want=%d", i, got, wantPID)
		}
		if wantPID != 1102 {
			continue
		}
		p, err := proto.ParseFPacket(payload)
		if err != nil {
			t.Fatalf("1102 解析失败: %v", err)
		}
		args, err := proto.UnpackCall(srv.RpcCfg, 1102, p)
		if err != nil {
			t.Fatalf("1102 解包失败: %v", err)
		}
		if len(args) != 1 || args[0] != int32(101) {
			t.Fatalf("1102 args=%v want [101]", args)
		}
	}
}

func TestPushMaterialCounts(t *testing.T) {
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	srv.RpcCfg = loadRPCForReloginTest(t)
	sess, ch := captureSession(t, srv)

	st := &PlayerState{UID: 9004, BagState: BagState{Items: map[string]uint32{
		"QC04201": 60, "ZH00103": 5, "OTHER": 9,
	}}}
	srv.Login().pushMaterialCounts(sess, st)

	select {
	case payload := <-ch:
		if got := payloadPID(payload); got != 618 {
			t.Fatalf("pid=%d want=618", got)
		}
		p, err := proto.ParseFPacket(payload)
		if err != nil {
			t.Fatalf("618 解析失败: %v", err)
		}
		args, err := proto.UnpackCall(srv.RpcCfg, 618, p)
		if err != nil {
			t.Fatalf("618 解包失败: %v", err)
		}
		list := args[0].([]interface{})
		got := map[string]int32{}
		for _, item := range list {
			row := item.(map[string]interface{})
			got[row["material"].(string)] = row["count"].(int32)
		}
		if len(got) != 2 || got["QC04201"] != 60 || got["ZH00103"] != 5 {
			t.Fatalf("618 只应含 QC/ZH：%v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("登录未推送 618 材料数量")
	}
}

func TestPushFabaoBarNoConfig(t *testing.T) {
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	sess, ch := captureSession(t, srv)
	st := &PlayerState{UID: 9002, FabaoState: FabaoState{FabaoList: []FabaoInstance{NewFabaoInstance(101)}}}
	srv.Login().pushFabaoBar(sess, st)
	select {
	case p := <-ch:
		t.Fatalf("RpcCfg 为空时不应发帧，实得 pid=%d", payloadPID(p))
	case <-time.After(50 * time.Millisecond):
	}
}
