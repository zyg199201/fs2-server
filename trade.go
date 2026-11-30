package fs2server

import (
	"log"
	"strconv"
	"sync"

	"fs2server/proto"
)

// 玩家对玩家交易层（P4：一对一交易，非 NPC 商店）。
//
// fid 真值（embed/rpc.cfg，module:module/trade/main，行号见前缀）。
//
// **values 个数的口径（实测，brief §3 这里算错了一位）**：proto.LoadRpcCfg 先给
// ArgList 塞一个 ctx 占位、再按 arg_count 追加真实 arg（proto/rpc_cfg.go:120-131），
// 因此 len(ArgList) = arg_count + 1；PackCall 硬约束
// len(values) == len(ArgList)-2 == **arg_count - 1**（不是 arg_count - 2）。
// 而且 PackCall 从 ArgList[2] 开始打包（proto/rpc_codec.go:19,23），即 **cfg 里的
// 第 1 个 arg 恒被丢弃**（C2S 侧那个 arg 就是 arg_type:3 的 ctx 槽位）。
// 下面 values 一列按 arg_count - 1 给；语义列逐条对齐客户端 handler 签名
// （game/net/trade.lua.dec，见下）。
//
//	662 rpc_client_trade_begin        arg_count 4  values=(i,i,i)=(trade_id,target,version)  S2C 发（开双方面板）
//	663 rpc_client_trade_close        arg_count 2  values=(i)=(trade_id)                    S2C 发（结束/回滚）
//	664 rpc_client_trade_lock         arg_count 2  values=(i)=(trade_id)                     S2C 发（对方已锁定）
//	665 rpc_client_trade_offer        arg_count 6  values=(i,i,i,s,i)=(trade_id,item,pos,ctype,count) S2C 发（对方看到你的挂物）
//	666 rpc_client_trade_offer_failure arg_count 3 values=(i,i)=(trade_id,item)              S2C 发（挂物失败/对方撤回）
//	667 rpc_client_trade_offer_money  arg_count 3  values=(i,i)=(trade_id,money)             S2C 发（对方挂了钱）
//	668 rpc_client_trade_request      arg_count 3  values=(i,i)                               S2C **不发**（客户端无 handler，见下）
//	669 rpc_client_trade_takeoff      arg_count 3  values=(i,i)=(trade_id,item)               S2C 发（一方撤回）
//	670 rpc_server_accept_qiecuo      arg_count 2  values=(int32)             C2S **只登记**（见下）
//	671 rpc_server_accept_trade       arg_count 2  values=(int32)             C2S **只登记**（见下）
//	672 rpc_server_trade_agree        arg_count 2  values=(int32 trade_id)     C2S 实现
//	673 rpc_server_trade_close        arg_count 2  values=(int32 trade_id)     C2S 实现
//	674 rpc_server_trade_lock         arg_count 2  values=(int32 trade_id)     C2S 实现（给**对方**发 664）
//	675 rpc_server_trade_offer        arg_count 4  values=(i,i,i)=(trade_id,item_id,pos)     C2S 实现（挂物品）
//	676 rpc_server_trade_offer_money  arg_count 3  values=(i,i)=(trade_id,money) C2S 实现（挂钱）
//	677 rpc_server_trade_request      arg_count 2  values=(int32 对方 uid)     C2S 实现（发起交易）
//	678 rpc_server_trade_respone      arg_count 3  values=(i,i)=(trade_id,decision) C2S 实现（应答，见下）
//	679 rpc_server_trade_takeoff      arg_count 4  values=(i,i,i)=(trade_id,item_id,pos)     C2S 实现（撤回）
//
// 方向约定 rpc_server_*=C2S / rpc_client_*=S2C（依据 handlers/friend.go 文件头的客户端证据）。
//
// **客户端 handler 真值（game/net/trade.lua.dec，全文 102 行，已逐条读）**：
//
//	:1   rpc_client_trade_begin(ctx, trade_id, target, version)
//	     → panel.init_variable(trade_id, target, version); panel.do_modal()  ← **面板由 662 打开**
//	:10  rpc_client_trade_lock(ctx, trade_id)  → panel.lock_other()          ← 本层在 674 时发给**对方**
//	:18  rpc_client_trade_offer_money(ctx, trade_id, money) → panel.set_money_other(money)
//	:26  rpc_client_trade_close(ctx, trade_id) → panel.close_ui()
//	:34  rpc_client_trade_offer_failure(ctx, trade_id, item) → panel.self_item_down({id=item})
//	:44  rpc_client_trade_offer(ctx, trade_id, item, pos, ctype, count)
//	     → item_info={id=item, type=ctype, count=count}; panel.other_item_up(item_info, pos)
//	:57  rpc_client_trade_takeoff(ctx, trade_id, item) → panel.other_item_down({id=item})
//
// 662 里 `version` 传给 `context.get_player_prop(target, version, cb)`（trade_panel.lua.dec:288-300），
// 是"对方属性版本号"。服务端没有这个版本号的来源，先恒传 0（客户端按"无缓存"重新取一次属性）。
//
// **668 rpc_client_trade_request 不发**：客户端全量搜索（_offline/exported 下 grep
// `rpc_client_trade_request`）只命中 rpc.cfg:3148 这一条，game/net/ 下**没有任何 handler**。
// 同理 `rpc_server_trade_respone`(678) 在客户端**没有任何调用点**（只命中 rpc.cfg:3183）。
// 结论：这一版客户端没有"请求-应答"往返 —— 面板的打开完全由 662 驱动，因此**交易会话在
// 677 rpc_server_trade_request 到达时就建立**，并立刻给双方发 662（见 Request）。
// 678 仍注册为 handler（保持 dispatch 对称），但语义降级为"应答登记"：accept 是空操作
// （会话已在 677 建立），reject 则拆掉会话并给双方发 663。
//
// 客户端调用点（arg 布局的直接证据，game/panel2/trade/trade_panel.lua.dec）：
//
//	:230 rpc_server_trade_offer_money(ctx, self._trade_id, self:get_money_mine())
//	:231 rpc_server_trade_lock(ctx, self._trade_id)
//	:261 rpc_server_trade_agree(ctx, self._trade_id)
//	:309 rpc_server_trade_close(ctx, self._trade_id)
//	:388 rpc_server_trade_offer(ctx, self._trade_id, item_info.id, pos)
//	:60  rpc_server_trade_takeoff(ctx, self._trade_id, info.id, info._trade_pos)
//	:78  self._trade_id = nil（reset）
//	:288 self._trade_id = trade_id（**只由 662 的 init_variable 赋值**）
// 以及发起点：game/panel2/heroprop/friend_info_panel.lua.dec:30、game/context2.lua.dec:1378
//		rpc_server_trade_request(ctx, id)   ← 发起方**不**本地开面板，等 662
//
// **brief 的一处修正**：670 rpc_server_accept_qiecuo 与 671 rpc_server_accept_trade
// 不是交易入口。它们的唯一客户端调用点在 game/panel/main/system_setting_panel.lua.dec
// 的系统设置页：
//
//	:868 rpc_server_accept_trade(context, 1)    new_config.allow_trade = true
//	:870 rpc_server_accept_trade(context, 0)   new_config.allow_trade = false
//	:930 rpc_server_accept_qiecuo(context, 1)   chk_pk 勾选（allow_pk = true）
//	:940 rpc_server_accept_qiecuo(context, 0)  chk_pk 取消勾选
//
// 即两条都是"玩家个人开关"（是否允许被交易 / 是否允许被 PK），参数是 1|0 开关值
// 而不是"对方 uid"。按 brief 的"只登记"处理：本任务不实现、不注册。
// **已知缺口**：allow_trade 开关既然只登记不落地，本层就无法在 677 时校验"对方是否
// 允许被交易"。缺一份个人配置表（超出本任务范围）。
//
// 并发约定（与 team.go / vote.go 同一纪律，避免死锁）：
//
//	只有一把 tm.mu，保护 sessions / byUID / nextTradeID 三张注册表状态。
//	持锁期间**只做 map 查改与 session 字段读写**；World.ByUID / 发帧 / 投 actor 的
//	In 全部在锁外。需要复用同一段查表逻辑时调 xxxLocked 后缀的无锁版本。
//
//	反面教材（同 vote.go 已修的 bug）：锁内再调自己会取 tm.mu 的对外方法
//	—— sync.Mutex 不可重入，直接死锁。
//
// **一条必须知道的偏离**（见报告）：OfferItems / OfferMoney 要在登记 offer 前
// 判断"库存/现金够不够"，因此会从 World.ByUID(uid).State.Items / .Cash **读**一份
// 快照。这与 team.go 的 teamMemberOf（team.go:110-122）读 a.State.* 是同一类
// 跨 goroutine 读，不是写：本层对 PlayerState 的**所有写**仍然只发生在各自
// actor 的 goroutine 内（TradeSettleMsg / TradeRollbackMsg 的 Apply）。
// 读快照与写之间的窗口极窄（写点只有结算一条，且由本层自己投递），
// 但确实是 data race 意义上的并发读，-race 可跑的环境应留意。

