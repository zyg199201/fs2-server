package handlers

import (
	"fmt"
	"log"
	"math/rand"
	"strings"

	"fs2server"
	"fs2server/proto"
)

// handlers/summon.go 是召唤/灵兽模块 38 条 C2S（fid 429-466）的 handler 与 S2C 回包。
//
// wire 口径与 T3 法宝一致：rpc.cfg 的 ArgList[0] 是 ctx 占位、ArgList[1] 是第一个
// arg_type 条目（客户端的 C2S 代理/S2C 分发都只遍历 ArgList[2:]），所以
// proto.PackCall 要求 len(values) == arg_count-1。本模块 C2S 的第一条 arg_type
// 几乎都是 arg_type:3（ctx），因此 wire 上的有效值就是 arg_count-1 个 int32/string。
//
// 重点条目（wire 已从客户端 Lua 取证）：
//
//	432 set_summon_fight [summon_id:int32, 0=取消] → 改 st.FightSummonID，回 395。
//	    这是战斗带宠物的唯一入口。
//	447 summon_pawnlist [0 参] → 回 414 的 0 参数纯 fid 帧。
//	461 summon_swap [id1, id2]（实例 id，不是栏位）→ 交换 Pos，回 406。
//	443 summon_lianyao [id] → 改 Grade/属性，回 406。
//	406 rpc_client_summon_info：struct63 summon_t（34 字段）+ struct66 + int32 effect_list，
//	    共 3 个上线值。struct66 三个数组形态**有分工**（客户端 net/summon.lua:116
//	    只对 SkillLib 拼 "1"，对 Skills/TalentSkills 不拼）：
//	      SkillLib 发 **base**（"618"）、Skills/TalentSkills 发**完整 id**（"6183"）。
//	    把三者统一成同一形态必错一边（2026-12-08 踩过，见 summon_skill.go 头注释）。
//	423 rpc_client_summon_skills：summon_id:int32 + struct66，共 2 个上线值。
//
// S2C 参数个数全部由 rpc.cfg 的 arg_count-1 推导，见各 reply 处注释。
// 随机/概率相关数值（炼妖、进化、蛋、亲密兑换等）没有客户端配置可依，
// 统一用固定默认值并标注「待真机调」；不在服务端臆造概率表。

const (
	fnClientOtherSummonInfo           = "rpc_client_other_summon_info"
	fnClientSetSummonFight            = "rpc_client_set_summon_fight"
	fnClientSetSummonShow             = "rpc_client_set_summon_show"
	fnClientShoulongRenew             = "rpc_client_shoulong_renew"
	fnClientShoulongSkills            = "rpc_client_shoulong_skills"
	fnClientSummonDel                 = "rpc_client_summon_del"
	fnClientSummonEggBatchNew         = "rpc_client_summon_egg_batch_new"
	fnClientSummonElement             = "rpc_client_summon_element"
	fnClientSummonInfo                = "rpc_client_summon_info"
	fnClientSummonJinhua              = "rpc_client_summon_jinhua"
	fnClientSummonMythic              = "rpc_client_summon_mythic"
	fnClientSummonNiepanSectionInfo   = "rpc_client_summon_niepan_section_info"
	fnClientSummonOpenEggPanel        = "rpc_client_summon_open_egg_panel"
	fnClientSummonPawnMaxamount       = "rpc_client_summon_pawn_maxamount"
	fnClientSummonPawnPanel           = "rpc_client_summon_pawn_panel"
	fnClientSummonPawndel             = "rpc_client_summon_pawndel"
	fnClientSummonPawninfo            = "rpc_client_summon_pawninfo"
	fnClientSummonQinmiInfo           = "rpc_client_summon_qinmi_info"
	fnClientSummonRename              = "rpc_client_summon_rename"
	fnClientSummonRongheRes           = "rpc_client_summon_ronghe_res"
	fnClientSummonShoulongInfo        = "rpc_client_summon_shoulong_info"
	fnClientSummonShoulongSkills      = "rpc_client_summon_shoulong_skills"
	fnClientSummonSkills              = "rpc_client_summon_skills"
	fnClientSummonTalent              = "rpc_client_summon_talent"
	fnClientSummonVSuperLianyaoTalent = "rpc_client_summon_v_super_lianyao_talent"
	fnClientSummonVTalent             = "rpc_client_summon_v_talent"
	fnClientTrainSummon               = "rpc_client_train_summon"
	fnClientUseShoulong               = "rpc_client_use_shoulong"
)

// 以下数值均为确定性占位，避免破坏存档/经济；客户端配置取证后单独调。
const (
	summonQinmiGain    uint32 = 10 // 亲密兑换一次增加的亲密值（待真机调）
	summonLianyaoGrade uint32 = 1  // 炼妖一次提升的境界（待真机调）

	// summonActiveSkillCost 是「元宝领悟技能」的价格。
	// 客户端 panel/summon/summon_skill_panel_3.lua.dec:505 写死 88，
	// 服务端按同一数值扣款（客户端只做余量预检，真正的扣减在这里）。
	summonActiveSkillCost uint64 = 88
	summonMythicRarity    uint32 = 4   // 神话品级占位（待真机调）
	summonEggBatchCount   int32  = 1   // 蛋批量面板的占位数量（待真机调）
	summonRongheExpGain   uint32 = 100 // 融合一次给主宠的经验（待真机调）

	// 炼妖：普通 1 个 / 高级 30 个炼妖石（客户端面板同口径），炼妖值封顶 1000。
	summonItemLianyao  = "ZH00004" // 炼妖石
	summonLianyaoCost  = 1         // 普通炼妖消耗
	summonSuperCost    = 30        // 高级炼妖消耗
	summonLianyaoCap   = 1000      // 炼妖值显示上限（客户端 max_lianyao）
)

// 灵兽涅槃/重生材料：主物品 + 客户端快速购买面板的替代物品。
const (
	summonItemFeather        = "ZH00008" // 凤凰之羽
	summonItemFeatherAlt     = "ZH00063"
	summonItemFireFeather    = "ZH00009" // 火凤之羽
	summonItemFireFeatherAlt = "ZH00064"
	summonItemFireBlood      = "ZH00318" // 炎凤之血
	summonItemFireBloodAlt   = "ZH00504"
)

// consumeSummonItem 先扣主物品，不足再扣替代物品；任一成功即返回 true。
func consumeSummonItem(a *fs2server.PlayerActor, cfg *proto.RpcConfig, primary, alt string, amount uint32) bool {
	if err := ConsumeItem(a, cfg, primary, amount); err == nil {
		return true
	}
	if alt != "" {
		return ConsumeItem(a, cfg, alt, amount) == nil
	}
	return false
}

// summonMutate 在 actor goroutine 内执行：读 st、改 st、经 hh 发 S2C。
// 状态写入一律走 actor In，handler 只投递，不跨 goroutine 直改 State。
type summonMutate func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler)

type summonApplyMsg struct {
	h  summonHandler
	fn summonMutate
}

func (m summonApplyMsg) Apply(st *fs2server.PlayerState, a *fs2server.PlayerActor) {
	if st == nil || a == nil || m.fn == nil {
		return
	}
	m.fn(st, a, m.h)
	SaveAfter(a)
}

// summonHandler 是 38 条 handler 共用的投递/回包出口。
type summonHandler struct{ Cfg *proto.RpcConfig }

func (h summonHandler) enqueue(a *fs2server.PlayerActor, fn summonMutate) {
	if a == nil || a.In == nil || a.State == nil || fn == nil {
		return
	}
	// 走 Send：actor 关闭（玩家下线）时返回 false 而不是向已关闭 channel 发送 panic。
	a.Send(summonApplyMsg{h: h, fn: fn})
}

// reply 按 S2C 函数名取 fid 后走公共 Send（PackCall + Out 非阻塞）。
func (h summonHandler) reply(a *fs2server.PlayerActor, name string, values []interface{}) {
	if h.Cfg == nil || a == nil {
		return
	}
	fi := h.Cfg.ByName(name)
	if fi == nil {
		log.Printf("summon: rpc.cfg 缺 %s", name)
		return
	}
	if err := Send(a, h.Cfg, fi.ID, values); err != nil {
		log.Printf("summon: pack %s err=%v", name, err)
	}
}

// summonC2S 把「解析 + 状态变更」合成一个 Handler：parse 在 handler 线程解析
// wire 参数并返回一个纯 mutate 闭包；真正读写 State 的闭包只在 actor In 里跑。
type summonC2S struct {
	summonHandler
	parse func(args []interface{}) (summonMutate, bool)
}

func (h summonC2S) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.parse == nil {
		return
	}
	fn, ok := h.parse(args)
	if !ok {
		return
	}
	h.enqueue(a, fn)
}

// ---- 参数解析（UnpackCall 产出，类型断言防御） ----

func summonArgID(args []interface{}, i int) (uint32, bool) {
	n, ok := argInt32(args, i)
	if !ok || n < 0 {
		return 0, false
	}
	return uint32(n), true
}

func summonArgString(args []interface{}, i int) (string, bool) {
	if i < 0 || i >= len(args) {
		return "", false
	}
	s, ok := args[i].(string)
	return s, ok
}

