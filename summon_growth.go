package fs2server

import (
	"log"
	"math"

	"fs2server/proto"
)

// summon_growth.go —— 灵兽成长与资质模型（P1）。
//
// 属性由实例资质驱动：Xxx = IniXxx + ZzXxx×(Grade-1)。
// 旧实现直接取配置的 max_init_*/max_zz_* 并强制写 Grow=1、Rarity=1、
// Life=2000，导致兽笼开出的品质档被覆盖；这里不再覆盖这三个字段。
// 境界由等级派生（SummonJingjieByGrade），与客户端 get_jingjie_by_level 一致。

// ApplySummonGrowth 按当前等级与资质重算全部派生字段（形象、属性、技能）。
// 不修改 Grow（品质档）、Life（寿命）；Rarity 以配置为准重算（同 typeid 固定）。
func ApplySummonGrowth(s *SummonInstance) {
	if s == nil {
		return
	}
	if s.Grade < 1 {
		s.Grade = 1
	}
	if s.Grade > SummonGradeMax {
		s.Grade = SummonGradeMax
	}
	cfg := SummonProp(s.TypeID)
	v := func(ini, zz uint32) uint32 { return ini + zz*(s.Grade-1) }

	s.Jingjie = SummonJingjieByGrade(s.Grade)
	s.Resid = cfg.Resid
	if s.Name == "" {
		s.Name = cfg.Name
	}
	if cfg.Rarity != 0 {
		s.Rarity = cfg.Rarity
	}
	if s.Life == 0 {
		s.Life = summonInitLife
	}

	// 血量处理：**保留当前 HP/MP 比例**，不无条件回满。
	//
	// 用户决策（2026-12-07）：炼妖/升级不应回满血。
	// 旧实现 `s.HP, s.MP = s.MaxHP, s.MaxMP` 等于每次重算都满血，
	// 让"炼妖"变成免费治疗，也不符合灵兽受伤后持续掉血的预期。
	//
	// 三种情形：
	//   1) 首次构造（oldMaxHP==0）→ 满血（新抓的灵兽应该是满的）
	//   2) 原本就满血 → 保持满血
	//   3) 其余 → 按原比例缩放，并保证不超过新上限
	oldMaxHP, oldMaxMP := s.MaxHP, s.MaxMP
	oldHP, oldMP := s.HP, s.MP

	s.MaxHP = v(s.IniHP, s.ZzHP)
	s.MaxMP = v(s.IniMP, s.ZzMP)
	if s.MaxHP == 0 {
		s.MaxHP = summonInitHP
	}
	if s.MaxMP == 0 {
		s.MaxMP = summonInitMP
	}
	switch {
	case oldMaxHP == 0:
		s.HP = s.MaxHP
	case oldHP >= oldMaxHP:
		s.HP = s.MaxHP
	default:
		s.HP = uint32(uint64(oldHP) * uint64(s.MaxHP) / uint64(oldMaxHP))
	}
	switch {
	case oldMaxMP == 0:
		s.MP = s.MaxMP
	case oldMP >= oldMaxMP:
		s.MP = s.MaxMP
	default:
		s.MP = uint32(uint64(oldMP) * uint64(s.MaxMP) / uint64(oldMaxMP))
	}
	// 兜底：缩比例后的舍入不会超过上限，但防御性再钳一次。
	if s.HP > s.MaxHP {
		s.HP = s.MaxHP
	}
	if s.MP > s.MaxMP {
		s.MP = s.MaxMP
	}
	s.Att = v(s.IniAtt, s.ZzAtt)
	s.Spe = v(s.IniSpe, s.ZzSpe)
	s.Def = v(s.IniFangyu, s.ZzFangyu)
	q := v(s.IniQiangfa, s.ZzQiangfa)
	s.QiangDi, s.QiangShui, s.QiangHuo, s.QiangFeng = q, q, q, q
	k := v(s.IniKangfa, s.ZzKangfa)
	s.KangDi, s.KangShui, s.KangHuo, s.KangFeng = k, k, k, k

	s.OldTypeID = s.TypeID

	// 涅槃进度必须是合法区间：满档或已满级时清零，避免旧档脏数据卡在进度条上。
	if need := SummonNiepanNeed(s.Grow); need <= 0 || int32(s.Usefeather) >= need {
		s.Usefeather = 0
	}

	// 技能只在**首次构造**（SkillLib 为空）时按 typeid+境界生成。
	//
	// 早先这里无条件覆盖三张技能表，后果很严重：
	//   - 融合学到的新技能（SkillLib 增长）会在下一次升级/炼妖时被抹掉；
	//   - 玩家已装备的 Skills 同样被重置；
	//   - 专精栏 TalentSkills 也一起丢。
	// 而 ApplySummonGrowth 会在经验升级、炼妖、融合、涅槃、登录 Normalize
	// 等所有路径上被调用，等于"学到什么都留不住"。
	//
	// 现在只补空缺：已有技能一律保留，只在 SkillLib 为空时生成初始套装。
	if len(s.SkillLib) == 0 {
		s.Skills, s.SkillLib, s.TalentSkills = SummonSkillSet(s.TypeID, s.Jingjie)
	}
}