// TradeMoneyID 是"挂钱"在 session 里的占位 itemID。
// 客户端没有"撤回挂的钱"的独立 fid（trade_panel.lua.dec 只有 offer_money），
// 撤回挂钱复用 679 rpc_server_trade_takeoff，本层用这个 itemID 区分"撤物"与"撤钱"。
const TradeMoneyID = ""

// 678 rpc_server_trade_respone 的 decision 取值。与好友层 549 的 1|2 同一惯例
// （friend.go:57-60 的 friendConfirmAccept/Reject 就是同一处客户端证据）。
const (
	tradeDecisionAccept int32 = 1
	tradeDecisionRefuse int32 = 2
)

// itemWireID 把服务端字符串物品键换回 665/666/669 的 int32 item 槽位。
//
// 客户端 675 传的是 `item_info.id`（数值型 typeid，arg_type:0 → int32），handlers 层
// 按十进制字符串存进 Items（见 handlers/trade.go 的 offerItemKey）；本函数是它的逆
// 映射。缺 typeid→itemID 物品表时（如 "ZH00103" 这类非数值键）回退 0，属已知缺口。
func itemWireID(itemID string) int32 {
	n, err := strconv.Atoi(itemID)
	if err != nil {
		return 0
	}
	return int32(n)
}

// TradeSession 是一一对一交易的运行时容器。
//
//	A / B 已按 min/max 归一化：A 永远是数值小的那一方，与"谁先发起"无关。
//	TradeID 是**服务端签发**的会话号，原样带回所有 S2C 帧 —— 客户端的 self._trade_id
//	只由 662 的 init_variable 赋值（trade_panel.lua.dec:288），服务端不给号客户端就无从
//	发起后续 672/673/675/676/679。
//	AItems/BItems 是双方挂出的物品（itemID → 数量），AMoney/BMoney 是挂出的钱。
//	ALocked/BLocked 对应 rpc_server_trade_lock(674)：客户端 handler 是
//	panel.lock_other()（trade.lua.dec:10-16），即"对方已锁定"，因此本层在 674 时
//	给**对方**发 664。这里同时留一份本侧标记，便于排查，不参与结算判定。
//	AAgreed/BAgreed 双方都成立时才结算（见 Agree）。
//	Cancelled 是终态标记：Cancelled=已回滚。
type TradeSession struct {
	TradeID   int32 // 服务端签发的 trade_id（客户端 self._trade_id 的唯一来源）
	A, B      uint32
	AItems    map[string]uint32
	BItems    map[string]uint32
	AMoney    uint64
	BMoney    uint64
	ALocked   bool
	BLocked   bool
	AAgreed   bool
	BAgreed   bool
	Cancelled bool
}