// summonArgStrings 解 array:-1 的 string 数组；UnpackCall 产出 []interface{}。
func summonArgStrings(args []interface{}, i int) []string {
	if i < 0 || i >= len(args) {
		return nil
	}
	switch v := args[i].(type) {
	case []interface{}:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	case []string:
		return v
	}
	return nil
}

// ---- state 读写辅助（只在 actor goroutine 内调用） ----

func summonByID(st *fs2server.PlayerState, id uint32) *fs2server.SummonInstance {
	if st == nil || id == 0 {
		return nil
	}
	for i := range st.Summons {
		if st.Summons[i].SummonID == id {
			return &st.Summons[i]
		}
	}
	return nil
}

func summonIndexOf(st *fs2server.PlayerState, id uint32) int {
	if st == nil || id == 0 {
		return -1
	}
	for i := range st.Summons {
		if st.Summons[i].SummonID == id {
			return i
		}
	}
	return -1
}

func primarySummon(st *fs2server.PlayerState) *fs2server.SummonInstance {
	if st == nil || len(st.Summons) == 0 {
		return nil
	}
	if s := summonByID(st, st.FightSummonID); s != nil {
		return s
	}
	return &st.Summons[0]
}

func nextSummonID(st *fs2server.PlayerState) uint32 {
	var max uint32
	if st != nil {
		for _, s := range st.Summons {
			if s.SummonID > max {
				max = s.SummonID
			}
		}
	}
	return max + 1
}

// summonOrPrimary 让查询类回包即使传了不存在的 id 也有一份可读快照，
// 避免客户端面板卡在「等待应答」状态。
func summonOrPrimary(st *fs2server.PlayerState, id uint32) *fs2server.SummonInstance {
	if s := summonByID(st, id); s != nil {
		return s
	}
	if s := primarySummon(st); s != nil {
		return s
	}
	// Summons 为空（例如 430 drop_summon 删掉最后一宠）时绝不能返回 nil：
	// 调用方直接取 s.Qinmi / s.Skills / s.Name，而 actor.Run 没有 recover，
	// nil 会打挂进程。用 NewSummonInstance(0,0) 造临时快照，map/slice 已初始化。
	empty := fs2server.NewSummonInstance(0, 0)
	return &empty
}

// ---- S2C 组包 ----

// stringsToIfaces 把 []string 变成 []interface{}：proto.packBasetype 的 array:-1
// 只认 []interface{} / []int32 来取长度前缀，直接传 []string 会被当成一个元素。
func stringsToIfaces(in []string) []interface{} {
	out := make([]interface{}, len(in))
	for i, s := range in {
		out[i] = s
	}
	return out
}

// summonSkillMap 打包 struct66 summon_skill_t。
// 三个数组一律是**完整 id**（含等级位）——客户端拿到值后会再砍一位反查境界表，
// 发 base 形态会让技能孔位全部停在模板默认的"未开启"（设计文档 §2.1/§2.2）。
// 旧存档的 base 形态由 fs2server.migrateSummonSkillVer 在 Normalize 里一次性转正。
func summonSkillMap(s *fs2server.SummonInstance) map[string]interface{} {
	if s == nil {
		return map[string]interface{}{
			"Skills": []interface{}{}, "SkillLib": []interface{}{}, "TalentSkills": []interface{}{},
		}
	}
	return map[string]interface{}{
		"Skills":       stringsToIfaces(s.Skills),
		"SkillLib":     stringsToIfaces(s.SkillLib),
		"TalentSkills": stringsToIfaces(s.TalentSkills),
	}
}

// summonStructMap 是 406 summon_t 的**转发层**：实现权威在 fs2server.BuildSummonStructMap
// （本包不能反向实现——登录补发 406 走的是 fs2server 包那条，两份各写就会出现
// 「激活后有效、重登就没了」）。
func summonStructMap(st *fs2server.PlayerState, s *fs2server.SummonInstance) map[string]interface{} {
	return fs2server.BuildSummonStructMapWith(st, s)
}

// summonInfoValues 是 S2C 406 的 3 个上线值：summon_t + summon_skill_t + effect_list。
// effect_list 没有服务端配置表，先发空数组（客户端按空列表处理）。
func summonInfoValues(st *fs2server.PlayerState, s *fs2server.SummonInstance) []interface{} {
	return []interface{}{summonStructMap(st, s), summonSkillMap(s), []interface{}{}}
}

// summonElementMap 打包 struct64 summon_element_t（6 个 int32），随 402 下发。
//
// 这 6 个字段**全部无基础值**（存档 SummonInstance 里根本没有对应字段），
// 所以标准为「0 基 + 已激活技能的 stat_mod 增量」，与战斗侧同源。
//
// 两个暴击程度（`phy_baoji_rate` / `magic_baoji_rate`）旧实现填的是
// `BaojiRate(PhyBaoji)`——那是**暴击率**，而客户端 tooltip 把它当**暴伤加成**
// （`value/10+100`，0 → 100%）。填反了（用户 2026-12-08 拍板 + 客户端原文双证）。
// 战斗侧本来就是 0 基（fightflow.go:497-498 的 `iWuliBaojidu: 0`），本次只是
// 让面板下发值与之对齐，**不触碰 BaojiRate / 战斗暴伤公式**。
func summonElementMap(st *fs2server.PlayerState, s *fs2server.SummonInstance) map[string]interface{} {
	var mods map[string]int64
	if s != nil {
		mods = fs2server.SummonPanelAttrs(s)
		if bonus := fs2server.NeidanBonus(st, s.SummonID, mods); len(bonus) > 0 {
			merged := make(map[string]int64, len(mods)+len(bonus))
			for k, v := range mods {
				merged[k] = v
			}
			for k, v := range bonus {
				merged[k] += v
			}
			mods = merged
		}
	}
	return map[string]interface{}{
		"phy_baoji_rate":   fs2server.SummonPanelDelta(mods, "iWuliBaojidu"),
		"pofang":           fs2server.SummonPanelDelta(mods, "iWuliPofang"),
		"phy_anti":         fs2server.SummonPanelDelta(mods, "iWuliMianyi"),
		"magic_baoji_rate": fs2server.SummonPanelDelta(mods, "iFashuBaojidu"),
		"magic_chuantou":   fs2server.SummonPanelDelta(mods, "iFashuChuantou"),
		"magic_kangxing":   fs2server.SummonPanelDelta(mods, "iFashuKangxing"),
	}
}

// summonTalentMap 打包 struct65 summon_talent_t（15 个 int32）。
//
// 这些是灵兽面板上的「资质」（zz_*）与「慧根」（ini_*）以及炼妖次数。
// 早先这里全部硬编码 0，导致真机面板上两项恒显示 0（2026-12-07 用户报告）。
// 实例字段本就齐全（state.go 的 SummonInstance 有全套 Ini*/Zz*），直接下发即可。
func summonTalentMap(s *fs2server.SummonInstance) map[string]interface{} {
	if s == nil {
		s = &fs2server.SummonInstance{}
	}
	// 炼妖值面板上限 1000（客户端 max_lianyao）；存档保留真实累加值。
	lianyao := s.Lianyao
	if lianyao > summonLianyaoCap {
		lianyao = summonLianyaoCap
	}
	return map[string]interface{}{
		"zz_hp": int32(s.ZzHP), "zz_mp": int32(s.ZzMP), "zz_att": int32(s.ZzAtt),
		"zz_fangyu": int32(s.ZzFangyu), "zz_spe": int32(s.ZzSpe),
		"zz_qiangfa": int32(s.ZzQiangfa), "zz_kangfa": int32(s.ZzKangfa),
		"ini_hp": int32(s.IniHP), "ini_mp": int32(s.IniMP), "ini_att": int32(s.IniAtt),
		"ini_fangyu": int32(s.IniFangyu), "ini_spe": int32(s.IniSpe),
		"ini_qiangfa": int32(s.IniQiangfa), "ini_kangfa": int32(s.IniKangfa),
		"lianyao": int32(lianyao),
	}
}

// summonZZMaxMap 打包"资质上限"7 项（字段形状沿用 struct69 niepan_section_t）：
// 客户端把 394/411 的 cur_ex_prop_set 直接当作资质上限显示、也是炼妖随机范围，
// 因此这里必须下发「图鉴 max_zz_* × 成长档缩放」的上限值，不能下发当前属性/资质数值。
// 图鉴 max_zz_* 已按灵兽类型区分（血型气血 143、法型强法 81…），缩放公式与客户端
// get_max_summon_zz 完全一致。
func summonZZMaxMap(s *fs2server.SummonInstance) map[string]interface{} {
	cfg := fs2server.SummonProp(0)
	grow := uint32(1)
	if s != nil {
		cfg = fs2server.SummonProp(s.TypeID)
		grow = s.Grow
	}
	return map[string]interface{}{
		"hp":      int32(fs2server.SummonZZMax(cfg.Grow.HP, grow)),
		"mp":      int32(fs2server.SummonZZMax(cfg.Grow.MP, grow)),
		"att":     int32(fs2server.SummonZZMax(cfg.Grow.Attack, grow)),
		"fangyu":  int32(fs2server.SummonZZMax(cfg.Grow.Def, grow)),
		"spe":     int32(fs2server.SummonZZMax(cfg.Grow.Speed, grow)),
		"qiangfa": int32(fs2server.SummonZZMax(cfg.Grow.Qiang, grow)),
		"kangfa":  int32(fs2server.SummonZZMax(cfg.Grow.Kang, grow)),
	}
}

