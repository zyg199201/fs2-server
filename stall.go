package fs2server

import (
	"log"
	"sort"
	"sync"

	"fs2server/proto"
)

// 摆摊层（P4：玩家摆摊卖物，上架即扣物、成交收钱、下架退还）。
//
// fid 真值（embed/rpc.cfg，module:module/trade/stall，行号见前缀）：
//
// values 个数 = arg_count - 1（同 trade.go 文件头那条实测口径；brief §3.2 少算了一位）。
//
//	834 rpc_client_search_stall_result arg_count 4 values=(i,i,i,[search_stall_goods_t]) S2C 发（搜索结果页）
//	835 rpc_client_search_stall_timeout arg_count 2 values=(i)   S2C **只登记**
//	836 rpc_client_sell_record          arg_count 2 values=(i,s) S2C **只登记**
//	837 rpc_client_stall_begin          arg_count 4 values=(i,i,s,[stall_goods_on_t]) S2C **只登记**
//	838 rpc_client_stall_close          arg_count 2 values=(i)   S2C **只登记**
//	839 rpc_client_stall_goods          arg_count 5 values=(i,i,i,i,[stall_goods_t]) S2C 发（摊位列表）
//	840 rpc_client_stall_off_ok         arg_count 3 values=(i,i)  S2C **只登记**
//	841 rpc_client_stall_on_ok          arg_count 4 values=(i,i,i) S2C **只登记**
//	842 rpc_server_search_stall_buy    arg_count 6 values=(i,i,i,i,i)=(StallMan,StallId,item_id,count,price) C2S 实现
//	843 rpc_server_search_stall_goods  arg_count 8 values=(s,s,i,i,i,i,i)=(selected_key,search_text,start,count,opt1,opt2,opt3) C2S 实现
//	844 rpc_server_stall_buy           arg_count 6 values=(i,i,i,i,i)=(owner_id,stall_id,item_id,count,price) C2S 实现
//	845 rpc_server_stall_close         arg_count 2 values=(i)=(stall_id)   C2S 实现（收摊）
//	846 rpc_server_stall_look          arg_count 2 values=(i)=(stall_id)   C2S **只登记**
//	847 rpc_server_stall_look_end      arg_count 2 values=(i)=(stall_id)   C2S **只登记**
//	848 rpc_server_stall_off           arg_count 3 values=(i,i)=(stall_id,item_id) → **item_id 在 args[1]**
//	849 rpc_server_stall_on            arg_count 4 values=(i,i,i)=(stall_id,item_id,price) C2S 实现（上架）
//	850 rpc_server_stall_rename        arg_count 3 values=(i,s)=(stall_id,sign) C2S **只登记**
//	851 rpc_server_stall_request        arg_count 1 values=()  C2S 实现（请求摊位列表）
//
// **class_index 是 0 基的**（这点最容易被数错）：proto.LoadRpcCfg 读 cfg 时做
// `StructIndex: ci + 1`（proto/rpc_cfg.go:116,124），StructByIndex(idx) 再取
// Structs[idx-1]（proto/rpc_cfg.go:48-51）。所以 cfg 里的 class_index:K 指
// `class_name` 出现顺序里的**第 K+1 个**（总数 285，cfg:1 class_table_num:285）：
//
//	834 的 class_index:142 → 第 143 个 = **search_stall_goods_t**（cfg:743，
//	     cType/iItem/iCnt/iPrice/**iStallMan/iStallId** —— 后两条正是 842 的客户端
//	     调用点 StallMan/StallId 的来源，自洽）；
//	839 的 class_index:141 → 第 142 个 = **stall_goods_t**（cfg:738，cType/item/cnt/price）；
//	837 的 class_index:140 → 第 141 个 = stall_goods_on_t（cfg:735，item/price），
//	     但 837 的语义（摆摊界面开启时的状态数组）无法从客户端确证 → 仍只登记。
//
// 交易行的 1861 同理：class_index:284 → 第 285 个 = **TradePack**（cfg:1512，
// tradeid/itemType/remainTime/price/count/level/sellerName/dyn_tips），
// 不是 gift_skill。**结论：cfg 的 class_index 没有错，之前"差 1"的判断是把 cfg 的
// 0 基序号当成 1 基数了**，因此 834/839/1861 三条**可以发真行数据**，不需要改 cfg。
//
// **客户端 handler 真值（不是搜不到，是搜对了才有）**：
//
//	game/net/stall.lua.dec:165  rpc_client_stall_goods(ctx, player_id, version, stall_id, goods_list)
//	game/net/stall.lua.dec:196  rpc_client_search_stall_result(ctx, total, startIndex, goods_list)
//	game/net/trade.lua.dec:78   rpc_client_jiaoyihang_fetch_page(ctx, page, maxPage, pageData)
//	   → jiaoyihang_panel.set_data（game/panel2/jiaoyihang/jiaoyihang_panel.lua.dec:1012）
//	     逐行读 v.tradeid / v.itemType / v.remainTime / v.price / v.count / v.level /
//	     v.sellerName / v.dyn_tips，与 TradePack 的 8 个字段一一对应。
//
// 仍只登记的几条 S2C 及原因（不是"发不了"，是语义缺证据）：
//
//	835 搜索超时时长、836 卖出记录结构（cfg 里 arg 全为 int32/string 占位，无客户端
//	     调用点确证字段含义）、837 摆摊开启状态数组（stall_goods_on_t 只有 item/price，
//	     语义与"摆摊开始"对不上）、838/840/841 三个回执（客户端只用来刷面板状态，
//	     服务端没有对应的"上架成功/下架成功"时点定义）。
//
// 客户端调用点（arg 布局的直接证据）：
//	_stall/stall_sell_panel.lua.dec:43   rpc_server_stall_close(ctx, self._stall_id)
//	:117                                rpc_server_stall_off(ctx, self._stall_id, item_info.id)
//	:233                                rpc_server_stall_on(ctx, self._stall_id, item_info.id, price)
//	:93                                 rpc_server_stall_rename(ctx, self._stall_id, sign)
//	_stall/stall_buy_panel.lua.dec:58    rpc_server_stall_buy(ctx, owner_id, stall_id, item.id, count, price)
//	_stall/stall_search_panel.lua.dec:2626 rpc_server_search_stall_buy(ctx, StallMan, StallId, item.id, count, price)
//	_stall/stall_search_panel.lua.dec:2247 fs_rpc_server_search_stall_goods(ctx, selected_key, search_text, start, count, opt1, opt2, opt3)
//	panel/item/item_panel.lua.dec:230    rpc_server_stall_request(ctx)
//
// **brief §3.2 的一处修正**：845 rpc_server_stall_close 的 arg_count 是 2 → values 1 个
// = stall_id（brief 写 "values 0"，少算了一位）。本层**拿到了**这个 stall_id，但它是
// 客户端面板句柄：服务端没有 "stall_id → 在售条目" 的映射表（849 上架时也只传
// (stall_id, item_id, price)，同一个 stall_id 可以挂多件），因此收摊只能按
// "下架该玩家名下**所有** listing" 处理，并在日志里带回 stall_id 便于排查。
// 851 rpc_server_stall_request 的 arg_count 是 1 → values 0 个（brief 一致）。
//
// 并发约定（与 team.go / trade.go 同一纪律）：
//
//	只有一把 sm.mu，保护 listings 这张注册表 map。持锁期间**只做 map 查改**；
//	World.ByUID / 发帧 / 投 actor 的 In 全部在锁外，绝不嵌套两把锁。
//
// **上架即扣物**（brief §4.2 的明确要求）：上架时从卖家 Items 扣除、成交时收钱、
// 下架时把剩余数量退还。扣物/收钱/退款**一律走 actor In 通道**
// （StallSellMsg / StallBuyMsg / StallRefundMsg），不在 manager 里直改 PlayerState。

