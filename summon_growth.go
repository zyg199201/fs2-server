package fs2server

import (
	proto "fs2server/internal/protocol"
	summonpkg "fs2server/internal/summon"
	"log"
	"math"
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
	if s.Grade > summonpkg.SummonGradeMax {
		s.Grade = summonpkg.SummonGradeMax
	}
	cfg := summonpkg.SummonProp(s.TypeID)
	v := func(ini, zz uint32) uint32 { return ini + zz*(s.Grade-1) }

	oldJingjie := s.Jingjie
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

	// 资质/慧根兜底：不得超过当前成长档对应的上限。
	// 超标来源：旧档按更高 Grow 生成、Grow 被下调、历史随机规则差异等；
	// 不钳制会让面板出现 153/140、89/87 这类越界显示。
	clampSummonTalent(s)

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

	// 技能分两种情形（2026-12-12 修反馈第 4/8 条）：
	//
	//  1) **首次构造**（SkillLib 为空）：按 typeid+境界生成初始套装。
	//     早先这里无条件覆盖三张技能表，会抹掉融合学到的技能、玩家已装备的
	//     Skills 与专精 TalentSkills，所以只在空库时生成。
	//  2) **已有技能库**（升级/跨境界）：把新境界可用的 base 增量补进 SkillLib，
	//     只增不减、幂等。旧实现不补，导致跨境界后客户端页签虽然可见，
	//     但页内技能格因 base 不在 tSkillLib 而全部 lock=true。
	//     Skills / TalentSkills 一律不动，避免抹掉玩家的装孔与融合结果。
	if len(s.SkillLib) == 0 {
		s.Skills, s.SkillLib, s.TalentSkills = SummonSkillSet(s.TypeID, s.Jingjie)
	} else if oldJingjie > 0 && s.Jingjie > oldJingjie {
		// 只在**跨境界**时补新境界那一档的 base；同境界内不动，
		// 以免把开宠随机未点亮的技能也补齐（点亮 ≠ 学会）。
		// oldJingjie==0 是未初始化实例（首次 Normalize），不补动态计算出来的境界。
		_, lib, _, _ := summonSkillCollect(s.TypeID, s.Jingjie)
		prev := map[string]bool{}
		if _, prevLib, _, _ := summonSkillCollect(s.TypeID, oldJingjie); prevLib != nil {
			for _, b := range prevLib {
				prev[b] = true
			}
		}
		have := make(map[string]bool, len(s.SkillLib))
		for _, b := range s.SkillLib {
			have[b] = true
		}
		for _, b := range lib {
			if b != "" && !prev[b] && !have[b] {
				s.SkillLib = append(s.SkillLib, b)
				have[b] = true
			}
		}
	}
}