// summonInfoTypeMap 打包 struct71 summon_info_t（蛋面板用）。
func summonInfoTypeMap(s *fs2server.SummonInstance) map[string]interface{} {
	if s == nil {
		s = &fs2server.SummonInstance{}
	}
	return map[string]interface{}{
		"iSummonType": int32(s.TypeID),
		"iGrow":       int32(s.Grow),
		"iAttrRate":   int32(0),
		"iIniRate":    int32(0),
		"aSkill":      stringsToIfaces(s.Skills),
	}
}

// otherSummonInfoValues 是 S2C 394 的 9 个上线值（arg_count=10）。
func otherSummonInfoValues(st *fs2server.PlayerState, otherUID uint32, s *fs2server.SummonInstance) []interface{} {
	return []interface{}{
		summonStructMap(st, s),
		summonElementMap(st, s),
		summonTalentMap(s),
		summonSkillMap(s),
		int32(otherUID),
		[]interface{}{},    // 服务端属性 kv（array:-1，暂无权威表）
		[]interface{}{},    // 内丹 struct70 数组
		[]interface{}{},    // 扩展 int32 数组
		summonZZMaxMap(s), // 资质上限（炼妖随机最大值）
	}
}

// ---- 38 条 C2S handler ----

// RegisterSummonHandlers 把 38 条 C2S 按 rpc.cfg 函数名注册进 dispatch 表。
// 找不到 fid 的名字静默跳过（与 RegisterFabaoHandlers 同策略）。
func RegisterSummonHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig) {
	if dispatch == nil || cfg == nil {
		return
	}
	base := summonHandler{Cfg: cfg}
	reg := map[string]Handler{}

	// 429 click_summon [summon_id] → 406 summon_info。
	reg["rpc_server_click_summon"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			hh.reply(a, fnClientSummonInfo, summonInfoValues(st, summonOrPrimary(st, id)))
		}, true
	}}

	// 430 drop_summon [summon_id] → 删除实例、 clears 出战 id，回 400 summon_del。
	reg["rpc_server_drop_summon"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			i := summonIndexOf(st, id)
			if i >= 0 {
				st.Summons = append(st.Summons[:i], st.Summons[i+1:]...)
			}
			if st.FightSummonID == id {
				st.FightSummonID = 0
				if p := primarySummon(st); p != nil {
					st.FightSummonID = p.SummonID
				}
			}
			hh.reply(a, fnClientSummonDel, []interface{}{int32(id)})
		}, true
	}}

	// 431 other_summon_info [other_uid] → 394 other_summon_info（9 个上线值）。
	// #72 注记（primary 冒充，架构限制）：语义应回「对方出战宠」，当前回的是
	// 自己的 primarySummon——fs2server 无全局 actor/PlayerState 索引（每玩家
	// 独立 actor goroutine，跨玩家读需注册表+锁），接入跨玩家数据通路后改为
	// 取对方 FightSummonID 实例快照。
	reg["rpc_server_other_summon_info"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		uid, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			hh.reply(a, fnClientOtherSummonInfo, otherSummonInfoValues(st, uid, primarySummon(st)))
		}, true
	}}

	// 432 set_summon_fight [summon_id, 0=取消] → 改 FightSummonID，回 395。
	// 这是战斗带宠物的唯一入口。
	reg["rpc_server_set_summon_fight"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			if id != 0 && summonByID(st, id) == nil {
				return
			}
			st.FightSummonID = id
			hh.reply(a, fnClientSetSummonFight, []interface{}{int32(id)})
		}, true
	}}

	// 895 set_train_summon [summon_id, train_type] → 回 892 同步万兽鼎面板。
	// 三类型仅在玩家境界≥4 显示（客户端 exp_choose）；不足时拒绝且不改档。
	// train_type：1 获得经验 / 2 获得亲密 / 3 存储经验。
	reg["rpc_server_set_train_summon"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		sid, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		tid, ok := summonArgID(args, 1)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			t := tid
			if t < 1 || t > 3 {
				t = 1
			}
			cur := st.TrainType
			if cur < 1 || cur > 3 {
				cur = 1
			}
			if st.JIngjie < 4 {
				// 境界不足：不改档，回当前状态让面板复位。
				hh.reply(a, fnClientTrainSummon, []interface{}{int32(st.TrainSummonID), int32(cur)})
				return
			}
			if sid == 0 {
				st.TrainSummonID = 0
				st.TrainType = t
				hh.reply(a, fnClientTrainSummon, []interface{}{int32(0), int32(t)})
				return
			}
			if summonByID(st, sid) == nil {
				hh.reply(a, fnClientTrainSummon, []interface{}{int32(st.TrainSummonID), int32(cur)})
				return
			}
			st.TrainSummonID = sid
			st.TrainType = t
			hh.reply(a, fnClientTrainSummon, []interface{}{int32(sid), int32(t)})
		}, true
	}}

	// 433 set_summon_show [summon_id] → 记录展示中的灵兽，回 396。
	// PetIcon 目前没有其他消费方，先复用为展示实例 id（待真机核对语义）。
	reg["rpc_server_set_summon_show"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			st.PetIcon = int32(id)
			hh.reply(a, fnClientSetSummonShow, []interface{}{int32(id)})
		}, true
	}}

	// 434 shoulong_renew [shoulong_id] → 回 397 的 0 参数纯 fid 帧。
	reg["rpc_server_shoulong_renew"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		if _, ok := summonArgID(args, 0); !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			hh.reply(a, fnClientShoulongRenew, []interface{}{})
		}, true
	}}

	// 435 shoulong_skills [shoulong_id] → 398 shoulong_skills = id + 占位 + struct66。
	reg["rpc_server_shoulong_skills"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			s := summonOrPrimary(st, id)
			hh.reply(a, fnClientShoulongSkills, []interface{}{
				int32(id), int32(0), summonSkillMap(s),
			})
		}, true
	}}

	// 436 summon_change_resid [summon_id, resid] → 改 Resid，回 406。
	reg["rpc_server_summon_change_resid"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		id, ok1 := summonArgID(args, 0)
		resid, ok2 := summonArgID(args, 1)
		if !ok1 || !ok2 {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			if s := summonByID(st, id); s != nil {
				if s.Resid != resid {
					// 客户端重生降级路径固定消耗 1 根凤凰之羽。
					if !consumeSummonItem(a, hh.Cfg, summonItemFeather, summonItemFeatherAlt, 1) {
						sendTeamTip(a, hh.Cfg, "凤凰之羽不足，无法重生。")
						return
					}
					s.Resid = resid
				}
			}
			// id 不存在也回一份快照，避免客户端面板停在等待应答。
			hh.reply(a, fnClientSummonInfo, summonInfoValues(st, summonOrPrimary(st, id)))
		}, true
	}}

	// 437 summon_egg_batch_new [egg_id] → 401 = egg_id + struct71 数组 + 占位。
	reg["rpc_server_summon_egg_batch_new"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		eggID, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			infos := []interface{}{}
			if s := primarySummon(st); s != nil {
				infos = append(infos, summonInfoTypeMap(s))
			}
			hh.reply(a, fnClientSummonEggBatchNew, []interface{}{
				int32(eggID), infos, summonEggBatchCount,
			})
		}, true
	}}

	// 438 summon_egg_get_summon [summon_id, 占位] → 从蛋取出灵兽（必要时建实例），回 406。
	reg["rpc_server_summon_egg_get_summon"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		if _, ok := summonArgID(args, 1); !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			s := summonByID(st, id)
			if s == nil {
				if id == 0 {
					id = nextSummonID(st)
				}
				// 11011 = info_summon_prop.lua.dec 的默认灵兽（state.go defaultSummonTypeID）。
				st.Summons = append(st.Summons, fs2server.NewSummonInstance(id, 11011))
				s = &st.Summons[len(st.Summons)-1]
				s.Pos = int32(len(st.Summons)) // 1 基栏位（appended：len 即新栏位）
			}
			hh.reply(a, fnClientSummonInfo, summonInfoValues(st, s))
		}, true
	}}

	// 439 summon_egg_open_batch_panel [egg_id] → 412 = id + struct71 + 2 个占位。
	reg["rpc_server_summon_egg_open_batch_panel"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		eggID, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			hh.reply(a, fnClientSummonOpenEggPanel, []interface{}{
				int32(eggID), summonInfoTypeMap(primarySummon(st)), int32(0), int32(0),
			})
		}, true
	}}

	// 440 summon_element [summon_id] → 402 summon_element = id + struct64。
	reg["rpc_server_summon_element"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			s := summonOrPrimary(st, id)
			hh.reply(a, fnClientSummonElement, []interface{}{int32(id), summonElementMap(st, s)})
		}, true
	}}

	// 441 summon_exchange_qinmi [summon_id] → 加亲密值，回 418 qinmi_info。
	reg["rpc_server_summon_exchange_qinmi"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			s := summonOrPrimary(st, id)
			if real := summonByID(st, id); real != nil {
				real.Qinmi += summonQinmiGain // 待真机调：兑换比例
				s = real
			}
			hh.reply(a, fnClientSummonQinmiInfo, []interface{}{
				int32(id), []interface{}{int32(s.Qinmi)},
			})
		}, true
	}}

	// 442 summon_jinhua [summon_id, kind] → 回 408 jinhua。
	// kind=1 涅槃（品质 +1 + 资质 +10），kind=2 重生进化（仅留痕）。
	reg["rpc_server_summon_jinhua"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		id, ok1 := summonArgID(args, 0)
		kind, ok2 := argInt32(args, 1)
		if !ok1 || !ok2 {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			// 约定：id 查不到也要回包（TestSummonMissingIDStillReplies），
			// 用 summonOrPrimary 兜底，绝不静默无响应。
			s := summonOrPrimary(st, id)
			if s == nil {
				hh.reply(a, fnClientSummonJinhua, []interface{}{int32(id)})
				return
			}
			// kind 语义（客户端 summon_refine_panel_2.lua.dec:217 传 1，
			// summon_rebirth_panel_2.lua.dec:188 传 2）：
			//   1 = 涅槃：品质档 1→2→3→4，同时所有资质上限各 +10；
			//   2 = 重生进化：只留痕（外形变更待后续）。
			// 旧实现对两者不做区分、且完全不动 Grow，所以涅槃永远没效果。
			if kind == 1 {
				need := fs2server.SummonNiepanNeed(s.Grow)
				if need <= 0 {
					sendTeamTip(a, hh.Cfg, "灵兽品质已达上限")
					return
				}
				// 涅槃材料按当前品质：普通→凤凰之羽、精良→火凤之羽、珍品→炎凤之血，各 10 个。
				item, alt := summonItemFeather, summonItemFeatherAlt
				switch s.Grow {
				case 2:
					item, alt = summonItemFireFeather, summonItemFireFeatherAlt
				case 3:
					item, alt = summonItemFireBlood, summonItemFireBloodAlt
				}
				if !consumeSummonItem(a, hh.Cfg, item, alt, 10) {
					sendTeamTip(a, hh.Cfg, "涅槃材料不足。")
					return
				}
				// 每次涅槃 +10 进度，累计到 need 才提升品质并清零。
				s.Usefeather += 10
				if int32(s.Usefeather) >= need {
					s.Usefeather = 0
					s.OldTypeID = s.TypeID
					s.Grow++
					fs2server.SummonNiepanTalents(s)
					log.Printf("summon: uid=%d 涅槃 id=%d grow=%d", st.UID, id, s.Grow)
				} else {
					log.Printf("summon: uid=%d 涅槃进度 id=%d %d/%d", st.UID, id, s.Usefeather, need)
				}
			} else if summonByID(st, id) != nil {
				// 重生进化：同种族同类型升到下一档造型，按新 typeid 重算属性与形象。
				next, ok := fs2server.NextSummonShape(s.TypeID)
				if !ok {
					sendTeamTip(a, hh.Cfg, "该灵兽没有可进化的造型")
					return
				}
				// 进化材料：稀有 50/珍品 100 凤凰之羽，连城 100 火凤之羽。
				item, alt := summonItemFeather, summonItemFeatherAlt
				amount := uint32(50)
				switch fs2server.SummonProp(next).Rarity {
				case 3:
					amount = 100
				case 4:
					item, alt, amount = summonItemFireFeather, summonItemFireFeatherAlt, 100
				}
				if !consumeSummonItem(a, hh.Cfg, item, alt, amount) {
					sendTeamTip(a, hh.Cfg, "重生材料不足。")
					return
				}
				oldType := s.TypeID
				s.TypeID = next
				fs2server.ApplySummonGrowth(s)
				// ApplySummonGrowth 内部会把 OldTypeID 设为当前 TypeID，这里覆盖回旧造型。
				s.OldTypeID = oldType
				log.Printf("summon: uid=%d 重生进化 id=%d %d→%d resid=%d", st.UID, id, oldType, next, s.Resid)
			}
			hh.reply(a, fnClientSummonJinhua, []interface{}{int32(id)})
			// 只有真正改过数据（id 命中）才补 406 刷新面板；
			// 缺失 id 的兜底路径只回 408，否则会多一帧破坏既有契约测试。
			if summonByID(st, id) != nil {
				hh.reply(a, fnClientSummonInfo, summonInfoValues(st, s))
				if kind == 1 {
					// 411 刷新涅槃进度条（use_feather_count）与下一次预览。
					hh.reply(a, fnClientSummonNiepanSectionInfo, []interface{}{
						int32(id), fs2server.SummonNiepanUsed(s),
						summonZZMaxMap(s), summonZZMaxMapPreview(s),
					})
				}
			}
		}, true
	}}

	// 443 summon_lianyao [id] → 重随资质/慧根（不低于上限 80%），扣炼妖石 1 个，回 406。
	//
	// 旧实现是「Grade+=1 + 重算属性」，既不改资质也不扣材料（反馈第 3 条）。
	// 炼妖不应提升等级——等级只由经验成长。
	reg["rpc_server_summon_lianyao"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			if s := summonByID(st, id); s != nil {
				if err := ConsumeItem(a, hh.Cfg, summonItemLianyao, summonLianyaoCost); err != nil {
					itemUseTip(a, hh.Cfg, "炼妖石不足，无法炼妖。")
					hh.reply(a, fnClientSummonInfo, summonInfoValues(st, s))
					return
				}
				fs2server.RerollSummonTalentForLianyao(s, false)
				s.Lianyao += summonLianyaoCost
				// 活动面板「灵兽炼妖」每次炼妖计 1 次。
				fs2server.AddActivityDaily(st, fs2server.ActivitySummonLianyao, 1)
				// 回 427（v_talent）而不是 406：客户端靠它把新资质写进 iZZ*_tmp
				// 并打开「炼妖确认」面板做新旧对比（net/summon.lua:521）。
				// 这里不能同时推 406——否则客户端正式字段先被改成新值，
				// 对比面板的旧值/新值会变成一样，玩家看到"没有变化"。
				hh.reply(a, fnClientSummonVTalent, []interface{}{int32(id), summonTalentMap(s)})
				return
			}
			hh.reply(a, fnClientSummonInfo, summonInfoValues(st, summonOrPrimary(st, id)))
		}, true
	}}

	// 444 summon_mythic [summon_id, 占位] → 改 Rarity，回 410 的 0 参数纯 fid 帧。
	reg["rpc_server_summon_mythic"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		id, ok1 := summonArgID(args, 0)
		if !ok1 {
			return nil, false
		}
		if _, ok := summonArgID(args, 1); !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			if s := summonByID(st, id); s != nil {
				s.Rarity = summonMythicRarity // 待真机调：神话品级数值
			}
			hh.reply(a, fnClientSummonMythic, []interface{}{})
		}, true
	}}

	// 445 summon_niepan_section_info [summon_id] → 411 = id + 占位 + 2×struct69。
	reg["rpc_server_summon_niepan_section_info"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			s := summonOrPrimary(st, id)
			// cur 是当前资质上限（图鉴 max_zz_* × 成长档缩放），next 是成长档 +1
			// 后的上限；客户端把 cur 直接作为面板资质上限显示，并用两者对比画涅槃进度。
			cur := summonZZMaxMap(s)
			next := summonZZMaxMapPreview(s)
			used := fs2server.SummonNiepanUsed(s)
			hh.reply(a, fnClientSummonNiepanSectionInfo, []interface{}{
				int32(id), used, cur, next,
			})
		}, true
	}}

	// 446 summon_pawn [summon_id] → 回 416 pawninfo（struct63）。
	reg["rpc_server_summon_pawn"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			s := summonByID(st, id)
			if s == nil {
				return
			}
			// 存入仓库：Pos 置 0（0 = 仓库态，见 state.go 的 Pos 语义）。
			// 客户端靠回包分流：415 pawndel 把它从携带列表删掉，
			// 416 pawninfo 再把它放进仓库列表（character.set_storage_summon_prop）。
			if st.FightSummonID == s.SummonID {
				st.FightSummonID = 0
				hh.reply(a, fnClientSetSummonFight, []interface{}{int32(0)})
			}
			s.Pos = 0
			hh.reply(a, fnClientSummonPawndel, []interface{}{int32(id)})
			hh.reply(a, fnClientSummonPawninfo, []interface{}{
				summonStructMap(st, s), summonSkillMap(s),
			})
			log.Printf("summon: uid=%d 存入仓库 id=%d", st.UID, id)
		}, true
	}}

	// 447 summon_pawnlist [0 参] → 回 413 容量帧（②修复：战斗开始时错误弹出
	// 灵兽寄存菜单）。旧实现回 414 pawn_panel——rpc_client_summon_pawn_panel
	// 客户端无条件 panel.open；而 summon_storage_panel.init（面板每次创建时）
	// 会发 447，get_panel 是惰性创建（context2.lua.dec:1982，不带 only_get 就
	// new+init），home_mgr.leave 关面板时先 get_panel 再 close——创建瞬间发
	// 447，服务端回 414 又把刚创建的面板打开，表现成"离开家园/战斗开始时
	// 寄存菜单凭空弹出"。寄存列表数据由面板 init 自取本地
	// （get_storage_summon_prop_list），447 只需回容量（413 只 set_capacity，
	// 不触发 open；容量 4 = 面板 _capactiy 默认值）。
	reg["rpc_server_summon_pawnlist"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			hh.reply(a, fnClientSummonPawnMaxamount, []interface{}{int32(4)})
		}, true
	}}

	// 448 summon_qinmi_info [summon_id] → 418 qinmi_info = id + int32 数组。
	reg["rpc_server_summon_qinmi_info"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			s := summonOrPrimary(st, id)
			hh.reply(a, fnClientSummonQinmiInfo, []interface{}{
				int32(id), []interface{}{int32(s.Qinmi)},
			})
		}, true
	}}

	// 449 summon_qinmi_set_wuxing [summon_id, wuxing:int32数组] → 回 418。
	// 五行与亲密值的换算没有配置依据，这里只确认请求并回当前快照（待真机调）。
	reg["rpc_server_summon_qinmi_set_wuxing"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		// 449 正常带 (summon_id, wuxing[])，截断包不能直接下标 args[1]。
		if len(args) < 2 {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			s := summonOrPrimary(st, id)
			hh.reply(a, fnClientSummonQinmiInfo, []interface{}{
				int32(id), []interface{}{int32(s.Qinmi)},
			})
		}, true
	}}

	// 450 summon_redeem [summon_id] → 取回典当灵兽，回 406。
	reg["rpc_server_summon_redeem"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			s := summonByID(st, id)
			if s == nil {
				return
			}
			// 从仓库取回：分配一个空闲携带栏位，再回 406 让客户端放进携带列表。
			s.Pos = nextFreeSummonPos(st, s.SummonID)
			hh.reply(a, fnClientSummonPawndel, []interface{}{int32(id)})
			hh.reply(a, fnClientSummonInfo, summonInfoValues(st, s))
			log.Printf("summon: uid=%d 从仓库取回 id=%d pos=%d", st.UID, id, s.Pos)
		}, true
	}}

	// 451 summon_rename [summon_id, name] → 改 Name，回 419 rename = id + name。
	reg["rpc_server_summon_rename"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		id, ok1 := summonArgID(args, 0)
		name, ok2 := summonArgString(args, 1)
		if !ok1 || !ok2 {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			if s := summonByID(st, id); s != nil {
				s.Name = name
			}
			hh.reply(a, fnClientSummonRename, []interface{}{int32(id), name})
		}, true
	}}

	// 452 summon_renew_egg [egg_id] → 回 412 蛋批量面板。
	reg["rpc_server_summon_renew_egg"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		eggID, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			hh.reply(a, fnClientSummonOpenEggPanel, []interface{}{
				int32(eggID), summonInfoTypeMap(primarySummon(st)), int32(0), int32(0),
			})
		}, true
	}}

	// 453 summon_ronghe [main_id, material_id, 占位] → 消耗材料宠、主宠加经验/境界，回 420。
	reg["rpc_server_summon_ronghe"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		mainID, ok1 := summonArgID(args, 0)
		materialID, ok2 := summonArgID(args, 1)
		if !ok1 || !ok2 {
			return nil, false
		}
		if _, ok := summonArgID(args, 2); !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			s := summonByID(st, mainID)
			if s == nil {
				return
			}
			// 融合前先算出「副宠有、主宠没有」的技能（主宠可领悟的集合）。
			// 必须在删除副宠之前取，删完就查不到了。
			var learnable []string
			if m := summonByID(st, materialID); m != nil && materialID != mainID {
				learnable = summonFuseLearnable(s, m)
			}
			if i := summonIndexOf(st, materialID); i >= 0 && materialID != mainID {
				st.Summons = append(st.Summons[:i], st.Summons[i+1:]...)
				s = summonByID(st, mainID) // 删除可能移动了切片下标
			}
			if s == nil {
				hh.reply(a, fnClientSummonRongheRes, []interface{}{[]interface{}{}})
				return
			}
			s.Exp += summonRongheExpGain // 待真机调
			s.Grade += summonLianyaoGrade
			s.Lianyao++
			// 技能融合：从可领悟集合里**随机合并 0~3 个**（用户决策 2026-12-07）。
			// 原版由客户端展示「副宠有、主宠没有」的全部技能，服务端落库时再随机取。
			// 这一步是 SkillLib 唯一的增长途径 —— 不做的话所有技能永远 lock=true，
			// 右键「花元宝领悟」与「激活」按钮都会因为"未学会"而不可用。
			merged := summonFusePickSkills(learnable, 3)
			if len(merged) > 0 {
				s.SkillLib = append(s.SkillLib, merged...)
			}
			fs2server.ApplySummonGrowth(s)
			log.Printf("summon: uid=%d 融合 main=%d material=%d 可领悟=%d 实合并=%v",
				st.UID, mainID, materialID, len(learnable), merged)
			hh.reply(a, fnClientSummonRongheRes, []interface{}{[]interface{}{}})
			hh.reply(a, fnClientSummonInfo, summonInfoValues(st, s))
		}, true
	}}

	// 454 summon_ronghe_shoulong [main_id, material_id, 占位] → 回 420。
	reg["rpc_server_summon_ronghe_shoulong"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		mainID, ok1 := summonArgID(args, 0)
		materialID, ok2 := summonArgID(args, 1)
		if !ok1 || !ok2 {
			return nil, false
		}
		if _, ok := summonArgID(args, 2); !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			if s := summonByID(st, mainID); s != nil {
				if i := summonIndexOf(st, materialID); i >= 0 && materialID != mainID {
					st.Summons = append(st.Summons[:i], st.Summons[i+1:]...)
				}
				// 兽龙融合的具体产出需要配置表，先只确认（待真机调）。
			}
			hh.reply(a, fnClientSummonRongheRes, []interface{}{[]interface{}{}})
		}, true
	}}

	// 455 summon_shoulong_info [shoulong_id] → 421 = id + typeid + struct66。
	reg["rpc_server_summon_shoulong_info"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			s := summonOrPrimary(st, id)
			hh.reply(a, fnClientSummonShoulongInfo, []interface{}{
				int32(id), int32(s.TypeID), summonSkillMap(s),
			})
		}, true
	}}

	// 456 summon_shoulong_skills [shoulong_id] → 422 = id + string 数组。
	reg["rpc_server_summon_shoulong_skills"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			s := summonOrPrimary(st, id)
			hh.reply(a, fnClientSummonShoulongSkills, []interface{}{
				int32(id), stringsToIfaces(s.Skills),
			})
		}, true
	}}

	// 457 summon_skills [summon_id] → 423 summon_skills = id + struct66。
	reg["rpc_server_summon_skills"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			s := summonOrPrimary(st, id)
			hh.reply(a, fnClientSummonSkills, []interface{}{int32(id), summonSkillMap(s)})
		}, true
	}}

	// 458 summon_start_super_lianyao [summon_id] → 426 = id + struct65。
	reg["rpc_server_summon_start_super_lianyao"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			s := summonOrPrimary(st, id)
			hh.reply(a, fnClientSummonVSuperLianyaoTalent, []interface{}{
				int32(id), summonTalentMap(s),
			})
		}, true
	}}

	// 459 summon_super_lianyao [summon_id, lock_set] → 高级炼妖：扣炼妖石 30 个，
	// 已达上限的属性保持原值（自动锁定），其余项重随，回 406。
	//
	// 第二个参数是客户端手动锁定的**属性名数组**（`lock_set`），不是天赋技能名。
	// 旧实现把它 append 进 TalentSkills，既污染技能表又完全没用上锁定语义
	// （反馈第 3 条"锁定数组错配"）。按用户口径改为服务端自动锁定已满属性。
	reg["rpc_server_summon_super_lianyao"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			if s := summonByID(st, id); s != nil {
				if err := ConsumeItem(a, hh.Cfg, summonItemLianyao, summonSuperCost); err != nil {
					itemUseTip(a, hh.Cfg, "炼妖石不足，无法高级炼妖。")
					hh.reply(a, fnClientSummonInfo, summonInfoValues(st, s))
					return
				}
				fs2server.RerollSummonTalentForLianyao(s, true)
				s.Lianyao += summonSuperCost
				// 回 426（v_super_lianyao_talent）：客户端写 iZZ*_tmp 并执行
				// on_finish_lianyao 刷新对比面板（net/summon.lua:812）。
				hh.reply(a, fnClientSummonVSuperLianyaoTalent, []interface{}{int32(id), summonTalentMap(s)})
				return
			}
			hh.reply(a, fnClientSummonInfo, summonInfoValues(st, summonOrPrimary(st, id)))
		}, true
	}}

	// 460 summon_super_talent_confirm [summon_id, session] → 回 425 + 406。
	//
	// 高级炼妖的新资质已在 459 落库；确认面板点「替换」时：
	//   425 rpc_client_summon_talent  → 把 iZZ*/iInit* 正式字段写成新值；
	//   406 rpc_client_summon_info    → 刷新 att/spe/def/maxhp 等派生属性。
	// 旧实现回 426（tmp 包），正式字段永远不会更新，表现为"替换不生效"。
	reg["rpc_server_summon_super_talent_confirm"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		id, ok1 := summonArgID(args, 0)
		if !ok1 {
			return nil, false
		}
		if _, ok := summonArgID(args, 1); !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			s := summonOrPrimary(st, id)
			hh.reply(a, fnClientSummonTalent, []interface{}{int32(id), summonTalentMap(s)})
			hh.reply(a, fnClientSummonInfo, summonInfoValues(st, s))
		}, true
	}}

	// 461 summon_swap [id1, id2]（实例 id，不是栏位）→ 交换 Pos，回两帧 406。
	reg["rpc_server_summon_swap"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		id1, ok1 := summonArgID(args, 0)
		id2, ok2 := summonArgID(args, 1)
		if !ok1 || !ok2 || id1 == 0 || id2 == 0 {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			i, j := summonIndexOf(st, id1), summonIndexOf(st, id2)
			if i >= 0 && j >= 0 {
				st.Summons[i].Pos, st.Summons[j].Pos = st.Summons[j].Pos, st.Summons[i].Pos
			}
			// 两端都要刷新，客户端按实例缓存整张 summon_t；
			// 缺失的实例回空快照，避免面板停在等待应答。
			hh.reply(a, fnClientSummonInfo, summonInfoValues(st, summonOrPrimary(st, id1)))
			hh.reply(a, fnClientSummonInfo, summonInfoValues(st, summonOrPrimary(st, id2)))
		}, true
	}}

	// 462 summon_talent [summon_id] → 425 = id + struct65。
	reg["rpc_server_summon_talent"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			s := summonOrPrimary(st, id)
			hh.reply(a, fnClientSummonTalent, []interface{}{int32(id), summonTalentMap(s)})
		}, true
	}}

	// 463 summon_talent_confirm [summon_id, session] → 回 425 + 406。
	//
	// 普通炼妖的新资质已在 443 落库；确认面板点「替换」时：
	//   425 → 写正式资质字段（iZZ*/iInit*）；
	//   406 → 刷新派生属性（att/spe/def/maxhp）。
	reg["rpc_server_summon_talent_confirm"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		id, ok1 := summonArgID(args, 0)
		if !ok1 {
			return nil, false
		}
		if _, ok := summonArgID(args, 1); !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			s := summonOrPrimary(st, id)
			hh.reply(a, fnClientSummonTalent, []interface{}{int32(id), summonTalentMap(s)})
			hh.reply(a, fnClientSummonInfo, summonInfoValues(st, s))
		}, true
	}}

	// 464 summon_wield_skill [summon_id, action, skill_name, slot] → 回 423。
	//
	// 这是**灵兽技能面板**的协议，与人物技能/装备栏无关：协议名里的 wield 指
	// 「把技能装进灵兽的已激活栏（Skills，最多 5 格）」，UI 上就是「激活」与
	// 「取消激活」两个动作。封神2（is_fengshen2）实际加载的是
	// panel2/summon/summon_skill_panel_tmp.lua，四个调用点：
	//   :459  激活按钮     → (id, 1, base_id, 0)
	//   :550  取消激活     → (id, 0, base_id, 0)   ← 2026-12-08 用户报的正是这条
	//   :1149 变更面板取消 → (id, 0, base_id, 0)
	//   :1225 拖拽到指定栏 → (id, 1, base_id, idx)
	// 花 88 元宝领悟走的是另一条协议 465 yuanbao_active_skill（:520）。
	//
	// action: 0=取消激活，1=激活（装备进栏）；slot: 0=自动选空位，>0=指定栏位。
	// 旧实现把第 2 个参数当栏位，导致拖拽永远只写 Skills[1]、
	// 取消激活反而把技能装到 Skills[0]。
	//
	// 三个分支（装备/取消激活/拖拽）客户端传的都是 **base_id**（面板自己
	// 砍位得到的），而 Skills/SkillLib 存的是完整 id：所有匹配必须走
	// skillBaseMatch 归一（indexOfSkillBase / clearSkillSlotsByBase），
	// 任何一处用精确相等就会静默失效（2026-12-08「无法取消激活」即此）。
	reg["rpc_server_summon_wield_skill"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		id, ok1 := summonArgID(args, 0)
		action, ok2 := argInt32(args, 1)
		name, ok3 := summonArgString(args, 2)
		slot, ok4 := argInt32(args, 3)
		if !ok1 || !ok2 || !ok3 || !ok4 || slot < 0 {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			s := summonByID(st, id)
			if s == nil {
				hh.reply(a, fnClientSummonSkills, []interface{}{
					int32(id), summonSkillMap(summonOrPrimary(st, id)),
				})
				return
			}
			if action == 0 {
				// 取消激活：清空该技能占用的栏位。
				//
				// 客户端 unactive_skill（summon_skill_panel.lua:550）发的是
				// skill_info.base_id（如 "618"），而 Skills 存的是技能库里的**完整 id**
				// （如 "6183"）——旧实现 `v == name` 精确相等永远匹配不上，取消激活
				// 静默失败：日志照打「取消成功」，客户端重刷面板技能还在
				// （2026-12-08 用户报告「无法取消激活技能」）。
				// 与上面的装备路径同口径：按 base 归一匹配。
				cleared := clearSkillSlotsByBase(s.Skills, name)
				s.Skills = trimTrailingEmptySkills(s.Skills)
				if cleared == 0 {
					log.Printf("summon: uid=%d 取消激活未命中任何栏位 base=%s id=%d skills=%v",
						st.UID, name, id, s.Skills)
				} else {
					log.Printf("summon: uid=%d 取消激活技能 base=%s id=%d 清空栏位=%d", st.UID, name, id, cleared)
				}
				hh.reply(a, fnClientSummonSkills, []interface{}{int32(id), summonSkillMap(s)})
				if cleared > 0 {
					// 同上：状态真的变了才补 406，让属性区与实力值当场刷新。
					hh.reply(a, fnClientSummonInfo, summonInfoValues(st, s))
				}
				return
			}
			// 装备（"激活"按钮，免费）必须校验**已融合学会**：
			// 客户端 summon_skill_panel_3.lua.dec:441-451 在发 464 前已挡掉
			// lock==true 的技能，服务端不能无条件信任客户端 ——
			// 旧实现直接写 Skills[slot]，等于免费装备任意技能。
			libIdx := indexOfSkillBase(s.SkillLib, name)
			if libIdx < 0 {
				log.Printf("summon: uid=%d 装备技能被拒（未学会 %s）id=%d", st.UID, name, id)
				sendTeamTip(a, hh.Cfg, "您的灵兽还未融合学会该技能")
				hh.reply(a, fnClientSummonSkills, []interface{}{int32(id), summonSkillMap(s)})
				return
			}
			// 先归一到库内的 base（SkillLib 存 base），再按灵兽境界取完整 id：
			// tSkillList 不拼 "1"，客户端直接 string.sub(id,1,-2) 砍位反查，
			// 写入 base 会被砍成"61"（张冠李戴）或""（查不到）。
			// 取档失败时同样回退写库内原值，不阻断装备。
			full, ok := fs2server.SummonSkillFullIDAt(s.SkillLib[libIdx], summonJingjieOf(s))
			if !ok {
				log.Printf("summon: uid=%d 装备取档失败 base=%s 境界=%d，回退写库内原值 id=%d",
					st.UID, s.SkillLib[libIdx], summonJingjieOf(s), id)
				full = s.SkillLib[libIdx]
			}
			name = full
			// 孔位基准换算（**别再直接拿 slot 当下标**）：
			//
			// 客户端 summon_skill_panel.lua:1013 `skill_wnd.idx = i`，i 走 1..10，
			// 拖拽时把这个 1-based 孔位号原样发上来（:1225 `... , 1, base_id, idx`）；
			// 而 Skills 是 Go 切片，下发后 Lua 侧同样 1-based，于是
			//
			//	孔位 i  ↔  Go s.Skills[i-1]
			//
			// 旧实现 `target := int(slot)` 整体错一格：拖到孔位 1（缘生）会写进
			// Skills[1]，客户端就画在孔位 2 上 —— 2026-12-08 用户报告
			// 「拖到缘生孔，技能却落到别的境界孔位」。
			// 同一处基准错位也污染了上面的重复装备判定，改为比较换算后的下标。
			target := slotIndexFromClient(slot)
			if exist := indexOfSkillBase(s.Skills, name); exist >= 0 && (target < 0 || exist != target) {
				sendTeamTip(a, hh.Cfg, "该技能已经装备在其他栏位")
				hh.reply(a, fnClientSummonSkills, []interface{}{int32(id), summonSkillMap(s)})
				return
			}
			if target < 0 {
				// 未指定栏位（替换按钮 :459、465 元宝激活）：找第一个空位，没有就追加。
				for i, v := range s.Skills {
					if v == "" {
						target = i
						break
					}
				}
				if target < 0 {
					target = len(s.Skills)
				}
			}
			for len(s.Skills) <= target {
				s.Skills = append(s.Skills, "")
			}
			// name 已在上方归一为技能库里的实际值（完整 id，含等级档），
			// 与 465 激活写入、卸下匹配同一口径。
			s.Skills[target] = name
			// 裁掉尾部空栏位：反复拖拽/取消会留下成串空串，Skills 越积越长；
			// 尾部空串对客户端无信息量（skill_list[i] 为空即渲染「未开启」）。
			s.Skills = trimTrailingEmptySkills(s.Skills)
			log.Printf("summon: uid=%d 装备技能 %s slot=%d→下标%d id=%d", st.UID, name, slot, target, id)
			hh.reply(a, fnClientSummonSkills, []interface{}{int32(id), summonSkillMap(s)})
			// 装备成功同样要刷属性区/实力（否则拖上技能后数值不动）。
			hh.reply(a, fnClientSummonInfo, summonInfoValues(st, s))
		}, true
	}}

	// 465 summon_yuanbao_active_skill [summon_id, skill_name] → 加技能库，回 423。
	// 元宝消耗单价没有配置依据，先不扣元宝（待真机调）。
	// 465 summon_yuanbao_active_skill [summon_id, base_id, 0] → 423 summon_skills。
	//
	// 原版权威规则（panel/summon/summon_skill_panel_3.lua.dec:489-536）：
	//   - 技能 lock==true = 灵兽**还没融合学会**，客户端直接拦下不让点；
	//   - lock==false（已在 SkillLib）= 可以花 88 元宝「领悟」；
	//   - 已激活再点 = 取消激活（不返还元宝）。
	// 旧实现把传入的名字直接 append 进 SkillLib，等于花 0 元宝凭空学会任意技能。
	reg["rpc_server_summon_yuanbao_active_skill"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		id, ok1 := summonArgID(args, 0)
		baseID, ok2 := summonArgString(args, 1)
		if !ok1 || !ok2 || baseID == "" {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			hh.handleActiveSkill(a, id, baseID)
		}, true
	}}

	// 466 use_shoulong [item_id]：打开兽笼 → 随机获得一只同种族灵兽。
	reg["rpc_server_use_shoulong"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			openShoulong(st, a, hh, int32(id))
		}, true
	}}

	for name, h := range reg {
		fi := cfg.ByName(name)
		if fi == nil {
			log.Printf("summon: rpc.cfg 缺 %s", name)
			continue
		}
		dispatch[fi.ID] = h
	}
}

