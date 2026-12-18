package fs2server

// state_normalize.go —— 归一化与境界等级辅助（由 state.go 拆分，仅文件组织调整，语义不变）。

import (
	summonpkg "fs2server/internal/summon"
	"math"
)

// Normalize 修正旧档缺字段与运行期脏数据（对齐 Python 进图时的校正）：
//   - scene/pos 零值兜底为 1001/(100,100)
//   - 境界按等级校正（早期升级只加了等级，没同步境界）
//   - 技能列表去空、去重
//   - 强系/法穿属性按等级档位归一化（iQiangfeng 等旧口径 982 重算，
//     iFashuChuantou/iFashuKangxing 补键，见 vxPropTierByLevel）
//   - 灵兽/法宝实例缺字段时按配置起步（旧档 Pets 只读迁移），灵兽 0/0 血蓝补齐初始档
//   - 出战 id 指向不存在的实例时清零
func (st *PlayerState) Normalize() {
	if st == nil {
		return
	}
	if st.SceneID == 0 {
		// 旧档缺字段：场景与坐标一起兜底。0 是合法坐标（地图边界），
		// 不能单独按 PosX/PosY==0 兜底，否则玩家走到边界后重登录会被
		// 错误重置到 (100,100) —— 这正是"只有第一次能回到下线坐标"的根因。
		st.SceneID = 1001
		st.PosX = 100
		st.PosY = 100
	}
	if want := JingjieByLevel(st.Level); st.JIngjie != want {
		st.JIngjie = want
	}
	// 升级门槛由等级决定（quest.go ExpNextForLevel）：旧档里写死的 3700 等
	// 历史值一律按当前等级重算，避免高等级仍然 3000 多经验就升级。
	if want := ExpNextForLevel(st.Level); st.ExpNext != want {
		st.ExpNext = want
	}
	// 老档没有 ItemInst/NextItemID：惰性建表并按已有 Items 分配实例 id，
	// 登录回放 365 与结算发奖都依赖这两个字段（客户端 item_mgr 只认数值 id）。
	if st.Items == nil {
		st.Items = map[string]uint32{}
	}
	if st.ItemInst == nil {
		st.ItemInst = map[string]uint32{}
	}
	if st.GemItems == nil {
		st.GemItems = map[uint32]string{}
	}
	// 老档没有飞行器列表：惰性初始化成空切片，保证补发时可直接 append。
	if st.FlyTools == nil {
		st.FlyTools = []FlyTool{}
	}
	// 老档没有成就表：惰性建表，达成与下发路径直接写。
	if st.AchieveStats == nil {
		st.AchieveStats = map[int32]int32{}
	}
	if st.AchieveDone == nil {
		st.AchieveDone = map[int32]int64{}
	}
	// 活动每日次数：惰性建表 + 跨天清零（北京时间）。
	NormalizeActivityDaily(st)
	// 灵隐护送：每日次数/免费刷新/进行中任务的跨天归一（北京时间）。
	// 跨天清掉未完成任务后，登录 Post 的 restoreEscortOnLogin 不会重发 467，
	// 客户端任务栏自然为空，不需要额外补 469。
	NormalizeEscort(st)
	// 家园：初始化/跨天恢复/离线任务结算（配置未加载时内部 no-op）。
	st.NormalizeHome()
	// 万兽鼎常规任务：清理非法任务 id / 越界击杀数（任务表未加载时跳过）。
	NormalizeWanshou(st)
	// 序章引擎：状态夹紧（Stage/Step/Count/QuizWrong）。
	NormalizeNewbie(st)
	// 主线 QuestEngine：map 字段惰性建表 + 非法 ActiveQuestID 清理。
	NormalizeQuest(st)
	for _, id := range st.ItemInst {
		if id > st.NextItemID {
			st.NextItemID = id
		}
	}
	for id := range st.GemItems {
		if id > st.NextItemID {
			st.NextItemID = id
		}
	}
	// 宝石独立实例迁移（幂等）：老档把宝石按 cType 堆在 Items 里，而客户端
	// 合成面板与镶嵌都需要每颗一个 item id。这里按数量拆到 GemItems，并删除
	// 聚合表/旧实例映射；拆分后再次登录不会重复拆。矿石（gem == 0）保持堆叠。
	for cType, count := range st.Items {
		item, ok := EquipGemItem(cType)
		if !ok || item.Gem != 1 || count == 0 {
			continue
		}
		for i := uint32(0); i < count; i++ {
			st.NextItemID++
			st.GemItems[st.NextItemID] = cType
		}
		delete(st.Items, cType)
		delete(st.ItemInst, cType)
	}

	seen := map[uint32]bool{}
	clean := st.Skills[:0]
	for _, id := range st.Skills {
		if id == 0 || seen[id] {
			continue
		}
		seen[id] = true
		clean = append(clean, id)
	}
	st.Skills = clean

	// 强系/法穿属性按等级档位归一化（2026-12-03）：缺键或仍是旧口径 982 的
	// 强系属性按角色等级重算（用户拍板「已有 982 也一起改」）；存档显式写入
	// 的其它值（含合法 0）尊重玩家数据不动。iFashuChuantou/iFashuKangxing
	// 旧档没有这两个键，按档位补齐——天命系控制命中率公式依赖法穿。
	if st.Attrs != nil {
		tier := vxPropTierByLevel(st.Level)
		for _, key := range qiangAttrKeys {
			if v, ok := st.Attrs[key]; !ok || v == qiangAttrDefault {
				st.Attrs[key] = tier.qiang
			}
		}
		if _, ok := st.Attrs["iFashuChuantou"]; !ok {
			st.Attrs["iFashuChuantou"] = tier.chuantou
		}
		if _, ok := st.Attrs["iFashuKangxing"]; !ok {
			st.Attrs["iFashuKangxing"] = tier.kangxing
		}
		// 战斗公式口径同步（属性加成审计第五轮 N-4 / §10.6）：
		// 玩家 st.Attrs 原本永不含 iGrade/iHpMax/iMpMax（建号只写 levelGrowAttrKeys，
		// 血蓝上限走 st.HPMax/st.MPMax 独立字段），导致 skills_data 里 509 处
		// #k(iHpMax)、93 处 #k(iMpMax)、1867 处 #k(iGrade) 对玩家取不到等级成长值；
		// 灵兽 summonAttrs 写的是完整值，两类单位口径不一致。
		// 这里按当前等级/上限直接赋值（幂等），levelSyncedAttrKeys 保证
		// growLevelAttrs 不会累加这三个键。面板不受影响：CharAttributes 的
		// propIGrade/propIHpMax/propIMpMax 走独立字段，不读 st.Attrs。
		// unitMaxHP 走 p.MaxHP + p.GearHPMax，不读 baseAttrs，故不会双算。
		st.Attrs["iGrade"] = uint64(st.Level)
		st.Attrs["iHpMax"] = uint64(st.HPMax)
		st.Attrs["iMpMax"] = uint64(st.MPMax)
	}

	// 宠物实例 id 迁移（2026-12-03）：早期建号用 1/2/… 作 summid，而客户端
	// hero.summon_list 以 summid 为键，1 与保留实体冲突 → 头像能画（靠 typeid/
	// resid）但点击事件绑不上，属性面板完全打不开（真机 429 click_summon 一次
	// 都没发出去）。对齐 Python 基线 stub_login.py:8061 的 uid*100+k+1。
	if len(st.Summons) > 0 && st.UID > 0 {
		remap := false
		for _, s := range st.Summons {
			if s.SummonID < 100 { // 旧建号 1..N；2001+ 的既有 id 视为显式分配，不迁移
				remap = true
				break
			}
		}
		if remap {
			oldFight := st.FightSummonID
			for i := range st.Summons {
				old := st.Summons[i].SummonID
				st.Summons[i].SummonID = st.UID*100 + uint32(i) + 1
				if oldFight == old {
					st.FightSummonID = st.Summons[i].SummonID
				}
			}
		}
	}

	// 老档没有实例列表：Pets 是 parsePets 的只读兼容层，按其中的 typeid
	// 生成灵兽实例（id 从 1 递增）；完全没有宠物时用建号赠送的默认灵兽。
	newSummons := st.Summons == nil
	newFabaos := st.FabaoList == nil
	if newSummons {
		if len(st.Pets) > 0 {
			st.Summons = make([]SummonInstance, 0, len(st.Pets))
			for i, pet := range st.Pets {
				s := NewSummonInstance(st.UID*100+uint32(i)+1, petTypeID(pet))
				// Pos 从 1 起（基线 stub_login.py:1749 "pos": _k+1）：客户端
				// summon_main_panel.init 用 insert_item(pos-1) 插行，pos=0 会
				// 变成 insert_item(-1) 把面板初始化打断——灵兽头像点不开的根因。
				s.Pos = int32(i + 1)
				st.Summons = append(st.Summons, s)
			}
		} else {
			def := NewSummonInstance(st.UID*100+1, defaultSummonTypeID)
			def.Pos = 1
			st.Summons = []SummonInstance{def}
		}
	}
	if newFabaos {
		fabao := NewFabaoInstance(defaultFabaoTypeID)
		fabao.FabaoID = 1
		st.FabaoList = []FabaoInstance{fabao}
	}
	// 老档已有灵兽实例可能带 0/0 血蓝（NewSummonInstance 接入前创建的）：
	// 战斗引擎按 HP<=0 视作死亡，补齐初始档让真实玩家也能正常出战。
	for i := range st.Summons {
		s := &st.Summons[i]
		if s.HP == 0 && s.MaxHP == 0 {
			s.HP, s.MaxHP = summonInitHP, summonInitHP
		}
		if s.MP == 0 && s.MaxMP == 0 {
			s.MP, s.MaxMP = summonInitMP, summonInitMP
		}
		// Pos 语义：>0 = 携带栏位（1..N），==0 = 仓库（灵兽寄存）。
		//
		// 老档（TalentInit=false）可能存过 0 基值（0 基时代落盘）：
		// 对它统一钳回 1 基，防止 summon_main_panel 的 insert_item(pos-1) 拿到 -1。
		// 新档（TalentInit=true）的 Pos==0 是**合法的仓库态**，必须原样保留，
		// 否则"存入仓库"每次登录都会被拉回携带列表。
		if s.Pos < 0 || (s.Pos == 0 && !s.TalentInit) {
			s.Pos = int32(i + 1)
		}
		// 成长档是客户端 GROW_TO_COLOR 的下标（1..4）。历史存档存在 grow=100
		// 这类旧口径脏数据，越界会让灵兽面板初始化时 set_text_color 报错、
		// 整个面板打不开（2026-12-06 uid=100003 真机实证），统一钳回 1。
		if s.Grow < 1 || s.Grow > SummonGrowMax {
			s.Grow = 1
		}
		// 新模型迁移：TalentInit=false 的旧档把 Grade 当品质档用，需换轨。
		if !s.TalentInit {
			migrateSummonToTalentModel(s)
		}
		// 越界钳制（新档也执行）：等级封顶、品质档合法、境界与等级一致。
		if s.Grade < 1 {
			s.Grade = 1
		}
		if s.Grade > summonpkg.SummonGradeMax {
			s.Grade, s.Exp = summonpkg.SummonGradeMax, 0
		}
		if s.Grow < 1 || s.Grow > SummonGrowMax {
			s.Grow = 1
		}
		if s.Jingjie != SummonJingjieByGrade(s.Grade) {
			s.Jingjie = SummonJingjieByGrade(s.Grade)
		}
		// 资质/慧根兜底（新档也执行）：历史存档存在超过面板上限的值
		// （真机 153/140、89/87、106/95 等），面板进度条范围由配置上限决定，
		// 越界会画到范围外。钳回后必须重算派生属性，否则 MaxHP/Att 仍按旧
		// 资质推导，面板数值与血条不一致。
		if clampSummonTalent(s) {
			ApplySummonGrowth(s)
		}
		// 技能形态一次性迁移（旧存档 SkillLib/Skills 是 base 形态）。
		//
		// 为什么必须独立成一条分支、不能只靠下面的 ApplySummonGrowth：
		// 那道门是 `Att==0 || Resid==0 || Name=="" || len(SkillLib)==0`，
		// 而待迁移的老存档恰恰字段齐全、SkillLib 非空（只是形态错），
		// 根本进不了那个门——只改 ApplySummonGrowth 等于迁移一次都不执行。
		//
		// 为什么必须放在 Jingjie 钳制之后：迁移按**当前境界**重算技能套装，
		// 境界没钳好就会按旧值取错档。
		if s.SkillVer < summonSkillVerCurrent {
			// v0/v1/v2 一律按当下的标准口径整套重发：v0/1 形态错（SkillLib 写成完整 id），
			// v2 形态对但内容错（魂/魔专精池互换、天生技缺档）。SkillVer=3 后不再重跑。
			ReissueSummonSkills(s)
		}
		// 点亮技能不得超过灵兽自身境界（用户口径 2026-12-13）：早期版本曾按
		// 全境界池点亮，老存档里会残留高于当前境界的条目，客户端页签会凭空
		// 多出高境界。幂等，裁干净后每次 Normalize 都是空操作。
		trimSummonSkillLibToJingjie(s)
		// 属性/形象/技能统一按配置与等级重建：resid 缺 → 头像白块；五维、
		// rarity、old_type_id 缺 → 客户端面板查表异常、点击灵兽无响应。
		if s.Att == 0 || s.Resid == 0 || s.Name == "" || len(s.SkillLib) == 0 {
			ApplySummonGrowth(s)
		}
	}
	// 栏位 pos 必须唯一且落在 1..N：历史存档出现过两只灵兽同为 pos=1，
	// 客户端按 pos 排序/插行会导致列表错位。仅在检测到重复或越界时按
	// 切片顺序整体重排，正常玩家的自定义排序不受影响。
	// Pos 语义：>0 = 携带栏位（1..N 唯一），==0 = 仓库（灵兽寄存，可多只）。
	// 重排只针对携带态 —— 早先 `p < 1` 会把 Pos==0 也判成脏值，
	// 导致仓库里的灵兽每次登录都被拉回携带列表，仓储功能形同虚设。
	posSeen := make(map[int32]bool, len(st.Summons))
	posDirty := false
	for i := range st.Summons {
		p := st.Summons[i].Pos
		if p == 0 {
			continue // 仓库态，合法，不参与重排
		}
		if p < 0 || p > int32(len(st.Summons)) || posSeen[p] {
			posDirty = true
			break
		}
		posSeen[p] = true
	}
	if posDirty {
		next := int32(1)
		for i := range st.Summons {
			if st.Summons[i].Pos == 0 {
				continue // 仓库态保持 0
			}
			st.Summons[i].Pos = next
			next++
		}
	}
	// 刚完成老档起步的实例给一个默认出战位；已有存档尊重玩家的取消出战。
	if newSummons && st.FightSummonID == 0 && len(st.Summons) > 0 {
		st.FightSummonID = st.Summons[0].SummonID
	}
	if newFabaos && st.FightFabaoID == 0 && len(st.FabaoList) > 0 {
		st.FightFabaoID = st.FabaoList[0].FabaoID
	}
	if st.FightSummonID != 0 && !hasSummon(st.Summons, st.FightSummonID) {
		st.FightSummonID = 0
	}
	if st.FightFabaoID != 0 && !hasFabao(st.FabaoList, st.FightFabaoID) {
		st.FightFabaoID = 0
	}
	if st.GourdExp == nil {
		st.GourdExp = map[string]uint64{}
	}
	if st.ShoulongSkills == nil {
		st.ShoulongSkills = map[uint32][]string{}
	}
	if st.ShoulongPets == nil {
		st.ShoulongPets = map[uint32]ShoulongRoll{}
	}
	if st.EggPets == nil {
		st.EggPets = map[uint32][]ShoulongRoll{}
	}
	// 组队阵法：老档没有等级/默认阵字段，按全阵 1 级起步。
	st.normalizeLineup()
	st.normalizeXinfa()
	st.normalizeEquipState()
	// 宝石实例属性：老档无属性字段，按哈希确定性补齐；同时清理悬空项。
	// 放在装备归一之后，孔位数组稳定后再对齐 EquipGemAttrs。
	normalizeGemAttrs(st)
	// 背包栏位迁移必须放在装备迁移之后：新版装备已从 Items 拆成实例，
	// 这里只处理剩余的普通堆叠与宝石/装备栏位。
	st.NormalizeBag()
	// 旧装备存量迁移放在背包迁移之后：此时栏位占用准确，便于把
	// "1 堆 N 件"原子拆成"N 个实例"（净增 N-1 栏位）；空位不足则保留堆形态。
	st.NormalizeLegacyEquipState()
	// 耐久初始化收尾：新旧装备的 Last 都已按配置补满，之后再出现 0 即为真实耗尽。
	st.DurabilityInited = true
	// 内丹槽位迁移放在灵兽实例迁移之后：OwnerID 合法性依赖 Summons，
	// 灵兽格数依赖等级派生的境界。
	st.NormalizeNeidan()
}