// StallListing 是一个摊位的在售条目。
//
// mu 只保护 Remaining（成交递减 / 退还读取）这一个字段，与 sm.mu 不嵌套：
// 注册表锁 sm.mu 摘除/新增条目，条目自身的 mu 只在摘出来之后单独取。
type StallListing struct {
	SellerUID uint32
	ID        int32 // 服务端签发的行号，1861 的 TradePack.tradeid 就填它
	ItemID    string
	Count     uint32 // 上架时的数量
	Remaining uint32 // 剩余未售出的数量（成交递减，下架时退还）
	Price     uint64 // 单个价格
	closed    bool   // 下架/收摊已生效；成交路径必须先过这道闸
	mu        sync.Mutex
}

// remaining 在 l.mu 下读剩余量。调用者保证已经通过 sm.mu 拿到这条 listing。
func (l *StallListing) remaining() uint32 {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.Remaining
}

// sellOne 在 l.mu 下卖掉一件，返回（是否真的卖掉一件、卖掉后是否售罄）。
//
// 两个返回值都必须看：第二个买家可能拿到同一个 listing 指针，但此时 Remaining
// 已被第一个买家卖空；只看"是否售罄"会把这种并发第二次购买也当成成功，
// 造成同一件货付两次钱。
func (l *StallListing) sellOne() (sold bool, soldOut bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed || l.Remaining == 0 {
		return false, false
	}
	l.Remaining--
	return true, l.Remaining == 0
}