// openShoulong 按兽笼种族随机开出一只灵兽（资质/境界/技能随配置），并扣掉一个兽笼。
func openShoulong(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler, itemID int32) {
	if st == nil || st.Items == nil {
		return
	}
	cType := lookupItemType(st, itemID)
	if rule, ok := fs2server.RuleForItem(cType); !ok || rule.Effect != "shoulong" {
		// 非确认型 / 非兽笼（含异常或测试 id）：回空提示，保持旧行为不让客户端卡住。
		hh.reply(a, fnClientUseShoulong, []interface{}{itemID, ""})
		return
	}
	sc, ok := fs2server.ShoulongItem(cType)
	if !ok {
		hh.reply(a, fnClientUseShoulong, []interface{}{itemID, ""})
		return
	}
	if st.Items[cType] == 0 {
		return
	}
	// 用户口径（2026-12-10）：种族固定、类型(攻/法/血/敏)随机、造型按兽笼品质档。
	// 因此只按 race + rarity 筛选，**不限制境界**——否则同品质下 type/造型会被
	// 锁死成单个 typeid，做不到"类型随机"。
	ids := fs2server.SummonTypeIDs(sc.Race, 0, sc.Rarity)
	if len(ids) == 0 {
		// 该种族/品质缺配置时退回同种族任意品质（至少保证种族正确），
		// 仍无结果才允许全图鉴兜底；两种情况都留日志便于补数据。
		ids = fs2server.SummonTypeIDs(sc.Race, 0, 0)
		if len(ids) > 0 {
			log.Printf("summon: 兽笼组合缺配置 uid=%d cType=%s race=%s rarity=%d，退回同种族随机",
				st.UID, cType, sc.Race, sc.Rarity)
		}
	}
	if len(ids) == 0 {
		log.Printf("summon: 开兽笼失败 uid=%d cType=%s race=%s rarity=%d 无可用灵兽配置",
			st.UID, cType, sc.Race, sc.Rarity)
		return
	}
	typeID := ids[rand.Intn(len(ids))]
	sum := fs2server.NewSummonInstance(nextSummonID(st), typeID)
	if sc.Grow >= 1 && sc.Grow <= fs2server.SummonGrowMax {
		sum.Grow = sc.Grow
	}
	// 等级/技能上限一律按灵兽自身境界（图鉴 jingjie）：
	// 兽笼编号的境界位只是笼子档位，随机池不限境界，物种境界可能更高
	//（例如旋照笼开出灵虚雪人）。物种/等级/技能三者必须同源，
	// 否则会出现"91 级灵虚灵兽只有旋照技能分类"（2026-12-11 用户报告）。
	skillCap := fs2server.SummonProp(typeID).Jingjie
	if skillCap == 0 {
		skillCap = sc.Jingjie
	}
	if skillCap == 0 {
		skillCap = 1
	}
	sum.Grade = fs2server.SummonGradeByJingjie(skillCap)
	// 兽笼成长档确定后重洗资质：客户端资质上限 = max_zz_* × (grow×0.1+0.7)，
	// 默认 Grow=1 的上限（×0.8）不能套到珍品（×1.0）灵兽上。
	fs2server.RerollSummonTalent(&sum)
	// 技能（2026-12-10 用户规则）：境界只限制技能激活——
	// 不到境界的技能不激活（旋照笼不会带筑基技能，筑基笼可带旋照+筑基），
	// 所有可学技能随机激活，激活数 ≤ 可学习总数 50%，且不超过已激活栏 5 格。
	// 技能库收全量（1..5），宝宝升级到更高境界后仍可继续学习。
	sum.Skills, sum.SkillLib, sum.TalentSkills = fs2server.SummonSkillSetRandom(sum.TypeID, skillCap)
	sum.Pos = int32(len(st.Summons) + 1)
	st.Summons = append(st.Summons, sum)

	hh.reply(a, "rpc_client_summon_info", fs2server.BuildSummonInfoValuesWith(st, &sum))
	if st.FightSummonID == 0 {
		st.FightSummonID = sum.SummonID
		hh.reply(a, fnClientSetSummonFight, []interface{}{int32(sum.SummonID)})
	}
	if st.ItemInst == nil {
		st.ItemInst = map[string]uint32{}
	}
	// 扣兽笼：走 BagStacks 权威模型 + 优先扣玩家点的那格。
	// 旧实现直接改 st.Items/st.ItemInst 兼容字段——与 BagStacks 脱节（多笼多堆时
	// 367 删的是 ItemInst 单值，玩家点的那格不动），2026-12-08 与宝盒同批修正。
	if err := ConsumeItemPrefer(a, hh.Cfg, cType, 1, preferToUint(itemID)); err != nil {
		log.Printf("summon: uid=%d 扣兽笼失败 cType=%s: %v", st.UID, cType, err)
	}
	log.Printf("summon: 开兽笼 uid=%d cType=%s race=%s rarity=%d typeid=%d grade=%d",
		st.UID, cType, sc.Race, sc.Rarity, typeID, sum.Grade)
}

