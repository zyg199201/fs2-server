package fs2server

import (
	"fmt"
	"strings"
	"testing"

	"fs2server/internal/config"
	"fs2server/internal/fightbuilder"
)

// tongpao_grid_internal_test.go —— 同袍罩子的视觉链守卫（2026-12-15）。
//
// 真机两个现象：
//   - 罩子跟着灵兽跑到对面再回来 → 状态 50 的 effect_list={6} 把 00006 挂在
//     单位身上（fighter.add_effect）。客户端补丁已让 tongpao 状态不画单位特效，
//     服务端这条 88 才是唯一的罩子。
//   - 有时完全看不见、减伤还在 → 早期 effect_type 传 "pao_fixed"，资源包里没
//     这个文件（只存在于本地 resource/effect 下的松散副本），客户端
//     add_grid_effect 取不到资源就静默不画。必须用资源包内真实存在的 00006。

// TestTongpaoGridEffectWireUsesPackedEffect 锁死 88 的字段顺序与美术名。
func TestTongpaoGridEffectWireUsesPackedEffect(t *testing.T) {
	id := gridEffectID("同袍", 4)
	for _, r := range id {
		if r > 127 {
			t.Fatalf("格子特效 id 必须是纯 ASCII（中文会随 GBK 打包进协议键）: %q", id)
		}
	}
	got := gridEffectAddWire(1, 12, id, "00006")
	want := "7,1110101;1;88,1,12," + id + ",00006,-1,0;2;8"
	if got != want {
		t.Fatalf("88 壳组变了：\n got=%s\nwant=%s", got, want)
	}
	// 字段顺序必须与 fight_protocol 的 88 解析一致：force,order,id,type,last,delay
	fields := strings.Split(strings.Split(got, ";")[2], ",")
	if len(fields) != 7 {
		t.Fatalf("88 字段数 = %d，客户端要 7 个（命令名 + 6 参）: %v", len(fields), fields)
	}
	if fields[1] != "1" || fields[2] != "12" || fields[3] != id || fields[4] != "00006" {
		t.Fatalf("88 字段顺序不对: %v", fields)
	}
	if fields[5] != "-1" {
		t.Fatalf("last_time 必须是 -1（无限播放，靠服务端 89 收）: %v", fields)
	}
}

// TestTongpaoGridEffectForceNormalized 客户端的 pos_rule 只有 1/2 两套坐标，
// 传 4/5 会取到 nil 当场不画，所以服务端必须先归一。
func TestTongpaoGridEffectForceNormalized(t *testing.T) {
	cases := map[int32]int32{0: 1, 1: 1, 2: 1, 3: 1, 4: 2, 5: 2, 6: 2}
	for in, want := range cases {
		if got := gridEffectForce(in); got != want {
			t.Fatalf("gridEffectForce(%d)=%d want=%d", in, got, want)
		}
	}
}

// TestTongpaoGridEffectBookkeeping 同池重复施放：同格只续倒计时，换格换位置。
func TestTongpaoGridEffectBookkeeping(t *testing.T) {
	s := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	sess := newTestSession(s, 1)
	ctx := NewTurnCtx()
	ctx.SetShieldPool(&shieldPool{Key: "同袍", Members: map[int32]bool{}})
	fs := &BattleState{Active: true, Ctx: ctx}
	sess.battle = fs

	s.Fight().spawnGridEffect(sess, 1, 12, "同袍", "00006", 3)
	if len(fs.GridEffects) != 1 {
		t.Fatalf("首次施放应登记 1 条格子特效，实得 %d", len(fs.GridEffects))
	}
	first := fs.GridEffects[0]
	if first.Order != 12 || first.Force != 1 || first.Type != "00006" || first.Left != 3 {
		t.Fatalf("登记内容不对: %+v", first)
	}

	// 同格再放：只续倒计时，不叠第二条
	fs.GridEffects[0].Left = 1
	s.Fight().spawnGridEffect(sess, 1, 12, "同袍", "00006", 3)
	if len(fs.GridEffects) != 1 {
		t.Fatalf("同格重放不该叠特效，实得 %d 条", len(fs.GridEffects))
	}
	if fs.GridEffects[0].Left != 3 {
		t.Fatalf("同格重放应把倒计时刷回 3，实得 %d", fs.GridEffects[0].Left)
	}
	if fs.GridEffects[0].ID != first.ID {
		t.Fatalf("同格重放不该换 id: %s -> %s", first.ID, fs.GridEffects[0].ID)
	}

	// 换格重放：旧条目要换成新位置（不得留在老格子）
	s.Fight().spawnGridEffect(sess, 1, 18, "同袍", "00006", 3)
	if len(fs.GridEffects) != 1 {
		t.Fatalf("换格重放应仍是 1 条（旧位置被 89 收掉），实得 %d", len(fs.GridEffects))
	}
	if fs.GridEffects[0].Order != 18 {
		t.Fatalf("罩子没搬到新格，实得 order=%d", fs.GridEffects[0].Order)
	}
}

// TestTongpaoGridEffectDelWire 89 壳组：一条消息可删多个。
func TestTongpaoGridEffectDelWire(t *testing.T) {
	got := gridEffectDelWire("ge_a", "ge_b")
	want := "7,1110101;1;89,ge_a;89,ge_b;2;8"
	if got != want {
		t.Fatalf("89 壳组变了：\n got=%s\nwant=%s", got, want)
	}
}

