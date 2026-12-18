package handlers

import (
	"log"
	"strconv"

	"fs2server"
	"fs2server/internal/protocol"
	"fs2server/internal/validate"
)

// handlers/stall.go 是 P4 摆摊 + 交易行层的 rpc fid → 业务处理分派。
//
// 摆摊 fid 真值（embed/rpc.cfg，module:module/trade/stall）：
//
// **values 个数 = arg_count - 1**（实测口径，同上面 662-679 的核算表）。
//
//	834 rpc_client_search_stall_result arg_count 4 values=(i,i,i,[search_stall_goods_t]) S2C 发（搜索结果页）
//	835 rpc_client_search_stall_timeout arg_count 2 values=(int32)            S2C **只登记**
//	836 rpc_client_sell_record          arg_count 2 values=(i,s)                 S2C **只登记**
//	837 rpc_client_stall_begin          arg_count 4 values=(i,i,s,[stall_goods_on_t]) S2C **只登记**
//	838 rpc_client_stall_close          arg_count 2 values=(int32)                S2C **只登记**
//	839 rpc_client_stall_goods          arg_count 5 values=(i,i,i,i,[stall_goods_t]) S2C 发（摊位列表）
//	840 rpc_client_stall_off_ok         arg_count 3 values=(i,i)                  S2C **只登记**
//	841 rpc_client_stall_on_ok          arg_count 4 values=(i,i,i)                 S2C **只登记**
//	842 rpc_server_search_stall_buy    arg_count 6 values=(i,i,i,i,i)=(StallMan,StallId,item.id,count,price) C2S 实现
//	843 rpc_server_search_stall_goods  arg_count 8 values=(s,s,i,i,i,i,i)=(selected_key,search_text,start,count,opt1,opt2,opt3) C2S 实现
//	844 rpc_server_stall_buy           arg_count 6 values=(i,i,i,i,i)=(owner_id,stall_id,item.id,count,price) C2S 实现
//	845 rpc_server_stall_close         arg_count 2 values=(int32 stall_id)       C2S 实现（收摊）
//	846 rpc_server_stall_look          arg_count 2 values=(int32 stall_id)       C2S **只登记**
//	847 rpc_server_stall_look_end      arg_count 2 values=(int32 stall_id)       C2S **只登记**
//	848 rpc_server_stall_off           arg_count 3 values=(i,i)=(stall_id,item_id) C2S 实现（下架）
//	849 rpc_server_stall_on            arg_count 4 values=(i,i,i)=(stall_id,item_id,price) C2S 实现（上架）
//	850 rpc_server_stall_rename        arg_count 3 values=(i,s)=(stall_id,sign)    C2S **只登记**
//	851 rpc_server_stall_request        arg_count 1 values=()                       C2S 实现（请求摊位列表）
//
// 关键：845 与 848 的 values **不是** brief 写的 0 个 —— 845 收到 1 个 stall_id、
// 848 收到 (stall_id, item_id)，所以 848 的 item_id 在 args[1] 而不是 args[0]。
//
// 交易行 fid 真值（module:module/jiaoyihang/main）。
// values 个数 = arg_count - 1（实测口径，见 handlers/trade.go 文件头的核算表）：
//
//	1861 rpc_client_jiaoyihang_fetch_page       S2C 发 values=(i,i,[class284])=(page,maxPage,pageData)
//	1862 rpc_client_jiaoyihang_get_min_price    S2C **只登记**
//	1863 rpc_client_jiaoyihang_open_panel       S2C **只登记**（values=0）
//	1864 rpc_client_jiaoyihang_search_time_out  S2C **只登记**
//	1865 rpc_server_jiaoyihang_add_new_trade    C2S 实现 values=(i,i)=(itemID,unit_price)
//	1866 rpc_server_jiaoyihang_buy_trade        C2S **只登记** values=(int32 _tradeID)
//	1867 rpc_server_jiaoyihang_cacel_trade      C2S **只登记** values=(int32 _tradeID)（cfg 里就是 cacel 拼写）
//	1868 rpc_server_jiaoyihang_fetch_my_trade   C2S 实现 values=(int32 page)
//	1869 rpc_server_jiaoyihang_fetch_page       C2S 实现 values=(i,i)=(typeID,page)
//	1870 rpc_server_jiaoyihang_get_min_price    C2S **只登记** values=(string itemType)
//	1871 rpc_server_jiaoyihang_search           C2S 实现 values=(s,i,i)=(keyword,page,flag)
//
// **class_index 是 0 基的 —— 这里最容易数错一位**：proto.LoadRpcCfg 读 cfg 时做
// `StructIndex: ci + 1`（proto/rpc_cfg.go:116,124），StructByIndex 再取 Structs[idx-1]。
// 所以 cfg 的 class_index:K 指 `class_name` 出现顺序里的**第 K+1 个**。既有先例可交叉
// 验证这条口径：rpc_client_friend_info(537) 写 `class_index:91`，而 friend_t 是第 **92**
// 个 class_name（cfg:466）—— handlers/friend.go:282 的 friendTArg 正是按这个结构在发真数据。
//
// 由此三条结构体数组的类号全部**对得上**，不是 cfg 标错：
//
//	834 的 class_index:142 → 第 143 个 = **search_stall_goods_t**（cfg:743，6 字段，
//	     多出的 **iStallMan / iStallId** 正是 842 客户端调用点 StallMan/StallId 的用途）；
//	839 的 class_index:141 → 第 142 个 = **stall_goods_t**（cfg:738，cType/item/cnt/price）；
//	1861 的 class_index:284 → 第 285 个 = **TradePack**（cfg:1512，8 字段），
//	     不是 gift_skill（cfg:1509 是第 284 个）。
//
// 因此 834 / 839 / 1861 **发真行数据**，不需要改 embed/rpc.cfg。行构造在根包
// stall.go 的 searchStallRows / stallGoodsRows / tradePackRows，字段名必须与 cfg 的
// field_name 完全一致（packStruct 按名字取键，proto/rpc_codec.go:80-107）。
//
// 仍只登记的 S2C 及原因（不是"发不了"，是语义缺证据）：
//
//	835/836/838/840/841 纯标量 arg，客户端没有对应的"何时算上架成功/下架成功/卖出"
//	     时点定义，本层没有可发的真值；
//	837 rpc_client_stall_begin 的数组结构 stall_goods_on_t 只有 item/price 两字段，
//	     与"摆摊界面开启"语义对不上，字段含义无法确证。
//
// **客户端 handler 真值**（之前记为"搜不到"是搜错了目录，实际都在 game/net/ 下）：
//
//	game/net/stall.lua.dec:165  rpc_client_stall_goods(ctx, player_id, version, stall_id, goods_list)
//	game/net/stall.lua.dec:196  rpc_client_search_stall_result(ctx, total, startIndex, goods_list)
//	game/net/trade.lua.dec:78   rpc_client_jiaoyihang_fetch_page(ctx, page, maxPage, pageData)
//	   → jiaoyihang_panel.set_data（jiaoyihang_panel.lua.dec:1012）逐行读
//	     v.tradeid / v.itemType / v.remainTime / v.price / v.count / v.level /
//	     v.sellerName / v.dyn_tips，与 TradePack 的 8 个字段一一对应。
//
// **交易行 arg 布局（brief §3.3 已定案的部分，实读客户端确证）**：
// 客户端调用点在 game/panel2/jiaoyihang/jiaoyihang_panel.lua.dec：
//
//	:275 rpc_server_jiaoyihang_add_new_trade(ctx, self._itemID, self._unit_price)
//	:336 rpc_server_jiaoyihang_cacel_trade(ctx, self._tradeID)
//	:378 rpc_server_jiaoyihang_buy_trade(ctx, self._tradeID)
//	:563 rpc_server_jiaoyihang_search(ctx, self._sousuo_str, 1, 0)
//	:565 rpc_server_jiaoyihang_fetch_page(ctx, self._typeID, 1)
//	:588 rpc_server_jiaoyihang_fetch_my_trade(ctx, 1)
//	:749 rpc_server_jiaoyihang_get_min_price(ctx, self._itemType)
//	:879 rpc_server_jiaoyihang_search(ctx, self._sousuo_str, 1, 1)
//	:893 rpc_server_jiaoyihang_search(ctx, self._sousuo_str, self._cur_page + 1, 0)
//
// 由 good_shajia_panel 的实现（同文件 :266-304）确证 `_itemID`/`_unit_price` 是
// **数值型**（`if 0 < self._itemID`、`uiutil.to_yuanbao_string(self._unit_price)`），
// 因此 1865 的两个 int32 就是 (itemID, unit_price)。
//
// **1866 / 1867 按"只登记"处理（brief §3.3 的"values 0"与实现都不对）**：
// arg_count 都是 2 → values 恰 1 个 = 客户端的 `self._tradeID`
// （jiaoyihang_panel.lua.dec:336/378）。这个 tradeID 是**服务端行号**：
// cfg:1512 的 TradePack 结构里第一个字段就叫 `tradeid`，客户端是从 1861 下发的
// 行数据里取出来回传的。本层**已经**签发这个行号（StallListing.ID，StallOn 时
// 分配），所以下发和回传两端都有真值。但 1866 的"买入"要动买家的钱与卖家的货、
// 1867 的"撤单"要退还卖家库存 —— 这两条撮合规则（手续费、谁扣谁收、部分成交）
// 在 cfg 与客户端 Lua 里都**没有确证**，按 handlers/chat.go 的先例：只登记 + 注释，
// 不臆造规则。等挂牌过期/手续费语义定案后再接。
// 1870 同理：arg_type:1 是 string，`_itemType` 缺物品表无法换算成物品键，只登记。
//
// 客户端调用点（摆摊 arg 布局的直接证据）：
//	stall_sell_panel.lua.dec:43   rpc_server_stall_close(ctx, self._stall_id)
//	stall_sell_panel.lua.dec:117  rpc_server_stall_off(ctx, self._stall_id, item_info.id)
//	stall_sell_panel.lua.dec:233  rpc_server_stall_on(ctx, self._stall_id, item_info.id, price)
//	stall_buy_panel.lua.dec:58     rpc_server_stall_buy(ctx, owner_id, stall_id, item.id, count, price)
//	stall_search_panel.lua.dec:2626 rpc_server_search_stall_buy(ctx, StallMan, StallId, item.id, count, price)
//	stall_search_panel.lua.dec:2247 fs_rpc_server_search_stall_goods(ctx, selected_key, search_text, start, count, opt1, opt2, opt3)
//	item_panel.lua.dec:230         rpc_server_stall_request(ctx)