// skillBaseMatch 判断列表元素 v 是否属于 baseID：完全相同，或长度恰好多 1 且
// 以其为前缀（"6183" 属于 base "618"，"618" 也自匹配）。
//
// 客户端在面板上把完整 id 砍掉最后一位还原 base 再回传（summon_skill_panel.lua
// 的 skill_info.base_id），而服务端存的是完整 id，两侧形态天然差一位；不能用裸
// HasPrefix —— 否则 "111" 会误匹配 "1110101"。空元素不参与匹配（464 卸下后栏位
// 置空串，不能被当成命中）。
func skillBaseMatch(v, baseID string) bool {
	if v == "" || baseID == "" {
		return false
	}
	return v == baseID || (len(v) == len(baseID)+1 && strings.HasPrefix(v, baseID))
}

// indexOfSkillBase 在技能 id 列表里按 base_id 定位。
//
// 技能 id 形如 base_id + 1 位等级档（如 "618" + "3" = "6183"），而客户端传的
// 是 base_id，匹配规则见 skillBaseMatch。
func indexOfSkillBase(list []string, baseID string) int {
	for i, v := range list {
		if skillBaseMatch(v, baseID) {
			return i
		}
	}
	return -1
}

// clearSkillSlotsByBase 按 base 归一清空 list 里所有命中栏位，返回清掉的数量。
// 置空串而不是压缩切片：栏位号是客户端面板的下标，删元素会让后面的技能整体错位。
func clearSkillSlotsByBase(list []string, baseID string) int {
	n := 0
	for i, v := range list {
		if skillBaseMatch(v, baseID) {
			list[i] = ""
			n++
		}
	}
	return n
}