// TradeManager 是交易 session 注册表。
//
// 字段命名：brief 用导出字段 `sessions` / `byUID` 的语义，这里都改非导出 ——
// Go 不允许 struct 字段与同名方法并存，而测试要调 `tm.Settled()` 之类的函数。
// 与 TeamManager（team.go:64-74）同一处理方式。
//
// Cfg 声明成 interface{} 以避免根包反向依赖 proto/handlers（同 team.go / vote.go）。
// handler 层构造 TradeManager 时把真实的 *proto.RpcConfig 塞进来，本层取回后
// 类型断言即可；为 nil 时静默跳过发帧（单测可直接调 Apply）。
type TradeManager struct {
	sessions    map[uint32]*TradeSession // key = min(A,B)，即归一化后的小 uid
	byUID       map[uint32]uint32        // 任一参与方 uid → key
	nextTradeID int32                    // 签发的 trade_id 自增序号（受 tm.mu 保护）
	world       *World
	Cfg         interface{}
	mu          sync.Mutex // 只保护上面三张注册表 + session 字段，绝不持锁读 PlayerState
}

func NewTradeManager(w *World, cfg interface{}) *TradeManager {
	return &TradeManager{
		sessions: map[uint32]*TradeSession{},
		byUID:    map[uint32]uint32{},
		world:    w,
		Cfg:      cfg,
	}
}