// rpc 函数名，按名字注册，不硬编码编号。
const (
	fnServerSearchStallBuy   = "rpc_server_search_stall_buy"   // 842 C2S 搜索页购买
	fnServerSearchStallGoods = "rpc_server_search_stall_goods" // 843 C2S 搜索请求
	fnServerStallBuy         = "rpc_server_stall_buy"          // 844 C2S 成交
	fnServerStallClose       = "rpc_server_stall_close"        // 845 C2S 收摊
	fnServerStallLook        = "rpc_server_stall_look"         // 846 C2S 只登记
	fnServerStallLookEnd     = "rpc_server_stall_look_end"     // 847 C2S 只登记
	fnServerStallOff         = "rpc_server_stall_off"          // 848 C2S 下架
	fnServerStallOn          = "rpc_server_stall_on"           // 849 C2S 上架
	fnServerStallRename      = "rpc_server_stall_rename"       // 850 C2S 只登记
	fnServerStallRequest     = "rpc_server_stall_request"      // 851 C2S 请求摊位列表

	fnServerJYHAddNewTrade  = "rpc_server_jiaoyihang_add_new_trade"  // 1865 C2S 上架
	fnServerJYHBuyTrade     = "rpc_server_jiaoyihang_buy_trade"      // 1866 C2S **只登记**（见文件头）
	fnServerJYHCancelTrade  = "rpc_server_jiaoyihang_cacel_trade"    // 1867 C2S **只登记**（cacel 拼写同 cfg）
	fnServerJYHFetchMyTrade = "rpc_server_jiaoyihang_fetch_my_trade" // 1868 C2S 我的挂单
	fnServerJYHFetchPage    = "rpc_server_jiaoyihang_fetch_page"     // 1869 C2S 翻页
	fnServerJYHGetMinPrice  = "rpc_server_jiaoyihang_get_min_price"  // 1870 C2S 只登记
	fnServerJYHSearch       = "rpc_server_jiaoyihang_search"         // 1871 C2S 搜索

	fnClientJYHFetchPage      = "rpc_client_jiaoyihang_fetch_page" // 1861 S2C 翻页结果
	fnClientSearchStallResult = "rpc_client_search_stall_result"   // 834 S2C 搜索结果页
	fnClientStallGoods        = "rpc_client_stall_goods"           // 839 S2C 摊位列表
)