// slotIndexFromClient 把客户端孔位序号（1..10）换算成 Skills 切片下标（0..9）。
//
// 客户端 summon_skill_panel.lua:1013 `skill_wnd.idx = i`（i 走 1..10），拖拽时
// 原样发上来（:1225）；Skills 下发后 Lua 侧也是 1-based，所以孔位 i ↔ Skills[i-1]。
// slot == 0 表示「未指定栏位」（替换按钮 :459、465），返回 -1 由调用方自选空位。
func slotIndexFromClient(slot int32) int {
	if slot <= 0 {
		return -1
	}
	return int(slot) - 1
}

// trimTrailingEmptySkills 裁掉尾部空栏位。
// 取消激活是置空串而非删元素（保栏位号），反复操作会在尾部留下成串空串；
// 尾部空串对客户端无信息量（skill_list[i] 为空即渲染「未开启」）。
func trimTrailingEmptySkills(list []string) []string {
	for len(list) > 0 && list[len(list)-1] == "" {
		list = list[:len(list)-1]
	}
	return list
}

// summonJingjieOf 取灵兽境界，脏值（=0）时按等级重算——与 Normalize 同一口径。
func summonJingjieOf(s *fs2server.SummonInstance) uint32 {
	if s == nil {
		return 1
	}
	if s.Jingjie > 0 {
		return s.Jingjie
	}
	return fs2server.SummonJingjieByGrade(s.Grade)
}

