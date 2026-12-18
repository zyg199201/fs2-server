package fs2server

import (
	fightpkg "fs2server/internal/fight"
	"strings"
	"testing"
	"time"

	"fs2server/internal/fightbuilder"
)

// shajie_official_internal_test.go —— 官方 2011-05 玩法口径（新浪软文披露）的
// 战斗引擎守卫：大宝死亡爆炸分裂（40 即时添加战士）、服输型主怪收场（83 逃跑）、
// M003 全队防御两回合智取守卫。

// newOfficialFight 构造一场白眼娘战：白眼娘（服输）+ 大宝（爆炸分裂 2 小宝），
// 3 名参战玩家各 MaxHP 10000（爆炸各扣 1000）。
func newOfficialFight(t *testing.T) *BattleState {
	t.Helper()
	fs := &BattleState{
		Active: true, Turn: 1, CD: map[string]int32{},
		PendingCharges: map[int32]*CastPlan{},
		Enemies: []*FightEnemy{
			{ID: 900001, Name: "白眼娘", Shape: 32031, HP: 15000, MaxHP: 15000, Order: 13,
				Surrender: true, Invincible: true},
			{ID: 900002, Name: "大宝", Shape: 24003, HP: 6000, MaxHP: 6000, Order: 8,
				SplitBoomRatio: 0.1,
				SplitInto: []SplitEnemySpec{
					{Name: "小宝", Shape: 24003, HP: 3000, Order: 6, SplitBoomRatio: 0.1,
						Split: []SplitEnemySpec{
							{Name: "小小宝", Shape: 24003, HP: 1000, Order: 12, SplitBoomRatio: 0.1},
							{Name: "小小宝", Shape: 24003, HP: 1000, Order: 14, SplitBoomRatio: 0.1},
						}},
					{Name: "小宝", Shape: 24003, HP: 3000, Order: 18, SplitBoomRatio: 0.1,
						Split: []SplitEnemySpec{
							{Name: "小小宝", Shape: 24003, HP: 1000, Order: 7, SplitBoomRatio: 0.1},
							{Name: "小小宝", Shape: 24003, HP: 1000, Order: 11, SplitBoomRatio: 0.1},
						}},
				},
			},
		},
		Sessions: map[uint32]*session{},
		OpOwner:  map[int32]uint32{},
	}
	fs.Ctx = NewTurnCtx()
	fs.Ctx.RegisterAt(900001, UnitEnemy, 2, 13)
	fs.Ctx.RegisterAt(900002, UnitEnemy, 2, 8)
	// StartFight 同款：无敌单位挂永久「无敌」状态（emitDamage 全免）。
	fs.Ctx.AddState(900001, &activeState{Key: "无敌"})
	for _, uid := range []uint32{1, 2, 3} {
		p := &FightPlayer{UID: uid, St: &PlayerState{UID: uid, Name: "p"}, MaxHP: 10000, HP: 10000, Order: int32(uid)}
		fs.addPlayer(p)
		fs.Participants = append(fs.Participants, p.HeroFID)
		fs.Ctx.RegisterAt(p.HeroFID, UnitHero, 1, p.Order)
	}
	// 血量源用真实 BattleState（spawnSplits 的爆炸行/markDies 按它判死）。
	fs.Ctx.SetSource(fs)
	return fs
}

// TestSpawnSplits 大宝死亡：全队各扣 MaxHP*10%，2 个小宝经 40 入场并可被选中；
// 同一流里必须补发 15 属性（iHpMax/iHp/iMpMax），否则客户端头顶不显示血蓝条。
func TestSpawnSplits(t *testing.T) {
	fs := newOfficialFight(t)
	srv := &Server{}
	sess, ch := captureSession(t, srv)
	sess.actor = &PlayerActor{UID: 1, State: fs.Players[1].St}
	sess.battle = fs
	fs.Sessions[1] = sess
	tables, err := fightpkg.LoadFightTables()
	if err != nil {
		t.Fatalf("fightpkg.LoadFightTables: %v", err)
	}
	s := &Server{}
	s.Fight().spawnSplits(sess, tables, []int32{900002})
	frames := drainFrames(ch, 300*time.Millisecond)
	all := joinedPayload(frames)

	spawned := 0
	for _, e := range fs.Enemies {
		if e.Name == "小宝" && e.HP == 3000 {
			spawned++
		}
	}
	if spawned != 2 {
		t.Fatalf("入场小宝数=%d want 2", spawned)
	}
	if len(fs.Enemies) != 4 {
		t.Fatalf("分裂后敌方数=%d want 4（白眼娘+大宝+2 小宝）", len(fs.Enemies))
	}
	for _, p := range fs.Players {
		if p.HP != 9000 {
			t.Fatalf("uid=%d 爆炸后 HP=%d want 9000（MaxHP 10000 的 10%%）", p.UID, p.HP)
		}
	}
	// 分裂配置用后即清：大宝不会二次分裂。
	if fs.Enemies[1].SplitInto != nil {
		t.Fatal("大宝死亡后 SplitInto 应清空（分裂只发生一次）")
	}
	// 新单位经 Ctx 登记为敌方：目标解析可选中。
	ut, ok := fs.Ctx.UnitOf(fs.SplitNext - 1)
	if !ok || ut != UnitEnemy {
		t.Fatalf("分裂单位登记=%v ok=%v want UnitEnemy", ut, ok)
	}
	// 血条/蓝条属性帧（15）必须带上分裂单位的初始血蓝上限。
	for _, want := range []string{"iHpMax,3000", "iHp,3000", "iHpPercent,100", "iMpMax,1500"} {
		if !strings.Contains(all, want) {
			t.Fatalf("分裂单位缺血条属性 %q：\n%s", want, all)
		}
	}
}