// intItemID 把客户端传的数值型 item id 转成服务端 Items 表的字符串键。
// 与 trade.go 的 offerItemKey 同一口径：缺 typeid→itemID 物品表，先按十进制透传。
func intItemID(v int32) string {
	if v <= 0 {
		return ""
	}
	return strconv.Itoa(int(v))
}

// pushJYHPage 下发 1861 rpc_client_jiaoyihang_fetch_page 的翻页结果。
//
// values 3 个 = (int32 page, int32 maxPage, []TradePack pageData)。pageData 走
// cfg:7308 的 class_index:284 → TradePack（0 基 +1，见文件头），行内容由
// StallManager.JYHPage / MyJYHPage 构造，本层只封包。
//
// 客户端 handler 签名（game/net/trade.lua.dec:78）：
// rpc_client_jiaoyihang_fetch_page(ctx, page, maxPage, pageData) →
// jiaoyihang_panel.set_data(panel, page, maxPage, pageData)，字段消费见文件头。
func pushJYHPage(cfg *proto.RpcConfig, a *fs2server.PlayerActor, page, maxPage int32, rows []interface{}) {
	if rows == nil {
		rows = []interface{}{}
	}
	push(cfg, a, fnClientJYHFetchPage, []interface{}{page, maxPage, rows})
}

