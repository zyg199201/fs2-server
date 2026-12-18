package handlers

import (
	"log"
	"strconv"

	"fs2server"
	"fs2server/internal/protocol"
	"fs2server/internal/validate"
)

// handlers/trade.go 是 P4 玩家对玩家交易层的 rpc fid → 业务处理分派。
//
// fid 真值（embed/rpc.cfg，module:module/trade/main）：
//
// **values 个数口径（实测）**：proto.LoadRpcCfg 先塞 ctx 占位再按 arg_count 追加
// 真实 arg，PackCall 硬约束 len(values) == arg_count - 1，且 cfg 里第 1 个 arg 恒被
// 丢弃（C2S 侧那个 arg 就是 arg_type:3 的 ctx 槽位）。所以下面 values 一列与
// brief §3 差一位。完整核算表见 trade.go 文件头。
//
//	662 rpc_client_trade_begin        S2C 发 values=(i,i,i)=(trade_id,target,version) —— **开双方面板**
//	663 rpc_client_trade_close        S2C 发 values=(i)=(trade_id)
//	664 rpc_client_trade_lock         S2C 发 values=(i)=(trade_id) —— 674 时发给**对方**
//	665 rpc_client_trade_offer        S2C 发 values=(i,i,i,s,i)=(trade_id,item,pos,ctype,count)
//	666 rpc_client_trade_offer_failure S2C 发 values=(i,i)=(trade_id,item)
//	667 rpc_client_trade_offer_money  S2C 发 values=(i,i)=(trade_id,money)
//	668 rpc_client_trade_request      S2C **不发**（客户端无 handler，见 trade.go 文件头）
//	669 rpc_client_trade_takeoff      S2C 发 values=(i,i)=(trade_id,item)
//	670 rpc_server_accept_qiecuo      C2S **只登记**（系统设置开关，见下）
//	671 rpc_server_accept_trade       C2S **只登记**（系统设置开关，见下）
//	672 rpc_server_trade_agree        C2S 实现 values=(int32 trade_id)
//	673 rpc_server_trade_close        C2S 实现 values=(int32 trade_id)
//	674 rpc_server_trade_lock         C2S 实现 values=(int32 trade_id)
//	675 rpc_server_trade_offer        C2S 实现 values=(i,i,i)=(trade_id,item_id,pos)
//	676 rpc_server_trade_offer_money  C2S 实现 values=(i,i)=(trade_id,money)
//	677 rpc_server_trade_request      C2S 实现 values=(int32 对方 uid)
//	678 rpc_server_trade_respone     C2S 实现 values=(i,i)=(trade_id,decision)（客户端无调用点）
//	679 rpc_server_trade_takeoff      C2S 实现 values=(i,i,i)=(trade_id,item_id,pos)
//
// 方向约定 rpc_server_*=C2S / rpc_client_*=S2C（依据本目录 friend.go 文件头的客户端证据）。
//
// 为什么 670/671 不实现（brief §3.1 的"对方 uid"是错的）：它们的唯一客户端调用点在
// game/panel/main/system_setting_panel.lua.dec 的系统设置页 ——
//
//	:868 rpc_server_accept_trade(context, 1)     new_config.allow_trade = true
//	:870 rpc_server_accept_trade(context, 0)     new_config.allow_trade = false
//	:930 rpc_server_accept_qiecuo(context, 1)    chk_pk 勾选 → allow_pk = true
//	:940 rpc_server_accept_qiecuo(context, 0)   chk_pk 取消 → allow_pk = false
//
// 两条都是"玩家个人开关"，参数是 1|0 而不是"对方 uid"。因此 670/671 按
// "只登记 + 注释"处理，不注册。（brief 原本以为接受交易的是 670/671，实测并非如此。）
//
// 客户端调用点（arg 布局的直接证据，game/panel2/trade/trade_panel.lua.dec ——
// 注意面板类实际在这里，不是 brief 写的 game/panel/main/tradepanel.lua.dec）：
//	:230 rpc_server_trade_offer_money(ctx, self._trade_id, self:get_money_mine())
//	:231 rpc_server_trade_lock(ctx, self._trade_id)
//	:261 rpc_server_trade_agree(ctx, self._trade_id)
//	:309 rpc_server_trade_close(ctx, self._trade_id)
//	:388 rpc_server_trade_offer(ctx, self._trade_id, item_info.id, pos)
//	:60  rpc_server_trade_takeoff(ctx, self._trade_id, info.id, info._trade_pos)
// 发起点：game/panel2/heroprop/friend_info_panel.lua.dec:30、game/context2.lua.dec:1378
//		rpc_server_trade_request(ctx, id)
//
// trade_id 的处理口径：trade_id 是**服务端签发**的会话号 —— 客户端的
// self._trade_id 只由 662 rpc_client_trade_begin 的 init_variable 赋值
// （trade_panel.lua.dec:288）。因此业务层在 677 时分配 trade_id 并原样带回
// 所有 S2C 帧；handler 层拿到的 trade_id 原样透传、不校验。
// 678 无客户端调用点、668 无客户端 handler，故不存在"请求-应答"往返：
// 会话在 677 就建立（见 trade.go 的 Request），678 的 handler 只做"应答登记"。

