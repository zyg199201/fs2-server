package handlers

import (
	"fmt"
	proto "fs2server/internal/protocol"
	summonpkg "fs2server/internal/summon"
	"log"
	"sort"
	"strings"

	"fs2server"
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
	fnClientSummonPos                 = "rpc_client_summon_pos"          // 417
	fnClientSummonTakeMaxsize         = "rpc_client_summon_take_maxsize" // 424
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

	// 融合材料：普通融合扣融合石，高级融合扣高级融合石（保底领悟 1 个技能）。
	summonItemFuseStone    = "ZH00007"
	summonItemFuseStoneAdv = "ZH00068"

	// 炼妖：普通 1 个 / 高级 30 个炼妖石（客户端面板同口径），炼妖值封顶 1000。
	summonItemLianyao = "ZH00004" // 炼妖石
	summonLianyaoCost = 1         // 普通炼妖消耗
	summonSuperCost   = 30        // 高级炼妖消耗
	summonLianyaoCap  = 1000      // 炼妖值显示上限（客户端 max_lianyao）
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

// paySummonFuseStone 融合扣材料：普通扣融合石 ZH00007，高级扣高级融合石 ZH00068。
// 客户端只做「购买/余量」预检，真正扣减在服务端。
func paySummonFuseStone(a *fs2server.PlayerActor, cfg *proto.RpcConfig, adv bool) bool {
	item := summonItemFuseStone
	tip := "融合石不足"
	if adv {
		item = summonItemFuseStoneAdv
		tip = "高级融合石不足"
	}
	if a == nil || a.State == nil || a.State.Items[item] == 0 {
		sendTeamTip(a, cfg, tip)
		return false
	}
	if err := ConsumeItem(a, cfg, item, 1); err != nil {
		sendTeamTip(a, cfg, tip)
		return false
	}
	return true
}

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
	parse   func(args []interface{}) (summonMutate, bool)
	op      string
	minArgs int
	maxArgs int
}

func (h summonC2S) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.parse == nil {
		return
	}
	if h.op != "" && !guardArgCount(a, h.op, args, h.minArgs, h.maxArgs) {
		return
	}
	fn, ok := h.parse(args)
	if !ok {
		reject(a, h.op, "invalid argument type or range")
		return
	}
	h.enqueue(a, fn)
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

// applySummonTalentDraft 把炼妖草稿写回灵兽实例（463/460 确认「替换」时）。
//
// 草稿是一次性的：无论是否命中都清空，避免下一次确认误用旧值。
// 玩家关掉确认面板时不会走到这里，草稿随内存丢弃——与客户端
// 「关闭会导致新属性无法保存」的提示一致。
func applySummonTalentDraft(st *fs2server.PlayerState, id uint32) {
	if st == nil {
		return
	}
	d := st.SummonTalentDraft
	fs2server.SetSummonTalentDraft(st, nil)
	if d == nil || d.SummonID != id {
		return
	}
	if s := summonByID(st, id); s != nil {
		d.ApplyTo(s)
		log.Printf("summon: uid=%d 炼妖确认替换 id=%d（高级=%v）", st.UID, id, d.LockAtMax)
	}
}