// tradePush 把一条 S2C 帧封包后经目标 actor 的 Out 非阻塞投递。
// cfg 为 nil（例如根包直接构造）时静默跳过，与 handlers/friend.go 的 push 同策略。
func tradePush(cfg interface{}, a *PlayerActor, fnName string, values []interface{}) {
	if cfg == nil || a == nil || a.Out == nil {
		return
	}
	rc, ok := cfg.(*proto.RpcConfig)
	if !ok || rc == nil {
		return
	}
	fi := rc.ByName(fnName)
	if fi == nil {
		log.Printf("trade: rpc.cfg 缺 %s", fnName)
		return
	}
	pak, err := proto.PackCall(rc, fi.ID, values)
	if err != nil {
		log.Printf("trade: pack %s err=%v", fnName, err)
		return
	}
	select {
	case a.Out <- pak.Bytes():
	default:
		log.Printf("trade: actor uid=%d Out 满，丢弃 %s", a.UID, fnName)
	}
}

// tradePushTo 按 uid 找到 actor 再发帧；离线时记日志并跳过。
func (tm *TradeManager) tradePushTo(uid uint32, fnName string, values []interface{}) {
	if tm.world == nil {
		return
	}
	a := tm.world.ByUID(uid)
	if a == nil {
		log.Printf("trade: 目标离线 uid=%d，跳过 %s", uid, fnName)
		return
	}
	tradePush(tm.Cfg, a, fnName, values)
}

// keyOf 把一对 uid 归一化成 session key = min(A,B)。
func keyOf(x, y uint32) uint32 {
	if x < y {
		return x
	}
	return y
}

// sideOf 返回 uid 在这个 session 里的角色：0 表示不在场内，1 = A 侧，2 = B 侧。
// 调用者须已持有 tm.mu。
func (s *TradeSession) sideOf(uid uint32) int {
	switch uid {
	case s.A:
		return 1
	case s.B:
		return 2
	}
	return 0
}

// sessionOfLocked 在 tm.mu 下按 uid 查 session，返回后立即由调用者释放锁。
func (tm *TradeManager) sessionOfLocked(uid uint32) *TradeSession {
	k, ok := tm.byUID[uid]
	if !ok {
		return nil
	}
	return tm.sessions[k]
}

// SessionOf 查某 uid 当前所在的交易 session。nil 表示不在交易中。
// 返回的是活引用，调用方**只读**（字段受 tm.mu 保护）。
func (tm *TradeManager) SessionOf(uid uint32) *TradeSession {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	return tm.sessionOfLocked(uid)
}

// actorOf 取 uid 对应的 actor。World 为 nil 或离线返回 nil。
func (tm *TradeManager) actorOf(uid uint32) *PlayerActor {
	if tm.world == nil {
		return nil
	}
	return tm.world.ByUID(uid)
}

// stockOf 读 uid 的库存快照（itemID → 数量）。
// **跨 goroutine 读 PlayerState.Items**，理由见文件头的"一条必须知道的偏离"。
func (tm *TradeManager) stockOf(uid uint32) map[string]uint32 {
	a := tm.actorOf(uid)
	if a == nil || a.State == nil {
		return nil
	}
	return a.State.Items
}

// cashOf 读 uid 的现金快照。同样是跨 goroutine 读（同 stockOf）。
func (tm *TradeManager) cashOf(uid uint32) uint64 {
	a := tm.actorOf(uid)
	if a == nil || a.State == nil {
		return 0
	}
	return a.State.Cash
}

// openPanels 给双方各发一帧 662 rpc_client_trade_begin，把交易界面打开。
// values 3 个 = (trade_id, target, version)，逐条对齐 trade.lua.dec:1 的
// `rpc_client_trade_begin(ctx, trade_id, target, version)`。
// version 是"对方属性版本号"，服务端无来源，恒传 0（见文件头说明）。
func (tm *TradeManager) openPanels(s *TradeSession) {
	for _, u := range []uint32{s.A, s.B} {
		target := uint32(s.B)
		if u == s.A {
			target = s.B
		} else {
			target = s.A
		}
		tm.tradePushTo(u, "rpc_client_trade_begin", []interface{}{
			s.TradeID, int32(target), int32(0),
		})
	}
}

