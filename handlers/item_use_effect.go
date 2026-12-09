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
	"log"
	"math"
	"math/rand"
	"strconv"
	"time"

	"fs2server"
	"fs2server/proto"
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
	default:
		// shoulong 或未知效果：383 不执行，避免绕过确认框。
		return
	}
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
		if s.Grade >= fs2server.SummonGradeMax {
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
		st.UID, cType, key, fs2server.NewEquipItemName(key), time.Since(begin))
	SaveAfter(a)
}

// equipPieceCollected 判断新版装备部位是否已在收集面板点亮。
func equipPieceCollected(st *fs2server.PlayerState, key string) bool {
	if st == nil {
		return false
	}
	cfg, ok := fs2server.NewEquipConfigByKey(key)
	if !ok || cfg.SetID == 0 || cfg.PlaceIndex == 0 {
		return false
	}
	return st.EquipCollected[cfg.SetID][cfg.PlaceIndex]
}

// equipBoxPool 组装候选池。
// 封神2 客户端的「装备包裹」只认新版装备（newequip_item_info），
// key = 品质 + E + 门派字母 + 境界 + 部位，前 4 位即池前缀。
// 新系统没有 T（套装）物品，套装宝盒暂用同品质普通池。
func equipBoxPool(st *fs2server.PlayerState, rule fs2server.ItemUseRule) []string {
	tier := strconv.Itoa(rule.Tier)
	poolFor := func(schoolLetter, quality string) []string {
		return fs2server.NewEquipItemKeysByPrefix(quality + "E" + schoolLetter + tier)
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
