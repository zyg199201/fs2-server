package fs2server

import (
	"encoding/binary"
	"testing"
)

// testReadI32 读取小端 int32（避开 login.go 的同名 helper）。
func testReadI32(t *testing.T, b []byte, off *int) int32 {
	t.Helper()
	if *off+4 > len(b) {
		t.Fatalf("读越界 off=%d len=%d", *off, len(b))
	}
	v := int32(binary.LittleEndian.Uint32(b[*off : *off+4]))
	*off += 4
	return v
}

// testReadStr 读取 strLE（u32 长度 + bytes）。
func testReadStr(t *testing.T, b []byte, off *int) string {
	t.Helper()
	n := int(testReadI32(t, b, off))
	if *off+n > len(b) {
		t.Fatalf("字符串越界 off=%d n=%d len=%d", *off, n, len(b))
	}
	s := string(b[*off : *off+n])
	*off += n
	return s
}

// TestBuildShowChallengePanelRewardStruct 断言 1115 的奖励参数是
// reward_t{type:string, grade:int} 数组，而不是裸物品 id。
func TestBuildShowChallengePanelRewardStruct(t *testing.T) {
	packet := BuildShowChallengePanel(1, 5, 100, 1000, []XuanGuanRewardProto{
		{Type: "ZH00137", Grade: 5},
		{Type: "LS01021", Grade: 0},
	})
	off := 0
	if id := testReadI32(t, packet, &off); id != 1115 {
		t.Fatalf("协议 ID=%d want 1115", id)
	}
	if v := testReadI32(t, packet, &off); v != 1 {
		t.Fatalf("level=%d", v)
	}
	testReadI32(t, packet, &off) // best
	testReadI32(t, packet, &off) // total
	testReadI32(t, packet, &off) // exp

	count := testReadI32(t, packet, &off)
	if count != 2 {
		t.Fatalf("奖励数量=%d want 2", count)
	}
	if typ := testReadStr(t, packet, &off); typ != "ZH00137" {
		t.Fatalf("第一项 type=%q", typ)
	}
	if g := testReadI32(t, packet, &off); g != 5 {
		t.Fatalf("第一项 grade=%d", g)
	}
	if typ := testReadStr(t, packet, &off); typ != "LS01021" {
		t.Fatalf("第二项 type=%q", typ)
	}
	testReadI32(t, packet, &off) // grade
	if off != len(packet) {
		t.Fatalf("包尾有多余字节 off=%d len=%d", off, len(packet))
	}
}

// TestBuildSkipChallengeLevels 断言 1116 为 min/max/单价 三个 int。
func TestBuildSkipChallengeLevels(t *testing.T) {
	p := BuildSkipChallengeLevels(6, 10, 2)
	off := 0
	if id := testReadI32(t, p, &off); id != 1116 {
		t.Fatalf("协议 ID=%d want 1116", id)
	}
	if v := testReadI32(t, p, &off); v != 6 {
		t.Fatalf("min=%d", v)
	}
	if v := testReadI32(t, p, &off); v != 10 {
		t.Fatalf("max=%d", v)
	}
	if v := testReadI32(t, p, &off); v != 2 {
		t.Fatalf("单价=%d", v)
	}
}

// TestBuildRankUserChallengePage 断言 1114 的 rankinfo_t 字段顺序与客户端一致。
func TestBuildRankUserChallengePage(t *testing.T) {
	p := BuildRankUserChallengePage(5, 2, 1, 1, []XuanGuanRankInfo{
		{UID: 7, Rank: 1, Name: "张三", Level: 88, ModRank: 0, School: 3},
	})
	off := 0
	if id := testReadI32(t, p, &off); id != 1114 {
		t.Fatalf("协议 ID=%d want 1114", id)
	}
	if v := testReadI32(t, p, &off); v != 5 { // version
		t.Fatalf("version=%d", v)
	}
	if v := testReadI32(t, p, &off); v != 2 { // jingjie
		t.Fatalf("jingjie=%d", v)
	}
	if v := testReadI32(t, p, &off); v != 1 { // page
		t.Fatalf("page=%d", v)
	}
	if v := testReadI32(t, p, &off); v != 1 { // total_page
		t.Fatalf("total_page=%d", v)
	}
	if v := testReadI32(t, p, &off); v != 1 { // 条目数
		t.Fatalf("count=%d", v)
	}
	if v := testReadI32(t, p, &off); v != 7 { // uid
		t.Fatalf("uid=%d", v)
	}
	if v := testReadI32(t, p, &off); v != 1 { // rank
		t.Fatalf("rank=%d", v)
	}
	if v := testReadStr(t, p, &off); v != "张三" { // name
		t.Fatalf("name=%q", v)
	}
	if v := testReadI32(t, p, &off); v != 88 { // level
		t.Fatalf("level=%d", v)
	}
	if v := testReadI32(t, p, &off); v != 0 { // mod_rank
		t.Fatalf("mod_rank=%d", v)
	}
	if v := testReadI32(t, p, &off); v != 3 { // school
		t.Fatalf("school=%d", v)
	}
	if off != len(p) {
		t.Fatalf("包尾多余字节 off=%d len=%d", off, len(p))
	}
}

