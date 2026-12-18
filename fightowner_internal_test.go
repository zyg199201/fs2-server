package fs2server

// fightowner_internal_test.go —— S2-E 归属反查与自动施法（S2-34..S2-37）。
//
// 双人 fixture 复用 fightbroadcast_internal_test.go 的 newPartyFixture（两个
// FightPlayer + Participants + OpOwner + Sessions + Ctx 登记），本文件只补
// 灵兽/法宝实例与被动登记。

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// TestSummonByIDMultiOwner 灵兽 fighter_id 反查按 owner 分派：
//   - 不同实例 id 时 A/B 各查各的；
//   - 撞号（同一 fid 属于两人）时 OpOwner 登记优先；
//   - 未登记时按 uid 升序遍历兜底（返回非 nil，确定性取 A）；
//   - 中途替补挂在 fs.Summons 表时直接命中。
func TestSummonByIDMultiOwner(t *testing.T) {
	f := newPartyFixture(t)

	sa := NewSummonInstance(5001, 11011)
	sa.Name, sa.HP, sa.MaxHP = "甲兽", 111, 999
	sb := NewSummonInstance(6001, 11011)
	sb.Name, sb.HP, sb.MaxHP = "乙兽", 222, 999
	f.a.St.Summons = []SummonInstance{sa}
	f.b.St.Summons = []SummonInstance{sb}
	f.fs.OpOwner[5001] = f.a.UID
	f.fs.OpOwner[6001] = f.b.UID

	if got := f.fs.summonByID(5001); got == nil || got.Name != "甲兽" || got.HP != 111 {
		t.Fatalf("5001 应反查到 A 的灵兽，实得 %+v", got)
	}
	if got := f.fs.summonByID(6001); got == nil || got.Name != "乙兽" || got.HP != 222 {
		t.Fatalf("6001 应反查到 B 的灵兽（旧实现只查队长会返回 nil），实得 %+v", got)
	}
	// S2-34：masterOf 按 owner 返回主人；英雄自身返回自己。
	e := &engine{ctx: f.fs.Ctx}
	if got := e.masterOf(6001); got != int32(f.b.UID) {
		t.Fatalf("masterOf(B 的灵兽)=%d，应为 B 的 uid %d", got, f.b.UID)
	}
	if got := e.masterOf(int32(f.a.UID)); got != int32(f.a.UID) {
		t.Fatalf("masterOf(英雄自身)=%d，应返回自身", got)
	}

	// 撞号：双方灵兽实例 id 相同，OpOwner 精确反查优先于遍历兜底。
	ca := NewSummonInstance(7777, 11011)
	ca.Name = "甲撞号"
	cb := NewSummonInstance(7777, 11011)
	cb.Name = "乙撞号"
	f.a.St.Summons = []SummonInstance{ca}
	f.b.St.Summons = []SummonInstance{cb}
	f.fs.OpOwner[7777] = f.b.UID
	if got := f.fs.summonByID(7777); got == nil || got.Name != "乙撞号" {
		t.Fatalf("撞号 + OpOwner=B 时应反查到 B 的实例，实得 %+v", got)
	}
	delete(f.fs.OpOwner, 7777)
	got := f.fs.summonByID(7777)
	if got == nil {
		t.Fatal("撞号且 OpOwner 未登记时应遍历玩家兜底返回非 nil")
	}
	// 兜底按 uid 升序（200001 甲）保证确定性。
	if got.Name != "甲撞号" {
		t.Fatalf("撞号兜底应按 uid 升序取 A，实得 %q", got.Name)
	}

	// 中途替补（#62）挂在 fs.Summons 查表层，优先命中。
	rein := NewSummonInstance(8888, 11011)
	rein.Name = "替补兽"
	f.fs.Summons = map[int32]*SummonInstance{8888: &rein}
	if got := f.fs.summonByID(8888); got != &rein {
		t.Fatalf("替补灵兽应直接命中 fs.Summons，实得 %+v", got)
	}
}

// TestFabaoByIDMultiOwner 法宝 fighter_id 反查同样按 owner 分派（第零步）。
func TestFabaoByIDMultiOwner(t *testing.T) {
	f := newPartyFixture(t)

	faA := NewFabaoInstance(101)
	faA.FabaoID = 71
	faB := NewFabaoInstance(102)
	faB.FabaoID = 72
	f.a.St.FabaoList = []FabaoInstance{faA}
	f.b.St.FabaoList = []FabaoInstance{faB}
	f.fs.OpOwner[fabaoFighterID(f.a.UID, 71)] = f.a.UID
	f.fs.OpOwner[fabaoFighterID(f.b.UID, 72)] = f.b.UID

	if got := f.fs.fabaoByID(fabaoFighterID(f.a.UID, 71)); got == nil || got.TypeID != 101 {
		t.Fatalf("A 的法宝应反查到 typeid=101，实得 %+v", got)
	}
	if got := f.fs.fabaoByID(fabaoFighterID(f.b.UID, 72)); got == nil || got.TypeID != 102 {
		t.Fatalf("B 的法宝应反查到 typeid=102（旧实现只查队长会返回 nil），实得 %+v", got)
	}
	// 归属未登记：编码 owner 段兜底仍能查到。
	delete(f.fs.OpOwner, fabaoFighterID(f.b.UID, 72))
	if got := f.fs.fabaoByID(fabaoFighterID(f.b.UID, 72)); got == nil || got.TypeID != 102 {
		t.Fatalf("B 的法宝在 OpOwner 未登记时应按编码 owner 兜底命中，实得 %+v", got)
	}
}

