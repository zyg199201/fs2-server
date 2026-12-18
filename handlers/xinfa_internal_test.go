package handlers

import (
	"os"
	"path/filepath"
	"testing"

	"fs2server"
	"fs2server/internal/protocol"
)

// 心法系统测试：9 条 C2S 走「PackCall 造 wire → ParseFPacket → UnpackCall →
// dispatch → 手动 Apply」完整链路，S2C 帧再解回来逐字段核对 pid 与 struct233 布局。

func loadXinfaCfg(t *testing.T) *proto.RpcConfig {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "internal", "assets", "embed", "rpc.cfg"))
	if err != nil {
		t.Fatalf("读 embed/rpc.cfg: %v", err)
	}
	cfg, err := proto.LoadRpcCfg(b)
	if err != nil {
		t.Fatalf("LoadRpcCfg: %v", err)
	}
	return cfg
}

type xinfaFixture struct {
	cfg      *proto.RpcConfig
	st       *fs2server.PlayerState
	actor    *fs2server.PlayerActor
	dispatch map[int]Handler
}

func newXinfaFixture(t *testing.T) *xinfaFixture {
	t.Helper()
	cfg := loadXinfaCfg(t)
	st := &fs2server.PlayerState{
		UID:      93001,
		Name:     "xinfa-test",
		Level:    100, // 境界 5 → 心法等级上限 45
		BagState: fs2server.BagState{Items: map[string]uint32{}},
	}
	st.Xinfa.Levels = map[uint32]uint32{}
	a := &fs2server.PlayerActor{
		UID:   st.UID,
		State: st,
		In:    make(chan fs2server.Msg, 16),
		Out:   make(chan []byte, 64),
	}
	d := map[int]Handler{}
	RegisterXinfaHandlers(d, cfg)
	return &xinfaFixture{cfg: cfg, st: st, actor: a, dispatch: d}
}

func (f *xinfaFixture) call(t *testing.T, fid int, values []interface{}) []interface{} {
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
	if p.Pos() != p.Len() {
		t.Fatalf("UnpackCall(%d) 未读完 wire: pos=%d len=%d", fid, p.Pos(), p.Len())
	}

	h.Handle(f.actor, args)
	select {
	case m := <-f.actor.In:
		m.Apply(f.st, f.actor)
	default:
		t.Fatalf("handler(%d) 未向 actor.In 投递状态消息", fid)
	}
	// Apply 末尾的 SaveMsg 清掉，避免污染后续断言。
	select {
	case <-f.actor.In:
	default:
	}
	return args
}

func (f *xinfaFixture) fidOf(t *testing.T, name string) int {
	t.Helper()
	fi := f.cfg.ByName(name)
	if fi == nil {
		t.Fatalf("rpc.cfg 缺 %s", name)
	}
	return fi.ID
}

func (f *xinfaFixture) nextFrame(t *testing.T, wantFID int) *proto.FPacket {
	t.Helper()
	select {
	case b := <-f.actor.Out:
		p, err := proto.ParseFPacket(b)
		if err != nil {
			t.Fatalf("解析 S2C 帧: %v", err)
		}
		if int(p.PID()) != wantFID {
			t.Fatalf("S2C 帧 fid=%d，期望 %d", p.PID(), wantFID)
		}
		return p
	default:
		t.Fatalf("未收到 S2C 帧（期望 fid=%d）", wantFID)
		return nil
	}
}

func (f *xinfaFixture) frameArgs(t *testing.T, fid int, p *proto.FPacket) []interface{} {
	t.Helper()
	args, err := proto.UnpackCall(f.cfg, fid, p)
	if err != nil {
		t.Fatalf("UnpackCall S2C %d: %v", fid, err)
	}
	if p.Pos() != p.Len() {
		t.Fatalf("S2C %d 解包未读完: pos=%d len=%d", fid, p.Pos(), p.Len())
	}
	return args
}

func xinfaInt(t *testing.T, args []interface{}, i int) int32 {
	t.Helper()
	if i >= len(args) {
		t.Fatalf("args 只有 %d 个，取第 %d 个越界", len(args), i)
	}
	v, ok := args[i].(int32)
	if !ok {
		t.Fatalf("args[%d] 类型 %T，期望 int32", i, args[i])
	}
	return v
}

