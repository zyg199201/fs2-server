package handlers

// item_use_effect.go —— 右键物品规则效果（383/466 共用）。
//
// 规则表见 fs2server/item_use_rule.go；本文件只负责执行效果：
//   - equip_box：按本门派 + 境界 + 品质 + 套装类型抽一件旧版装备，365 发放并扣盒；
//   - shoulong：不在这里执行，兽笼走 428 确认 → 466 的既有链路。
//
// 383/466 handler 都在玩家 actor goroutine 内（server.go DispatchMsg），
// 因此这里直接读写 a.State，最后用 SaveAfter 落盘。

import (
	itembag "fs2server/internal/bag"
	equipcfg "fs2server/internal/equip"
	proto "fs2server/internal/protocol"
	summonpkg "fs2server/internal/summon"
	"log"
	"math"
	"math/rand"
	"strconv"
	"strings"
	"time"

	"fs2server"
)

// runItemUseEffect 执行一条非确认型规则；确认型（shoulong）由 466 处理。
// runItemUseEffect 执行一条非确认型规则；确认型（shoulong）由 466 处理。
// preferInstID 是玩家右键的实例 id：扣减优先扣那一格（ConsumeItemPrefer），
// 否则客户端收到的 367/366 与玩家操作错位（点 A 格删 B 格）。
func runItemUseEffect(a *fs2server.PlayerActor, cfg *proto.RpcConfig, rule fs2server.ItemUseRule, cType string, preferInstID int32) {
	if a == nil || a.State == nil || cfg == nil {
		return
	}
	switch rule.Effect {
	case "equip_box":
		equipBoxEffect(a, cfg, rule, cType, preferInstID)
	case "summon_exp_gourd", "summon_qinmi_gourd":
		summonGourdEffect(a, cfg, cType, preferInstID)
	case "xinfa_book":
		xinfaBookEffect(a, cfg, rule, cType, preferInstID)
	case "lineup_skill":
		lineupSkillEffect(a, cfg, rule, cType, preferInstID)
	case "gift":
		giftEffect(a, cfg, cType, preferInstID)
	default:
		// shoulong 或未知效果：383 不执行，避免绕过确认框。
		return
	}
}

// giftEffect 打开礼包：按 gift_rewards.json 发放奖励，再扣掉 1 个礼包。
// 客户端 info_gift_item 没有内容字段，奖励只能由服务端配置决定。
func giftEffect(a *fs2server.PlayerActor, cfg *proto.RpcConfig, cType string, preferInstID int32) {
	st := a.State
	if st == nil || st.Items[cType] == 0 {
		return
	}
	rewards := itembag.GiftRewardsFor(cType)
	if len(rewards) == 0 {
		itemUseTip(a, cfg, "该礼包暂未配置内容，服务端不会打开。")
		return
	}
	giftName := cType
	if m, ok := itembag.ItemMetaOf(cType); ok && m.Name != "" {
		giftName = m.Name
	}
	// 先确认至少能放下第一件奖励，避免「礼包被扣了、东西没拿到」。
	if len(rewards) > 0 && !st.HasFreeSlots(1) {
		itemUseTip(a, cfg, "背包已满，无法打开"+giftName+"。")
		return
	}
	got := make([]string, 0, len(rewards))
	for _, r := range rewards {
		if err := GrantShajieItem(a, cfg, r.CType, r.Amount); err != nil {
			log.Printf("item_use: uid=%d 开礼包 %s 发奖励 %s x%d 失败: %v",
				st.UID, cType, r.CType, r.Amount, err)
			itemUseTip(a, cfg, "背包空间不足，礼包未打开。")
			return
		}
		name := r.CType
		if m, ok := itembag.ItemMetaOf(r.CType); ok && m.Name != "" {
			name = m.Name
		}
		got = append(got, name+"×"+strconv.FormatUint(uint64(r.Amount), 10))
	}
	consumeOneItem(a, cfg, cType, preferInstID)
	itemUseTip(a, cfg, "打开"+giftName+"，获得"+strings.Join(got, "、")+"。")
	log.Printf("item_use: uid=%d 开礼包 %s 获得=%v", st.UID, cType, got)
	SaveAfter(a)
}