// pushStallGoods 下发 839 rpc_client_stall_goods 的摊位列表。
//
// values 4 个 = (player_id, version, stall_id, []stall_goods_t)。客户端签名
// （game/net/stall.lua.dec:165）：rpc_client_stall_goods(ctx, player_id, version,
// stall_id, goods_list)。version 与 662 的 version 同一语义（属性版本号），服务端
// 没有来源 → 恒 0；stall_id 是客户端面板句柄 → 恒 0（同 845/848 的记账）。
func pushStallGoods(cfg *proto.RpcConfig, a *fs2server.PlayerActor, ownerUID uint32, rows []interface{}) {
	if rows == nil {
		rows = []interface{}{}
	}
	push(cfg, a, fnClientStallGoods, []interface{}{int32(ownerUID), int32(0), int32(0), rows})
}

// pushSearchStallResult 下发 834 rpc_client_search_stall_result 的搜索结果页。
//
// values 3 个 = (total, startIndex, []search_stall_goods_t)。客户端签名
// （game/net/stall.lua.dec:196）：rpc_client_search_stall_result(ctx, total,
// startIndex, goods_list)；调用点同文件 :234 把 g_Total / g_StartIndex / g_GoodsList
// 三个成员原样回填，说明 total 是"命中总数"、startIndex 是"本页起始下标"。
func pushSearchStallResult(cfg *proto.RpcConfig, a *fs2server.PlayerActor, total, startIndex int32, rows []interface{}) {
	if rows == nil {
		rows = []interface{}{}
	}
	push(cfg, a, fnClientSearchStallResult, []interface{}{total, startIndex, rows})
}

// ---- 摆摊 C2S handler ----

// StallRequestHandler 处理 rpc_server_stall_request(851)：请求摊位列表。
// values=()，无参数。名下条目经 rpc_client_stall_goods(839) 下发 —— 行结构
// stall_goods_t 的字段布局已由 cfg:738 与客户端 handler 签名确证（见文件头）。
type StallRequestHandler struct{ TS *TradeService }

func (h StallRequestHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TS == nil || h.TS.SM == nil || a == nil || a.State == nil {
		return
	}
	if err := validate.ArgCount(args, 0, 0); err != nil {
		rejectErr(a, "stall.request", err)
		return
	}
	ls := h.TS.SM.MyStalls(a.State.UID)
	pushStallGoods(h.TS.Cfg, a, a.State.UID, fs2server.StallGoodsRows(ls))
	log.Printf("stall: 请求摊位列表 uid=%d 在售条目=%d（已下发 839）", a.State.UID, len(ls))
}

// StallOnHandler 处理 rpc_server_stall_on(849)：上架。
// args = (int32 stall_id, int32 item_id, int32 price)。
//
// count 取 1：**这是本任务的一处已知缺口** —— 849 的调用点
// （stall_sell_panel.lua.dec:233 `rpc_server_stall_on(ctx, self._stall_id, item_info.id, price)`）
// 只传 3 个值，没有数量参数，客户端一次上架整包数量走的是面板内部状态。
// 服务端拿不到，先按 1 件上架，接上物品/面板层后再补。
type StallOnHandler struct{ TS *TradeService }