// ---- 经验分流（万兽鼎） ----

const (
	// SummonTrainTypeExp/Qinmi/Store 是万兽鼎三种归属类型（客户端 exp_choose）。
	SummonTrainTypeExp   uint32 = 1
	SummonTrainTypeQinmi uint32 = 2
	SummonTrainTypeStore uint32 = 3

	// SummonGourdExpType / SummonGourdQinmiType 是两种灵葫的 cType。
	SummonGourdExpType   = "RW01130"
	SummonGourdQinmiType = "RW01169"

	// summonQinmiRatio 是历练经验转亲密的换算比（用户拍板 10:1，余数丢弃）。
	summonQinmiRatio uint32 = 10

	// SummonGourdCap 单只灵葫的存储上限（客户端描述注明 10 亿）。
	SummonGourdCap uint64 = 1_000_000_000
)

// SummonExpResult 描述一次经验分流的结果，供回包层决定发 403/406/418。
type SummonExpResult struct {
	Routed     bool   // true = 已接管本笔经验，玩家不再获得
	SummonID   uint32 // 接管的灵兽实例 id
	ExpChanged bool   // 灵兽经验发生变化（类型 1）
	LevelUp    bool   // 本次是否发生升级
	GainQinmi  bool   // 本次是否有亲密度变化
}

// SummonGainExp 给灵兽加经验并连升，返回到达 120 级后仍未用完的经验。
func SummonGainExp(s *SummonInstance, exp uint32) uint32 {
	if s == nil || exp == 0 {
		return 0
	}
	if s.Grade >= SummonGradeMax {
		return exp
	}
	v := uint64(s.Exp) + uint64(exp)
	for s.Grade < SummonGradeMax {
		need := uint64(SummonNextExp(s.Grade))
		if need == 0 || v < need {
			break
		}
		v -= need
		s.Grade++
		ApplySummonGrowth(s)
	}
	if s.Grade >= SummonGradeMax {
		s.Exp = 0
		if v > math.MaxUint32 {
			v = math.MaxUint32
		}
		return uint32(v)
	}
	s.Exp = uint32(v)
	return 0
}

// SummonTrainRoute 尝试把历练经验交给万兽鼎中的灵兽。
// 返回 Routed=false 表示未接管（未启用/灵兽失效/类型非法），经验照常给玩家。
// 只在 actor goroutine 内调用。
func SummonTrainRoute(st *PlayerState, exp uint32) SummonExpResult {
	var res SummonExpResult
	if st == nil || exp == 0 || st.TrainSummonID == 0 {
		return res
	}
	if st.TrainType != SummonTrainTypeExp && st.TrainType != SummonTrainTypeQinmi &&
		st.TrainType != SummonTrainTypeStore {
		st.TrainSummonID = 0
		return res
	}
	s := findSummonByID(st, st.TrainSummonID)
	if s == nil {
		// 灵兽已删除：清标记，经验回退给玩家。
		st.TrainSummonID = 0
		return res
	}
	res.Routed = true
	res.SummonID = s.SummonID
	switch st.TrainType {
	case SummonTrainTypeExp:
		before := s.Grade
		leftover := SummonGainExp(s, exp)
		res.ExpChanged = true
		res.LevelUp = s.Grade > before
		// 满级溢出转存灵葫；无葫或已满则作废（设计 §6.1）。
		StoreSummonGourd(st, SummonGourdExpType, leftover)
	case SummonTrainTypeQinmi:
		add := exp / summonQinmiRatio
		if add > 0 {
			if uint64(s.Qinmi)+uint64(add) > math.MaxUint32 {
				s.Qinmi = math.MaxUint32
			} else {
				s.Qinmi += add
			}
			res.GainQinmi = true
		}
	case SummonTrainTypeStore:
		StoreSummonGourd(st, SummonGourdExpType, exp)
	}
	return res
}