// Request 发起一场交易：uid 向 peerUID 发出 677 后，本层**立刻**建立会话并给双方
// 发 662 打开面板。
//
// 为什么不等"对方接受"才建会话：这一版客户端没有接受/拒绝的往返
// （678 无客户端调用点、668 无客户端 handler，见文件头），而面板的打开完全由 662
// 驱动（trade.lua.dec:1-8）。若等一个永远不会来的 678，整条链路都会卡死。
// 已在一场交易中的任一方不能再发起（防重入，同 team.go HandleJoin 段 1 的口径）。
func (tm *TradeManager) Request(uid, peerUID uint32) bool {
	if uid == 0 || peerUID == 0 || uid == peerUID {
		return false
	}
	if tm.actorOf(peerUID) == nil {
		log.Printf("trade: 对方不在线 uid=%d peer=%d", uid, peerUID)
		return false
	}
	tm.mu.Lock()
	if _, busy := tm.byUID[uid]; busy {
		tm.mu.Unlock()
		log.Printf("trade: 已在交易中，拒绝新发起 uid=%d peer=%d", uid, peerUID)
		return false
	}
	if _, busy := tm.byUID[peerUID]; busy {
		tm.mu.Unlock()
		log.Printf("trade: 对方已在其他交易中 uid=%d peer=%d", uid, peerUID)
		return false
	}
	key := keyOf(uid, peerUID)
	aUID, bUID := peerUID, uid
	if key == peerUID {
		aUID, bUID = peerUID, uid
	} else {
		aUID, bUID = uid, peerUID
	}
	s := &TradeSession{
		A:      aUID,
		B:      bUID,
		AItems: map[string]uint32{},
		BItems: map[string]uint32{},
	}
	tm.nextTradeID++
	s.TradeID = tm.nextTradeID
	tm.sessions[key] = s
	tm.byUID[aUID] = key
	tm.byUID[bUID] = key
	tm.mu.Unlock()

	log.Printf("trade: 建立会话 trade_id=%d A=%d B=%d", s.TradeID, aUID, bUID)
	tm.openPanels(s)
	return true
}

// Respond 处理 678 rpc_server_trade_respone 的"应答登记"。
//
// 客户端没有这条的调用点（见文件头），因此这里**不**承担建立会话的职责：
// accept 时会话早已在 677 建立，是空操作；reject 时拆掉 (uid, peerUID) 的会话并
// 给双方发 663（交易结束）。返回 true 表示"应答被处理了"，不等于 accept。
func (tm *TradeManager) Respond(uid, peerUID uint32, accept bool) bool {
	if uid == 0 || peerUID == 0 || uid == peerUID {
		return false
	}
	tm.mu.Lock()
	s := tm.sessionOfLocked(peerUID)
	if s == nil || s.sideOf(peerUID) == 0 || s.sideOf(uid) == 0 {
		tm.mu.Unlock()
		return false
	}
	var tradeID int32
	if accept {
		tradeID = s.TradeID
		tm.mu.Unlock()
		return true
	}
	s.Cancelled = true
	key := keyOf(s.A, s.B)
	a, b := s.A, s.B
	if cur := tm.sessions[key]; cur == s {
		delete(tm.sessions, key)
		delete(tm.byUID, a)
		delete(tm.byUID, b)
	}
	tm.mu.Unlock()
	tm.tradePushTo(a, "rpc_client_trade_close", []interface{}{tradeID})
	tm.tradePushTo(b, "rpc_client_trade_close", []interface{}{tradeID})
	return true
}