// eggItemOpenEffect 处理 383 右键灵兽蛋：生成 1 只候选并下发 412，
// 客户端弹出灵兽蛋面板，点确认后走 438 创建灵兽并扣蛋。
// 蛋本身不在这里扣，避免玩家打开面板又关闭时丢蛋。
func eggItemOpenEffect(a *fs2server.PlayerActor, cfg *proto.RpcConfig, itemID int32, cType string, grow uint32) {
	st := a.State
	if st == nil || cfg == nil || itemID <= 0 {
		return
	}
	rolls := fs2server.EggRolls(cType, 1)
	if len(rolls) == 0 {
		itemUseTip(a, cfg, "该灵兽蛋暂无可孵化的灵兽。")
		return
	}
	fs2server.EnsureEggPets(st)
	st.EggPets[uint32(itemID)] = rolls
	fi := cfg.ByName("rpc_client_summon_open_egg_panel")
	if fi == nil {
		log.Printf("item_use: uid=%d 缺 rpc_client_summon_open_egg_panel，蛋面板无法打开", st.UID)
		return
	}
	if err := Send(a, cfg, fi.ID, []interface{}{
		int32(itemID), eggInfoMap(&rolls[0]), int32(0), int32(0),
	}); err != nil {
		log.Printf("item_use: uid=%d 发蛋面板失败 cType=%s: %v", st.UID, cType, err)
		return
	}
	log.Printf("item_use: uid=%d 打开灵兽蛋 %s inst=%d grow=%d typeid=%d",
		st.UID, cType, itemID, grow, rolls[0].TypeID)
}

// xinfaBookEffect 使用心法秘录（ZH00390 / 高级 ZH00391）：
// 每日次数未满时 +熟练度（普通 100 / 高级 200），并刷新心法面板顶部数值。
//
// 每日重置口径见 XinfaState.BookDay（本地日期 yyyymmdd），与其它每日玩法定一致。
func xinfaBookEffect(a *fs2server.PlayerActor, cfg *proto.RpcConfig, rule fs2server.ItemUseRule, cType string, preferInstID int32) {
	st := a.State
	if st == nil {
		return
	}
	if st.Items[cType] == 0 {
		return
	}
	st.NormalizeXinfa()
	if st.XinfaBookRemain() <= 0 {
		itemUseTip(a, cfg, "你今日心法秘录和高级心法秘录已达到使用上限了哦，练习心法非一朝一夕之事，请改日再使用。")
		return
	}
	gain := uint64(rule.Exp)
	if gain == 0 {
		// 规则表缺 exp 时按物品名兜底，避免静默不生效。
		gain = uint64(fs2server.XinfaExpPerBook)
		if cType == fs2server.XinfaItemBookHigh {
			gain = uint64(fs2server.XinfaExpPerBookHigh)
		}
	}
	if uint64(st.Xinfa.Exp)+gain > uint64(xinfaExpCeiling) {
		itemUseTip(a, cfg, "心法熟练度已达上限。")
		return
	}
	st.Xinfa.Exp += uint32(gain)
	st.Xinfa.BookUsed++
	consumeOneItem(a, cfg, cType, preferInstID)

	// 1453 update_xinfa：刷新面板顶部熟练度/剩余次数/清心丹需求。
	h := xinfaHandler{Cfg: cfg}
	h.sendUpdateXinfa(st, a)
	itemUseTip(a, cfg, "使用心法秘录，获得"+strconv.FormatUint(gain, 10)+"点心法熟练度。")
	SaveAfter(a)
}