// rpc 函数名，按名字注册，不硬编码编号。
const (
	fnServerTradeRequest    = "rpc_server_trade_request"     // 677 C2S 发起交易
	fnServerTradeRespone    = "rpc_server_trade_respone"     // 678 C2S 应答（注意 cfg 里就是 respone 拼写）
	fnServerTradeAgree      = "rpc_server_trade_agree"       // 672 C2S 同意
	fnServerTradeClose      = "rpc_server_trade_close"       // 673 C2S 收摊
	fnServerTradeLock       = "rpc_server_trade_lock"        // 674 C2S 锁定 toggle
	fnServerTradeOffer      = "rpc_server_trade_offer"       // 675 C2S 挂物品
	fnServerTradeOfferMoney = "rpc_server_trade_offer_money" // 676 C2S 挂钱
	fnServerTradeTakeoff    = "rpc_server_trade_takeoff"     // 679 C2S 撤回

	fnServerAcceptQiecuo = "rpc_server_accept_qiecuo" // 670 C2S 只登记（系统设置开关）
	fnServerAcceptTrade  = "rpc_server_accept_trade"  // 671 C2S 只登记（系统设置开关）
)

// TradeService 是交易层的门面：World 提供在线表（跨 actor 投递），Cfg 提供帧封包，
// TM/SM 分别是玩家对玩家交易与摆摊的业务层。
// 与 FriendService{World, Cfg} 同一持参写法，多加两个 manager 是因为
// 摆摊与交易行共用一张 dispatch 表（见 RegisterTradeHandlers）。
type TradeService struct {
	World *fs2server.World
	Cfg   *proto.RpcConfig
	TM    *fs2server.TradeManager
	SM    *fs2server.StallManager
}

// tradePeer 从 args[0] 取"对方 uid"，严格校验正整数。
func tradePeer(args []interface{}) (uint32, error) {
	v, err := validate.Int32(args, 0, 1, validate.MaxInt32)
	if err != nil {
		return 0, err
	}
	return uint32(v), nil
}

// peerOfSession 取 uid 当前所在 session 的另一方；不在交易中返回 0。
func (ts *TradeService) peerOfSession(uid uint32) uint32 {
	if ts == nil || ts.TM == nil {
		return 0
	}
	s := ts.TM.SessionOf(uid)
	if s == nil {
		return 0
	}
	if s.A == uid {
		return s.B
	}
	return s.A
}

// RequestHandler 处理 rpc_server_trade_request(677)：发起交易。args[0] = 对方 uid。
type RequestHandler struct{ TS *TradeService }

func (h RequestHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TS == nil || h.TS.TM == nil || a == nil || a.State == nil {
		return
	}
	if err := validate.ArgCount(args, 1, 1); err != nil {
		rejectErr(a, "trade.request", err)
		return
	}
	peer, err := tradePeer(args)
	if err != nil {
		rejectErr(a, "trade.request", err)
		return
	}
	if !h.TS.TM.Request(a.State.UID, peer) {
		log.Printf("trade: 发起交易被拒 uid=%d peer=%d", a.State.UID, peer)
	}
}

// ResponeHandler 处理 rpc_server_trade_respone(678)：应答登记。
// args = (int32 trade_id, int32 decision)，decision 1 接受 / 2 拒绝
// （与好友 549 的 1|2 同一惯例）。
//
// **这一版客户端没有这条的调用点**（全量 grep 只命中 rpc.cfg:3183），因此它不承担
// 建立会话的职责 —— 会话在 677 就建好了。这里只在 decision=2 时把会话拆掉（TM.Respond
// 会给双方发 663），accept 时是空操作。peer 从当前 session 取，不从 args 取
// （args[0] 是 trade_id 不是 uid）。
type ResponeHandler struct{ TS *TradeService }

func (h ResponeHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TS == nil || h.TS.TM == nil || a == nil || a.State == nil {
		return
	}
	if err := validate.ArgCount(args, 2, 2); err != nil {
		rejectErr(a, "trade.respone", err)
		return
	}
	if _, err := validate.Int32(args, 0, 1, validate.MaxInt32); err != nil {
		rejectErr(a, "trade.respone", err)
		return
	}
	decision, err := validate.Int32(args, 1, 1, 2)
	if err != nil {
		rejectErr(a, "trade.respone", err)
		return
	}
	peer := h.TS.peerOfSession(a.State.UID)
	if peer == 0 {
		return
	}
	accept := decision != 2
	if !h.TS.TM.Respond(a.State.UID, peer, accept) {
		log.Printf("trade: 应答登记被拒 uid=%d peer=%d accept=%v", a.State.UID, peer, accept)
	}
}