// closeForRefund 在 l.mu 下把条目置为已关闭，返回（剩余量、是否是第一次关闭）。
//
// 下架/收摊先摘掉注册表再退还，但摘表与退还之间还有一个窗口：买家的 Buy 可能
// 已经通过 sm.mu 拿到 listing 指针。这里必须把 closed 置位，防止它在窗口里继续成交。
//
// 第二个返回值用于防重复退款：同一条 listing 可能同时被"改价重开"和"下架"两条
// 路径摘到（StallOn 在退还旧条目时会短暂离开 sm.mu），只有第一次拿到 first=true
// 的那条路径才允许把剩余量退还给卖家。
func (l *StallListing) closeForRefund() (uint32, bool) {
	if l == nil {
		return 0, false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return l.Remaining, false
	}
	l.closed = true
	return l.Remaining, true
}

// StallManager 是摆摊注册表。
//
//	listings[sellerUID][itemID] = listing：同一玩家同一种物品只允许一个在售条目，
//	重复上架视为"改价"（覆盖 Count/Price 前先退还旧条目的剩余量）。
type StallManager struct {
	listings map[uint32]map[string]*StallListing
	world    *World
	Cfg      interface{} // 同 TradeManager：避免根包反向依赖 proto
	nextID   int32       // 下一条 listing 的行号，与 listings 同锁保护
	mu       sync.Mutex  // 只保护 listings 与 nextID
}

func NewStallManager(w *World) *StallManager {
	return &StallManager{
		listings: map[uint32]map[string]*StallListing{},
		world:    w,
	}
}

// stallPush 封包并经目标 actor 的 Out 非阻塞投递（同 trade.go 的 tradePush）。
func stallPush(cfg interface{}, a *PlayerActor, fnName string, values []interface{}) {
	if cfg == nil || a == nil || a.Out == nil {
		return
	}
	rc, ok := cfg.(*proto.RpcConfig)
	if !ok || rc == nil {
		return
	}
	fi := rc.ByName(fnName)
	if fi == nil {
		log.Printf("stall: rpc.cfg 缺 %s", fnName)
		return
	}
	pak, err := proto.PackCall(rc, fi.ID, values)
	if err != nil {
		log.Printf("stall: pack %s err=%v", fnName, err)
		return
	}
	select {
	case a.Out <- pak.Bytes():
	default:
		log.Printf("stall: actor uid=%d Out 满，丢弃 %s", a.UID, fnName)
	}
}

func (sm *StallManager) actorOf(uid uint32) *PlayerActor {
	if sm.world == nil {
		return nil
	}
	return sm.world.ByUID(uid)
}

// postTo 非阻塞投递一条 Msg 给目标 actor；离线或 In 满时记日志并返回 false。
func (sm *StallManager) postTo(uid uint32, m Msg) bool {
	a := sm.actorOf(uid)
	if a == nil || a.In == nil {
		log.Printf("stall: 目标离线/无 In uid=%d msg=%T", uid, m)
		return false
	}
	select {
	case a.In <- m:
		return true
	default:
		log.Printf("stall: 目标 In 满，丢弃 uid=%d msg=%T", uid, m)
		return false
	}
}

// stockOf 读库存快照（跨 goroutine 读，理由同 trade.go 的 stockOf）。
func (sm *StallManager) stockOf(uid uint32) map[string]uint32 {
	a := sm.actorOf(uid)
	if a == nil || a.State == nil {
		return nil
	}
	return a.State.Items
}

// Cash 读现金快照（跨 goroutine 读，同上）。
func (sm *StallManager) Cash(uid uint32) uint64 {
	a := sm.actorOf(uid)
	if a == nil || a.State == nil {
		return 0
	}
	return a.State.Cash
}