func (h StallOnHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TS == nil || h.TS.SM == nil || a == nil || a.State == nil {
		return
	}
	if err := validate.ArgCount(args, 3, 3); err != nil {
		rejectErr(a, "stall.on", err)
		return
	}
	if _, err := validate.Int32(args, 0, 0, validate.MaxInt32); err != nil {
		rejectErr(a, "stall.on", err)
		return
	}
	itemKey, err := intItemIDValidated(args, 1)
	if err != nil {
		rejectErr(a, "stall.on", err)
		return
	}
	price, err := validate.Int32(args, 2, 1, validate.MaxInt32)
	if err != nil {
		rejectErr(a, "stall.on", err)
		return
	}
	if !allowDebounce(a, "jiaoyihang.add") {
		return
	}
	if !h.TS.SM.StallOn(a.State.UID, itemKey, 1, uint64(price)) {
		log.Printf("stall: 上架被拒 uid=%d %s price=%d", a.State.UID, itemKey, price)
	}
}

// StallOffHandler 处理 rpc_server_stall_off(848)：下架。
// args = (int32 stall_id, int32 item_id)（stall_sell_panel.lua.dec:117 的调用点），
// 所以 item_id 在 **args[1]**；stall_id 是客户端面板句柄，服务端不消费。
type StallOffHandler struct{ TS *TradeService }

func (h StallOffHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TS == nil || h.TS.SM == nil || a == nil || a.State == nil {
		return
	}
	if err := validate.ArgCount(args, 2, 2); err != nil {
		rejectErr(a, "stall.off", err)
		return
	}
	if _, err := validate.Int32(args, 0, 0, validate.MaxInt32); err != nil {
		rejectErr(a, "stall.off", err)
		return
	}
	itemKey, err := intItemIDValidated(args, 1)
	if err != nil {
		rejectErr(a, "stall.off", err)
		return
	}
	if !h.TS.SM.StallOff(a.State.UID, itemKey) {
		log.Printf("stall: 下架被拒 uid=%d %s", a.State.UID, itemKey)
	}
}

// StallCloseHandler 处理 rpc_server_stall_close(845)：收摊。
// args = (int32 stall_id) —— cfg arg_count 2 → values 1 个（brief 写的 0 少了一位）。
// stall_id 是客户端面板句柄，服务端没有"stall_id → 在售条目"的映射，
// 因此按"下架该玩家名下所有条目"处理，并在日志里带回 stall_id 便于排查。
type StallCloseHandler struct{ TS *TradeService }

func (h StallCloseHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TS == nil || h.TS.SM == nil || a == nil || a.State == nil {
		return
	}
	if err := validate.ArgCount(args, 1, 1); err != nil {
		rejectErr(a, "stall.close", err)
		return
	}
	stallID, err := validate.Int32(args, 0, 0, validate.MaxInt32)
	if err != nil {
		rejectErr(a, "stall.close", err)
		return
	}
	n := h.TS.SM.Close(a.State.UID)
	log.Printf("stall: 收摊 uid=%d stall_id=%d 下架条目=%d", a.State.UID, stallID, n)
}

// StallBuyHandler 处理 rpc_server_stall_buy(844) 与 rpc_server_search_stall_buy(842)。
// 两者 values 布局同为 (i,i,i,i,i)，客户端调用点：
//
//	stall_buy_panel.lua.dec:58      (owner_id, stall_id, item.id, count, price)
//	stall_search_panel.lua.dec:2626 (StallMan, StallId, item.id, count, price)
//
// 即 args = (卖家 uid, stall_id, item_id, count, price)。count/price 落在被丢弃的
// 语义里（stall_id 是客户端面板句柄），服务端按 listing 单价结算、一次一件 ——
// 见 StallManager.Buy 的注释。
type StallBuyHandler struct{ TS *TradeService }

func (h StallBuyHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TS == nil || h.TS.SM == nil || a == nil || a.State == nil {
		return
	}
	if err := validate.ArgCount(args, 5, 5); err != nil {
		rejectErr(a, "stall.buy", err)
		return
	}
	seller, err := validate.Int32(args, 0, 1, validate.MaxInt32)
	if err != nil {
		rejectErr(a, "stall.buy", err)
		return
	}
	if _, err := validate.Int32(args, 1, 0, validate.MaxInt32); err != nil {
		rejectErr(a, "stall.buy", err)
		return
	}
	itemKey, err := intItemIDValidated(args, 2)
	if err != nil {
		rejectErr(a, "stall.buy", err)
		return
	}
	if _, err := validate.Int32(args, 3, 1, validate.MaxInt32); err != nil {
		rejectErr(a, "stall.buy", err)
		return
	}
	if _, err := validate.Int32(args, 4, 1, validate.MaxInt32); err != nil {
		rejectErr(a, "stall.buy", err)
		return
	}
	if !a.RequestGuard().AllowDebounce(a.State.UID, "stall.buy") {
		reject(a, "stall.buy", "duplicate request within debounce window")
		return
	}
	if !h.TS.SM.Buy(a.State.UID, uint32(seller), itemKey) {
		log.Printf("stall: 购买被拒 buyer=%d seller=%d %s", a.State.UID, seller, itemKey)
	}
}