// handleActiveSkill 是 465 的业务实现（抽出来便于单测）。
//
// 流程（对齐客户端 summon_skill_panel_3）：
//  1. 已激活 → 取消激活（元宝不返还）
//  2. 未在 SkillLib → 拒绝（客户端 lock==true 的语义）
//  3. 元宝不足 88 → 拒绝
//  4. 扣 88，加入 Skills（存技能库里的完整 id，不存客户端传来的 base）
func (h summonHandler) handleActiveSkill(a *fs2server.PlayerActor, id uint32, baseID string) {
	if a == nil || a.State == nil || id == 0 || baseID == "" {
		return
	}
	st := a.State
	// 与 453 summon_talent 同口径：id 查不到时回落到主灵兽（summonOrPrimary 永不返回 nil）。
	s := summonOrPrimary(st, id)
	if s == nil {
		return
	}
	// 约定：id 缺失也要回一帧 423（TestSummonMissingIDStillReplies）。
	// 但"未学会/元宝不足"要走 387 提示，所以只在灵兽真的不存在时才静默回 423。
	if summonByID(st, id) == nil {
		h.reply(a, fnClientSummonSkills, []interface{}{int32(id), summonSkillMap(s)})
		return
	}

	// 1) 已激活 → 取消激活。
	//
	// 与 464 取消激活同一口径：走 clearSkillSlotsByBase 按 base 归一**置空栏位**，
	// 不再 append 删元素。旧写法会让后面的技能整体前移一格——客户端
	// summon_skill_change_panel.update_skill 是按 skill_list[i] 的下标渲染栏位的，
	// 压缩数组等于把所有后续技能挪位，拖拽指定栏位（slot=idx）的语义也就乱了。
	if cleared := clearSkillSlotsByBase(s.Skills, baseID); cleared > 0 {
		h.reply(a, fnClientSummonSkills, []interface{}{int32(id), summonSkillMap(s)})
		// 属性区与实力值刷新：客户端 423 handler 只更新技能三数组，不会反过来
		// 请求 406，灵兽主面板也不请求（只靠服务端推）——不补这一帧，
		// 玩家取消激活后属性/实力仍停在旧值。
		h.reply(a, fnClientSummonInfo, summonInfoValues(st, s))
		log.Printf("summon: uid=%d 取消激活技能 base=%s id=%d 清空栏位=%d", st.UID, baseID, id, cleared)
		return
	}

	// 2) 未学会（不在 SkillLib）→ 拒绝。
	//
	// SkillLib 存的是 base（客户端 net/summon.lua:116 会拼 "1"），与客户端传来的
	// skill_info.base_id 同形态，因此这里本质是精确命中；indexOfSkillBase 的
	// 归一只是兼容旧存档把完整 id 放进库里的情况。
	libIdx := indexOfSkillBase(s.SkillLib, baseID)
	if libIdx < 0 {
		log.Printf("summon: uid=%d 激活被拒（未学会 %s）id=%d", st.UID, baseID, id)
		sendTeamTip(a, h.Cfg, "您的灵兽还未融合学会该技能")
		return
	}

	// 3) 元宝校验
	if st.Yuanbao < summonActiveSkillCost {
		log.Printf("summon: uid=%d 激活被拒（元宝 %d < %d）", st.UID, st.Yuanbao, summonActiveSkillCost)
		sendTeamTip(a, h.Cfg, fmt.Sprintf("身上元宝不足%d", summonActiveSkillCost))
		return
	}

	// 归一到库内的 base：客户端正常传 skill_info.base_id，但旧存档/旧入口
	// 可能传完整 id，两者都要能取到同一个档。
	libBase := s.SkillLib[libIdx]
	// 4) 扣款 + 激活：写入**按灵兽境界取档的完整 id**（如 "6183"）。
	//
	// SkillLib 存的是 base（客户端会拼 "1"），所以不能直接拿库内值入库；
	// 而 tSkillList 不拼 "1"，客户端直接 string.sub(id,1,-2) 砍位反查，
	// 存 base 会被砍成 "61"（张冠李戴）或 ""（查不到）。
	//
	// 配置里查不到该 base（历史脏数据、非宠物技族）时**回退写库内原值**：
	// 面板显示可能错位，但远好于把玩家卡成「点不动」（取档失败不该吞掉
	// 一次已付费的激活）。
	full, ok := fs2server.SummonSkillFullIDAt(libBase, summonJingjieOf(s))
	if !ok {
		log.Printf("summon: uid=%d 激活取档失败 base=%s 境界=%d，回退写库内原值 id=%d",
			st.UID, libBase, summonJingjieOf(s), id)
		full = libBase
	}
	st.Yuanbao -= summonActiveSkillCost
	s.Skills = append(s.Skills, full)
	h.reply(a, fnClientSummonSkills, []interface{}{int32(id), summonSkillMap(s)})
	h.reply(a, fnClientSummonInfo, summonInfoValues(st, s))
	log.Printf("summon: uid=%d 激活技能 base=%s -> %s id=%d 剩余元宝 %d", st.UID, baseID, full, id, st.Yuanbao)
}