// lineupSkillEffect 使用 XX秘传阵图：给对应阵法加熟练度并自动升级。
// 数值口径见 fs2server/lineup_state.go（每级 100 熟练，每张图 +5）。
// 阵法加成只在组队战斗中生效，数值按队长等级（队长所持该阵等级）。
func lineupSkillEffect(a *fs2server.PlayerActor, cfg *proto.RpcConfig, rule fs2server.ItemUseRule, cType string, preferInstID int32) {
	st := a.State
	if st == nil || st.Items[cType] == 0 {
		return
	}
	id := rule.Lineup
	if id == 0 {
		if lid, ok := fs2server.LineupIDForItem(cType); ok {
			id = lid
		}
	}
	cfgRow, ok := fs2server.LineupCfgOf(id)
	if !ok {
		itemUseTip(a, cfg, "该阵图未配置对应阵法，使用无效。")
		return
	}
	gain := uint32(rule.Exp)
	if gain == 0 {
		gain = fs2server.LineupSkillItemGain
	}
	// 已满级且熟练也满：不再消耗阵图，避免玩家白扔道具。
	if st.LineupLevel(id) >= fs2server.LineupMaxLevel && st.LineupSkill(id) >= fs2server.LineupSkillPerLevel {
		itemUseTip(a, cfg, cfgRow.Name+"阵法已达满级，无需再使用阵图。")
		return
	}
	level, up := st.AddLineupSkill(id, gain)
	consumeOneItem(a, cfg, cType, preferInstID)
	SaveAfter(a)

	name := cfgRow.Name
	if name == "" {
		name = cType
	}
	msg := "使用" + name + "阵图，阵法熟练度 +" + strconv.FormatUint(uint64(gain), 10) + "。"
	if up {
		msg += "阵法升至 " + strconv.FormatInt(int64(level), 10) + " 级！"
	} else if level >= fs2server.LineupMaxLevel && st.LineupSkill(id) >= fs2server.LineupSkillPerLevel {
		msg += "阵法已满级。"
	}
	itemUseTip(a, cfg, msg)
	sendLineupInfo(a, cfg)
	log.Printf("item_use: uid=%d 使用阵图 %s → 阵 %d 等级=%d 熟练=%d",
		st.UID, cType, id, level, st.LineupSkill(id))
}

// summonGourdEffect 使用灵兽经验/亲密灵葫：把存量注入参战灵兽。
// 经验葫注入后仍溢出的部分退回葫中（不浪费）；存量归零才扣道具。
func summonGourdEffect(a *fs2server.PlayerActor, cfg *proto.RpcConfig, cType string, preferInstID int32) {
	st := a.State
	if st.Items[cType] == 0 {
		return
	}
	if st.GourdExp == nil || st.GourdExp[cType] == 0 {
		itemUseTip(a, cfg, "灵葫里没有可用的存量。")
		return
	}
	s := summonByID(st, st.FightSummonID)
	if s == nil {
		itemUseTip(a, cfg, "请先设置参战灵兽。")
		return
	}
	amount := st.GourdExp[cType]
	if cType == fs2server.SummonGourdExpType {
		if s.Grade >= summonpkg.SummonGradeMax {
			itemUseTip(a, cfg, "灵兽已达最高等级，无法使用。")
			return
		}
		left := fs2server.SummonGainExp(s, uint32(amount))
		if left == 0 {
			delete(st.GourdExp, cType)
		} else {
			st.GourdExp[cType] = uint64(left)
		}
		sendSummonInfoFrame(a, cfg, s)
	} else {
		if uint64(s.Qinmi)+amount > math.MaxUint32 {
			s.Qinmi = math.MaxUint32
		} else {
			s.Qinmi += uint32(amount)
		}
		delete(st.GourdExp, cType)
		sendSummonQinmiFrame(a, cfg, s)
	}
	if st.GourdExp[cType] == 0 {
		delete(st.GourdExp, cType)
		consumeOneItem(a, cfg, cType, preferInstID)
	}
	SaveAfter(a)
}