// clampSummonTalent 把 14 项资质/慧根钳到面板上限以内（兜底），
// 返回是否发生了钳制（调用方据此决定要不要重算派生属性）。
//
// 上限口径必须与客户端面板一致（panel2/summon/summon_lianyao_ex_panel.lua.dec）：
//   - 慧根：data.summon_prop[typeid]["max_init_*"]，即配置的 Ini 上限；
//   - 资质：get_max_summon_zz(prop, typeid, iGrow)，即 SummonZZMax(配置值, Grow)。
//
// 超标来源：旧档按更高 Grow 生成后 Grow 被下调、历史随机规则差异、
// 涅槃/炼妖叠加越界等。不钳制会让面板出现 153/140、89/87 这类越界显示。
// 配置里查不到该 typeid（上限为 0）时跳过，避免把未知灵兽清成 0。
func clampSummonTalent(s *SummonInstance) bool {
	if s == nil {
		return false
	}
	changed := false
	cfg := summonpkg.SummonProp(s.TypeID)
	clamp := func(v *uint32, max uint32) {
		if max > 0 && *v > max {
			*v = max
			changed = true
		}
	}
	clamp(&s.ZzHP, SummonZZMax(cfg.Grow.HP, s.Grow))
	clamp(&s.ZzMP, SummonZZMax(cfg.Grow.MP, s.Grow))
	clamp(&s.ZzAtt, SummonZZMax(cfg.Grow.Attack, s.Grow))
	clamp(&s.ZzFangyu, SummonZZMax(cfg.Grow.Def, s.Grow))
	clamp(&s.ZzSpe, SummonZZMax(cfg.Grow.Speed, s.Grow))
	clamp(&s.ZzQiangfa, SummonZZMax(cfg.Grow.Qiang, s.Grow))
	clamp(&s.ZzKangfa, SummonZZMax(cfg.Grow.Kang, s.Grow))
	clamp(&s.IniHP, cfg.Init.HP)
	clamp(&s.IniMP, cfg.Init.MP)
	clamp(&s.IniAtt, cfg.Init.Attack)
	clamp(&s.IniFangyu, cfg.Init.Def)
	clamp(&s.IniSpe, cfg.Init.Speed)
	clamp(&s.IniQiangfa, cfg.Init.Qiang)
	clamp(&s.IniKangfa, cfg.Init.Kang)
	return changed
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
	if s.Grade >= summonpkg.SummonGradeMax {
		return exp
	}
	v := uint64(s.Exp) + uint64(exp)
	for s.Grade < summonpkg.SummonGradeMax {
		need := uint64(summonpkg.SummonNextExp(s.Grade))
		if need == 0 || v < need {
			break
		}
		v -= need
		s.Grade++
		ApplySummonGrowth(s)
	}
	if s.Grade >= summonpkg.SummonGradeMax {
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

// SummonNiepanTalents 涅槃加成：7 项资质（Zz*）各 +10，随后按新资质重算属性
// （HP/MP 按比例保留，见 ApplySummonGrowth）。
//
// 用户口径（2026-12-12 修订）：**涅槃只加资质上限，不加慧根**。
// 慧根（Ini*）的面板上限是配置的 max_init_*（统一 140），客户端进度条的
// range 也写死这个值，再往上加只会画出越界条；因此这里不再动 Ini*。
// 资质上限随 Grow 档位缩放，+10 落在面板允许的范围内。
// 涅槃本体走 442 summon_jinhua(id, 1)，同时把品质档 Grow +1。
func SummonNiepanTalents(s *SummonInstance) {
	if s == nil {
		return
	}
	const step uint32 = 10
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

// ---- 技能孔位解锁（464 装备校验用） ----

// summonSkillSlotJingjie 是 10 个技能孔位各自的最低境界要求，与客户端
// panel2/summon/summon_skill_panel.lua.dec:3-14 的 pos_to_jingjie 完全同表
// （下标 0 对应 1-based 孔位 1）。
var summonSkillSlotJingjie = [10]uint32{1, 3, 2, 5, 3, 4, 5, 6, 7, 8}

// summonSkillSlotGrow 是额外要求品质档的孔位（客户端 pos_to_grow 同表，1-based）。
var summonSkillSlotGrow = map[int]uint32{2: 2, 4: 3}

// SummonSkillSlotCount 是技能孔位数（客户端两页各 5 格）。
const SummonSkillSlotCount = 10

// SummonSkillSlotJingjie 返回 1-based 孔位要求的最低境界（客户端 pos_to_jingjie 同表）。
//
// 客户端拖拽技能时会先比 skill_info.skill_jingjie <= skill_wnd.jingjie
// （summon_skill_panel.lua.dec:1195-1219），服务端 464 必须同口径拦截，
// 否则改包就能把灵虚技能塞进缘生孔位。
func SummonSkillSlotJingjie(slot int) (uint32, bool) {
	if slot < 1 || slot > SummonSkillSlotCount {
		return 0, false
	}
	return summonSkillSlotJingjie[slot-1], true
}

// SummonSkillSlotUnlocked 判断 1-based 孔位 slot 是否已对该灵兽解锁。
// 规则与客户端 summon_skill_change_panel.set_select_skill_jingjie 一致：
//   - 孔位 2 / 4 看品质档（Grow ≥ 2 / 3），其余看境界；
//   - 越界孔位一律视为未解锁。
func SummonSkillSlotUnlocked(s *SummonInstance, slot int) bool {
	if s == nil || slot < 1 || slot > SummonSkillSlotCount {
		return false
	}
	// 零值兜底：未经 Normalize 的实例（旧档/测试构造）Jingjie/Grow 可能是 0，
	// 一律按 1 档处理，避免把合法装备请求误判成「孔位未解锁」。
	grow, jingjie := s.Grow, s.Jingjie
	if grow < 1 {
		grow = 1
	}
	if jingjie < 1 {
		jingjie = 1
	}
	if need, ok := summonSkillSlotGrow[slot]; ok {
		return grow >= need
	}
	return jingjie >= summonSkillSlotJingjie[slot-1]
}