// ---- 静态配置 ----

func TestXinfaConfigTable(t *testing.T) {
	if len(fs2server.XinfaDefs) != 20 {
		t.Fatalf("心法条数 = %d，期望 20", len(fs2server.XinfaDefs))
	}
	ids := map[uint32]bool{}
	skills := map[uint32]bool{}
	for _, d := range fs2server.XinfaDefs {
		if ids[d.ID] {
			t.Fatalf("心法 id 重复: %d", d.ID)
		}
		if skills[d.SkillID] {
			t.Fatalf("技能 id 重复: %d", d.SkillID)
		}
		ids[d.ID] = true
		skills[d.SkillID] = true
		if d.Type < 1 || d.Type > 3 {
			t.Fatalf("心法 %d 分类 %d 越界（1..3）", d.ID, d.Type)
		}
		if d.Name == "" || d.Tips1 == "" {
			t.Fatalf("心法 %d 名称/加成属性为空", d.ID)
		}
		if d.Coef1 <= 0 {
			t.Fatalf("心法 %d 效果系数必须为正", d.ID)
		}
	}
	// id 段与 info_xinfa.lua.dec 一致：10001..10020。
	for want := uint32(10001); want <= 10020; want++ {
		if !ids[want] {
			t.Fatalf("缺心法 id %d", want)
		}
	}
}

func TestXinfaNeedExpCurve(t *testing.T) {
	cases := []struct {
		level int32
		want  uint32
	}{
		{-1, 0}, {0, 100}, {1, 200}, {10, 1100}, {44, 4500}, {45, 0}, {99, 0},
	}
	for _, c := range cases {
		if got := fs2server.XinfaNeedExp(c.level); got != c.want {
			t.Fatalf("XinfaNeedExp(%d) = %d，期望 %d", c.level, got, c.want)
		}
	}
}

func TestXinfaMaxLevelForJingjie(t *testing.T) {
	cases := []struct {
		jingjie int32
		want    int32
	}{{0, 10}, {1, 10}, {3, 30}, {4, 40}, {5, 45}, {9, 45}}
	for _, c := range cases {
		if got := fs2server.XinfaMaxLevelForJingjie(c.jingjie); got != c.want {
			t.Fatalf("XinfaMaxLevelForJingjie(%d) = %d，期望 %d", c.jingjie, got, c.want)
		}
	}
}

func TestXinfaEffectValues(t *testing.T) {
	ziwei, _ := fs2server.XinfaDefByID(10011) // 紫薇：气血 + 法力
	if got := fs2server.XinfaEffectValues(ziwei, 3); got[0] != 3 || got[1] != 3 {
		t.Fatalf("紫薇 3 级效果 = %v，期望 [3 3]", got)
	}
	qiankun, _ := fs2server.XinfaDefByID(10001)
	if got := fs2server.XinfaEffectValues(qiankun, 0); got[0] != 0 || got[1] != 0 {
		t.Fatalf("乾坤 0 级效果 = %v，期望 [0 0]", got)
	}
	if got := fs2server.XinfaEffectValues(qiankun, 5); got[0] != 5 || got[1] != 0 {
		t.Fatalf("乾坤 5 级效果 = %v，期望 [5 0]", got)
	}
}

func TestXinfaAttrBonus(t *testing.T) {
	bonus := fs2server.XinfaAttrBonus(map[uint32]uint32{
		10001: 3, // 乾坤 → iAttack 3
		10006: 2, // 刚毅 → iDefence 2
		10011: 4, // 紫薇 → iHpMax/iMpMax 4（上限，不是当前值）
		10012: 1, // 凌波 → iSpeed 1
		10002: 9, // 烈火 → iQianghuo 9
		10013: 7, // 器定 → iWuliBaojiji 7（进阶类，属性名取客户端面板映射表）
	})
	want := map[string]int64{
		"iAttack": 3, "iDefence": 2, "iHpMax": 4, "iMpMax": 4,
		"iSpeed": 1, "iQianghuo": 9, "iWuliBaojiji": 7,
	}
	if len(bonus) != len(want) {
		t.Fatalf("属性条数 = %d，期望 %d（%v）", len(bonus), len(want), bonus)
	}
	for k, v := range want {
		if bonus[k] != v {
			t.Fatalf("%s = %d，期望 %d", k, bonus[k], v)
		}
	}
}