// SearchStallGoodsHandler 处理 rpc_server_search_stall_goods(843)：搜索请求。
// args = (string selected_key, string search_text, int32 start, int32 count, i, i)。
// 搜索结果经 rpc_client_search_stall_result(834) 下发；行结构 search_stall_goods_t
// 已由 cfg:743 与客户端 handler 签名确证（见文件头），因此这里发真行数据。
// startIndex 原样回传客户端的 start，total 是命中总数。
type SearchStallGoodsHandler struct{ TS *TradeService }

func (h SearchStallGoodsHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TS == nil || h.TS.SM == nil || a == nil || a.State == nil {
		return
	}
	if err := validate.ArgCount(args, 7, 7); err != nil {
		rejectErr(a, "stall.search", err)
		return
	}
	if _, err := validate.String(args, 0, 256); err != nil {
		rejectErr(a, "stall.search", err)
		return
	}
	cond, err := validate.String(args, 1, 256)
	if err != nil {
		rejectErr(a, "stall.search", err)
		return
	}
	if _, err := validate.Int32(args, 2, 0, validate.MaxInt32); err != nil {
		rejectErr(a, "stall.search", err)
		return
	}
	if _, err := validate.Int32(args, 3, 1, 1000); err != nil {
		rejectErr(a, "stall.search", err)
		return
	}
	for i := 4; i <= 6; i++ {
		if _, err := validate.Int32(args, i, 0, validate.MaxInt32); err != nil {
			rejectErr(a, "stall.search", err)
			return
		}
	}
	// 客户端调用点（stall_search_panel.lua.dec:2247）的 arg 序是
	// (selected_key, search_text, start, count, opt1, opt2, opt3)：
	// 搜索词在 args[1]，本页起始下标在 args[2]。
	startIndex, _ := validate.Int32(args, 2, 0, validate.MaxInt32)
	hits := h.TS.SM.Search(a.State.UID, cond)
	pushSearchStallResult(h.TS.Cfg, a, int32(len(hits)), startIndex, fs2server.SearchStallRows(hits))
	log.Printf("stall: 搜索摊位 uid=%d 条件=%q 命中=%d（已下发 834）", a.State.UID, cond, len(hits))
}

// intItemIDValidated 严格校验客户端数值型 item id 并转成十进制字符串键。
func intItemIDValidated(args []interface{}, i int) (string, error) {
	v, err := validate.Int32(args, i, 1, validate.MaxInt32)
	if err != nil {
		return "", err
	}
	return intItemID(v), nil
}

// ---- 交易行 C2S handler ----

// JYHAddNewTradeHandler 处理 rpc_server_jiaoyihang_add_new_trade(1865)：上架。
// args = (int32 itemID, int32 unit_price)，两条都由 good_shajia_panel 的实现确证为数值型。
// 数量同 849 的缺口：面板的 _itemNum 不上线，先按 1 件上架。
type JYHAddNewTradeHandler struct{ TS *TradeService }

func (h JYHAddNewTradeHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TS == nil || h.TS.SM == nil || a == nil || a.State == nil {
		return
	}
	if err := validate.ArgCount(args, 2, 2); err != nil {
		rejectErr(a, "jiaoyihang.add", err)
		return
	}
	itemKey, err := intItemIDValidated(args, 0)
	if err != nil {
		rejectErr(a, "jiaoyihang.add", err)
		return
	}
	price, err := validate.Int32(args, 1, 1, validate.MaxInt32)
	if err != nil {
		rejectErr(a, "jiaoyihang.add", err)
		return
	}
	if !allowDebounce(a, "jiaoyihang.add") {
		return
	}
	if !h.TS.SM.StallOn(a.State.UID, itemKey, 1, uint64(price)) {
		log.Printf("jiaoyihang: 上架被拒 uid=%d %s price=%d", a.State.UID, itemKey, price)
	}
}