// TestSpawnSplitsChain 小宝死亡 → 再爆 10% 并分裂出 2 个小小宝；小小宝死亡只爆炸
// 不再分裂（用户 2026-12-05 口径：大宝/小宝/小小宝死亡都扣全队 10%）。
func TestSpawnSplitsChain(t *testing.T) {
	fs := newOfficialFight(t)
	srv := &Server{}
	sess, _ := captureSession(t, srv)
	sess.actor = &PlayerActor{UID: 1, State: fs.Players[1].St}
	sess.battle = fs
	fs.Sessions[1] = sess
	tables, err := fightpkg.LoadFightTables()
	if err != nil {
		t.Fatalf("fightpkg.LoadFightTables: %v", err)
	}
	s := &Server{}
	s.Fight().spawnSplits(sess, tables, []int32{900002}) // 大宝死：HP 9000，2 小宝
	var xb *FightEnemy
	for _, e := range fs.Enemies {
		if e.Name == "小宝" {
			xb = e
			break
		}
	}
	if xb == nil {
		t.Fatal("未找到小宝")
	}
	xb.HP = 0
	s.Fight().spawnSplits(sess, tables, []int32{xb.ID}) // 小宝死：HP 8000，2 小小宝
	xxs := 0
	for _, e := range fs.Enemies {
		if e.Name == "小小宝" {
			xxs++
		}
	}
	if xxs != 2 {
		t.Fatalf("小宝死亡后小小宝数=%d want 2", xxs)
	}
	for _, p := range fs.Players {
		if p.HP != 8000 {
			t.Fatalf("小宝爆炸后 uid=%d HP=%d want 8000", p.UID, p.HP)
		}
	}
	// 小小宝死亡：只爆炸不分裂。
	before := len(fs.Enemies)
	var xx *FightEnemy
	for _, e := range fs.Enemies {
		if e.Name == "小小宝" {
			xx = e
			break
		}
	}
	xx.HP = 0
	s.Fight().spawnSplits(sess, tables, []int32{xx.ID})
	if len(fs.Enemies) != before {
		t.Fatalf("小小宝不应分裂：敌方数 %d → %d", before, len(fs.Enemies))
	}
	for _, p := range fs.Players {
		if p.HP != 7000 {
			t.Fatalf("小小宝爆炸后 uid=%d HP=%d want 7000", p.UID, p.HP)
		}
	}
}

// TestInvincibleEnemy 白眼娘无敌：挂永久「无敌」状态、不计入必须击杀，
// 即便 HP 归零也不影响收场判定（仍以清完全部分裂小怪为准）。
func TestInvincibleEnemy(t *testing.T) {
	fs := newOfficialFight(t)
	if !fs.Ctx.HasState(900001, "无敌") {
		t.Fatal("白眼娘应挂永久无敌状态")
	}
	for _, e := range fs.mustKillEnemies() {
		if e.Name == "白眼娘" {
			t.Fatal("无敌白眼娘不应计入必须击杀")
		}
	}
	fs.Enemies[0].HP = 0 // 就算被打死也不影响
	if fs.aliveMustKillEnemies() != 1 {
		t.Fatalf("必须击杀的存活敌方=%d want 1（只有大宝）", fs.aliveMustKillEnemies())
	}
}

// TestCheckVictorySurrender 必须击杀的敌方全灭 → 服输主怪不要求击杀，战斗判胜。
func TestCheckVictorySurrender(t *testing.T) {
	fs := newOfficialFight(t)
	fs.FinishDelay = 1 // 测试不真等 4 秒演绎
	sess := &session{actor: &PlayerActor{UID: 1, State: fs.Players[1].St}}
	sess.battle = fs
	fs.Sessions[1] = sess
	tables, err := fightpkg.LoadFightTables()
	if err != nil {
		t.Fatalf("fightpkg.LoadFightTables: %v", err)
	}
	// 大宝被击杀：服输型白眼娘仍存活。
	fs.Enemies[1].HP = 0
	if fs.aliveMustKillEnemies() != 0 {
		t.Fatal("大宝死后必须击杀的敌方应为 0")
	}
	if fs.aliveSurrenderEnemy() == nil {
		t.Fatal("白眼娘应仍在场（服输型不要求击杀）")
	}
	s := &Server{}
	if !s.Fight().checkVictory(sess, fs, tables) {
		t.Fatal("必须击杀的敌方全灭后应判胜（白眼娘服输）")
	}
	if !fs.Finishing {
		t.Fatal("checkVictory 收场后 Finishing 应置位")
	}
}