// TestFabaoAutoPerPlayer 自动释放型法宝按玩家逐个施放：A、B 各带一只自动法宝，
// fabaoAutoCast 必须两边都出 CD（旧实现只处理队长，B 的法宝永不自动）。
func TestFabaoAutoPerPlayer(t *testing.T) {
	f := newPartyFixture(t)
	tables := mustFightTables(t)

	faA := NewFabaoInstance(101) // 神通降魔：1810101，自动
	faA.FabaoID = 71
	faB := NewFabaoInstance(102) // 雾露乾坤网：1810201，自动
	faB.FabaoID = 72
	f.a.St.FabaoList = []FabaoInstance{faA}
	f.a.St.FightFabaoID = 71
	f.b.St.FabaoList = []FabaoInstance{faB}
	f.b.St.FightFabaoID = 72
	fidA, fidB := fabaoFighterID(f.a.UID, 71), fabaoFighterID(f.b.UID, 72)
	f.fs.OpOwner[fidA] = f.a.UID
	f.fs.OpOwner[fidB] = f.b.UID
	f.fs.Ctx.RegisterAt(fidA, UnitFabao, 1, fightFabaoOrder)
	f.fs.Ctx.RegisterAt(fidB, UnitFabao, 1, fightFabaoOrder+1)

	f.srv.Fabao().fabaoAutoCast(f.sessA, tables)

	if left, ok := f.fs.Ctx.CDLeft(fidA, "1810101"); !ok || left <= 0 {
		t.Fatalf("A 的法宝应自动施放并登记 CD（left=%d ok=%v）", left, ok)
	}
	if left, ok := f.fs.Ctx.CDLeft(fidB, "1810201"); !ok || left <= 0 {
		t.Fatalf("B 的法宝应自动施放并登记 CD（旧实现只处理队长，left=%d ok=%v）", left, ok)
	}
	// 施法动作组是世界事件，全员广播（A/B 都该看到 13 施法帧）。
	for name, ch := range map[string]<-chan []byte{"A": f.chA, "B": f.chB} {
		frames := drainFrames(ch, 100*time.Millisecond)
		if countCmd(frames, "13") == 0 {
			t.Fatalf("%s 未收到法宝施法 13 帧：%s", name, joinedPayload(frames))
		}
	}
	// 各自 CD 独立：A 的技能不会给 B 记 CD，反之亦然。
	if _, ok := f.fs.Ctx.CDLeft(fidA, "1810201"); ok {
		t.Fatal("A 的法宝 fid 不应登记 B 的技能 CD（CD key 必须按 caster fid）")
	}
	if _, ok := f.fs.Ctx.CDLeft(fidB, "1810101"); ok {
		t.Fatal("B 的法宝 fid 不应登记 A 的技能 CD")
	}
}

// TestPartySkullMultiHolder 两个英雄同时持掠骨 131060：各自只收到自己的 75
// 数量，且各自的变化判定互不影响（旧实现只看 holders[0]）。
func TestPartySkullMultiHolder(t *testing.T) {
	f := newPartyFixture(t)
	f.fs.Ctx.SetPassives(f.a.HeroFID, []string{"131060"})
	f.fs.Ctx.SetPassives(f.b.HeroFID, []string{"131060"})
	f.fs.Ctx.AddResource(f.a.HeroFID, "skull", 3)
	f.fs.Ctx.AddResource(f.b.HeroFID, "skull", 5)
	f.fs.Ctx.MarkSkullDirty()

	f.srv.Fight().flushSkull(f.sessA, false)
	fa := drainFrames(f.chA, 100*time.Millisecond)
	fb := drainFrames(f.chB, 100*time.Millisecond)

	wantA := fmt.Sprintf("75,%d,3", f.a.HeroFID)
	wantB := fmt.Sprintf("75,%d,5", f.b.HeroFID)
	allA, allB := joinedPayload(fa), joinedPayload(fb)
	if !strings.Contains(allA, wantA) {
		t.Fatalf("A 应收到自己的 %q：\n%s", wantA, allA)
	}
	if strings.Contains(allA, fmt.Sprintf("75,%d,", f.b.HeroFID)) {
		t.Fatalf("A 收到了 B 的骷髅数（串台）：\n%s", allA)
	}
	if !strings.Contains(allB, wantB) {
		t.Fatalf("B 应收到自己的 %q（旧实现只发 holders[0]）：\n%s", wantB, allB)
	}
	if strings.Contains(allB, fmt.Sprintf("75,%d,", f.a.HeroFID)) {
		t.Fatalf("B 收到了 A 的骷髅数（串台）：\n%s", allB)
	}

	// 无变化且无脏标记：不重复发。
	f.srv.Fight().flushSkull(f.sessA, false)
	if all := joinedPayload(drainFrames(f.chA, 80*time.Millisecond)); strings.Contains(all, "75,") {
		t.Fatalf("数值未变时不该重发 75：\n%s", all)
	}

	// force=true（回合末补发）两人各一条当前值。
	f.srv.Fight().flushSkull(f.sessA, true)
	fa = drainFrames(f.chA, 80*time.Millisecond)
	fb = drainFrames(f.chB, 80*time.Millisecond)
	if !strings.Contains(joinedPayload(fa), wantA) || !strings.Contains(joinedPayload(fb), wantB) {
		t.Fatalf("force 重发应各发自己的当前值：A=%s B=%s", joinedPayload(fa), joinedPayload(fb))
	}
}