// OfferItems 把 uid 挂出的物品登记进 session（**不立即扣**）。
//
// 库存不足时**整笔拒绝**：session 里不留部分记录，并给挂单方发 666。
// 库存校验用 stockOf 读快照（见文件头的偏离说明），校验通过才写入 session。
func (tm *TradeManager) OfferItems(uid, peerUID uint32, items map[string]uint32) bool {
	if len(items) == 0 {
		return false
	}
	tm.mu.Lock()
	s := tm.sessionOfLocked(uid)
	if s == nil || s.sideOf(uid) == 0 || s.Cancelled {
		tm.mu.Unlock()
		return false
	}
	tradeID := s.TradeID
	tm.mu.Unlock()
	stock := tm.stockOf(uid)
	for itemID, cnt := range items {
		if cnt == 0 {
			continue
		}
		if stock == nil || stock[itemID] < cnt {
			log.Printf("trade: 库存不足，拒绝挂物 uid=%d %s want=%d have=%d", uid, itemID, cnt, stock[itemID])
			// 666：挂物失败（values 2 个 = trade_id, item）
			tm.tradePushTo(uid, "rpc_client_trade_offer_failure", []interface{}{tradeID, itemWireID(itemID)})
			return false
		}
	}
	tm.mu.Lock()
	// 复核 session 未被并发结束
	if s2 := tm.sessionOfLocked(uid); s2 != s || s2.Cancelled {
		tm.mu.Unlock()
		return false
	}
	side := s.sideOf(uid)
	bucket := s.AItems
	if side == 2 {
		bucket = s.BItems
	}
	for itemID, cnt := range items {
		if cnt == 0 {
			continue
		}
		bucket[itemID] += cnt
	}
	tm.mu.Unlock()

	// 665：对方视角看到你挂的物品（values 5 个 = trade_id, item, pos, ctype, count）
	// 客户端 handler 是 rpc_client_trade_offer(ctx, trade_id, item, pos, ctype, count)，
	// item_info = {id=item, type=ctype, count=count}（trade.lua.dec:44-55）。
	// pos 是客户端面板槽位号，服务端不消费 → 恒 0；ctype 是物品"类型"字段，
	// 缺物品表时无法确证 → 恒传空串（不臆造）。
	for itemID, cnt := range items {
		if cnt == 0 {
			continue
		}
		tm.tradePushTo(peerUID, "rpc_client_trade_offer", []interface{}{
			tradeID, itemWireID(itemID), int32(0), "", int32(cnt),
		})
	}
	return true
}

// OfferMoney 把 uid 挂出的钱登记进 session（**不立即扣**）。
// 现金不足时整笔拒绝（同 OfferItems 的口径）。
func (tm *TradeManager) OfferMoney(uid, peerUID uint32, money uint64) bool {
	if money == 0 {
		return false
	}
	tm.mu.Lock()
	s := tm.sessionOfLocked(uid)
	if s == nil || s.sideOf(uid) == 0 || s.Cancelled {
		tm.mu.Unlock()
		return false
	}
	tradeID := s.TradeID
	tm.mu.Unlock()
	if tm.cashOf(uid) < money {
		log.Printf("trade: 现金不足，拒绝挂钱 uid=%d want=%d", uid, money)
		tm.tradePushTo(uid, "rpc_client_trade_offer_failure", []interface{}{tradeID, int32(0)})
		return false
	}
	tm.mu.Lock()
	if s2 := tm.sessionOfLocked(uid); s2 != s || s2.Cancelled {
		tm.mu.Unlock()
		return false
	}
	if s.sideOf(uid) == 1 {
		s.AMoney += money
	} else {
		s.BMoney += money
	}
	tm.mu.Unlock()
	// 667：对方挂了钱（values 2 个 = trade_id, money）
	tm.tradePushTo(peerUID, "rpc_client_trade_offer_money", []interface{}{tradeID, int32(money)})
	return true
}

// TakeOff 撤回 uid 自己挂出的某一项（**不结算、不退款**，只是从 session 里去掉）。
//
// itemID 传 TradeMoneyID 表示撤回挂的钱。count 与该侧当前挂出的数量相等时整项删除，
// 不等则减量（客户端 679 是"整槽撤回"，见 trade_panel.lua.dec:60）。撤回后给对方发 669。
func (tm *TradeManager) TakeOff(uid, peerUID uint32, itemID string, count uint32) bool {
	tm.mu.Lock()
	s := tm.sessionOfLocked(uid)
	if s == nil || s.sideOf(uid) == 0 || s.Cancelled {
		tm.mu.Unlock()
		return false
	}
	tradeID := s.TradeID
	side := s.sideOf(uid)
	var bucket map[string]uint32
	var money *uint64
	if side == 1 {
		bucket, money = s.AItems, &s.AMoney
	} else {
		bucket, money = s.BItems, &s.BMoney
	}
	removed := false
	if itemID == TradeMoneyID {
		have := *money
		if count == 0 || uint64(count) >= have {
			*money = 0
			removed = have > 0
		} else {
			*money = have - uint64(count)
			removed = true
		}
	} else if have, ok := bucket[itemID]; ok {
		if count == 0 || count >= have {
			delete(bucket, itemID)
			removed = true
		} else {
			bucket[itemID] = have - count
			removed = true
		}
	}
	tm.mu.Unlock()
	if !removed {
		log.Printf("trade: 撤回失败，session 里没有这项 uid=%d item=%q", uid, itemID)
		return false
	}
	// 669：一方撤回了 offer（values 2 个 = trade_id, item）
	tm.tradePushTo(peerUID, "rpc_client_trade_takeoff", []interface{}{tradeID, itemWireID(itemID)})
	return true
}