// TestTongpaoAbsorbTipWire 76「同袍」蓝字浮字（2026-12-16「罩子吸收量看不见」）。
//
// 客户端显示吸收量的两条通道：
//   - 状态图标 tooltip：desc_ex 占位 + 52 param_list（客户端数据补丁，本测试不管）；
//   - 罩子上的蓝字：76「同袍」浮字（fight_protocol.lua.dec:482 → float_tip_list），
//     位置按格子坐标 get_pixel_pos_by_logic_pos(force, order)，不是单位 id。
//
// 服务端此前的缺口是**从来没发过 76**，玩家挨打时罩子毫无数字反馈。
func TestTongpaoAbsorbTipWire(t *testing.T) {
	srv, sess, fs := auditSW132Setup(t, 1320301, 1321101)
	caster := int32(fs.primaryUID())

	g, err := auditSW132Run(t, fs, "1321101", fightSelfOrder)
	if err != nil {
		t.Fatalf("1321101 效果流失败: %v", err)
	}
	auditSW132Apply(fs, g)
	pool := fs.Ctx.ShieldPool("同袍")
	if pool == nil {
		t.Fatalf("同袍护盾池未建立")
	}

	// 罩子还没挂格子（88 未发）：池没有格子坐标，不得飘字——否则浮字会取不到像素位置。
	e := auditSW132Engine(t, fs, "1321101")
	if left := e.absorbAndReduce(77, 400, false); left != 0 {
		t.Fatalf("非中心 77 受 400 伤害未被池吸收，剩余 %d", left)
	}
	if len(e.g.Tips) != 0 {
		t.Fatalf("池没有格子坐标时不该发 76 浮字，实得 %+v", e.g.Tips)
	}

	// 88 挂格子后把坐标记回池子（spawnGridEffect），之后每次吸收都要飘一条。
	srv.Fight().spawnGridEffect(sess, 4, fightSelfOrder, "同袍", "00006", 3) // 传 4（敌方侧）也要归一成 2/我方 1
	wantForce := gridEffectForce(4)
	if pool.CellForce != wantForce || pool.CellOrder != fightSelfOrder {
		t.Fatalf("池未记住罩子格：cell=(%d,%d) want=(%d,%d)",
			pool.CellForce, pool.CellOrder, wantForce, fightSelfOrder)
	}
	if left := e.absorbAndReduce(77, 665, false); left != 0 {
		t.Fatalf("第二段 665 伤害未被吸收，剩余 %d", left)
	}
	if len(e.g.Tips) != 1 {
		t.Fatalf("吸收一次应发 1 条 76 浮字，实得 %d 条：%+v", len(e.g.Tips), e.g.Tips)
	}
	tip := e.g.Tips[0]
	if tip.Value != 665 || tip.Force != wantForce || tip.Order != fightSelfOrder {
		t.Fatalf("浮字应记 (force=%d order=%d value=665)，实得 %+v", wantForce, fightSelfOrder, tip)
	}

	// 组装成 wire：76 行的字段顺序必须是 76,force,order,value,kind（kind 空=蓝字加法）。
	plan := &CastPlan{CasterID: caster, SkillID: "1321101", Force: wantForce, Order: fightSelfOrder,
		Groups: []ActionGroup{*e.g}}
	cmds, err := ComposeCast(plan, mustFightTables(t))
	if err != nil {
		t.Fatalf("ComposeCast: %v", err)
	}
	want := fmt.Sprintf("76,%d,%d,665,", wantForce, fightSelfOrder)
	found := false
	inAction := false
	for _, c := range cmds {
		if len(c) == 0 {
			continue
		}
		if fmt.Sprint(c[0]) == "1" {
			inAction = true
		}
		if fmt.Sprint(c[0]) == "2" {
			inAction = false
		}
		row := make([]string, len(c))
		for i, v := range c {
			row[i] = fmt.Sprint(v)
		}
		if strings.Join(row, ",") != want {
			continue
		}
		if !inAction {
			t.Fatalf("76 浮字必须落在动作列表 1..2 内（客户端会丢弃）：%v", cmds)
		}
		found = true
	}
	if !found {
		t.Fatalf("组装后的命令流里没有 %q：%v", want, cmds)
	}
	if err := fightbuilder.CheckSeq(cmds); err != nil {
		t.Fatalf("命令流序列守卫不过：%v", err)
	}
}

// TestTongpaoAbsorbTipSkipsPoolWithoutCell 没有格子的池（苦行按池减免 / 蚩尤之力
// 共享免物理）不该发同袍浮字：它们没有 88 挂过格子，浮字会取不到坐标。
func TestTongpaoAbsorbTipSkipsPoolWithoutCell(t *testing.T) {
	ctx := NewTurnCtx()
	pool := &shieldPool{Key: "苦行", Members: map[int32]bool{1: true}, Amount: 5000,
		ReduceOnly: true}
	ctx.SetShieldPool(pool)
	ctx.AddState(1, &activeState{Key: "苦行", Turns: 3,
		Params: map[string]any{"reduce": float64(90)}})
	g := &ActionGroup{}
	e := &engine{ctx: ctx, g: g, env: &EffectEnv{Caster: 1}}
	if left := e.absorbAndReduce(1, 1000, false); left != 100 {
		t.Fatalf("苦行应减 900（90%%）并计入池耗，剩 100 伤害，实得 %d", left)
	}
	if pool.Amount != 4100 {
		t.Fatalf("苦行减免量应计入池耗：5000-900=4100，实得 %d", pool.Amount)
	}
	if len(g.Tips) != 0 {
		t.Fatalf("苦行池没有格子坐标，不该发 76 浮字，实得 %+v", g.Tips)
	}
}