// nameOf 读玩家名快照（跨 goroutine 读，同上）。1861 的 TradePack.sellerName 要填
// 卖家昵称；离线时返回空串（客户端 get_item_name 之类对空串本身有兜底）。
func (sm *StallManager) nameOf(uid uint32) string {
	a := sm.actorOf(uid)
	if a == nil || a.State == nil {
		return ""
	}
	return a.State.Name
}

// StallOn 上架：itemID × count，单价 price。
//
// **上架即扣物**：登记成功就立刻往卖家自己 actor 的 In 投 StallSellMsg，
// 由卖家的 goroutine 扣 Items。库存不足则拒绝（整笔，不部分上架）。
func (sm *StallManager) StallOn(uid uint32, itemID string, count uint32, price uint64) bool {
	if uid == 0 || itemID == "" || count == 0 || price == 0 {
		return false
	}
	if sm.stockOf(uid)[itemID] < count {
		log.Printf("stall: 库存不足，拒绝上架 uid=%d %s want=%d", uid, itemID, count)
		return false
	}
	sm.mu.Lock()
	sellerStalls := sm.listings[uid]
	if sellerStalls == nil {
		sellerStalls = map[string]*StallListing{}
		sm.listings[uid] = sellerStalls
	}
	old := sellerStalls[itemID]
	if old != nil {
		// 同一种物品已有在售条目：先退还旧的剩余量，再按新价重开
		sm.mu.Unlock()
		sm.refund(uid, old, "改价重开")
		sm.mu.Lock()
		sellerStalls = sm.listings[uid]
		if sellerStalls == nil {
			sellerStalls = map[string]*StallListing{}
			sm.listings[uid] = sellerStalls
		}
	}
	sm.nextID++
	sellerStalls[itemID] = &StallListing{
		ID:        sm.nextID,
		SellerUID: uid,
		ItemID:    itemID,
		Count:     count,
		Remaining: count,
		Price:     price,
	}
	sm.mu.Unlock()
	return sm.postTo(uid, StallSellMsg{ItemID: itemID, Count: count, Cfg: sm.Cfg})
}

// StallOff 下架某个条目，把剩余数量退还卖家。返回是否真的有该条目可下。
func (sm *StallManager) StallOff(uid uint32, itemID string) bool {
	sm.mu.Lock()
	sellerStalls := sm.listings[uid]
	l := sellerStalls[itemID]
	if l == nil {
		sm.mu.Unlock()
		return false
	}
	delete(sellerStalls, itemID)
	if len(sellerStalls) == 0 {
		delete(sm.listings, uid)
	}
	sm.mu.Unlock()
	// 摘出后再取 l.mu（与 sm.mu 不嵌套）
	return sm.refund(uid, l, "下架")
}

// refund 把 listing 的剩余量退还卖家：投 StallRefundMsg 给卖家自己 actor。
//
// 先 closeForRefund 再投递，保证"已关闭的条目不可能再成交"，同时只有第一次关闭
// 的那条路径能退款（见 closeForRefund）。返回 false 表示没有可退的数量、这条
// listing 已被别人退过、或投递失败。
func (sm *StallManager) refund(uid uint32, l *StallListing, why string) bool {
	if l == nil {
		return false
	}
	left, first := l.closeForRefund()
	if !first || left == 0 {
		return false
	}
	log.Printf("stall: %s退还 uid=%d %s ×%d", why, uid, l.ItemID, left)
	return sm.postTo(uid, StallRefundMsg{ItemID: l.ItemID, Count: left, Cfg: sm.Cfg})
}

// Close 收摊：下架该玩家名下**所有**条目。845 的 values 是 1 个 stall_id（客户端面板
// 句柄），但服务端没有 "stall_id → 条目" 映射，只能按玩家名下全下（见文件头）。
// 返回下架了多少条。
func (sm *StallManager) Close(uid uint32) int {
	sm.mu.Lock()
	sellerStalls := sm.listings[uid]
	out := make([]*StallListing, 0, len(sellerStalls))
	for _, l := range sellerStalls {
		out = append(out, l)
	}
	delete(sm.listings, uid)
	sm.mu.Unlock()
	n := 0
	for _, l := range out {
		if sm.refund(uid, l, "收摊") {
			n++
		}
	}
	return n
}