// StoreSummonGourd 把经验/亲密存入对应 cType 的灵葫，返回实际存入量。
// 背包没有该葫、或已达上限时不存（作废），由调用方决定是否记录日志。
func StoreSummonGourd(st *PlayerState, cType string, amount uint32) uint32 {
	if st == nil || amount == 0 {
		return 0
	}
	if n, ok := st.Items[cType]; !ok || n == 0 {
		return 0
	}
	if st.GourdExp == nil {
		st.GourdExp = map[string]uint64{}
	}
	cur := st.GourdExp[cType]
	if cur >= SummonGourdCap {
		return 0
	}
	add := uint64(amount)
	if room := SummonGourdCap - cur; add > room {
		add = room
	}
	st.GourdExp[cType] = cur + add
	return uint32(add)
}

func findSummonByID(st *PlayerState, id uint32) *SummonInstance {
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

// notifySummonExp 把分流结果按客户端处理器语义下发：
// 升级发 406 全量快照，否则发 403 经验；亲密变化追加 418。
func notifySummonExp(sess *session, st *PlayerState, r SummonExpResult) {
	if sess == nil || sess.s == nil || sess.actor == nil || sess.actor.Rpc == nil || st == nil {
		return
	}
	s := findSummonByID(st, r.SummonID)
	if s == nil {
		return
	}
	cfg := sess.actor.Rpc
	send := func(name string, values []interface{}) {
		fi := cfg.ByName(name)
		if fi == nil {
			return
		}
		pak, err := proto.PackCall(cfg, fi.ID, values)
		if err != nil {
			log.Printf("summon: pack %s err=%v", name, err)
			return
		}
		sess.s.sendPacket(sess, pak.Bytes())
	}
	if r.LevelUp {
		send("rpc_client_summon_info", BuildSummonInfoValuesWith(st, s))
	} else if r.ExpChanged {
		// 类型 2/3 不改灵兽经验，不发 403（客户端无需刷新经验条）。
		send("rpc_client_summon_exp", []interface{}{int32(s.SummonID), int32(s.Exp)})
	}
	if r.GainQinmi {
		send("rpc_client_summon_qinmi_info", []interface{}{
			int32(s.SummonID), []interface{}{int32(s.Qinmi)},
		})
	}
}

// SummonNiepanTalents 涅槃加成：14 项资质（7 个 Ini* + 7 个 Zz*）各 +10，
// 随后按新资质重算属性（HP/MP 按比例保留，见 ApplySummonGrowth）。
//
// 用户定义（2026-12-07）：「涅槃可以增加所有资质上限 10 点」。
// 涅槃本体走 442 summon_jinhua(id, 1)，同时把品质档 Grow +1。
func SummonNiepanTalents(s *SummonInstance) {
	if s == nil {
		return
	}
	const step uint32 = 10
	s.IniHP += step
	s.IniMP += step
	s.IniAtt += step
	s.IniFangyu += step
	s.IniSpe += step
	s.IniQiangfa += step
	s.IniKangfa += step
	s.ZzHP += step
	s.ZzMP += step
	s.ZzAtt += step
	s.ZzFangyu += step
	s.ZzSpe += step
	s.ZzQiangfa += step
	s.ZzKangfa += step
	ApplySummonGrowth(s)
}

// SummonNiepanNeed 返回当前品质档涅槃所需材料总数（与客户端 refine_panel 同口径）。
// 客户端 panel/summon/summon_refine_panel_2.lua.dec:105-133 按 iGrow 分三档：
// 1/2 → 50，3 → 100，4（已满）→ 0。
func SummonNiepanNeed(grow uint32) int32 {
	switch grow {
	case 1, 2:
		return 50
	case 3:
		return 100
	default:
		return 0
	}
}

// SummonNiepanUsed 返回面板进度条分子（已投入材料数）。
// 每次涅槃 +10，累计到 SummonNiepanNeed 后品质提升并清零。
func SummonNiepanUsed(s *SummonInstance) int32 {
	if s == nil {
		return 0
	}
	need := SummonNiepanNeed(s.Grow)
	if need <= 0 {
		return 0
	}
	if int32(s.Usefeather) > need {
		return need
	}
	return int32(s.Usefeather)
}