// TestXinfaItemUseRules 校验心法秘录已进入物品规则表，且参数正确。
func TestXinfaItemUseRules(t *testing.T) {
	for _, c := range []struct {
		cType string
		exp   int
	}{
		{fs2server.XinfaItemBook, 100},
		{fs2server.XinfaItemBookHigh, 200},
	} {
		rule, ok := fs2server.RuleForItem(c.cType)
		if !ok {
			t.Fatalf("物品规则表缺 %s", c.cType)
		}
		if rule.Effect != "xinfa_book" {
			t.Fatalf("%s effect = %q，期望 xinfa_book", c.cType, rule.Effect)
		}
		if rule.Exp != c.exp {
			t.Fatalf("%s exp = %d，期望 %d", c.cType, rule.Exp, c.exp)
		}
		if rule.Confirm {
			t.Fatalf("%s 不应需要二次确认", c.cType)
		}
	}
}

// TestXinfaBookEffect 走真实 383 效果入口：发物品 → 使用 → 熟练度/次数/扣除。
func TestXinfaBookEffect(t *testing.T) {
	f := newXinfaFixture(t)
	f.st.BagSize = 36

	if err := GrantItem(f.actor, f.cfg, fs2server.XinfaItemBook, 3); err != nil {
		t.Fatalf("发放心法秘录: %v", err)
	}
	if got := f.st.Items[fs2server.XinfaItemBook]; got != 3 {
		t.Fatalf("发放后数量 = %d，期望 3", got)
	}

	rule, ok := fs2server.RuleForItem(fs2server.XinfaItemBook)
	if !ok {
		t.Fatal("心法秘录无规则")
	}

	// 第一次使用：+100 熟练、次数 1、物品 -1。
	xinfaBookEffect(f.actor, f.cfg, rule, fs2server.XinfaItemBook, 0)
	if got := f.st.Xinfa.Exp; got != 100 {
		t.Fatalf("熟练度 = %d，期望 100", got)
	}
	if got := f.st.Xinfa.BookUsed; got != 1 {
		t.Fatalf("已用次数 = %d，期望 1", got)
	}
	if got := f.st.Items[fs2server.XinfaItemBook]; got != 2 {
		t.Fatalf("使用后数量 = %d，期望 2", got)
	}

	// 刷到上限：再用 4 次（物品不足时不扣但也不加）。
	for i := 0; i < 4; i++ {
		if f.st.Items[fs2server.XinfaItemBook] == 0 {
			if err := GrantItem(f.actor, f.cfg, fs2server.XinfaItemBook, 1); err != nil {
				t.Fatalf("补发: %v", err)
			}
		}
		xinfaBookEffect(f.actor, f.cfg, rule, fs2server.XinfaItemBook, 0)
	}
	if got := f.st.Xinfa.BookUsed; got != fs2server.XinfaBookDailyLimit {
		t.Fatalf("已用次数 = %d，期望上限 %d", got, fs2server.XinfaBookDailyLimit)
	}

	// 超限：不再加熟练度。
	before := f.st.Xinfa.Exp
	if err := GrantItem(f.actor, f.cfg, fs2server.XinfaItemBook, 1); err != nil {
		t.Fatalf("补发: %v", err)
	}
	xinfaBookEffect(f.actor, f.cfg, rule, fs2server.XinfaItemBook, 0)
	if got := f.st.Xinfa.Exp; got != before {
		t.Fatalf("超限仍加熟练度: %d → %d", before, got)
	}
}

