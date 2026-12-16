package fs2server

// npc_dir_internal_test.go —— NPC add_npc(16) dir 字段与客户端朝向约定的回归守卫。
//
// 原版客户端 fs.fchar:set_dir 的取值是 0..7（game/home/waiter.lua.dec:3-10）：
//
//	0=右下 1=左下 2=左上 3=右上 4=下 5=左 6=上 7=右
//
// 37 寻路包的方向字节则是另一套 1..8（1=右上…8=右），两者不能混用。

import "testing"

func TestDirTo8ClientSetDirEncoding(t *testing.T) {
	const ox, oy = int32(100), int32(100)
	cases := []struct {
		name    string
		tx, ty  int32
		wantDir int32
	}{
		{"右下", 110, 110, 0},
		{"左下", 90, 110, 1},
		{"左上", 90, 90, 2},
		{"右上", 110, 90, 3},
		{"下", 100, 110, 4},
		{"左", 90, 100, 5},
		{"上", 100, 90, 6},
		{"右", 110, 100, 7},
		{"同点默认", 100, 100, 0},
	}
	for _, c := range cases {
		if got := DirTo8(ox, oy, c.tx, c.ty); got != c.wantDir {
			t.Errorf("%s: DirTo8((%d,%d)->(%d,%d))=%d，期望 %d", c.name, ox, oy, c.tx, c.ty, got, c.wantDir)
		}
	}
}

func TestDirTo8NeverOutOfClientRange(t *testing.T) {
	// 绕一圈采样：dir 必须始终落在客户端 set_dir 的 0..7，不能出现越界的 8。
	for deg := 0; deg < 360; deg += 5 {
		// 简单用 8 个主方向加偏移覆盖
		var dx, dy int32
		switch {
		case deg < 45 || deg >= 315:
			dx = 50
		case deg < 135:
			dy = 50
		case deg < 225:
			dx = -50
		default:
			dy = -50
		}
		d := DirTo8(0, 0, dx, dy)
		if d < 0 || d > 7 {
			t.Fatalf("DirTo8 输出 %d 越界（deg=%d）", d, deg)
		}
	}
}

func TestNpcDirForFacesPlayerWithClientEncoding(t *testing.T) {
	srv := NewServer(&ServerConfig{PlayersDir: t.TempDir()})
	_ = srv
	st := &PlayerState{UID: 63102, PosX: 100, PosY: 120}
	sess := &session{actor: &PlayerActor{UID: 63102, State: st}}
	// NPC 在玩家正上方 → 应朝下（4，正面）看向玩家
	if got := NpcDirFor(sess, 100, 100); got != 4 {
		t.Fatalf("玩家在 NPC 正下方时 dir=%d，期望 4(下)", got)
	}
	// NPC 在玩家左上方 → 应朝右下（0，正面偏右）看向玩家
	if got := NpcDirFor(sess, 90, 110); got != 0 {
		t.Fatalf("玩家在 NPC 右下时 dir=%d，期望 0(右下)", got)
	}
	// 玩家坐标未知 → 原版默认 0
	st.PosX, st.PosY = 0, 0
	if got := NpcDirFor(sess, 10, 10); got != 0 {
		t.Fatalf("无玩家坐标时 dir=%d，期望默认 0", got)
	}
	if got := NpcDirFor(nil, 10, 10); got != 0 {
		t.Fatalf("nil 会话时 dir=%d，期望默认 0", got)
	}
}