// nextFreeSummonPos 返回 1..maxPos 中第一个未被占用的携带栏位。
// 跳过 self（正在取回的这只，它当前 Pos 可能还是 0）与仓库态（Pos<=0）。
func nextFreeSummonPos(st *fs2server.PlayerState, self uint32) int32 {
	if st == nil {
		return 1
	}
	used := map[int32]bool{}
	maxPos := int32(0)
	for i := range st.Summons {
		s := &st.Summons[i]
		if s == nil || s.SummonID == self || s.Pos <= 0 {
			continue
		}
		used[s.Pos] = true
		if s.Pos > maxPos {
			maxPos = s.Pos
		}
	}
	for p := int32(1); p <= maxPos; p++ {
		if !used[p] {
			return p
		}
	}
	return maxPos + 1
}

// summonZZMaxMapPreview 返回「成长档 +1」后的资质上限快照（涅槃预览用），不修改原实例。
func summonZZMaxMapPreview(s *fs2server.SummonInstance) map[string]interface{} {
	if s == nil {
		return summonZZMaxMap(nil)
	}
	cp := *s
	if cp.Grow < fs2server.SummonGrowMax {
		cp.Grow++
	}
	return summonZZMaxMap(&cp)
}

// summonFuseLearnable 返回「副宠有、主宠没有」的技能（主宠融合后可领悟的集合）。
//
// 口径直接对齐客户端 summon_fuse_panel_2.lua.dec:397-423 的 get_active_skill_list：
// 遍历副宠 SkillLib，凡主宠 SkillLib 里没有的就纳入。
// 该集合为空时客户端会把该副宠置灰（"没有可领悟的技能"），
// 所以服务端也应在为空时拒绝融合，避免白吃一只灵兽。
func summonFuseLearnable(main, material *fs2server.SummonInstance) []string {
	if main == nil || material == nil {
		return nil
	}
	owned := make(map[string]bool, len(main.SkillLib))
	for _, id := range main.SkillLib {
		owned[id] = true
	}
	out := make([]string, 0, len(material.SkillLib))
	for _, id := range material.SkillLib {
		if id == "" || owned[id] {
			continue
		}
		owned[id] = true // 副宠内部去重
		out = append(out, id)
	}
	return out
}

// summonFusePickSkills 从候选里随机取最多 max 个（用户决策：随机合并 0~3 个）。
// 取 0 个是合法结果 —— 理解为"这次融合没领悟到技能"。
// 传入 rng 为 nil 时用全局随机源。
func summonFusePickSkills(candidates []string, max int) []string {
	if len(candidates) == 0 || max <= 0 {
		return nil
	}
	pool := append([]string(nil), candidates...)
	// 洗牌后取前 n 个：Fisher-Yates，避免依赖 sort 的稳定性。
	for i := len(pool) - 1; i > 0; i-- {
		j := rand.Intn(i + 1)
		pool[i], pool[j] = pool[j], pool[i]
	}
	n := rand.Intn(max + 1) // 0..max
	if n > len(pool) {
		n = len(pool)
	}
	if n == 0 {
		return nil
	}
	return pool[:n]
}
