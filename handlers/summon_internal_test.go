package handlers

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"fs2server"
	"fs2server/proto"
)

// 每条 C2S 走完整链路：PackCall 造 wire → ParseFPacket → UnpackCall → dispatch →
// 手动 Apply actor.In 里的状态消息（避免起 goroutine）→ 断言 PlayerState 与 Out 帧。
// S2C 帧再用 proto.UnpackCall 解回，逐字段核对 fid / struct 布局 / 参数个数。

func loadSummonCfg(t *testing.T) *proto.RpcConfig {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "embed", "rpc.cfg"))
	if err != nil {
		t.Fatalf("读 embed/rpc.cfg: %v", err)
	}
	cfg, err := proto.LoadRpcCfg(b)
	if err != nil {
		t.Fatalf("LoadRpcCfg: %v", err)
	}
	return cfg
}

type summonFixture struct {
	cfg      *proto.RpcConfig
	st       *fs2server.PlayerState
	actor    *fs2server.PlayerActor
	dispatch map[int]Handler
}

func newSummonFixture(t *testing.T) *summonFixture {
	t.Helper()
	cfg := loadSummonCfg(t)
	st := &fs2server.PlayerState{
		UID:           91001,
		Name:          "summon-test",
		Cash:          100000,
		Yuanbao:       10000,
		Items:         map[string]uint32{},
		PetIcon:       1,
		FightSummonID: 1,
	}
	s1 := fs2server.NewSummonInstance(1, 11011)
	s1.Pos, s1.Name, s1.Grade, s1.Att, s1.Spe, s1.Def = 0, "小灰", 1, 10, 5, 8
	s1.Qinmi = 5
	s1.Skills = []string{"skill_raw_1"}
	s1.SkillLib = []string{"skill_a", "skill_b"} // 原始 id，不能带等级后缀
	s1.TalentSkills = []string{"talent_a"}
	s2 := fs2server.NewSummonInstance(2, 11012)
	s2.Pos, s2.Name, s2.Grade = 1, "小黄", 2
	st.Summons = []fs2server.SummonInstance{s1, s2}

	a := &fs2server.PlayerActor{
		UID:   st.UID,
		State: st,
		In:    make(chan fs2server.Msg, 8),
		Out:   make(chan []byte, 64),
	}
	d := map[int]Handler{}
	RegisterSummonHandlers(d, cfg)
	return &summonFixture{cfg: cfg, st: st, actor: a, dispatch: d}
}

// call 从真实 wire 出发解包并投递给 handler，再在测试 goroutine 里执行 Apply。
func (f *summonFixture) call(t *testing.T, fid int, values []interface{}) []interface{} {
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
	// Apply 末尾必须投一条 SaveMsg（SaveAfter 落盘）：这里断言后清掉，
	// 避免下一条 C2S 冒烟时被误当成状态消息。
	select {
	case m := <-f.actor.In:
		save, ok := m.(fs2server.SaveMsg)
		if !ok {
			t.Fatalf("handler(%d) 投递的第二条消息不是 SaveMsg：%T", fid, m)
		}
		if save.UID != f.actor.UID {
			t.Fatalf("SaveMsg.UID=%d，期望 %d", save.UID, f.actor.UID)
		}
	default:
		t.Fatalf("handler(%d) 未投递 SaveMsg（SaveAfter 未生效）", fid)
	}
	return args
}

func (f *summonFixture) fidOf(name string) int {
	fi := f.cfg.ByName(name)
	if fi == nil {
		return 0
	}
	return fi.ID
}