// sendSummonInfoFrame 发 406 全量快照（升级后属性/经验/技能都变了）。
func sendSummonInfoFrame(a *fs2server.PlayerActor, cfg *proto.RpcConfig, s *fs2server.SummonInstance) {
	fi := cfg.ByName("rpc_client_summon_info")
	if fi == nil {
		return
	}
	if err := Send(a, cfg, fi.ID, summonInfoValues(a.State, s)); err != nil {
		log.Printf("item_use: uid=%d 发 406 失败: %v", a.State.UID, err)
	}
}

// sendSummonQinmiFrame 发 418 亲密度数组。
func sendSummonQinmiFrame(a *fs2server.PlayerActor, cfg *proto.RpcConfig, s *fs2server.SummonInstance) {
	fi := cfg.ByName("rpc_client_summon_qinmi_info")
	if fi == nil {
		return
	}
	values := []interface{}{int32(s.SummonID), []interface{}{int32(s.Qinmi)}}
	if err := Send(a, cfg, fi.ID, values); err != nil {
		log.Printf("item_use: uid=%d 发 418 失败: %v", a.State.UID, err)
	}
}

// equipBoxEffect 打开一个装备宝盒。
func equipBoxEffect(a *fs2server.PlayerActor, cfg *proto.RpcConfig, rule fs2server.ItemUseRule, cType string, preferInstID int32) {
	st := a.State
	if st.Items[cType] == 0 {
		return
	}
	begin := time.Now()

	pool := equipBoxPool(st, rule)
	if len(pool) == 0 {
		itemUseTip(a, cfg, "该宝盒暂无可获得的装备。")
		return
	}
	// 过滤已收集部位：重复的新装备在客户端只能丢弃，没有使用价值。
	// 池里还有未收集部位时只从这些部位里抽；全部收集完则不消耗宝盒并提示。
	unowned := make([]string, 0, len(pool))
	for _, k := range pool {
		if !equipPieceCollected(st, k) {
			unowned = append(unowned, k)
		}
	}
	if len(unowned) == 0 {
		itemUseTip(a, cfg, "该宝盒内的装备均已收集，暂不打开。")
		return
	}

	key := unowned[rand.Intn(len(unowned))]
	// 失败必须告知玩家：旧实现只写日志就 return，玩家端毫无反馈，
	// 于是反复右键（2026-12-08「要点好几次才能打开」的体感来源之一）。
	if err := GrantShajieItem(a, cfg, key, 1); err != nil {
		log.Printf("item_use: uid=%d 开装备宝盒发装备失败 cType=%s key=%s: %v", st.UID, cType, key, err)
		itemUseTip(a, cfg, "背包已满，无法获得装备，请先清理背包。")
		return
	}
	consumeOneItem(a, cfg, cType, preferInstID)

	name := rule.DisplayName
	if name == "" {
		name = cType
	}
	itemUseTip(a, cfg, "打开"+name+"，获得一件装备。")
	// 耗时诊断（不改变行为）：若服务端这段耗时明显，说明卡顿在这里；
	// 否则问题在客户端渲染/资源加载。
	log.Printf("item_use: uid=%d 开装备宝盒 cType=%s 获得=%s(%s) 耗时=%v",
		st.UID, cType, key, equipcfg.NewEquipItemName(key), time.Since(begin))
	SaveAfter(a)
}