// jiaoyihangTradeID 校验 1866/1867 唯一的那个值：客户端回传的行号 self._tradeID
// （jiaoyihang_panel.lua.dec:336/378）。
func jiaoyihangTradeID(args []interface{}) (int32, error) {
	return validate.Int32(args, 0, 1, validate.MaxInt32)
}

// JYHBuyTradeHandler 处理 rpc_server_jiaoyihang_buy_trade(1866)：**只登记**。
//
// 服务端拿到 1 个 int32 = 客户端的 self._tradeID，那是从 1861 下发的挂牌行
// （cfg:1512 TradePack 的第一个字段就叫 tradeid）里取出来的行号。服务端这边
// 不下发行、也没有"tradeID → 在售条目"映射，因此无法定位"买谁的哪一条"。
// 按 handlers/chat.go 的先例：只登记 + 文件头注释，不臆造撮合规则。
type JYHBuyTradeHandler struct{ TS *TradeService }

func (h JYHBuyTradeHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TS == nil || a == nil || a.State == nil {
		return
	}
	if err := validate.ArgCount(args, 1, 1); err != nil {
		rejectErr(a, "jiaoyihang.buy", err)
		return
	}
	tradeID, err := jiaoyihangTradeID(args)
	if err != nil {
		rejectErr(a, "jiaoyihang.buy", err)
		return
	}
	log.Printf("jiaoyihang: 购买只登记 buyer=%d tradeID=%d（撮合规则未定案，见文件头）",
		a.State.UID, tradeID)
}

// JYHCancelTradeHandler 处理 rpc_server_jiaoyihang_cacel_trade(1867)：**只登记**。
// cfg 里函数名就是 `cacel`（拼写如此，不是笔误）。理由同 JYHBuyTradeHandler。
type JYHCancelTradeHandler struct{ TS *TradeService }

func (h JYHCancelTradeHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TS == nil || a == nil || a.State == nil {
		return
	}
	if err := validate.ArgCount(args, 1, 1); err != nil {
		rejectErr(a, "jiaoyihang.cancel", err)
		return
	}
	tradeID, err := jiaoyihangTradeID(args)
	if err != nil {
		rejectErr(a, "jiaoyihang.cancel", err)
		return
	}
	log.Printf("jiaoyihang: 撤单只登记 uid=%d tradeID=%d（同上，无 tradeID→条目映射）",
		a.State.UID, tradeID)
}

// JYHFetchPageHandler 处理 rpc_server_jiaoyihang_fetch_page(1869)：按 typeID 翻页。
// args = (int32 typeID, int32 page) —— 两条都由 jiaoyihang_panel.lua.dec:565/1099
// `fetch_page(ctx, self._typeID, 1)` 确证（第二参才是页码）。
//
// typeID 是客户端的"物品类型"筛选项，本层没有"类型 → 物品键"映射表（同"缺
// typeid→itemID 物品表"那一处缺口），因此不参与过滤，只在日志里带回便于排查；
// 行内容经 1861 下发（见 pushJYHPage）。
type JYHFetchPageHandler struct{ TS *TradeService }

func (h JYHFetchPageHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TS == nil || h.TS.Cfg == nil || h.TS.SM == nil || a == nil || a.State == nil {
		return
	}
	if err := validate.ArgCount(args, 2, 2); err != nil {
		rejectErr(a, "jiaoyihang.fetch_page", err)
		return
	}
	typeID, err := validate.Int32(args, 0, 0, validate.MaxInt32)
	if err != nil {
		rejectErr(a, "jiaoyihang.fetch_page", err)
		return
	}
	page, err := validate.Int32(args, 1, 1, validate.MaxInt32)
	if err != nil {
		rejectErr(a, "jiaoyihang.fetch_page", err)
		return
	}
	rows, maxPage, total := h.TS.SM.JYHPage("", page)
	log.Printf("jiaoyihang: 翻页 uid=%d typeID=%d page=%d 本页=%d 总页=%d 命中=%d",
		a.State.UID, typeID, page, len(rows), maxPage, total)
	pushJYHPage(h.TS.Cfg, a, page, maxPage, rows)
}

// JYHFetchMyTradeHandler 处理 rpc_server_jiaoyihang_fetch_my_trade(1868)：我的挂单翻页。
// args = (int32 page) —— 由 jiaoyihang_panel.lua.dec:588/900
// `fetch_my_trade(ctx, 1)` / `(ctx, self._cur_page + 1)` 确证。
type JYHFetchMyTradeHandler struct{ TS *TradeService }

