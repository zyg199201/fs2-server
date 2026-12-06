package handlers

import (
	"log"
	"math/rand"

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
//	    共 3 个上线值。客户端会给 SkillLib 每项追加 "1"，所以 Go 必须发**不带等级后缀**
//	    的原始技能 id（见 summonSkillMap）。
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
	summonQinmiGain     uint32 = 10  // 亲密兑换一次增加的亲密值（待真机调）
	summonLianyaoGrade  uint32 = 1   // 炼妖一次提升的境界（待真机调）
	summonLianyaoAttr   uint32 = 1   // 炼妖一次提升的攻/速/防（待真机调）
	summonMythicRarity  uint32 = 4   // 神话品级占位（待真机调）
	summonEggBatchCount int32  = 1   // 蛋批量面板的占位数量（待真机调）
	summonRongheExpGain uint32 = 100 // 融合一次给主宠的经验（待真机调）
)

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
	select {
	case a.In <- summonApplyMsg{h: h, fn: fn}:
	default:
		// In 满时丢弃本次操作（与其他养成 handler 一致，不阻塞网络线程）。
	}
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
// SkillLib 发的是服务端原始技能 id，**不追加客户端显示的等级后缀 "1"**。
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

// summonStructMap 按 rpc.cfg:282-316 的 summon_t（struct63）34 字段顺序逐个供值。
// 打包顺序由 cfg.Structs 的字段顺序保证；这里用 map 按字段名取值，缺字段会落零值。
func summonStructMap(s *fs2server.SummonInstance) map[string]interface{} {
	if s == nil {
		s = &fs2server.SummonInstance{}
	}
	// 成长档必须是客户端 GROW_TO_COLOR 的合法下标（1..4），越界会让
	// 灵兽面板初始化报错打不开（与 summon_payload.go 同口径）。
	grow := s.Grow
	if grow < 1 || grow > fs2server.SummonGrowMax {
		grow = 1
	}
	return map[string]interface{}{
		"summid":      int32(s.SummonID),
		"typeid":      int32(s.TypeID),
		"pos":         s.Pos,
		"lockinfo":    int32(s.LockInfo),
		"name":        s.Name,
		"grade":       int32(s.Grade),
		"life":        int32(s.Life),
		"grow":        int32(grow),
		"exp":         int32(s.Exp),
		"hp":          int32(s.HP),
		"maxhp":       int32(s.MaxHP),
		"mp":          int32(s.MP),
		"maxmp":       int32(s.MaxMP),
		"att":         int32(s.Att),
		"spe":         int32(s.Spe),
		"def":         int32(s.Def),
		"qiangdi":     int32(s.QiangDi),
		"qiangshui":   int32(s.QiangShui),
		"qianghuo":    int32(s.QiangHuo),
		"qiangfeng":   int32(s.QiangFeng),
		"kangdi":      int32(s.KangDi),
		"kangshui":    int32(s.KangShui),
		"kanghuo":     int32(s.KangHuo),
		"kangfeng":    int32(s.KangFeng),
		"tattooId":    int32(s.TattooID),
		"tattooTO":    int32(s.TattooTO),
		"jingjie":     int32(s.Jingjie),
		"fightpoint":  int32(s.FightPoint),
		"phy_baoji":   int32(s.PhyBaoji),
		"magic_baoji": int32(s.MagicBaoji),
		"resid":       int32(s.Resid),
		"qinmi":       int32(s.Qinmi),
		"old_type_id": int32(s.OldTypeID),
		"rarity":      int32(s.Rarity),
	}
}

// summonInfoValues 是 S2C 406 的 3 个上线值：summon_t + summon_skill_t + effect_list。
// effect_list 没有服务端配置表，先发空数组（客户端按空列表处理）。
func summonInfoValues(s *fs2server.SummonInstance) []interface{} {
	return []interface{}{summonStructMap(s), summonSkillMap(s), []interface{}{}}
}

// summonElementMap 打包 struct64 summon_element_t（6 个 int32）。
// 暴击率由 BaojiRate 从存档暴击等级换算（fightcrit.go，设计 §6.5）——
// 旧实现把等级当率直传（402 桩常数 5 口径），已修正；其余成长系数
// 没有配置表，固定 0（待真机调）。
func summonElementMap(s *fs2server.SummonInstance) map[string]interface{} {
	if s == nil {
		s = &fs2server.SummonInstance{}
	}
	return map[string]interface{}{
		"phy_baoji_rate":   int32(fs2server.BaojiRate(uint64(s.PhyBaoji))),
		"pofang":           int32(0),
		"phy_anti":         int32(0),
		"magic_baoji_rate": int32(fs2server.BaojiRate(uint64(s.MagicBaoji))),
		"magic_chuantou":   int32(0),
		"magic_kangxing":   int32(0),
	}
}