// summonTalentBase 返回一次炼妖的随机基准：同宠草稿（面板当前显示值）优先，
// 没有草稿时用正式实例。
//
// 为什么必须以草稿为基准：玩家可能把某项刷到上限（如速度 181）、点了锁，
// 但还没点「替换」；若服务端仍从正式值 164 重随，锁定项"保持"的就是 164，
// 等于把面板上的 181 刷回去了（真机「锁了还是随机」）。
// 以草稿为基准后，锁定项保持的就是玩家在面板上看到的那个数。
// 返回副本，不会改到存档。
func summonTalentBase(st *fs2server.PlayerState, s *fs2server.SummonInstance) fs2server.SummonInstance {
	if st != nil && st.SummonTalentDraft != nil && st.SummonTalentDraft.SummonID == s.SummonID {
		return st.SummonTalentDraft.Preview(s)
	}
	return *s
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
	cfg := summonpkg.SummonProp(0)
	grow := uint32(1)
	if s != nil {
		cfg = summonpkg.SummonProp(s.TypeID)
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

// eggInfoMap struct71（蛋候选）：客户端按 iGrow 显示品质标题、按 iSummonType 取图鉴、
// 按 aSkill 显示技能图标。
func eggInfoMap(roll *fs2server.ShoulongRoll) map[string]interface{} {
	if roll == nil {
		roll = &fs2server.ShoulongRoll{}
	}
	return map[string]interface{}{
		"iSummonType": int32(roll.TypeID),
		"iGrow":       int32(roll.Grow),
		"iAttrRate":   int32(0),
		"iIniRate":    int32(0),
		"aSkill":      stringsToIfaces(roll.Skills),
	}
}

// itemCType 按背包实例 id 取 cType（找不到返回空串）。
func itemCType(st *fs2server.PlayerState, instID uint32) string {
	if _, ref, found := bagCurrentRef(st, instID); found {
		return ref.CType
	}
	return ""
}

// grantEggSummon 按蛋候选创建灵兽：上限校验 → 加入 → 回 406。失败返回 nil。
func grantEggSummon(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler,
	roll fs2server.ShoulongRoll) *fs2server.SummonInstance {
	if !fs2server.CanAddSummon(st) {
		sendTeamTip(a, hh.Cfg, "灵兽栏已满")
		return nil
	}
	sum := fs2server.NewSummonInstance(nextSummonID(st), roll.TypeID)
	sum.Grow = roll.Grow
	// 与兽笼一致：蛋开出的灵兽同样是 1 级初始宝宝（用户口径 2026-12-13）。
	sum.Grade = 1
	fs2server.RerollSummonTalent(&sum)
	sum.Skills, sum.SkillLib, sum.TalentSkills = roll.Skills, roll.SkillLib, roll.TalentSkills
	sum.Pos = nextFreeSummonPos(st, sum.SummonID)
	fs2server.AppendSummon(st, sum)
	s := &st.Summons[len(st.Summons)-1]
	hh.reply(a, fnClientSummonInfo, summonInfoValues(st, s))
	if st.FightSummonID == 0 {
		fs2server.SetFightSummonID(st, s.SummonID)
		hh.reply(a, fnClientSetSummonFight, []interface{}{int32(s.SummonID)})
	}
	return s
}

// otherSummonInfoValues 是 S2C 394 的 9 个上线值（arg_count=10）。
func otherSummonInfoValues(st *fs2server.PlayerState, otherUID uint32, s *fs2server.SummonInstance) []interface{} {
	return []interface{}{
		summonStructMap(st, s),
		summonElementMap(st, s),
		summonTalentMap(s),
		summonSkillMap(s),
		int32(otherUID),
		[]interface{}{},   // 服务端属性 kv（array:-1，暂无权威表）
		[]interface{}{},   // 内丹 struct70 数组
		[]interface{}{},   // 扩展 int32 数组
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

	registerSummonCoreHandlerSet(reg, base)
	registerSummonTrainHandlerSet(reg, base)
	registerSummonSkillHandlerSet(reg, base)
	registerSummonMiscHandlerSet(reg, base)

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
	sc, ok := summonpkg.ShoulongItem(cType)
	if !ok {
		hh.reply(a, fnClientUseShoulong, []interface{}{itemID, ""})
		return
	}
	if st.Items[cType] == 0 {
		return
	}
	// 455 预览已在 ShoulongPet 里绑定「将开出的灵兽」，开笼直接使用同一结果，
	// 保证预览即所得（用户 2026-12-12 口径）；种族/品质筛选口径见 ShoulongPet。
	roll, ok := fs2server.ShoulongPet(st, uint32(itemID), cType)
	if !ok {
		log.Printf("summon: 开兽笼失败 uid=%d cType=%s race=%s rarity=%d 无可用灵兽配置",
			st.UID, cType, sc.Race, sc.Rarity)
		return
	}
	// 用户口径 2026-12-13：玩家境界 < 携带境界（预览上显示的灵兽境界）→ 拒绝开启，
	// 且**不扣兽笼**（与 455 预览同一道门槛，避免预览能看、开笼才发现开不了）。
	if pj := playerJingjie(st); pj < roll.SkillCap {
		log.Printf("summon: 开兽笼被拒 uid=%d cType=%s typeid=%d 玩家境界=%d < 携带境界=%d",
			st.UID, cType, roll.TypeID, pj, roll.SkillCap)
		sendTeamTip(a, hh.Cfg, "境界不足，无法开启")
		hh.reply(a, fnClientUseShoulong, []interface{}{itemID, ""})
		return
	}
	sum := fs2server.NewSummonInstance(nextSummonID(st), roll.TypeID)
	sum.Grow = roll.Grow
	// 用户口径 2026-12-13：兽笼开出的灵兽初始等级固定为 1 级
	//（此前按图鉴境界给 21/41/61/91，属性却仍是 1 级值，显示虚高）。
	sum.Grade = 1
	// 兽笼成长档确定后重洗资质：客户端资质上限 = max_zz_* × (grow×0.1+0.7)，
	// 默认 Grow=1 的上限（×0.8）不能套到珍品（×1.0）灵兽上。
	fs2server.RerollSummonTalent(&sum)
	// 技能与预览同源：SummonSkillSetRandom 在 ShoulongPet 内只掷一次。
	sum.Skills, sum.SkillLib, sum.TalentSkills = roll.Skills, roll.SkillLib, roll.TalentSkills
	sum.Pos = int32(len(st.Summons) + 1)
	if !fs2server.CanAddSummon(st) {
		sendTeamTip(a, hh.Cfg, "灵兽栏已满")
		return
	}
	fs2server.AppendSummon(st, sum)

	hh.reply(a, "rpc_client_summon_info", fs2server.BuildSummonInfoValuesWith(st, &sum))
	if st.FightSummonID == 0 {
		fs2server.SetFightSummonID(st, sum.SummonID)
		hh.reply(a, fnClientSetSummonFight, []interface{}{int32(sum.SummonID)})
	}
	fs2server.EnsureItemInst(st)
	// 扣兽笼：走 BagStacks 权威模型 + 优先扣玩家点的那格。
	// 旧实现直接改 st.Items/st.ItemInst 兼容字段——与 BagStacks 脱节（多笼多堆时
	// 367 删的是 ItemInst 单值，玩家点的那格不动），2026-12-08 与宝盒同批修正。
	if err := ConsumeItemPrefer(a, hh.Cfg, cType, 1, preferToUint(itemID)); err != nil {
		log.Printf("summon: uid=%d 扣兽笼失败 cType=%s: %v", st.UID, cType, err)
	}
	// 开笼后清理该实例的预览绑定与融合技能缓存（实例 id 不再复用）。
	delete(st.ShoulongPets, uint32(itemID))
	delete(st.ShoulongSkills, uint32(itemID))
	log.Printf("summon: 开兽笼 uid=%d cType=%s race=%s rarity=%d typeid=%d grade=%d",
		st.UID, cType, sc.Race, sc.Rarity, roll.TypeID, sum.Grade)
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

// playerJingjie 取玩家当前境界（兽笼开启门槛用）：
// 优先用 Normalize 维护的 JIngjie，缺失/滞后时按等级换算兜底。
func playerJingjie(st *fs2server.PlayerState) uint32 {
	if st == nil {
		return 1
	}
	jj := st.JIngjie
	if byLevel := fs2server.JingjieByLevel(st.Level); byLevel > jj {
		jj = byLevel
	}
	if jj < 1 {
		jj = 1
	}
	return jj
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

	// 2.5) 天生技常驻生效、不占孔位（用户口径 2026-12-14）：它在库里有条目，
	// 但激活只会白扣元宝并白占一个孔位，直接拒绝并刷新面板。
	if fs2server.SummonIsBirthSkill(s.TypeID, baseID) {
		log.Printf("summon: uid=%d 激活被拒（天生技常驻生效 base=%s）id=%d", st.UID, baseID, id)
		sendTeamTip(a, h.Cfg, "天生技常驻生效，无需激活")
		h.reply(a, fnClientSummonSkills, []interface{}{int32(id), summonSkillMap(s)})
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
	// 3.5) 技能境界不得超过该灵兽的携带境界（图鉴境界）。
	// 超了的话这个技能会在玩家下次登录被 trimSummonSkillLibToJingjie 删掉，
	// 等于白扣一次元宝（融合进来的同类技能同理，见 summonFuseLearnable*）。
	if jj, ok := fs2server.SummonSkillJingjie(libBase); ok {
		if carry := fs2server.SummonSkillCarryJingjie(s.TypeID); jj > carry {
			log.Printf("summon: uid=%d 激活被拒（技能境界 %d > 携带境界 %d）base=%s id=%d",
				st.UID, jj, carry, libBase, id)
			sendTeamTip(a, h.Cfg, "该技能超出灵兽的境界上限")
			h.reply(a, fnClientSummonSkills, []interface{}{int32(id), summonSkillMap(s)})
			return
		}
	}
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
	fs2server.DeductYuanbao(st, summonActiveSkillCost)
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
// summonCompactPos 把携带中的灵兽 Pos 重排为 1..n，位置变化时逐只发 417。
// 客户端 main_panel 按 iPos 排序并监听 iPos_change 重插行，Pos 有空洞会落错栏位。
func summonCompactPos(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
	carried := make([]*fs2server.SummonInstance, 0, len(st.Summons))
	for i := range st.Summons {
		if st.Summons[i].Pos > 0 {
			carried = append(carried, &st.Summons[i])
		}
	}
	sort.SliceStable(carried, func(i, j int) bool { return carried[i].Pos < carried[j].Pos })
	for i, s := range carried {
		want := int32(i + 1)
		if s.Pos == want {
			continue
		}
		s.Pos = want
		hh.reply(a, fnClientSummonPos, []interface{}{int32(s.SummonID), want})
	}
}

// summonFuseLearnableList 从给定技能池里挑主宠尚未学会的（base 去重）。
// 兽笼融合 454 用：兽笼技能来自 ShoulongSkillList，不是某只副宠的 SkillLib。
//
// 超出主宠携带境界（图鉴境界）的技能直接排除（2026-12-13）：这类技能学进来
// 也会在下一次登录被 trim 删掉，融合石等于白花。
func summonFuseLearnableList(main *fs2server.SummonInstance, pool []string) []string {
	if main == nil || len(pool) == 0 {
		return nil
	}
	carry := fs2server.SummonSkillCarryJingjie(main.TypeID)
	owned := make(map[string]bool, len(main.SkillLib))
	for _, id := range main.SkillLib {
		owned[id] = true
	}
	out := make([]string, 0, len(pool))
	for _, id := range pool {
		if id == "" || owned[id] {
			continue
		}
		if jj, ok := fs2server.SummonSkillJingjie(id); ok && jj > carry {
			continue
		}
		owned[id] = true
		out = append(out, id)
	}
	return out
}

func summonFuseLearnable(main, material *fs2server.SummonInstance) []string {
	if main == nil || material == nil {
		return nil
	}
	carry := fs2server.SummonSkillCarryJingjie(main.TypeID)
	owned := make(map[string]bool, len(main.SkillLib))
	for _, id := range main.SkillLib {
		owned[id] = true
	}
	out := make([]string, 0, len(material.SkillLib))
	for _, id := range material.SkillLib {
		if id == "" || owned[id] {
			continue
		}
		if jj, ok := fs2server.SummonSkillJingjie(id); ok && jj > carry {
			continue
		}
		owned[id] = true // 副宠内部去重
		out = append(out, id)
	}
	return out
}