// TestStartXuanGuanFightCarriesMode 验证「开始挑战 → BattleState.Mode →
// 战斗结束分发」整条链路没有断点（旧实现这里完全没接线）。
func TestStartXuanGuanFightCarriesMode(t *testing.T) {
	srv := NewServer(nil)
	sess := newTestSession(srv, 1)
	sess.actor = &PlayerActor{UID: 1, State: &PlayerState{UID: 1, Name: "测试"}}
	srv.registerSession(1, sess)

	srv.XuanGuan().startXuanGuanFight(sess)
	if sess.battle == nil {
		t.Fatal("开战后 sess.battle 为空")
	}
	if sess.battle.Mode != FightModeXuanGuan {
		t.Fatalf("战斗来源=%d want %d", sess.battle.Mode, FightModeXuanGuan)
	}

	// 模拟本场战斗胜利，走真实 onFightEnd 分发（与 FinishFight 同一入口）。
	srv.Fight().onFightEnd(sess.battle, 1, FightResult{Win: true})
	if sess.actor.State.XuanGuanLevel != 1 {
		t.Fatalf("胜利后层数=%d want 1", sess.actor.State.XuanGuanLevel)
	}
}

// TestXuanGuanFightEndWiring 确认 NewServer 默认接线，且结算只对玄关来源生效。
func TestXuanGuanFightEndWiring(t *testing.T) {
	srv := NewServer(nil)
	if srv.XuanGuanFightEnd == nil {
		t.Fatal("NewServer 未接线 XuanGuanFightEnd")
	}

	var xgCalls, shajieCalls int
	srv.XuanGuanFightEnd = func(uid uint32, r FightResult) { xgCalls++ }
	srv.ShajieFightEnd = func(uid uint32, r FightResult) { shajieCalls++ }

	// 普通战斗：只走杀劫钩子（其内部按上下文过滤），不能推进玄关。
	srv.Fight().onFightEnd(&BattleState{Mode: FightModeNone}, 1, FightResult{Win: true})
	if xgCalls != 0 {
		t.Fatalf("普通战斗误触发玄关结算 %d 次", xgCalls)
	}
	if shajieCalls != 1 {
		t.Fatalf("杀劫钩子调用=%d want 1", shajieCalls)
	}

	// 玄关战斗：两个钩子都按人调用。
	srv.Fight().onFightEnd(&BattleState{Mode: FightModeXuanGuan}, 1, FightResult{Win: true})
	if xgCalls != 1 {
		t.Fatalf("玄关结算调用=%d want 1", xgCalls)
	}
}

// TestXuanGuanFightEndAdvancesLevel 验证胜利后层数/最好成绩推进并落盘口径可达。
func TestXuanGuanFightEndAdvancesLevel(t *testing.T) {
	srv := NewServer(nil)
	sess := newTestSession(srv, 1)
	st := &PlayerState{UID: 1, Name: "测试玩家"}
	sess.actor = &PlayerActor{UID: 1, State: st}
	srv.registerSession(1, sess)

	srv.XuanGuanFightEnd(1, FightResult{Win: true})
	if st.XuanGuanLevel != 1 || st.XuanGuanBestLevel != 1 {
		t.Fatalf("胜利后 level=%d best=%d want 1/1", st.XuanGuanLevel, st.XuanGuanBestLevel)
	}
	if st.Exp <= 0 || st.Cash == 0 {
		t.Fatalf("未发放奖励 exp=%d cash=%d", st.Exp, st.Cash)
	}

	// 失败不推进（次数已在开战时扣）。
	srv.XuanGuanFightEnd(1, FightResult{Win: false})
	if st.XuanGuanLevel != 1 {
		t.Fatalf("失败后层数被推进为 %d", st.XuanGuanLevel)
	}
}

// TestCollectXuanGuanRankingPage 验证榜单过滤/排序/分页。
func TestCollectXuanGuanRankingPage(t *testing.T) {
	// collectXuanGuanRanking 现在收「玩家档案快照」切片（审查 P1-1：
	// 榜单页不再直接 range 裸 map）。这里按 uid 顺序构造同样的数据。
	players := []*PlayerState{
		{UID: 1, Name: "A", School: 1, XuanGuanState: XuanGuanState{XuanGuanBestLevel: 20}, JIngjie: 1},
		{UID: 2, Name: "B", School: 2, XuanGuanState: XuanGuanState{XuanGuanBestLevel: 30}, JIngjie: 2},
		{UID: 3, Name: "C", School: 1, XuanGuanState: XuanGuanState{XuanGuanBestLevel: 10}, JIngjie: 1},
		{UID: 4, Name: "D", XuanGuanState: XuanGuanState{XuanGuanBestLevel: 0}, JIngjie: 1}, // 未挑战，不入榜
	}

	all := collectXuanGuanRanking(players, 0)
	if len(all) != 3 || all[0].UID != 2 || all[1].UID != 1 || all[2].UID != 3 {
		t.Fatalf("全榜排序错误: %+v", all)
	}
	if all[0].Level != 30 || all[0].Rank != 1 {
		t.Fatalf("榜单展示层/排名错误: %+v", all[0])
	}

	j1 := collectXuanGuanRanking(players, 1)
	if len(j1) != 2 || j1[0].UID != 1 || j1[1].UID != 3 {
		t.Fatalf("境界过滤错误: %+v", j1)
	}

	page, total := xuanGuanRankPage(all, 2)
	if total != 1 || len(page) != 3 {
		t.Fatalf("单页分页错误 total=%d len=%d", total, len(page))
	}
}
