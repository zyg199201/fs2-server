// npc_shop.go —— NPC 商店购买（806 rpc_server_buy）。
//
// 客户端调用：rpc_server_buy(ctx, npc_id, cType, count, section_id)
// rpc.cfg 的 arg_list 为 [隐式目标, npc_id, cType, count, section_id]，
// proto.UnpackCall 跳过隐式项后，args = [npc_id, cType, count, section_id]。

package handlers

import (
	"log"

	"fs2server"
	"fs2server/proto"
)

const fnServerShopBuy = "rpc_server_buy"

type shopBuyHandler struct {
	cfg *proto.RpcConfig
}

func (h shopBuyHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if a == nil || a.State == nil || h.cfg == nil {
		return
	}
	st := a.State
	if len(args) < 4 {
		log.Printf("npc_shop: uid=%d 购买参数不足 args=%v", st.UID, args)
		return
	}
	// args[0] 是 npc_id，服务端按 cType + section_id 定位商品，不依赖它。
	cType, _ := args[1].(string)
	count, ok := argInt32(args, 2)
	sectionID, _ := argInt32(args, 3)
	if cType == "" || !ok || count <= 0 {
		log.Printf("npc_shop: uid=%d 购买参数非法 cType=%q count=%d args=%v",
			st.UID, cType, count, args)
		return
	}
	if count > 99 {
		count = 99
	}

	_, good, found := fs2server.FindNPCShopGood(sectionID, cType)
	if !found {
		log.Printf("npc_shop: uid=%d 商品不存在 section=%d cType=%s", st.UID, sectionID, cType)
		sendShopTalk(a, "本店没有这件商品。")
		return
	}

	total := uint64(good.Price) * uint64(count)
	if total == 0 {
		return
	}
	if st.Cash < total {
		sendShopTalk(a, "金钱不足，无法购买。")
		return
	}

	st.Cash -= total
	if err := GrantShajieItem(a, h.cfg, cType, uint32(count)); err != nil {
		st.Cash += total // 发放失败退款，避免扣钱丢货
		log.Printf("npc_shop: uid=%d 购买发货失败 %s x%d: %v", st.UID, cType, count, err)
		sendShopTalk(a, "购买失败，请稍后再试。")
		return
	}
	// 495 全量属性刷新金钱显示；365 已由 GrantShajieItem 下发。
	sendEquipAttrs(a, st)
	SaveAfter(a)
	log.Printf("npc_shop: uid=%d 购买 %s(%s) x%d 花费=%d 剩余=%d",
		st.UID, good.Name, cType, count, total, st.Cash)
}

func sendShopTalk(a *fs2server.PlayerActor, msg string) {
	if a == nil || a.Out == nil {
		return
	}
	a.SendOut(fs2server.BuildNPCTalk(10001, "", "", msg))
}

// RegisterShopHandlers 注册 806。
func RegisterShopHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig) {
	if dispatch == nil || cfg == nil {
		return
	}
	fi := cfg.ByName(fnServerShopBuy)
	if fi == nil {
		log.Printf("npc_shop: rpc.cfg 缺 %s", fnServerShopBuy)
		return
	}
	dispatch[fi.ID] = shopBuyHandler{cfg: cfg}
}