// Buy 第三人从 seller 的摊位买一件 itemID。
//
// 买家收物（StallBuyMsg 投买家）、卖家收钱（StallBuyMsg 投卖家），
// listing 计数在 sm.mu 下递减。买家就是卖家时拒绝（不能自买自卖）。
// cash 取当前单价（客户端 844 的 price 参数落在被丢弃的槽位，服务端按 listing 价结算）。
func (sm *StallManager) Buy(buyerUID, sellerUID uint32, itemID string) bool {
	if buyerUID == 0 || sellerUID == 0 || buyerUID == sellerUID || itemID == "" {
		return false
	}
	// 只在 sm.mu 下拿活引用与价格，不在这里读 l.Remaining（那会嵌套 l.mu）。
	// 真正的"有没有货"交给摘出锁之后的 sellOne 判定。
	sm.mu.Lock()
	l := sm.listings[sellerUID][itemID]
	if l == nil {
		sm.mu.Unlock()
		log.Printf("stall: 无可买条目 buyer=%d seller=%d %s", buyerUID, sellerUID, itemID)
		return false
	}
	price := l.Price
	sm.mu.Unlock()

	// 摘出后再取 l.mu 卖一件（与 sm.mu 不嵌套）。sold=false 覆盖两种情况：
	// 已被 closeForRefund 关掉（下架/收摊/改价窗口），或 Remaining 已被别的买家卖空。
	sold, soldOut := l.sellOne()
	if !sold {
		log.Printf("stall: 条目已售罄或已下架 buyer=%d seller=%d %s", buyerUID, sellerUID, itemID)
		return false
	}
	if soldOut {
		// 只删"还是这一条"的 map 槽位。StallOn 的改价重开可能在 sellOne 之后
		// 摘掉旧条目并插入一条新 listing；无脑 delete 会把新条目一起删掉。
		sm.mu.Lock()
		if cur := sm.listings[sellerUID][itemID]; cur == l {
			delete(sm.listings[sellerUID], itemID)
			if len(sm.listings[sellerUID]) == 0 {
				delete(sm.listings, sellerUID)
			}
		}
		sm.mu.Unlock()
	}

	// 买家收 1 件（1 件是 844 调用点的实参 count，见 stall_buy_panel.lua.dec:58）
	buyerOK := sm.postTo(buyerUID, StallBuyMsg{
		Role:   stallRoleBuyer,
		ItemID: itemID,
		Count:  1,
		Cfg:    sm.Cfg,
	})
	// 卖家收钱
	sellerOK := sm.postTo(sellerUID, StallBuyMsg{
		Role:     stallRoleSeller,
		Cash:     price,
		BuyerUID: buyerUID,
		Cfg:      sm.Cfg,
	})
	return buyerOK && sellerOK
}

// stallRole 区分 StallBuyMsg 的两条投递：买家收物 / 卖家收钱。
type stallRole int

const (
	stallRoleBuyer stallRole = iota
	stallRoleSeller
)

// StallBuyMsg 是摆摊成交消息，按 Role 分别投递给买家与卖家，
// 由**接收方自己**的 actor goroutine 改自己的 PlayerState。
type StallBuyMsg struct {
	Role     stallRole
	ItemID   string
	Count    uint32
	Cash     uint64
	BuyerUID uint32
	Cfg      interface{}
}

func (m StallBuyMsg) Apply(st *PlayerState, a *PlayerActor) {
	if st == nil || a == nil {
		return
	}
	switch m.Role {
	case stallRoleBuyer:
		if m.Count == 0 {
			return
		}
		if st.Items == nil {
			st.Items = map[string]uint32{}
		}
		st.Items[m.ItemID] += m.Count
	case stallRoleSeller:
		st.Cash += m.Cash
	}
}

// StallSellMsg 是"上架即扣物"，投递给**卖家自己**的 In。
type StallSellMsg struct {
	ItemID string
	Count  uint32
	Cfg    interface{}
}

func (m StallSellMsg) Apply(st *PlayerState, a *PlayerActor) {
	if st == nil || a == nil || m.Count == 0 {
		return
	}
	if st.Items[m.ItemID] < m.Count {
		log.Printf("stall: 上架扣物时库存不足 uid=%d %s have=%d want=%d", st.UID, m.ItemID, st.Items[m.ItemID], m.Count)
		return
	}
	st.Items[m.ItemID] -= m.Count
	if st.Items[m.ItemID] == 0 {
		delete(st.Items, m.ItemID)
	}
}

