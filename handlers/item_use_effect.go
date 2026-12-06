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

	"fs2server"
	"fs2server/proto"
)

// runItemUseEffect 执行一条非确认型规则；确认型（shoulong）由 466 处理。
func runItemUseEffect(a *fs2server.PlayerActor, cfg *proto.RpcConfig, rule fs2server.ItemUseRule, cType string) {
	if a == nil || a.State == nil || cfg == nil {
		return
	}
	switch rule.Effect {
	case "equip_box":
		equipBoxEffect(a, cfg, rule, cType)
	case "summon_exp_gourd", "summon_qinmi_gourd":
		summonGourdEffect(a, cfg, cType)
	default:
		// shoulong 或未知效果：383 不执行，避免绕过确认框。
		return
	}
}

// summonGourdEffect 使用灵兽经验/亲密灵葫：把存量注入参战灵兽。
// 经验葫注入后仍溢出的部分退回葫中（不浪费）；存量归零才扣道具。
func summonGourdEffect(a *fs2server.PlayerActor, cfg *proto.RpcConfig, cType string) {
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
		consumeOneItem(a, cfg, cType)
	}
	SaveAfter(a)
}

// sendSummonInfoFrame 发 406 全量快照（升级后属性/经验/技能都变了）。
func sendSummonInfoFrame(a *fs2server.PlayerActor, cfg *proto.RpcConfig, s *fs2server.SummonInstance) {
	fi := cfg.ByName("rpc_client_summon_info")
	if fi == nil {
		return
	}
	if err := Send(a, cfg, fi.ID, summonInfoValues(s)); err != nil {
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
func equipBoxEffect(a *fs2server.PlayerActor, cfg *proto.RpcConfig, rule fs2server.ItemUseRule, cType string) {
	st := a.State
	if st.Items[cType] == 0 {
		return
	}

	pool := equipBoxPool(st, rule)
	if len(pool) == 0 {
		itemUseTip(a, cfg, "该宝盒暂无可获得的装备。")
		return
	}

	key := pool[rand.Intn(len(pool))]
	if err := GrantShajieItem(a, cfg, key, 1); err != nil {
		log.Printf("item_use: uid=%d 开装备宝盒发装备失败 cType=%s key=%s: %v", st.UID, cType, key, err)
		return
	}
	consumeOneItem(a, cfg, cType)

	name := rule.DisplayName
	if name == "" {
		name = cType
	}
	itemUseTip(a, cfg, "打开"+name+"，获得一件装备。")
	log.Printf("item_use: uid=%d 开装备宝盒 cType=%s 获得=%s(%s)", st.UID, cType, key, fs2server.NewEquipItemName(key))
	SaveAfter(a)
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
func consumeOneItem(a *fs2server.PlayerActor, cfg *proto.RpcConfig, cType string) {
	if err := ConsumeItem(a, cfg, cType, 1); err != nil {
		log.Printf("item_use: uid=%d 扣物品失败 cType=%s: %v", a.State.UID, cType, err)
	}
}

// itemUseTip 弹一条系统提示（387 chat，channel=12、poptype=1）。
func itemUseTip(a *fs2server.PlayerActor, cfg *proto.RpcConfig, msg string) {
	sendTeamTip(a, cfg, msg)
}