// AgreeHandler 处理 rpc_server_trade_agree(672)：确认交易。args[0] = trade_id（不校验）。
type AgreeHandler struct{ TS *TradeService }

func (h AgreeHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TS == nil || h.TS.TM == nil || a == nil || a.State == nil {
		return
	}
	if err := validate.ArgCount(args, 1, 1); err != nil {
		rejectErr(a, "trade.agree", err)
		return
	}
	if _, err := validate.Int32(args, 0, 1, validate.MaxInt32); err != nil {
		rejectErr(a, "trade.agree", err)
		return
	}
	if !allowDebounce(a, "trade.agree") {
		return
	}
	peer := h.TS.peerOfSession(a.State.UID)
	if peer == 0 {
		return
	}
	if !h.TS.TM.Agree(a.State.UID, peer) {
		log.Printf("trade: 同意被拒 uid=%d peer=%d", a.State.UID, peer)
	}
}

// CloseHandler 处理 rpc_server_trade_close(673)：收摊，整场回滚。
type CloseHandler struct{ TS *TradeService }

func (h CloseHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TS == nil || h.TS.TM == nil || a == nil || a.State == nil {
		return
	}
	if err := validate.ArgCount(args, 1, 1); err != nil {
		rejectErr(a, "trade.close", err)
		return
	}
	if _, err := validate.Int32(args, 0, 1, validate.MaxInt32); err != nil {
		rejectErr(a, "trade.close", err)
		return
	}
	peer := h.TS.peerOfSession(a.State.UID)
	if peer == 0 {
		return
	}
	if !h.TS.TM.Close(a.State.UID, peer) {
		log.Printf("trade: 收摊被拒 uid=%d peer=%d", a.State.UID, peer)
	}
}

// LockHandler 处理 rpc_server_trade_lock(674)：告诉**对方**"我这一侧锁定了"。
// args = (int32 trade_id)。客户端 handler 是 panel.lock_other()
// （game/net/trade.lua.dec:10-16），因此 TM.Lock 给 peerUID 发 664 而不是回发给自己。
type LockHandler struct{ TS *TradeService }

func (h LockHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TS == nil || h.TS.TM == nil || a == nil || a.State == nil {
		return
	}
	if err := validate.ArgCount(args, 1, 1); err != nil {
		rejectErr(a, "trade.lock", err)
		return
	}
	if _, err := validate.Int32(args, 0, 1, validate.MaxInt32); err != nil {
		rejectErr(a, "trade.lock", err)
		return
	}
	if !allowDebounce(a, "trade.lock") {
		return
	}
	peer := h.TS.peerOfSession(a.State.UID)
	if peer == 0 {
		return
	}
	if !h.TS.TM.Lock(a.State.UID, peer) {
		log.Printf("trade: 锁定被拒 uid=%d", a.State.UID)
	}
}

// offerItemKey 把客户端传来的 item_id 转成服务端 Items 表的键。
//
// 客户端 tradepanel.lua.dec:53 传的是 `item_info.id`（数值型 typeid，arg_type:0 → int32）；
// 服务端 PlayerState.Items 的键是字符串物品 id（如 "ZH00103"）。两者之间缺一张
// "typeid → itemID" 的物品表（本任务范围外，属物品层），这里先按 **十进制字符串**
// 透传，保证整条链路可跑通且不丢数据。接上物品表后把这一行换成查表即可。
func offerItemKey(args []interface{}, i int) (string, error) {
	v, err := validate.Int32(args, i, 1, validate.MaxInt32)
	if err != nil {
		return "", err
	}
	return strconv.Itoa(int(v)), nil
}

// OfferHandler 处理 rpc_server_trade_offer(675)：挂物品。
// args = (int32 trade_id, int32 item_id, int32 pos)。
// 客户端一次一件（tradepanel 里 self_item_up 是逐槽位挂，pos 是交易面板槽位号），
// 因此这里每次登记 1 件；pos 落在被丢弃的语义里，服务端不消费。
type OfferHandler struct{ TS *TradeService }