// TestCheckVictoryNotYet 必须击杀的敌方仍有存活 → 不判胜。
func TestCheckVictoryNotYet(t *testing.T) {
	fs := newOfficialFight(t)
	fs.FinishDelay = 1
	sess := &session{actor: &PlayerActor{UID: 1, State: fs.Players[1].St}}
	sess.battle = fs
	s := &Server{}
	if s.Fight().checkVictory(sess, fs, nil) {
		t.Fatal("大宝仍存活时不应判胜（白眼娘服输不等于战斗结束）")
	}
}

// TestAllDefendWin M003 智取：全队主动防御判全防；超时兜底与混入攻击都不算。
func TestAllDefendWin(t *testing.T) {
	ops := []int32{100001, 100002, 100003}
	defense := func() map[int32]FightCmd {
		cmds := map[int32]FightCmd{}
		for _, op := range ops {
			cmds[op] = FightCmd{OpID: op, Action: "defense"}
		}
		return cmds
	}
	if !allOpsDefended(ops, defense()) {
		t.Fatal("全队 defense 应判定为全防")
	}
	if allOpsDefended(ops, map[int32]FightCmd{100001: {OpID: 100001, Action: "defense"}}) {
		t.Fatal("超时兜底（指令缺失）不应算主动防御")
	}
	cmds := defense()
	cmds[100002] = FightCmd{OpID: 100002, Action: "attack", SkillID: "1110101"}
	if allOpsDefended(ops, cmds) {
		t.Fatal("混入攻击不应算全防")
	}
}

// TestAddFighterWire 40「即时添加战士」行：落在动作组 1..2 内，UTF-8 文本含中文首词。
func TestAddFighterWire(t *testing.T) {
	plan := &CastPlan{
		Tick: true, CasterID: 900002, SkillID: tickShellSkillID,
		Groups: []ActionGroup{{
			AddFighters: []FighterRow{
				{FighterID: 900065, Name: "小宝", Force: 2, Order: 6, ShapeID: 24003},
			},
			Rows: []EffectRow{{Target: 100001, Kind: "hp", Value: -1000}},
		}},
	}
	tables, err := fightpkg.LoadFightTables()
	if err != nil {
		t.Fatalf("fightpkg.LoadFightTables: %v", err)
	}
	cmds, err := ComposeTick(plan, tables)
	if err != nil {
		t.Fatalf("ComposeTick: %v", err)
	}
	if err := fightbuilder.CheckSeq(cmds); err != nil {
		t.Fatalf("CheckSeq: %v", err)
	}
	// 40 行存在且在 1..2 之间。
	open, close, found := false, false, false
	for _, c := range cmds {
		switch c[0] {
		case 1:
			open = true
		case 2:
			close = true
		case 40:
			if !open || close {
				t.Fatalf("40 行必须落在 1..2 内: %v", cmds)
			}
			if len(c) != 7 || c[1] != int32(900065) || c[2] != "小宝" || c[3] != int32(2) || c[5] != int32(24003) {
				t.Fatalf("40 行格式错误: %v", c)
			}
			found = true
		}
	}
	if !found {
		t.Fatalf("未找到 40 行: %v", cmds)
	}
	// BuildFightMsg 的 UTF-8 路径：40 行的**名字字段**是中文（wire 行首是数字
	// 命令号 40，「即时添加战士」的名称映射在客户端解码层），UTF-8 下不被替换。
	msg := string(BuildFightMsg(cmds, planNeedsUTF8(plan)))
	if !strings.Contains(msg, "小宝") {
		t.Fatalf("UTF-8 组流应保留中文名字字段: %q", msg)
	}
	// GBK 路径会把中文名打成 '?'——客户端收到 "40,900065,??..." 无法匹配单位名
	// （对照验证：中文消失）。
	gbk := string(BuildFightMsg(cmds, false))
	if strings.Contains(gbk, "小宝") {
		t.Fatalf("GBK 路径不应保留中文名（对照验证）: %q", gbk)
	}
	if !planNeedsUTF8(plan) {
		t.Fatal("含 AddFighters 的计划应判 UTF-8")
	}
	if planNeedsUTF8(&CastPlan{Groups: []ActionGroup{{Rows: []EffectRow{{Target: 1, Kind: "hp", Value: -1}}}}}) {
		t.Fatal("普通计划不应判 UTF-8")
	}
}
