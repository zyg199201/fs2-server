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
	default:
		// shoulong 或未知效果：383 不执行，避免绕过确认框。
		return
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
	log.Printf("item_use: uid=%d 开装备宝盒 cType=%s 获得=%s(%s)", st.UID, cType, key, fs2server.EquipItemName(key))
	SaveAfter(a)
}

// equipBoxPool 组装候选池。
// 装备 key = 品质 + E/T + 门派 + 境界 + 部位编号，前 4 位即池前缀。
func equipBoxPool(st *fs2server.PlayerState, rule fs2server.ItemUseRule) []string {
	prefix := func(school int) string {
		return rule.Quality + rule.Class + strconv.Itoa(school) + strconv.Itoa(rule.Tier)
	}

	if st.School >= 1 && st.School <= 6 {
		return fs2server.EquipItemKeysByPrefix(prefix(int(st.School)))
	}

	// 老档/异常门派：退回全门派并集，避免开盒无结果。
	log.Printf("item_use: uid=%d School=%d 非法，装备池回退全门派", st.UID, st.School)
	var out []string
	for school := 1; school <= 6; school++ {
		out = append(out, fs2server.EquipItemKeysByPrefix(prefix(school))...)
	}
	return out
}

// consumeOneItem 扣掉 1 个物品：还有剩发 366，用完发 367 并清实例。
func consumeOneItem(a *fs2server.PlayerActor, cfg *proto.RpcConfig, cType string) {
	st := a.State
	if st == nil || st.Items[cType] == 0 {
		return
	}
	if st.ItemInst == nil {
		st.ItemInst = map[string]uint32{}
	}

	if st.Items[cType] <= 1 {
		delete(st.Items, cType)
		if inst := st.ItemInst[cType]; inst != 0 {
			if fi := cfg.ByName("rpc_client_item_del"); fi != nil {
				_ = Send(a, cfg, fi.ID, []interface{}{int32(inst)})
			}
			delete(st.ItemInst, cType)
		}
		return
	}

	st.Items[cType]--
	if inst := st.ItemInst[cType]; inst != 0 {
		if fi := cfg.ByName("rpc_client_item_amount"); fi != nil {
			_ = Send(a, cfg, fi.ID, []interface{}{int32(inst), int32(st.Items[cType])})
		}
	}
}

// itemUseTip 弹一条系统提示（387 chat，channel=12、poptype=1）。
func itemUseTip(a *fs2server.PlayerActor, cfg *proto.RpcConfig, msg string) {
	sendTeamTip(a, cfg, msg)
}
