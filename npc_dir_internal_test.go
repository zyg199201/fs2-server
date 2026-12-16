package fs2server

// npc_dir_internal_test.go —— NPC add_npc(16) dir 字段与客户端朝向约定的回归守卫。
//
// 原版客户端 fsrunner.exe 里 fchar 按 dir%8 查方向表（stand 类动作见 0xc8480c
// = [0,1,2,5,4,5,2,1]，镜像旗标 = fileIdx != dir），真实朝向语义是屏幕俯视
// 逆时针 0=正上：
//
//	0=上(正背) 1=左上 2=左 3=左下 4=下(正面) 5=右下 6=右 7=右上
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
		{"上", 100, 90, 0},
		{"左上", 90, 90, 1},
		{"左", 90, 100, 2},
		{"左下", 90, 110, 3},
		{"下", 100, 110, 4},
		{"右下", 110, 110, 5},
		{"右", 110, 100, 6},
		{"右上", 110, 90, 7},
		{"同点默认", 100, 100, 0},
	}
	for _, c := range cases {
		if got := DirTo8(ox, oy, c.tx, c.ty); got != c.wantDir {
			t.Errorf("%s: DirTo8((%d,%d)->(%d,%d))=%d，期望 %d", c.name, ox, oy, c.tx, c.ty, got, c.wantDir)
		}
	}
}

func TestDirTo8NeverOutOfClientRange(t *testing.T) {
	// 绕一圈采样：dir 必须始终落在客户端朝向编码的 0..7，不能出现越界的 8。
	for deg := 0; deg < 360; deg += 5 {
		// 简单用 4 个主方向覆盖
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

func TestNpcDirForDefaultFrontLikeZhouGongDan(t *testing.T) {
	srv := NewServer(&ServerConfig{PlayersDir: t.TempDir()})
	_ = srv
	st := &PlayerState{UID: 63102, PosX: 100, PosY: 120}
	sess := &session{actor: &PlayerActor{UID: 63102, State: st}}
	// 无论玩家在哪，原版站桩 NPC 都保持正面朝前（和 31008 周公旦 的显示一致），
	// 不能按方位翻出背面。
	if got := NpcDirFor(sess, 100, 100); got != NpcDefaultDir {
		t.Fatalf("玩家在 NPC 正下方时 dir=%d，期望 %d(默认正面)", got, NpcDefaultDir)
	}
	if got := NpcDirFor(sess, 90, 110); got != NpcDefaultDir {
		t.Fatalf("玩家在 NPC 右下时 dir=%d，期望 %d(默认正面)", got, NpcDefaultDir)
	}
	if got := NpcDirFor(nil, 10, 10); got != NpcDefaultDir {
		t.Fatalf("nil 会话时 dir=%d，期望 %d", got, NpcDefaultDir)
	}
	// NpcDefaultDir 必须映射到后缀 .5 且不镜像（客户端方向表 0xc8480c[5]==5）。
	if table := [8]int32{0, 1, 2, 5, 4, 5, 2, 1}; table[NpcDefaultDir] != 5 {
		t.Fatalf("NpcDefaultDir=%d 在内核方向表里不是后缀 5", NpcDefaultDir)
	}
}