// StallRefundMsg 是"下架/收摊退还"，投递给**卖家自己**的 In。
type StallRefundMsg struct {
	ItemID string
	Count  uint32
	Cfg    interface{}
}

func (m StallRefundMsg) Apply(st *PlayerState, a *PlayerActor) {
	if st == nil || a == nil || m.Count == 0 {
		return
	}
	if st.Items == nil {
		st.Items = map[string]uint32{}
	}
	st.Items[m.ItemID] += m.Count
}

// Remaining 查某玩家某物品的剩余在售数量。供测试与 handler 层回读。
func (sm *StallManager) Remaining(uid uint32, itemID string) uint32 {
	sm.mu.Lock()
	l := sm.listings[uid][itemID]
	sm.mu.Unlock()
	return l.remaining()
}

// Price 查某玩家某物品的在售单价。无该条目返回 0。
func (sm *StallManager) Price(uid uint32, itemID string) uint64 {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	if l := sm.listings[uid][itemID]; l != nil {
		return l.Price
	}
	return 0
}

// MyStalls 返回某玩家名下的全部在售条目。
func (sm *StallManager) MyStalls(uid uint32) []*StallListing {
	sm.mu.Lock()
	defer sm.mu.Unlock()
	out := make([]*StallListing, 0, len(sm.listings[uid]))
	for _, l := range sm.listings[uid] {
		out = append(out, l)
	}
	return out
}