func TestXinfaNormalize(t *testing.T) {
	st := &fs2server.PlayerState{Level: 100}
	st.Xinfa.Levels = map[uint32]uint32{
		10001: 3,   // 合法
		99999: 10,  // 未知 id → 删
		10002: 0,   // 0 级 → 删
		10003: 999, // 超上限 → 截到 45
	}
	st.Xinfa.Exp = 1 << 31 // 脏档 → 归零
	st.Xinfa.ShengWang = 1 << 20
	st.Xinfa.BookDay = 19700101
	st.Xinfa.BookUsed = 3

	st.Normalize()

	if _, ok := st.Xinfa.Levels[99999]; ok {
		t.Fatal("未知心法 id 未清理")
	}
	if _, ok := st.Xinfa.Levels[10002]; ok {
		t.Fatal("0 级心法未清理")
	}
	if got := st.Xinfa.Levels[10003]; got != uint32(fs2server.XinfaMaxLevel) {
		t.Fatalf("超上限等级 = %d，期望 %d", got, fs2server.XinfaMaxLevel)
	}
	if st.Xinfa.Exp != 0 {
		t.Fatalf("脏熟练度未归零: %d", st.Xinfa.Exp)
	}
	if st.Xinfa.ShengWang != fs2server.XinfaMaxShengWang {
		t.Fatalf("声望未截到上限: %d", st.Xinfa.ShengWang)
	}
	if st.Xinfa.BookUsed != 0 {
		t.Fatalf("跨天未重置秘录次数: %d", st.Xinfa.BookUsed)
	}
}

// ---- 协议链路 ----

func TestXinfaShowPanelWire(t *testing.T) {
	f := newXinfaFixture(t)
	f.st.Xinfa.Exp = 1234
	f.st.Xinfa.ShengWang = 567
	f.st.Xinfa.Levels[10001] = 7

	f.call(t, f.fidOf(t, "rpc_server_xinfa_show_panel"), nil)

	s2c := f.fidOf(t, "rpc_client_xinfa_show_panel")
	args := f.frameArgs(t, s2c, f.nextFrame(t, s2c))
	if len(args) != 8 {
		t.Fatalf("show_panel 参数个数 = %d，期望 8", len(args))
	}
	if got := xinfaInt(t, args, 0); got != 1234 {
		t.Fatalf("熟练度 = %d，期望 1234", got)
	}
	if got := xinfaInt(t, args, 1); got != 567 {
		t.Fatalf("声望 = %d，期望 567", got)
	}
	if got := xinfaInt(t, args, 2); got != int32(fs2server.XinfaMaxShengWang) {
		t.Fatalf("声望上限 = %d", got)
	}
	if got := xinfaInt(t, args, 3); got != 45 {
		t.Fatalf("境界上限 = %d，期望 45", got)
	}
	if got := xinfaInt(t, args, 4); got != 0 {
		t.Fatalf("羽化标记 = %d，期望 0", got)
	}

	list, ok := args[5].([]interface{})
	if !ok {
		t.Fatalf("心法列表类型 %T，期望 []interface{}", args[5])
	}
	if len(list) != 20 {
		t.Fatalf("心法列表条数 = %d，期望 20", len(list))
	}
	first, ok := list[0].(map[string]interface{})
	if !ok {
		t.Fatalf("心法元素类型 %T，期望 map", list[0])
	}
	// struct233 字段名必须与 rpc.cfg 完全一致，否则 PackCall 会静默填零。
	for _, key := range []string{"Id", "iLevel", "iNeedXinfa", "iEffectValue", "iNextEffectValue"} {
		if _, ok := first[key]; !ok {
			t.Fatalf("struct233 缺字段 %q（实际 %v）", key, first)
		}
	}
	if got := first["Id"].(int32); got != 10001 {
		t.Fatalf("首条心法 Id = %d", got)
	}
	if got := first["iLevel"].(int32); got != 7 {
		t.Fatalf("乾坤等级 = %d，期望 7", got)
	}
	effect, ok := first["iEffectValue"].([]interface{})
	if !ok || len(effect) != 2 {
		t.Fatalf("iEffectValue = %v，期望长度 2 的数组", first["iEffectValue"])
	}
	if got := effect[0].(int32); got != 7 {
		t.Fatalf("乾坤效果值 = %d，期望 7", got)
	}
	if got := xinfaInt(t, args, 7); got <= 0 {
		t.Fatalf("清心丹需求 = %d，期望 > 0", got)
	}
}