// equipPieceCollected 判断新版装备部位是否已在收集面板点亮。
//
// 判定按「套系 + 派系 + 等级档 + 部位」：100002/100003 各自覆盖 30~110 全部等级、
// 18 个派系，任何一层合并都会把别的档/别的派系一起点亮，导致宝盒误判
// "均已收集"（2026-12-13 用户报）。EquipCollectedByLevel 与收集面板
// 每组 12 格的展示口径一一对应。
func equipPieceCollected(st *fs2server.PlayerState, key string) bool {
	if st == nil {
		return false
	}
	cfg, ok := equipcfg.NewEquipConfigByKey(key)
	if !ok || cfg.SetID == 0 || cfg.PlaceIndex == 0 {
		return false
	}
	lidx := equipcfg.CollectLevelIndex(cfg.LevelLimit)
	if lidx == 0 {
		return st.EquipCollected[cfg.SetID][cfg.PlaceIndex]
	}
	dept := cfg.Department
	if dept == "" {
		dept = "通用"
	}
	places := st.EquipCollectedByLevel[equipcfg.EquipCollectedLevelKey(cfg.SetID, lidx)][dept]
	return places[cfg.PlaceIndex]
}

// equipBoxPool 组装候选池。
// 封神2 客户端的「装备包裹」只认新版装备（newequip_item_info），
// key = 品质 + E + 门派字母 + 境界 + 部位，前 4 位即池前缀。
// 新系统没有 T（套装）物品，套装宝盒暂用同品质普通池。
func equipBoxPool(st *fs2server.PlayerState, rule fs2server.ItemUseRule) []string {
	tier := strconv.Itoa(rule.Tier)
	poolFor := func(schoolLetter, quality string) []string {
		keys := equipcfg.NewEquipItemKeysByPrefix(quality + "E" + schoolLetter + tier)
		if rule.Place <= 0 {
			return keys
		}
		// 指定部位（如 30级珍稀武器宝箱 place=1）：只保留 place_index 命中的装备，
		// 避免武器宝箱开出帽子/衣服。部位口径见 NewEquipConfig.PlaceIndex（1 武器…12 护腕）。
		out := make([]string, 0, len(keys))
		for _, k := range keys {
			if cfg, ok := equipcfg.NewEquipConfigByKey(k); ok && int(cfg.PlaceIndex) == rule.Place {
				out = append(out, k)
			}
		}
		return out
	}
	// 缘生境界（tier=1）只有 G 品质；精良宝盒（B）需要回退到 G。
	pickFor := func(schoolLetter, quality string) []string {
		if pool := poolFor(schoolLetter, quality); len(pool) > 0 {
			return pool
		}
		if rule.Tier == 1 {
			return poolFor(schoolLetter, "G")
		}
		return nil
	}

	if st.School >= 1 && st.School <= 6 {
		return pickFor(string(rune('A'+st.School-1)), rule.Quality)
	}

	// 老档/异常门派：退回全门派并集，避免开盒无结果。
	log.Printf("item_use: uid=%d School=%d 非法，装备池回退全门派", st.UID, st.School)
	var out []string
	for school := 1; school <= 6; school++ {
		out = append(out, pickFor(string(rune('A'+school-1)), rule.Quality)...)
	}
	return out
}

// consumeOneItem 扣掉 1 个物品，统一走 ConsumeItem（逐堆回 366/367）。
// preferToUint 把 383 传来的实例 id（int32）转成 ConsumeItemPrefer 的参数；
// ≤0 = 未指定，返回 0（按 slot 顺序扣，与旧 ConsumeItem 行为一致）。
func preferToUint(v int32) uint32 {
	if v <= 0 {
		return 0
	}
	return uint32(v)
}

func consumeOneItem(a *fs2server.PlayerActor, cfg *proto.RpcConfig, cType string, preferInstID int32) {
	if err := ConsumeItemPrefer(a, cfg, cType, 1, preferToUint(preferInstID)); err != nil {
		log.Printf("item_use: uid=%d 扣物品失败 cType=%s: %v", a.State.UID, cType, err)
	}
}

// itemUseTip 弹一条系统提示（387 chat，channel=12、poptype=1）。
func itemUseTip(a *fs2server.PlayerActor, cfg *proto.RpcConfig, msg string) {
	sendTeamTip(a, cfg, msg)
}