// petTypeID 从 parsePets 的 {"typeid": 11011} 项中取配置 id。
// JSON 解出的数字是 float64，手工构造的 map 可能是整型，两边都兼容。
// 非正数/超过 uint32 范围的值会回绕成非法 typeid，统一回退到默认灵兽。
func petTypeID(pet map[string]interface{}) uint32 {
	switch v := pet["typeid"].(type) {
	case uint32:
		if v > 0 {
			return v
		}
	case uint64:
		if v > 0 && v <= uint64(^uint32(0)) {
			return uint32(v)
		}
	default:
		if n := toInt64(pet["typeid"]); n > 0 && n <= math.MaxUint32 {
			return uint32(n)
		}
	}
	return defaultSummonTypeID
}

func hasSummon(list []SummonInstance, id uint32) bool {
	for i := range list {
		if list[i].SummonID == id {
			return true
		}
	}
	return false
}

func hasFabao(list []FabaoInstance, id uint32) bool {
	for i := range list {
		if list[i].FabaoID == id {
			return true
		}
	}
	return false
}

// JingjieByLevel 境界按等级推算（Python jingjie_by_level 的简化版）。
// 新号 Lv60 对应境界 3（见 stub_login.py:8271），这里按每 20 级一档。
func JingjieByLevel(level uint32) uint32 {
	if level == 0 {
		return 1
	}
	return (level-1)/20 + 1
}