// Lock 处理 674 rpc_server_trade_lock：把"你这一侧锁了"告诉**对方**。
//
// 客户端 handler 是 `panel.lock_other(panel)`（trade.lua.dec:10-16）—— 语义就是
// "对方已锁定"，因此本层给 peerUID 发 664（values 1 个 = trade_id），而不是回发给自己。
// 674 在客户端只出现一次调用点（trade_panel.lua.dec:231，挂钱后紧跟），是"上锁"而非
// toggle，故本层不做翻转、只做"通知对方 + 记本侧标记"。
func (tm *TradeManager) Lock(uid, peerUID uint32) bool {
	tm.mu.Lock()
	s := tm.sessionOfLocked(uid)
	if s == nil {
		tm.mu.Unlock()
		return false
	}
	tradeID := s.TradeID
	switch s.sideOf(uid) {
	case 1:
		s.ALocked = true
	case 2:
		s.BLocked = true
	default:
		tm.mu.Unlock()
		return false
	}
	tm.mu.Unlock()
	tm.tradePushTo(peerUID, "rpc_client_trade_lock", []interface{}{tradeID})
	return true
}

// Agree uid 表示"确认交易内容"。双方都成立时才结算：
//
//	给 A、B **各自**投一条 TradeSettleMsg（在各自 actor 的 goroutine 内执行
//	"扣自己挂出的、收对方挂出的"），并在各自 goroutine 内推 663。
//
// 已回滚（Cancelled）的 session 不再接受 Agree。
func (tm *TradeManager) Agree(uid, peerUID uint32) bool {
	tm.mu.Lock()
	s := tm.sessionOfLocked(uid)
	if s == nil || s.Cancelled || s.sideOf(uid) == 0 {
		tm.mu.Unlock()
		return false
	}
	if s.sideOf(uid) == 1 {
		s.AAgreed = true
	} else {
		s.BAgreed = true
	}
	both := s.AAgreed && s.BAgreed
	// 结算所需的快照在锁内取完，避免读已摘除的 session 字段（data race）
	aItems, bItems := copyItemMap(s.AItems), copyItemMap(s.BItems)
	aMoney, bMoney := s.AMoney, s.BMoney
	tradeID := s.TradeID
	a, b := s.A, s.B
	if both {
		if cur := tm.sessions[keyOf(a, b)]; cur == s {
			s.Cancelled = true
			delete(tm.sessions, keyOf(a, b))
			delete(tm.byUID, a)
			delete(tm.byUID, b)
		}
	}
	tm.mu.Unlock()
	if !both {
		return true // 已记下这一侧的同意，等对方
	}

	postSettle := func(u uint32, mine, theirs map[string]uint32, myMoney, theirMoney uint64) {
		ta := tm.actorOf(u)
		if ta == nil || ta.In == nil {
			log.Printf("trade: 结算目标离线/无 In uid=%d", u)
			return
		}
		msg := TradeSettleMsg{
			TradeID:    tradeID,
			MineItems:  mine,
			TheirItems: theirs,
			MineMoney:  myMoney,
			TheirMoney: theirMoney,
			PeerUID:    peerOf(u, a, b),
			Cfg:        tm.Cfg,
		}
		select {
		case ta.In <- msg:
		default:
			log.Printf("trade: 目标 In 满，丢弃结算 uid=%d", u)
		}
	}
	postSettle(a, aItems, bItems, aMoney, bMoney)
	postSettle(b, bItems, aItems, bMoney, aMoney)
	return true
}

// peerOf 取 session 里 uid 的另一方。
func peerOf(uid, a, b uint32) uint32 {
	if uid == a {
		return b
	}
	return a
}

