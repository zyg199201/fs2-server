package fs2server

import (
	"fs2server/internal/config"
	"testing"
)

// newuid_internal_test.go —— pid=66 真建号落盘的白盒测试（M2）。

func TestNewUIDCreatesCharacter(t *testing.T) {
	dir := t.TempDir()
	srv := NewServer(&config.ServerConfig{PlayersDir: dir, AccountsDir: dir})
	srv.World = NewWorld()

	icon := int32(10001)
	name := "测试号"
	uid, err := srv.NewCharacter("tester", icon, name)
	if err != nil {
		t.Fatalf("NewCharacter: %v", err)
	}
	if uid <= 100002 {
		t.Fatalf("新 UID %d 应 > 100002", uid)
	}
	st := srv.Players[uid]
	if st == nil {
		t.Fatal("新角色未加入 Players 表")
	}
	if st.School != 1 || st.SceneID != 1002 || st.PosX != 483 || st.PosY != 330 {
		t.Fatalf("新角色字段错: school=%d scene=%d pos=(%d,%d)", st.School, st.SceneID, st.PosX, st.PosY)
	}
	if len(st.Skills) != 32 {
		t.Fatalf("镇国府 Lv60 应有 32 组技能，实得 %d", len(st.Skills))
	}
	// 落盘文件存在且可重新加载
	loaded, err := LoadPlayer(dir, uid)
	if err != nil {
		t.Fatalf("新角色未落盘: %v", err)
	}
	if loaded.Name != name || loaded.Icon != icon {
		t.Fatalf("落盘内容与内存不符: %+v", loaded)
	}
	// UID 递增
	uid2, err := srv.NewCharacter("tester", 10003, "二号")
	if err != nil || uid2 <= uid {
		t.Fatalf("第二个 UID 未递增: uid2=%d uid1=%d err=%v", uid2, uid, err)
	}
}

func TestNewUIDViaHandleLogin(t *testing.T) {
	dir := t.TempDir()
	srv := NewServer(&config.ServerConfig{PlayersDir: dir, AccountsDir: dir})
	srv.World = NewWorld()

	// [pid=66][i32 icon=10001][i32 unk=0][str name]
	p := append(le32t(66), le32t(10001)...)
	p = append(p, le32t(0)...)
	p = append(p, le32t(uint32(len("阿狸")))...)
	p = append(p, []byte("阿狸")...)
	sess := &session{s: srv, cid: 3, ums: "tester"}
	if !srv.Login().handleLogin(sess, 66, p) {
		t.Fatal("66 应由登录链路处理")
	}
	if len(srv.Players) != 1 {
		t.Fatalf("建号后 Players 应有 1 人，实得 %d", len(srv.Players))
	}
}