func TestXinfaLearnSkill(t *testing.T) {
	f := newXinfaFixture(t)
	f.st.Xinfa.Exp = 1000

	// 学 1 级：need(0)=100。
	f.call(t, f.fidOf(t, "rpc_server_xinfa_learn_skill"), []interface{}{int32(10001)})
	if got := f.st.Xinfa.Levels[10001]; got != 1 {
		t.Fatalf("乾坤等级 = %d，期望 1", got)
	}
	if got := f.st.Xinfa.Exp; got != 900 {
		t.Fatalf("熟练度 = %d，期望 900", got)
	}

	s2c := f.fidOf(t, "rpc_client_xinfa_learn_skill")
	args := f.frameArgs(t, s2c, f.nextFrame(t, s2c))
	if len(args) != 5 {
		t.Fatalf("learn_skill 参数个数 = %d，期望 5", len(args))
	}
	if xinfaInt(t, args, 0) != 10001 || xinfaInt(t, args, 1) != 1 {
		t.Fatalf("learn_skill 回包 = %v，期望 [10001 1 ...]", args[:2])
	}
	if got := xinfaInt(t, args, 3); got != 200 {
		t.Fatalf("下级需求 = %d，期望 200", got)
	}

	// 紧接着还会发一条 1453 刷新顶部熟练度。
	up := f.fidOf(t, "rpc_client_xinfa_update_xinfa")
	ua := f.frameArgs(t, up, f.nextFrame(t, up))
	if xinfaInt(t, ua, 0) != 900 {
		t.Fatalf("update_xinfa 熟练度 = %d，期望 900", xinfaInt(t, ua, 0))
	}
}

func TestXinfaLearnSkillInsufficient(t *testing.T) {
	f := newXinfaFixture(t)
	f.st.Xinfa.Exp = 0

	f.call(t, f.fidOf(t, "rpc_server_xinfa_learn_skill"), []interface{}{int32(10001)})
	if got := f.st.Xinfa.Levels[10001]; got != 0 {
		t.Fatalf("熟练度不足仍升级: %d", got)
	}
	// 只应有一条系统提示（387），不应有 1448。
	for len(f.actor.Out) > 0 {
		b := <-f.actor.Out
		p, _ := proto.ParseFPacket(b)
		if int(p.PID()) == f.fidOf(t, "rpc_client_xinfa_learn_skill") {
			t.Fatal("熟练度不足仍回了 learn_skill")
		}
	}
}

func TestXinfaLearnSkillLevelCap(t *testing.T) {
	f := newXinfaFixture(t)
	f.st.Xinfa.Exp = 1 << 20
	f.st.Level = 10 // 境界 1 → 上限 10
	f.st.Xinfa.Levels[10001] = 10

	f.call(t, f.fidOf(t, "rpc_server_xinfa_learn_skill"), []interface{}{int32(10001)})
	if got := f.st.Xinfa.Levels[10001]; got != 10 {
		t.Fatalf("超境界上限仍升级: %d", got)
	}
	if got := f.st.Xinfa.Exp; got != 1<<20 {
		t.Fatalf("满级仍扣熟练度: %d", got)
	}
}

func TestXinfaExchangeShengWang(t *testing.T) {
	f := newXinfaFixture(t)
	f.st.Xinfa.ShengWang = 100

	f.call(t, f.fidOf(t, "rpc_server_xinfa_exchange_shengwang"), []interface{}{int32(10)})
	if got := f.st.Xinfa.ShengWang; got != 90 {
		t.Fatalf("声望 = %d，期望 90", got)
	}
	if got := f.st.Xinfa.Exp; got != 100 {
		t.Fatalf("熟练度 = %d，期望 100（1 声望 = 10 熟练）", got)
	}

	// 超额兑换必须被拒。
	f.call(t, f.fidOf(t, "rpc_server_xinfa_exchange_shengwang"), []interface{}{int32(9999)})
	if got := f.st.Xinfa.ShengWang; got != 90 {
		t.Fatalf("超额兑换未拒绝，声望 = %d", got)
	}
}

func TestXinfaSetAutoUse(t *testing.T) {
	f := newXinfaFixture(t)
	f.call(t, f.fidOf(t, "rpc_server_xinfa_set_auto_use"), []interface{}{int32(1)})
	if !f.st.Xinfa.AutoUse {
		t.Fatal("自动使用未开启")
	}
	s2c := f.fidOf(t, "rpc_client_xinfa_update_auto_use")
	args := f.frameArgs(t, s2c, f.nextFrame(t, s2c))
	if xinfaInt(t, args, 0) != 1 {
		t.Fatalf("回包 = %d，期望 1", xinfaInt(t, args, 0))
	}
}