func (h OfferHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TS == nil || h.TS.TM == nil || a == nil || a.State == nil {
		return
	}
	if err := validate.ArgCount(args, 3, 3); err != nil {
		rejectErr(a, "trade.offer", err)
		return
	}
	if _, err := validate.Int32(args, 0, 1, validate.MaxInt32); err != nil {
		rejectErr(a, "trade.offer", err)
		return
	}
	itemID, err := offerItemKey(args, 1)
	if err != nil {
		rejectErr(a, "trade.offer", err)
		return
	}
	if _, err := validate.Int32(args, 2, 0, validate.MaxInt32); err != nil {
		rejectErr(a, "trade.offer", err)
		return
	}
	peer := h.TS.peerOfSession(a.State.UID)
	if peer == 0 {
		return
	}
	if !h.TS.TM.OfferItems(a.State.UID, peer, map[string]uint32{itemID: 1}) {
		log.Printf("trade: 挂物被拒 uid=%d item=%s", a.State.UID, itemID)
	}
}

// OfferMoneyHandler 处理 rpc_server_trade_offer_money(676)：挂钱。
// args = (int32 trade_id, int32 money)。
type OfferMoneyHandler struct{ TS *TradeService }

func (h OfferMoneyHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TS == nil || h.TS.TM == nil || a == nil || a.State == nil {
		return
	}
	if err := validate.ArgCount(args, 2, 2); err != nil {
		rejectErr(a, "trade.offer_money", err)
		return
	}
	if _, err := validate.Int32(args, 0, 1, validate.MaxInt32); err != nil {
		rejectErr(a, "trade.offer_money", err)
		return
	}
	money, err := validate.Int32(args, 1, 1, validate.MaxInt32)
	if err != nil {
		rejectErr(a, "trade.offer_money", err)
		return
	}
	if !allowDebounce(a, "trade.offer_money") {
		return
	}
	peer := h.TS.peerOfSession(a.State.UID)
	if peer == 0 {
		return
	}
	if !h.TS.TM.OfferMoney(a.State.UID, peer, uint64(money)) {
		log.Printf("trade: 挂钱被拒 uid=%d money=%d", a.State.UID, money)
	}
}

// TakeoffHandler 处理 rpc_server_trade_takeoff(679)：撤回自己挂的物品。
// args = (int32 trade_id, int32 item_id, int32 pos)；pos 不消费。
type TakeoffHandler struct{ TS *TradeService }

func (h TakeoffHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TS == nil || h.TS.TM == nil || a == nil || a.State == nil {
		return
	}
	if err := validate.ArgCount(args, 3, 3); err != nil {
		rejectErr(a, "trade.takeoff", err)
		return
	}
	if _, err := validate.Int32(args, 0, 1, validate.MaxInt32); err != nil {
		rejectErr(a, "trade.takeoff", err)
		return
	}
	itemID, err := offerItemKey(args, 1)
	if err != nil {
		rejectErr(a, "trade.takeoff", err)
		return
	}
	if _, err := validate.Int32(args, 2, 0, validate.MaxInt32); err != nil {
		rejectErr(a, "trade.takeoff", err)
		return
	}
	peer := h.TS.peerOfSession(a.State.UID)
	if peer == 0 {
		return
	}
	// 客户端整槽撤回（一件），count 传 0 表示"全部撤回这一项"
	if !h.TS.TM.TakeOff(a.State.UID, peer, itemID, 0) {
		log.Printf("trade: 撤回被拒 uid=%d item=%s", a.State.UID, itemID)
	}
}

// RegisterTradeHandlers 把**三个模块**（玩家对玩家交易 / 摆摊 / 交易行）的 C2S fid
// 全注册进同一张 dispatch 表。找不到 fid 的名字静默跳过（rpc.cfg 版本差异时不硬失败），
// 与 friend.go / team.go 同策略。
//
// 拆成两个函数而不是三个：dispatch 表只有一张，而摆摊与交易行的 handler 共用
// TradeService（见 handlers/stall.go），分成三个注册函数会让调用方必须记得
// 按顺序调三次、且没法用一个守卫测试断言"三个模块的 fid 都在同一张表里"。
func RegisterTradeHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig, ts *TradeService) {
	if dispatch == nil || cfg == nil || ts == nil || ts.World == nil || ts.Cfg == nil {
		return
	}
	registerStallHandlers(dispatch, cfg, ts)

	register := map[string]Handler{
		fnServerTradeRequest:    RequestHandler{TS: ts},
		fnServerTradeRespone:    ResponeHandler{TS: ts},
		fnServerTradeAgree:      AgreeHandler{TS: ts},
		fnServerTradeClose:      CloseHandler{TS: ts},
		fnServerTradeLock:       LockHandler{TS: ts},
		fnServerTradeOffer:      OfferHandler{TS: ts},
		fnServerTradeOfferMoney: OfferMoneyHandler{TS: ts},
		fnServerTradeTakeoff:    TakeoffHandler{TS: ts},
	}
	for name, h := range register {
		fi := cfg.ByName(name)
		if fi == nil {
			log.Printf("trade: rpc.cfg 缺 %s，跳过注册", name)
			continue
		}
		dispatch[fi.ID] = h
	}
}