func (h JYHFetchMyTradeHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TS == nil || h.TS.Cfg == nil || h.TS.SM == nil || a == nil || a.State == nil {
		return
	}
	if err := validate.ArgCount(args, 1, 1); err != nil {
		rejectErr(a, "jiaoyihang.fetch_my_trade", err)
		return
	}
	page, err := validate.Int32(args, 0, 1, validate.MaxInt32)
	if err != nil {
		rejectErr(a, "jiaoyihang.fetch_my_trade", err)
		return
	}
	// 行内容同样走 1861，但只取自己名下的条目
	rows, maxPage, total := h.TS.SM.MyJYHPage(a.State.UID, page)
	log.Printf("jiaoyihang: 我的挂单 uid=%d page=%d 本页=%d 总页=%d 在售=%d",
		a.State.UID, page, len(rows), maxPage, total)
	pushJYHPage(h.TS.Cfg, a, page, maxPage, rows)
}

// JYHSearchHandler 处理 rpc_server_jiaoyihang_search(1871)：搜索。
// args = (string keyword, int32 page, int32 flag)。客户端调用点：
//
//	:563  search(ctx, self._sousuo_str, 1, 0)
//	:879  search(ctx, self._sousuo_str, 1, 1)
//	:893  search(ctx, self._sousuo_str, self._cur_page + 1, 0)
//
// flag 的含义（是否首搜）未定案，本层只消费搜索词与页码，结果同样走 1861。
type JYHSearchHandler struct{ TS *TradeService }

func (h JYHSearchHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.TS == nil || h.TS.Cfg == nil || h.TS.SM == nil || a == nil || a.State == nil {
		return
	}
	if err := validate.ArgCount(args, 3, 3); err != nil {
		rejectErr(a, "jiaoyihang.search", err)
		return
	}
	cond, err := validate.String(args, 0, 256)
	if err != nil {
		rejectErr(a, "jiaoyihang.search", err)
		return
	}
	page, err := validate.Int32(args, 1, 1, validate.MaxInt32)
	if err != nil {
		rejectErr(a, "jiaoyihang.search", err)
		return
	}
	if _, err := validate.Int32(args, 2, 0, 1); err != nil {
		rejectErr(a, "jiaoyihang.search", err)
		return
	}
	rows, maxPage, total := h.TS.SM.JYHPage(cond, page)
	log.Printf("jiaoyihang: 搜索 uid=%d 条件=%q 页=%d 本页=%d 总页=%d 命中=%d",
		a.State.UID, cond, page, len(rows), maxPage, total)
	pushJYHPage(h.TS.Cfg, a, page, maxPage, rows)
}

// registerStallHandlers 把摆摊 + 交易行的 C2S fid 注册进同一张 dispatch 表。
// 由 RegisterTradeHandlers（handlers/trade.go）调用 —— 三个模块共用一张表。
func registerStallHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig, ts *TradeService) {
	if dispatch == nil || cfg == nil || ts == nil || ts.SM == nil {
		return
	}
	register := map[string]Handler{
		fnServerSearchStallBuy:   StallBuyHandler{TS: ts},
		fnServerSearchStallGoods: SearchStallGoodsHandler{TS: ts},
		fnServerStallBuy:         StallBuyHandler{TS: ts},
		fnServerStallClose:       StallCloseHandler{TS: ts},
		fnServerStallOff:         StallOffHandler{TS: ts},
		fnServerStallOn:          StallOnHandler{TS: ts},
		fnServerStallRequest:     StallRequestHandler{TS: ts},
		fnServerJYHAddNewTrade:   JYHAddNewTradeHandler{TS: ts},
		fnServerJYHBuyTrade:      JYHBuyTradeHandler{TS: ts},
		fnServerJYHCancelTrade:   JYHCancelTradeHandler{TS: ts},
		fnServerJYHFetchMyTrade:  JYHFetchMyTradeHandler{TS: ts},
		fnServerJYHFetchPage:     JYHFetchPageHandler{TS: ts},
		fnServerJYHSearch:        JYHSearchHandler{TS: ts},
	}
	for name, h := range register {
		fi := cfg.ByName(name)
		if fi == nil {
			log.Printf("stall: rpc.cfg 缺 %s，跳过注册", name)
			continue
		}
		dispatch[fi.ID] = h
	}
}