// summonTalentMap 打包 struct65 summon_talent_t（15 个 int32）。
// 服务端只记了等级/境界，天赋明细没有权威表，统一发 0（待真机调）。
func summonTalentMap(s *fs2server.SummonInstance) map[string]interface{} {
	return map[string]interface{}{
		"zz_hp": int32(0), "zz_mp": int32(0), "zz_att": int32(0),
		"zz_fangyu": int32(0), "zz_spe": int32(0), "zz_qiangfa": int32(0),
		"zz_kangfa": int32(0), "ini_hp": int32(0), "ini_mp": int32(0),
		"ini_att": int32(0), "ini_fangyu": int32(0), "ini_spe": int32(0),
		"ini_qiangfa": int32(0), "ini_kangfa": int32(0), "lianyao": int32(0),
	}
}

// summonNiepanMap 打包 struct69 niepan_section_t（7 个 int32）。
func summonNiepanMap(s *fs2server.SummonInstance) map[string]interface{} {
	if s == nil {
		s = &fs2server.SummonInstance{}
	}
	return map[string]interface{}{
		"hp": int32(s.HP), "mp": int32(s.MP), "att": int32(s.Att),
		"fangyu": int32(s.Def), "spe": int32(s.Spe),
		"qiangfa": int32(s.QiangHuo), "kangfa": int32(s.KangHuo),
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
		summonStructMap(s),
		summonElementMap(s),
		summonTalentMap(s),
		summonSkillMap(s),
		int32(otherUID),
		[]interface{}{},    // 服务端属性 kv（array:-1，暂无权威表）
		[]interface{}{},    // 内丹 struct70 数组
		[]interface{}{},    // 扩展 int32 数组
		summonNiepanMap(s), // 涅槃段位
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
			hh.reply(a, fnClientSummonInfo, summonInfoValues(summonOrPrimary(st, id)))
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
				s.Resid = resid
			}
			// id 不存在也回一份快照，避免客户端面板停在等待应答。
			hh.reply(a, fnClientSummonInfo, summonInfoValues(summonOrPrimary(st, id)))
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
			hh.reply(a, fnClientSummonInfo, summonInfoValues(s))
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
			hh.reply(a, fnClientSummonElement, []interface{}{int32(id), summonElementMap(s)})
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

	// 442 summon_jinhua [summon_id, 占位] → 旧 typeid 留痕，回 408 jinhua。
	reg["rpc_server_summon_jinhua"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		id, ok1 := summonArgID(args, 0)
		if !ok1 {
			return nil, false
		}
		if _, ok := summonArgID(args, 1); !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			if s := summonByID(st, id); s != nil {
				s.OldTypeID = s.TypeID
				// 新 typeid 需要客户端配置决定，这里不变（待真机调）。
			}
			hh.reply(a, fnClientSummonJinhua, []interface{}{int32(id)})
		}, true
	}}

	// 443 summon_lianyao [id] → 改 Grade/Att/Spe/Def，回 406。
	reg["rpc_server_summon_lianyao"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			if s := summonByID(st, id); s != nil {
				// 炼妖数值为确定性占位，待真机调。
				s.Grade += summonLianyaoGrade
				s.Att += summonLianyaoAttr
				s.Spe += summonLianyaoAttr
				s.Def += summonLianyaoAttr
			}
			hh.reply(a, fnClientSummonInfo, summonInfoValues(summonOrPrimary(st, id)))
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
			hh.reply(a, fnClientSummonNiepanSectionInfo, []interface{}{
				int32(id), int32(0), summonNiepanMap(s), summonNiepanMap(s),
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
			hh.reply(a, fnClientSummonPawninfo, []interface{}{
				summonStructMap(summonOrPrimary(st, id)),
			})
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
		_ = args[1]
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
			hh.reply(a, fnClientSummonInfo, summonInfoValues(summonOrPrimary(st, id)))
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
			if i := summonIndexOf(st, materialID); i >= 0 && materialID != mainID {
				st.Summons = append(st.Summons[:i], st.Summons[i+1:]...)
				s = summonByID(st, mainID) // 删除可能移动了切片下标
			}
			if s != nil {
				s.Exp += summonRongheExpGain // 待真机调
				s.Grade += summonLianyaoGrade
			}
			hh.reply(a, fnClientSummonRongheRes, []interface{}{[]interface{}{}})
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

	// 459 summon_super_lianyao [summon_id, string数组] → 记天赋技能、升境界，回 406。
	reg["rpc_server_summon_super_lianyao"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		id, ok := summonArgID(args, 0)
		if !ok {
			return nil, false
		}
		talents := summonArgStrings(args, 1)
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			if s := summonByID(st, id); s != nil {
				for _, name := range talents {
					if name != "" {
						s.TalentSkills = append(s.TalentSkills, name)
					}
				}
				s.Grade += summonLianyaoGrade // 待真机调
			}
			hh.reply(a, fnClientSummonInfo, summonInfoValues(summonOrPrimary(st, id)))
		}, true
	}}

	// 460 summon_super_talent_confirm [summon_id, 占位] → 回 426。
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
			hh.reply(a, fnClientSummonVSuperLianyaoTalent, []interface{}{
				int32(id), summonTalentMap(s),
			})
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
			hh.reply(a, fnClientSummonInfo, summonInfoValues(summonOrPrimary(st, id1)))
			hh.reply(a, fnClientSummonInfo, summonInfoValues(summonOrPrimary(st, id2)))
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

	// 463 summon_talent_confirm [summon_id, 占位] → 回 425。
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
		}, true
	}}

	// 464 summon_wield_skill [summon_id, slot, skill_name, 占位] → 写 Skills[slot]，回 423。
	reg["rpc_server_summon_wield_skill"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		id, ok1 := summonArgID(args, 0)
		slot, ok2 := argInt32(args, 1)
		name, ok3 := summonArgString(args, 2)
		if !ok1 || !ok2 || !ok3 || slot < 0 {
			return nil, false
		}
		if _, ok := summonArgID(args, 3); !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			if s := summonByID(st, id); s != nil {
				for len(s.Skills) <= int(slot) {
					s.Skills = append(s.Skills, "")
				}
				s.Skills[slot] = name // 原始技能 id，不发等级后缀
			}
			hh.reply(a, fnClientSummonSkills, []interface{}{
				int32(id), summonSkillMap(summonOrPrimary(st, id)),
			})
		}, true
	}}

	// 465 summon_yuanbao_active_skill [summon_id, skill_name] → 加技能库，回 423。
	// 元宝消耗单价没有配置依据，先不扣元宝（待真机调）。
	reg["rpc_server_summon_yuanbao_active_skill"] = summonC2S{base, func(args []interface{}) (summonMutate, bool) {
		id, ok1 := summonArgID(args, 0)
		name, ok2 := summonArgString(args, 1)
		if !ok1 || !ok2 {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh summonHandler) {
			if s := summonByID(st, id); s != nil {
				found := false
				for _, old := range s.SkillLib {
					if old == name {
						found = true
						break
					}
				}
				if !found {
					s.SkillLib = append(s.SkillLib, name)
				}
			}
			hh.reply(a, fnClientSummonSkills, []interface{}{
				int32(id), summonSkillMap(summonOrPrimary(st, id)),
			})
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
	ids := fs2server.SummonTypeIDsByRace(sc.Race)
	if len(ids) == 0 {
		log.Printf("summon: 开兽笼失败 uid=%d cType=%s race=%s 无可用灵兽配置", st.UID, cType, sc.Race)
		return
	}
	typeID := ids[rand.Intn(len(ids))]
	sum := fs2server.NewSummonInstance(nextSummonID(st), typeID)
	// 兽笼只决定品质档 Grow；等级从 1 起，资质随机、品级按 typeid 配置，
	// 均由 NewSummonInstance/ApplySummonGrowth 负责（P1 修正旧口径覆盖）。
	if sc.Grow >= 1 && sc.Grow <= fs2server.SummonGrowMax {
		sum.Grow = sc.Grow
	}
	fs2server.ApplySummonGrowth(&sum)
	sum.Pos = int32(len(st.Summons) + 1)
	st.Summons = append(st.Summons, sum)

	hh.reply(a, "rpc_client_summon_info", fs2server.BuildSummonInfoValues(&sum))
	if st.FightSummonID == 0 {
		st.FightSummonID = sum.SummonID
		hh.reply(a, fnClientSetSummonFight, []interface{}{int32(sum.SummonID)})
	}
	if st.ItemInst == nil {
		st.ItemInst = map[string]uint32{}
	}
	// 扣兽笼：还有剩 → 366 改数量；用完 → 367 删实例并清存档。
	if st.Items[cType] <= 1 {
		delete(st.Items, cType)
		if inst := st.ItemInst[cType]; inst != 0 {
			hh.reply(a, "rpc_client_item_del", []interface{}{int32(inst)})
			delete(st.ItemInst, cType)
		}
	} else {
		st.Items[cType]--
		if inst := st.ItemInst[cType]; inst != 0 {
			hh.reply(a, "rpc_client_item_amount", []interface{}{int32(inst), int32(st.Items[cType])})
		}
	}
	log.Printf("summon: 开兽笼 uid=%d cType=%s race=%s typeid=%d grade=%d", st.UID, cType, sc.Race, typeID, sum.Grade)
}