func TestXinfaBookRemainAndShengWangPanel(t *testing.T) {
	f := newXinfaFixture(t)
	f.st.Xinfa.ShengWang = 321

	f.call(t, f.fidOf(t, "rpc_server_xinfa_book_remain_cnt"), nil)
	s2c := f.fidOf(t, "rpc_client_xinfa_book_remain_cnt")
	args := f.frameArgs(t, s2c, f.nextFrame(t, s2c))
	if got := xinfaInt(t, args, 0); got != fs2server.XinfaBookDailyLimit {
		t.Fatalf("剩余秘录次数 = %d，期望 %d", got, fs2server.XinfaBookDailyLimit)
	}

	f.call(t, f.fidOf(t, "rpc_server_xinfa_show_shengwang_panel"), nil)
	s2c = f.fidOf(t, "rpc_client_xinfa_show_shengwang_panel")
	args = f.frameArgs(t, s2c, f.nextFrame(t, s2c))
	if got := xinfaInt(t, args, 0); got != 321 {
		t.Fatalf("声望面板 = %d，期望 321", got)
	}
}

func TestXinfaTryWing(t *testing.T) {
	f := newXinfaFixture(t)
	// 未满级：拒绝。
	f.call(t, f.fidOf(t, "rpc_server_xinfa_try_wing"), nil)
	if f.st.Xinfa.Wing {
		t.Fatal("未满级仍羽化成功")
	}
	// 清掉上一步「未满级」的系统提示帧，避免污染后续断言。
	for len(f.actor.Out) > 0 {
		<-f.actor.Out
	}
	// 全部满级：成功，回 1446（0 参数）+ 1453。
	for _, d := range fs2server.XinfaDefs {
		f.st.Xinfa.Levels[d.ID] = uint32(fs2server.XinfaMaxLevel)
	}
	f.call(t, f.fidOf(t, "rpc_server_xinfa_try_wing"), nil)
	if !f.st.Xinfa.Wing {
		t.Fatal("满级未羽化")
	}
	active := f.fidOf(t, "rpc_client_xinfa_active")
	args := f.frameArgs(t, active, f.nextFrame(t, active))
	if len(args) != 0 {
		t.Fatalf("xinfa_active 参数个数 = %d，期望 0", len(args))
	}
}

func TestXinfaUseCunfang(t *testing.T) {
	f := newXinfaFixture(t)
	f.call(t, f.fidOf(t, "rpc_server_xinfa_use_cunfang"), nil)
	if !f.st.Xinfa.Cunfang {
		t.Fatal("存方未生效")
	}
	s2c := f.fidOf(t, "rpc_client_xinfa_update_xinfa")
	if args := f.frameArgs(t, s2c, f.nextFrame(t, s2c)); len(args) != 4 {
		t.Fatalf("update_xinfa 参数个数 = %d，期望 4", len(args))
	}
}

func TestXinfaResetWithoutItem(t *testing.T) {
	f := newXinfaFixture(t)
	f.st.Xinfa.Levels[10001] = 5
	f.st.Xinfa.Exp = 0

	f.call(t, f.fidOf(t, "rpc_server_xinfa_reset_skill"), nil)
	// 背包没有清心丹：状态不变，只发系统提示。
	if got := f.st.Xinfa.Levels[10001]; got != 5 {
		t.Fatalf("无清心丹仍重置: 等级 = %d", got)
	}
}

func TestXinfaRegisterCoversAllPids(t *testing.T) {
	f := newXinfaFixture(t)
	names := []string{
		"rpc_server_xinfa_book_remain_cnt",
		"rpc_server_xinfa_exchange_shengwang",
		"rpc_server_xinfa_learn_skill",
		"rpc_server_xinfa_reset_skill",
		"rpc_server_xinfa_set_auto_use",
		"rpc_server_xinfa_show_panel",
		"rpc_server_xinfa_show_shengwang_panel",
		"rpc_server_xinfa_try_wing",
		"rpc_server_xinfa_use_cunfang",
	}
	for _, n := range names {
		fi := f.cfg.ByName(n)
		if fi == nil {
			t.Fatalf("rpc.cfg 缺 %s", n)
		}
		if _, ok := f.dispatch[fi.ID]; !ok {
			t.Fatalf("%s（fid %d）未注册", n, fi.ID)
		}
	}
}