// Close 收摊：整场回滚，**什么都不动**（挂出的物品与钱都还在原地）。
// 任一方都可以调；回滚后双方各收到一帧 663。
func (tm *TradeManager) Close(uid, peerUID uint32) bool {
	tm.mu.Lock()
	s := tm.sessionOfLocked(uid)
	if s == nil || s.sideOf(uid) == 0 {
		tm.mu.Unlock()
		return false
	}
	key := keyOf(s.A, s.B)
	a, b, tradeID := s.A, s.B, s.TradeID
	s.Cancelled = true
	if cur := tm.sessions[key]; cur == s {
		delete(tm.sessions, key)
		delete(tm.byUID, a)
		delete(tm.byUID, b)
	}
	tm.mu.Unlock()

	postRollback := func(u uint32) {
		ta := tm.actorOf(u)
		if ta == nil || ta.In == nil {
			return
		}
		select {
		case ta.In <- TradeRollbackMsg{TradeID: tradeID, Cfg: tm.Cfg}:
		default:
			log.Printf("trade: 目标 In 满，丢弃回滚 uid=%d", u)
		}
	}
	postRollback(a)
	postRollback(b)
	return true
}

// Settled 保留以满足 brief §4.1 的接口要求：结算由 Agree 直接投递 TradeSettleMsg
// 完成、session 在结算时即摘出注册表，因此没有"待取走的已结算 session"可交 ——
// 恒返回空切片。保留它让 handler 有一个明确的取走出口，而不是反复探注册表。
func (tm *TradeManager) Settled() []*TradeSession {
	return nil
}

func copyItemMap(in map[string]uint32) map[string]uint32 {
	out := make(map[string]uint32, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// TradeSettleMsg 是"双方已同意，执行这一侧的结算"，投递给**结算方自己**的 In。
//
// Apply 发生在该玩家自己的 actor goroutine 内，因此这里读/写 st.Items / st.Cash
// 无竞态 —— 这是 zero-parallel-lock 纪律的落点：跨玩家的扣/收一律经此通道。
type TradeSettleMsg struct {
	TradeID    int32
	MineItems  map[string]uint32 // 自己挂出的（要扣）
	TheirItems map[string]uint32 // 对方挂出的（要收）
	MineMoney  uint64
	TheirMoney uint64
	PeerUID    uint32
	Cfg        interface{}
}

func (m TradeSettleMsg) Apply(st *PlayerState, a *PlayerActor) {
	if st == nil || a == nil {
		return
	}
	if st.Items == nil {
		st.Items = map[string]uint32{}
	}
	for id, cnt := range m.MineItems {
		if cnt == 0 {
			continue
		}
		if st.Items[id] < cnt {
			// 挂物后库存被别的系统消耗掉的情况：按实际扣到 0，不做负数
			log.Printf("trade: 结算时库存不足 uid=%d %s have=%d want=%d", st.UID, id, st.Items[id], cnt)
			cnt = st.Items[id]
		}
		st.Items[id] -= cnt
		if st.Items[id] == 0 {
			delete(st.Items, id)
		}
	}
	for id, cnt := range m.TheirItems {
		if cnt == 0 {
			continue
		}
		st.Items[id] += cnt
	}
	st.Cash = st.Cash - m.MineMoney + m.TheirMoney
	// 663：交易结束（values 1 个 = trade_id）
	tradePush(m.Cfg, a, "rpc_client_trade_close", []interface{}{m.TradeID})
	log.Printf("trade: 结算完成 trade_id=%d uid=%d peer=%d 出物=%d 入物=%d 出钱=%d 入钱=%d",
		m.TradeID, st.UID, m.PeerUID, len(m.MineItems), len(m.TheirItems), m.MineMoney, m.TheirMoney)
}

// TradeRollbackMsg 是"这场交易作废"，投递给**回滚方自己**的 In。
// 物品与钱都没动过，所以这里只做一件事：推 663 让客户端关掉交易界面。
type TradeRollbackMsg struct {
	TradeID int32
	Cfg     interface{}
}

func (m TradeRollbackMsg) Apply(st *PlayerState, a *PlayerActor) {
	if a == nil {
		return
	}
	tradePush(m.Cfg, a, "rpc_client_trade_close", []interface{}{m.TradeID})
}