// AllListings 返回全部在售条目（交易行搜索用），按行号排序。
//
// Go 的 map 遍历顺序不确定，而 1861 是**分页**下发（客户端按 6 条一页翻页，
// jiaoyihang_panel.lua.dec:3 MAX_GOOD_COUNT = 6）：不排序的话同一批 listing 在
// 两次翻页之间会重排，出现重复或漏条目。按 ID 排序让页边界稳定。
func (sm *StallManager) AllListings() []*StallListing {
	sm.mu.Lock()
	out := make([]*StallListing, 0, len(sm.listings))
	for _, byItem := range sm.listings {
		for _, l := range byItem {
			out = append(out, l)
		}
	}
	sm.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Search 按条件搜索全部在售条目。
//
// cond 为空返回全部；否则按 itemID 子串匹配（客户端 843 的 search_text 是玩家输入，
// 精确匹配会漏掉"按类型搜"的用例，先做子串匹配，后续接物品表再细化）。
// buyerUID 目前不参与过滤（同场景/好友优先排序等属未定案语义，不臆造）。
func (sm *StallManager) Search(buyerUID uint32, cond string) []*StallListing {
	all := sm.AllListings()
	if cond == "" {
		return all
	}
	out := make([]*StallListing, 0, len(all))
	for _, l := range all {
		if containsItemID(l.ItemID, cond) {
			out = append(out, l)
		}
	}
	return out
}

func containsItemID(itemID, cond string) bool {
	if len(cond) > len(itemID) {
		return false
	}
	for i := 0; i+len(cond) <= len(itemID); i++ {
		if itemID[i:i+len(cond)] == cond {
			return true
		}
	}
	return false
}

// jyhPageSize 是交易行一页的条数，取客户端的 MAX_GOOD_COUNT
// （game/panel2/jiaoyihang/jiaoyihang_panel.lua.dec:3 `local MAX_GOOD_COUNT = 6`）。
const jyhPageSize = 6

// jyhPage 把一批 listing 按 jyhPageSize 切成第 page 页。
//
// 返回（本页行、总页数、总条数）。page < 1 按 1 处理；翻过尾页返回空页，
// 但 maxPage/total 仍是正确值，客户端 set_data 据此把 _tol_page 设对。
func (sm *StallManager) jyhPage(ls []*StallListing, page int32) ([]interface{}, int32, int32) {
	if page < 1 {
		page = 1
	}
	total := int32(len(ls))
	maxPage := (total + jyhPageSize - 1) / jyhPageSize
	if maxPage < 1 {
		maxPage = 1
	}
	start := (page - 1) * jyhPageSize
	if start >= total {
		return []interface{}{}, maxPage, total
	}
	end := start + jyhPageSize
	if end > total {
		end = total
	}
	return sm.tradePackRows(ls[start:end]), maxPage, total
}

// JYHPage 取"全市场"的一页挂牌（1869 rpc_server_jiaoyihang_fetch_page 用）。
func (sm *StallManager) JYHPage(cond string, page int32) ([]interface{}, int32, int32) {
	return sm.jyhPage(sm.Search(0, cond), page)
}

// MyJYHPage 取"我自己名下"的一页挂牌（1868 rpc_server_jiaoyihang_fetch_my_trade 用）。
func (sm *StallManager) MyJYHPage(uid uint32, page int32) ([]interface{}, int32, int32) {
	return sm.jyhPage(sm.MyStalls(uid), page)
}

// tradePackRows 把 listing 转成 1861 的 pageData 行。
//
// 行结构是 cfg:1512 的 **TradePack**（8 个字段，顺序与类型见文件头），
// 客户端逐字段的消费点在 jiaoyihang_panel.set_data（:1012-1080）：
// v.tradeid / v.itemType / v.remainTime / v.price / v.count / v.level /
// v.sellerName / v.dyn_tips，字段名与这里 map 的键一一对应（packStruct 按
// field_name 取值，proto/rpc_codec.go:80-107）。
//
// 两个字段**没有服务端来源**，按 0/空填（客户端本身有兜底）：
//
//	remainTime —— cfg 语义是"剩余有效期"，本层没有挂牌过期逻辑（缺 TTL 设计）；
//	level      —— 物品等级，缺"物品 → 等级"表（同"缺 typeid→itemID 物品表"那一处缺口）。
func (sm *StallManager) tradePackRows(ls []*StallListing) []interface{} {
	rows := make([]interface{}, 0, len(ls))
	for _, l := range ls {
		rows = append(rows, map[string]interface{}{
			"tradeid":    l.ID,
			"itemType":   l.ItemID,
			"remainTime": int32(0),
			"price":      int32(l.Price),
			"count":      int32(l.remaining()),
			"level":      int32(0),
			"sellerName": sm.nameOf(l.SellerUID),
			"dyn_tips":   "",
		})
	}
	return rows
}

// stallGoodsRows 把 listing 转成 839 rpc_client_stall_goods 的 goods_list 行。
//
// 行结构是 stall_goods_t（cfg:738，第 142 个 class_name，class_index:141 → ci+1）。
// 客户端 handler 签名（game/net/stall.lua.dec:165）：
// rpc_client_stall_goods(ctx, player_id, version, stall_id, goods_list)，
// 即 values = (player_id, version, stall_id, goods_list)。
//
// cType 是 string 字段，客户端拿它去查物品表（同 TradePack.itemType），所以填
// 服务端物品键；item 是 int32 槽位，走 itemWireID 的十进制回映射。
func StallGoodsRows(ls []*StallListing) []interface{} {
	rows := make([]interface{}, 0, len(ls))
	for _, l := range ls {
		rows = append(rows, map[string]interface{}{
			"cType": l.ItemID,
			"item":  itemWireID(l.ItemID),
			"cnt":   int32(l.remaining()),
			"price": int32(l.Price),
		})
	}
	return rows
}

// SearchStallRows 把 listing 转成 834 rpc_client_search_stall_result 的 goods_list 行。
//
// 行结构是 search_stall_goods_t（cfg:743，第 143 个 class_name，class_index:142 → ci+1），
// 比 stall_goods_t 多出 **iStallMan / iStallId** —— 这两条正是买家在搜索结果里点购买时
// 回传 842 rpc_server_search_stall_buy(ctx, StallMan, StallId, item.id, count, price)
// 的卖方 uid 与摊位号（stall_search_panel.lua.dec:2626），因此 iStallMan 必须填真 uid。
func SearchStallRows(ls []*StallListing) []interface{} {
	rows := make([]interface{}, 0, len(ls))
	for _, l := range ls {
		rows = append(rows, map[string]interface{}{
			"cType":     l.ItemID,
			"iItem":     itemWireID(l.ItemID),
			"iCnt":      int32(l.remaining()),
			"iPrice":    int32(l.Price),
			"iStallMan": int32(l.SellerUID),
			// iStallId：客户端面板句柄，服务端没有对应物（同 845/848 的 stall_id），填 0
			"iStallId": int32(0),
		})
	}
	return rows
}