func (f *summonFixture) nextFrame(t *testing.T, wantFID int) *proto.FPacket {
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

func (f *summonFixture) noMoreFrames(t *testing.T) {
	t.Helper()
	if len(f.actor.Out) != 0 {
		t.Fatalf("多发了 %d 帧 S2C", len(f.actor.Out))
	}
}

func (f *summonFixture) frameArgs(t *testing.T, fid int, p *proto.FPacket) []interface{} {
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

func summonWantI32(t *testing.T, got interface{}, want int32, where string) {
	t.Helper()
	if got != want {
		t.Fatalf("%s=%v，期望 %d", where, got, want)
	}
}

func summonWantString(t *testing.T, got interface{}, want string, where string) {
	t.Helper()
	if got != want {
		t.Fatalf("%s=%v，期望 %q", where, got, want)
	}
}

func asMap(t *testing.T, v interface{}, where string) map[string]interface{} {
	t.Helper()
	m, ok := v.(map[string]interface{})
	if !ok {
		t.Fatalf("%s 不是 map：%T", where, v)
	}
	return m
}

func asStrings(t *testing.T, v interface{}, where string) []interface{} {
	t.Helper()
	s, ok := v.([]interface{})
	if !ok {
		t.Fatalf("%s 不是 []interface{}：%T", where, v)
	}
	return s
}

// ---- 重点 6 条端到端 ----

// TestSummonSetFight 覆盖 432：改 FightSummonID，0=取消出战，各回一帧 395。
func TestSummonSetFight(t *testing.T) {
	f := newSummonFixture(t)
	fid := f.fidOf("rpc_server_set_summon_fight")
	if fid != 432 {
		t.Fatalf("set_summon_fight fid=%d want=432", fid)
	}
	args := f.call(t, fid, []interface{}{int32(2)})
	if len(args) != 1 {
		t.Fatalf("UnpackCall 产出 %d 参，期望 1", len(args))
	}
	if f.st.FightSummonID != 2 {
		t.Fatalf("FightSummonID=%d，期望 2", f.st.FightSummonID)
	}
	reply := f.frameArgs(t, 395, f.nextFrame(t, 395))
	if len(reply) != 1 {
		t.Fatalf("395 参数数=%d，期望 1", len(reply))
	}
	summonWantI32(t, reply[0], 2, "395 summon_id")

	f.call(t, fid, []interface{}{int32(0)})
	if f.st.FightSummonID != 0 {
		t.Fatalf("取消出战失败：FightSummonID=%d", f.st.FightSummonID)
	}
	reply = f.frameArgs(t, 395, f.nextFrame(t, 395))
	summonWantI32(t, reply[0], 0, "395 取消出战")
	f.noMoreFrames(t)
}

// TestSummonPawnlist 覆盖 447：0 参 → 413 容量帧（不回 414 打开面板——
// 414 会 panel.open，寄存面板被 home_mgr.leave 等路径 get_panel 惰性创建时
// init 发 447，回 414 就把面板凭空打开，体感"战斗开始时弹出灵兽寄存菜单"）。
func TestSummonPawnlist(t *testing.T) {
	f := newSummonFixture(t)
	fid := f.fidOf("rpc_server_summon_pawnlist")
	if fid != 447 {
		t.Fatalf("summon_pawnlist fid=%d want=447", fid)
	}
	args := f.call(t, fid, []interface{}{})
	if len(args) != 0 {
		t.Fatalf("447 解出 %d 参，期望 0", len(args))
	}
	reply := f.frameArgs(t, 413, f.nextFrame(t, 413))
	if len(reply) != 1 {
		t.Fatalf("413 参数数=%d，期望 1（容量）", len(reply))
	}
	if got, ok := reply[0].(int32); !ok || got != 4 {
		t.Fatalf("413 容量=%v，期望 4", reply[0])
	}
	// noMoreFrames 隐含断言：414（打开面板）不再出现
	f.noMoreFrames(t)
}

// TestSummonSwap 覆盖 461：参数是实例 id，交换两实例 Pos，回两帧 406。
func TestSummonSwap(t *testing.T) {
	f := newSummonFixture(t)
	fid := f.fidOf("rpc_server_summon_swap")
	if fid != 461 {
		t.Fatalf("summon_swap fid=%d want=461", fid)
	}
	f.call(t, fid, []interface{}{int32(1), int32(2)})
	if got := f.st.Summons[0].Pos; got != 1 {
		t.Fatalf("Summons[0].Pos=%d，期望 1", got)
	}
	if got := f.st.Summons[1].Pos; got != 0 {
		t.Fatalf("Summons[1].Pos=%d，期望 0", got)
	}
	for _, wantID := range []int32{1, 2} {
		reply := f.frameArgs(t, 406, f.nextFrame(t, 406))
		if len(reply) != 3 {
			t.Fatalf("406 参数数=%d，期望 3", len(reply))
		}
		s := asMap(t, reply[0], "406 summon_t")
		summonWantI32(t, s["summid"], wantID, "406 summid")
		summonWantI32(t, s["pos"], 2-wantID, "406 pos")
		skills := asMap(t, reply[1], "406 summon_skill_t")
		lib := asStrings(t, skills["SkillLib"], "406 SkillLib")
		if wantID == 1 && (len(lib) != 2 || lib[0] != "skill_a" || lib[1] != "skill_b") {
			t.Fatalf("406 SkillLib 必须发原始 id（不带等级后缀）：%v", lib)
		}
		if eff := asStrings(t, reply[2], "406 effect_list"); len(eff) != 0 {
			t.Fatalf("406 effect_list 应为空：%v", eff)
		}
	}
	f.noMoreFrames(t)
}

// TestSummonLianyao 覆盖 443：改 Grade/Att/Spe/Def，回 406 且字段一致。
func TestSummonLianyao(t *testing.T) {
	f := newSummonFixture(t)
	fid := f.fidOf("rpc_server_summon_lianyao")
	if fid != 443 {
		t.Fatalf("summon_lianyao fid=%d want=443", fid)
	}
	f.call(t, fid, []interface{}{int32(1)})
	s := f.st.Summons[0]
	if s.Grade != 2 || s.Att != 11 || s.Spe != 6 || s.Def != 9 {
		t.Fatalf("炼妖未改属性：%+v", s)
	}
	reply := f.frameArgs(t, 406, f.nextFrame(t, 406))
	if len(reply) != 3 {
		t.Fatalf("406 参数数=%d，期望 3", len(reply))
	}
	packed := asMap(t, reply[0], "406 summon_t")
	summonWantI32(t, packed["grade"], 2, "406 grade")
	summonWantI32(t, packed["att"], 11, "406 att")
	summonWantI32(t, packed["spe"], 6, "406 spe")
	summonWantI32(t, packed["def"], 9, "406 def")
	f.noMoreFrames(t)
}

// TestSummonStruct063AndInfo 覆盖 406：34 字段顺序 + struct66 原始技能 id。
func TestSummonStruct063AndInfo(t *testing.T) {
	f := newSummonFixture(t)
	fid := f.fidOf("rpc_server_click_summon")
	if fid != 429 {
		t.Fatalf("click_summon fid=%d want=429", fid)
	}
	// cfg 的 class_index 是 0-based，加载时 +1 成为 1-based 的 StructIndex。
	st := f.cfg.StructByIndex(64)
	if st == nil || st.Name != "summon_t" {
		t.Fatalf("struct63 不是 summon_t：%+v", st)
	}
	wantFields := []string{
		"summid", "typeid", "pos", "lockinfo", "name", "grade", "life", "grow",
		"exp", "hp", "maxhp", "mp", "maxmp", "att", "spe", "def",
		"qiangdi", "qiangshui", "qianghuo", "qiangfeng",
		"kangdi", "kangshui", "kanghuo", "kangfeng",
		"tattooId", "tattooTO", "jingjie", "fightpoint",
		"phy_baoji", "magic_baoji", "resid", "qinmi", "old_type_id", "rarity",
	}
	if len(st.Fields) != len(wantFields) {
		t.Fatalf("summon_t 字段数=%d，期望 %d", len(st.Fields), len(wantFields))
	}
	for i, want := range wantFields {
		if st.Fields[i].FieldName != want {
			t.Fatalf("summon_t 第 %d 字段=%q，期望 %q", i, st.Fields[i].FieldName, want)
		}
	}

	f.call(t, fid, []interface{}{int32(1)})
	reply := f.frameArgs(t, 406, f.nextFrame(t, 406))
	if len(reply) != 3 {
		t.Fatalf("406 参数数=%d，期望 3", len(reply))
	}
	s := asMap(t, reply[0], "406 summon_t")
	for _, key := range wantFields {
		if _, ok := s[key]; !ok {
			t.Fatalf("406 summon_t 缺字段 %s", key)
		}
	}
	summonWantString(t, s["name"], "小灰", "406 name")
	skills := asMap(t, reply[1], "406 summon_skill_t")
	if got := asStrings(t, skills["Skills"], "406 Skills"); len(got) != 1 || got[0] != "skill_raw_1" {
		t.Fatalf("406 Skills=%v", got)
	}
	if got := asStrings(t, skills["TalentSkills"], "406 TalentSkills"); len(got) != 1 || got[0] != "talent_a" {
		t.Fatalf("406 TalentSkills=%v", got)
	}
	if got := asStrings(t, skills["SkillLib"], "406 SkillLib"); len(got) != 2 || got[0] != "skill_a" || got[1] != "skill_b" {
		t.Fatalf("406 原始技能 id 被改写：%v", got)
	}
	f.noMoreFrames(t)
}

// TestSummonSkills 覆盖 423：summon_id + struct66，2 个上线值。
func TestSummonSkills(t *testing.T) {
	f := newSummonFixture(t)
	fid := f.fidOf("rpc_server_summon_skills")
	if fid != 457 {
		t.Fatalf("summon_skills fid=%d want=457", fid)
	}
	f.call(t, fid, []interface{}{int32(1)})
	reply := f.frameArgs(t, 423, f.nextFrame(t, 423))
	if len(reply) != 2 {
		t.Fatalf("423 参数数=%d，期望 2", len(reply))
	}
	summonWantI32(t, reply[0], 1, "423 summon_id")
	skills := asMap(t, reply[1], "423 summon_skill_t")
	if got := asStrings(t, skills["SkillLib"], "423 SkillLib"); len(got) != 2 || got[0] != "skill_a" {
		t.Fatalf("423 SkillLib=%v", got)
	}
	f.noMoreFrames(t)
}

// TestOtherSummonInfo 覆盖 394：9 个上线值，struct63/64/65/66 + 4 个尾参数。
func TestOtherSummonInfo(t *testing.T) {
	f := newSummonFixture(t)
	f.call(t, 431, []interface{}{int32(777)})
	reply := f.frameArgs(t, 394, f.nextFrame(t, 394))
	if len(reply) != 9 {
		t.Fatalf("394 参数数=%d，期望 9", len(reply))
	}
	summonWantI32(t, reply[4], 777, "394 other_uid")
	asMap(t, reply[0], "394 summon_t")
	asMap(t, reply[1], "394 summon_element_t")
	asMap(t, reply[2], "394 summon_talent_t")
	asMap(t, reply[3], "394 summon_skill_t")
	asStrings(t, reply[5], "394 属性数组")
	asStrings(t, reply[6], "394 内丹数组")
	asStrings(t, reply[7], "394 扩展数组")
	asMap(t, reply[8], "394 niepan_section_t")
	f.noMoreFrames(t)
}

// ---- 全量注册 + 32 条冒烟 ----

// summonC2SNames 是 38 条 C2S 的完整清单（fid 429-466）。
var summonC2SNames = map[string]int{
	"rpc_server_click_summon":                429,
	"rpc_server_drop_summon":                 430,
	"rpc_server_other_summon_info":           431,
	"rpc_server_set_summon_fight":            432,
	"rpc_server_set_summon_show":             433,
	"rpc_server_shoulong_renew":              434,
	"rpc_server_shoulong_skills":             435,
	"rpc_server_summon_change_resid":         436,
	"rpc_server_summon_egg_batch_new":        437,
	"rpc_server_summon_egg_get_summon":       438,
	"rpc_server_summon_egg_open_batch_panel": 439,
	"rpc_server_summon_element":              440,
	"rpc_server_summon_exchange_qinmi":       441,
	"rpc_server_summon_jinhua":               442,
	"rpc_server_summon_lianyao":              443,
	"rpc_server_summon_mythic":               444,
	"rpc_server_summon_niepan_section_info":  445,
	"rpc_server_summon_pawn":                 446,
	"rpc_server_summon_pawnlist":             447,
	"rpc_server_summon_qinmi_info":           448,
	"rpc_server_summon_qinmi_set_wuxing":     449,
	"rpc_server_summon_redeem":               450,
	"rpc_server_summon_rename":               451,
	"rpc_server_summon_renew_egg":            452,
	"rpc_server_summon_ronghe":               453,
	"rpc_server_summon_ronghe_shoulong":      454,
	"rpc_server_summon_shoulong_info":        455,
	"rpc_server_summon_shoulong_skills":      456,
	"rpc_server_summon_skills":               457,
	"rpc_server_summon_start_super_lianyao":  458,
	"rpc_server_summon_super_lianyao":        459,
	"rpc_server_summon_super_talent_confirm": 460,
	"rpc_server_summon_swap":                 461,
	"rpc_server_summon_talent":               462,
	"rpc_server_summon_talent_confirm":       463,
	"rpc_server_summon_wield_skill":          464,
	"rpc_server_summon_yuanbao_active_skill": 465,
	"rpc_server_use_shoulong":                466,
	// 895 属 cmd/task 模块，但语义是灵兽万兽鼎，由本模块统一注册。
	"rpc_server_set_train_summon": 895,
}

// TestRegisterSummonHandlers 检查 39 条 C2S 全挂上，S2C 出口不进 dispatch。
func TestRegisterSummonHandlers(t *testing.T) {
	cfg := loadSummonCfg(t)
	d := map[int]Handler{}
	RegisterSummonHandlers(d, cfg)
	if len(d) != len(summonC2SNames) {
		t.Fatalf("dispatch 有 %d 条，期望 %d", len(d), len(summonC2SNames))
	}
	for name, fid := range summonC2SNames {
		fi := cfg.ByName(name)
		if fi == nil || fi.ID != fid {
			t.Fatalf("%s fid=%v，期望 %d", name, fi, fid)
		}
		if d[fid] == nil {
			t.Fatalf("dispatch 缺 %s(%d)", name, fid)
		}
	}
	for _, name := range []string{
		fnClientSummonInfo, fnClientSummonSkills, fnClientSummonPawnPanel,
		fnClientSetSummonFight, fnClientOtherSummonInfo,
	} {
		if fi := cfg.ByName(name); fi != nil && d[fi.ID] != nil {
			t.Fatalf("S2C %s(%d) 不应进 dispatch", name, fi.ID)
		}
	}
}

// summonSampleArgs 给每条 C2S 一组最小合法 wire 参数（数量 = arg_count-1）。
func summonSampleArgs(fid int) []interface{} {
	switch fid {
	case 436, 442, 444, 460, 463:
		return []interface{}{int32(1), int32(0)}
	case 438:
		return []interface{}{int32(1), int32(0)}
	case 449:
		return []interface{}{int32(1), []interface{}{int32(1)}}
	case 451:
		return []interface{}{int32(1), "新名字"}
	case 453, 454:
		return []interface{}{int32(1), int32(2), int32(0)}
	case 459:
		return []interface{}{int32(1), []interface{}{"talent_x"}}
	case 461:
		return []interface{}{int32(1), int32(2)}
	case 895:
		return []interface{}{int32(1), int32(1)}
	case 464:
		return []interface{}{int32(1), int32(0), "skill_x", int32(0)}
	case 465:
		return []interface{}{int32(1), "skill_y"}
	case 447:
		return []interface{}{}
	default:
		return []interface{}{int32(1)}
	}
}

// TestSummonAllHandlers 对 39 条逐条冒烟：注册 → Handle 不 panic → 有 S2C 或状态变更。
func TestSummonAllHandlers(t *testing.T) {
	for name, fid := range summonC2SNames {
		t.Run(name, func(t *testing.T) {
			f := newSummonFixture(t)
			before, err := json.Marshal(f.st)
			if err != nil {
				t.Fatalf("快照 state: %v", err)
			}
			f.call(t, fid, summonSampleArgs(fid))
			after, err := json.Marshal(f.st)
			if err != nil {
				t.Fatalf("快照 state: %v", err)
			}
			if len(f.actor.Out) == 0 && bytes.Equal(before, after) {
				t.Fatalf("fid=%d 既没回 S2C 也没改状态", fid)
			}
		})
	}
}

// TestSummonSwapIsInstanceID 确认 swap 收的是实例 id（1/2），不是栏位号（0/1）。
func TestSummonSwapIsInstanceID(t *testing.T) {
	f := newSummonFixture(t)
	f.call(t, 461, []interface{}{int32(2), int32(1)})
	// 若按栏位解释会把 Pos=2/1 的实例当成栏位而找不到实例，这里必须真的交换。
	if f.st.Summons[0].Pos != 1 || f.st.Summons[1].Pos != 0 {
		t.Fatalf("按实例 id 交换失败：%+v", f.st.Summons)
	}
	f.frameArgs(t, 406, f.nextFrame(t, 406))
	f.frameArgs(t, 406, f.nextFrame(t, 406))
	f.noMoreFrames(t)
}

// TestSummonEmptySummonsNoPanic 是 Critical bug 的针对性回归：
// 430 drop_summon 删掉最后一宠后，5 条直接取 summonOrPrimary 字段的 handler
// 必须不 panic（actor.Run 无 recover），且每条都有 S2C 回包。
func TestSummonEmptySummonsNoPanic(t *testing.T) {
	cases := []struct {
		fid      int
		values   []interface{}
		replyFID int
		wantArgs int
	}{
		{448, []interface{}{int32(1)}, 418, 2},                          // s.Qinmi
		{449, []interface{}{int32(1), []interface{}{int32(1)}}, 418, 2}, // s.Qinmi
		{455, []interface{}{int32(1)}, 421, 3},                          // s.TypeID
		{456, []interface{}{int32(1)}, 422, 2},                          // s.Skills
		{466, []interface{}{int32(1)}, 428, 2},                          // s.Name
	}
	for _, tc := range cases {
		t.Run(summonC2SName(tc.fid), func(t *testing.T) {
			f := newSummonFixture(t)
			f.st.Summons = nil // 模拟删掉最后一宠
			f.st.FightSummonID = 0
			f.call(t, tc.fid, tc.values) // panic 会直接让本测试失败
			reply := f.frameArgs(t, tc.replyFID, f.nextFrame(t, tc.replyFID))
			if len(reply) != tc.wantArgs {
				t.Fatalf("S2C %d 参数数=%d，期望 %d", tc.replyFID, len(reply), tc.wantArgs)
			}
			f.noMoreFrames(t)
			if len(f.st.Summons) != 0 {
				t.Fatalf("只读回包不应创建实例：%d", len(f.st.Summons))
			}
		})
	}
}

// TestSetTrainSummon 覆盖 895/892：正常设置、取消、境界不足、灵兽不存在。
func TestSetTrainSummon(t *testing.T) {
	// 正常设置：境界≥4。
	f := newSummonFixture(t)
	f.st.JIngjie = 4
	f.call(t, 895, []interface{}{int32(2), int32(3)})
	if f.st.TrainSummonID != 2 || f.st.TrainType != 3 {
		t.Fatalf("设置失败: train=%d type=%d", f.st.TrainSummonID, f.st.TrainType)
	}
	args := f.frameArgs(t, 892, f.nextFrame(t, 892))
	if len(args) != 2 {
		t.Fatalf("892 参数数=%d want 2", len(args))
	}
	summonWantI32(t, args[0], 2, "892.summon_id")
	summonWantI32(t, args[1], 3, "892.train_type")
	f.noMoreFrames(t)

	// 取消：summon_id=0，保留类型。
	f.call(t, 895, []interface{}{int32(0), int32(2)})
	if f.st.TrainSummonID != 0 || f.st.TrainType != 2 {
		t.Fatalf("取消失败: train=%d type=%d", f.st.TrainSummonID, f.st.TrainType)
	}
	args = f.frameArgs(t, 892, f.nextFrame(t, 892))
	summonWantI32(t, args[0], 0, "892.summon_id")
	summonWantI32(t, args[1], 2, "892.train_type")
	f.noMoreFrames(t)

	// 灵兽不存在：不改档，回当前状态。
	f.call(t, 895, []interface{}{int32(9999), int32(1)})
	if f.st.TrainSummonID != 0 {
		t.Fatalf("不存在的灵兽不应写入: %d", f.st.TrainSummonID)
	}
	f.frameArgs(t, 892, f.nextFrame(t, 892))
	f.noMoreFrames(t)
}

func TestSetTrainSummonRejectsLowJingjie(t *testing.T) {
	f := newSummonFixture(t)
	f.st.JIngjie = 3
	f.call(t, 895, []interface{}{int32(1), int32(2)})
	if f.st.TrainSummonID != 0 || f.st.TrainType != 0 {
		t.Fatalf("境界不足不应改档: train=%d type=%d", f.st.TrainSummonID, f.st.TrainType)
	}
	args := f.frameArgs(t, 892, f.nextFrame(t, 892))
	summonWantI32(t, args[0], 0, "892.summon_id")
	summonWantI32(t, args[1], 1, "892.train_type")
	f.noMoreFrames(t)
}

// TestOpenShoulongKeepsGrow 锁 P1 修正：兽笼只决定品质档，等级从 1 起，
// 资质在新模型下随机且品级来自 typeid 配置。
func TestOpenShoulongKeepsGrow(t *testing.T) {
	f := newSummonFixture(t)
	f.st.Summons = nil
	f.st.FightSummonID = 0
	f.st.Items["LS00025"] = 1 // grow=3 的兽笼
	if f.st.ItemInst == nil {
		f.st.ItemInst = map[string]uint32{}
	}
	f.st.ItemInst["LS00025"] = 9001
	openShoulong(f.st, f.actor, summonHandler{Cfg: f.cfg}, 9001)
	if len(f.st.Summons) != 1 {
		t.Fatalf("应开出一只灵兽，实得 %d", len(f.st.Summons))
	}
	s := &f.st.Summons[0]
	if s.Grow != 3 || s.Grade != 1 || s.Jingjie != 1 {
		t.Fatalf("兽笼档位/等级错误: grow=%d grade=%d jingjie=%d", s.Grow, s.Grade, s.Jingjie)
	}
	cfg := fs2server.SummonProp(s.TypeID)
	if s.Rarity != cfg.Rarity {
		t.Fatalf("品级应来自配置 %d，实得 %d", cfg.Rarity, s.Rarity)
	}
	if s.ZzHP < 1 || s.ZzHP > cfg.Grow.HP {
		t.Fatalf("ZzHP=%d 越界 [1,%d]", s.ZzHP, cfg.Grow.HP)
	}
}

func summonC2SName(fid int) string {
	for name, id := range summonC2SNames {
		if id == fid {
			return name
		}
	}
	return "unknown"
}

// TestSummonKeyStateReplies 给改动状态的几条补 fid 与字段断言，
// 避免冒烟测试只验证「有回包」而漏掉 wire 布局错误。
func TestSummonKeyStateReplies(t *testing.T) {
	t.Run("433_set_summon_show", func(t *testing.T) {
		f := newSummonFixture(t)
		f.call(t, 433, []interface{}{int32(2)})
		if f.st.PetIcon != 2 {
			t.Fatalf("PetIcon=%d，期望 2", f.st.PetIcon)
		}
		reply := f.frameArgs(t, 396, f.nextFrame(t, 396))
		if len(reply) != 1 {
			t.Fatalf("396 参数数=%d，期望 1", len(reply))
		}
		summonWantI32(t, reply[0], 2, "396 summon_id")
		f.noMoreFrames(t)
	})
	t.Run("451_rename", func(t *testing.T) {
		f := newSummonFixture(t)
		f.call(t, 451, []interface{}{int32(1), "大灰"})
		if f.st.Summons[0].Name != "大灰" {
			t.Fatalf("Name=%q，期望 %q", f.st.Summons[0].Name, "大灰")
		}
		reply := f.frameArgs(t, 419, f.nextFrame(t, 419))
		if len(reply) != 2 {
			t.Fatalf("419 参数数=%d，期望 2", len(reply))
		}
		summonWantI32(t, reply[0], 1, "419 summon_id")
		wantString(t, reply[1], "大灰", "419 name")
		f.noMoreFrames(t)
	})
	t.Run("464_wield_skill", func(t *testing.T) {
		f := newSummonFixture(t)
		f.call(t, 464, []interface{}{int32(1), int32(3), "skill_raw_3", int32(0)})
		got := f.st.Summons[0].Skills
		if len(got) != 4 || got[3] != "skill_raw_3" {
			t.Fatalf("Skills=%v，期望下标 3 为 skill_raw_3", got)
		}
		reply := f.frameArgs(t, 423, f.nextFrame(t, 423))
		if len(reply) != 2 {
			t.Fatalf("423 参数数=%d，期望 2", len(reply))
		}
		summonWantI32(t, reply[0], 1, "423 summon_id")
		skills := asMap(t, reply[1], "423 summon_skill_t")
		if lib := asStrings(t, skills["Skills"], "423 Skills"); len(lib) != 4 || lib[3] != "skill_raw_3" {
			t.Fatalf("423 技能 id 被改写：%v", lib)
		}
		f.noMoreFrames(t)
	})
	t.Run("465_active_skill", func(t *testing.T) {
		f := newSummonFixture(t)
		f.call(t, 465, []interface{}{int32(1), "skill_new"})
		found := false
		for _, s := range f.st.Summons[0].SkillLib {
			if s == "skill_new" {
				found = true
			}
		}
		if !found {
			t.Fatalf("SkillLib=%v，缺 skill_new", f.st.Summons[0].SkillLib)
		}
		reply := f.frameArgs(t, 423, f.nextFrame(t, 423))
		if len(reply) != 2 {
			t.Fatalf("423 参数数=%d，期望 2", len(reply))
		}
		skills := asMap(t, reply[1], "423 summon_skill_t")
		if lib := asStrings(t, skills["SkillLib"], "423 SkillLib"); len(lib) != 3 || lib[2] != "skill_new" {
			t.Fatalf("423 SkillLib=%v", lib)
		}
		f.noMoreFrames(t)
	})
}

// TestSummonMissingIDStillReplies 覆盖评审建议的 10 条：id 不存在（Summons 已空）
// 时也必须回包，避免客户端面板停在等待应答。
func TestSummonMissingIDStillReplies(t *testing.T) {
	cases := []struct {
		fid      int
		values   []interface{}
		replyFID int
		frames   int
	}{
		{436, []interface{}{int32(1), int32(9)}, 406, 1},
		{441, []interface{}{int32(1)}, 418, 1},
		{442, []interface{}{int32(1), int32(0)}, 408, 1},
		{443, []interface{}{int32(1)}, 406, 1},
		{444, []interface{}{int32(1), int32(0)}, 410, 1},
		{451, []interface{}{int32(1), "新名字"}, 419, 1},
		{459, []interface{}{int32(1), []interface{}{"talent_x"}}, 406, 1},
		{461, []interface{}{int32(1), int32(2)}, 406, 2},
		{464, []interface{}{int32(1), int32(0), "skill_x", int32(0)}, 423, 1},
		{465, []interface{}{int32(1), "skill_y"}, 423, 1},
	}
	for _, tc := range cases {
		t.Run(summonC2SName(tc.fid), func(t *testing.T) {
			f := newSummonFixture(t)
			f.st.Summons = nil
			f.st.FightSummonID = 0
			f.call(t, tc.fid, tc.values)
			for i := 0; i < tc.frames; i++ {
				f.frameArgs(t, tc.replyFID, f.nextFrame(t, tc.replyFID))
			}
			f.noMoreFrames(t)
			if len(f.st.Summons) != 0 {
				t.Fatalf("缺失 id 的回包不应创建实例：%d", len(f.st.Summons))
			}
		})
	}
}
