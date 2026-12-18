package handlers

import (
	"fs2server/internal/config"
	neidancfg "fs2server/internal/neidan"
	proto "fs2server/internal/protocol"
	"log"
	"math/rand"
	"sort"
	"strings"

	"fs2server"
)

// handlers/neidan.go 是内丹模块 12 条 C2S（fid 1533-1544）的 handler 与 S2C 回包。
//
// wire 口径与 T3 法宝 / T4 召唤一致：rpc.cfg 的 ArgList[0] 是 ctx 占位、
// ArgList[1] 是第一个 arg_type 条目（客户端 C2S 代理和 S2C 分发都只遍历
// ArgList[2:]），所以 proto.PackCall 要求 len(values) == arg_count-1。
// 本模块 12 条 C2S 的 ArgList[1] 都是 arg_type:3（ctx），上线参数从 ArgList[2] 起：
//   1533/1534/1535/1538/1539 无参数；
//   1536 [内丹id, owner_id, idx]；1537/1540/1541/1542/1544 各 1 参；
//   1543 [内丹id, summon_id]。
//
// S2C 参数个数同样按 arg_count-1（逐个对过 embed/rpc.cfg:6186-6236）：
//   1518 add / 1522 del / 1525 lianhua_cnt / 1527 pack_size / 1530 up_info → 2 值；
//   1523 get_new_neidan / 1524 lianhua_cash / 1526 lianhua_step /
//   1520 can_auto_lianhua / 1528 put_on_summ / 1531 zhaohuan_result → 1 值；
//   1519 buy_lianhua_info → 3 值。
//
// 数据流要点（客户端 neidan_data_mgr）：
//   1518 add 是列表的唯一来源（owner_id + struct70 数组，先删旧 id 再插入），
//   1527 pack_size 决定格子数；任何归属变化都必须先同步这两帧，再发 1528/1530，
//   否则客户端 neidan_mgr 仍按旧 owner/旧格子复位，看起来「没装上/没取下」。
//
// struct70 neidan_t（rpc.cfg:359-364）= {id, iPos, sType:string, iExp, iLevel}；
// struct237 neidan_attr_t（rpc.cfg:1250-1252）= {iKey, iValue}。
//
// Pos 统一 1 起；英雄格数取 PlayerState.NeidanCap（缺省 15），灵兽格数按境界派生。
// 属性来自 info_neidan_tips，经 neidan_config 反查成 prop_rule 的属性 key。

const (
	fnClientNeidanAdd             = "rpc_client_neidan_add"
	fnClientNeidanBuyLianhuaInfo  = "rpc_client_neidan_buy_lianhua_info"
	fnClientNeidanCanAutoLianhua  = "rpc_client_neidan_can_auto_lianhua"
	fnClientNeidanCanZhaohuan     = "rpc_client_neidan_can_zhaohuan"
	fnClientNeidanDel             = "rpc_client_neidan_del"
	fnClientNeidanGetNewNeidan    = "rpc_client_neidan_get_new_neidan"
	fnClientNeidanLianhuaCash     = "rpc_client_neidan_lianhua_cash"
	fnClientNeidanLianhuaCnt      = "rpc_client_neidan_lianhua_cnt"
	fnClientNeidanLianhuaStep     = "rpc_client_neidan_lianhua_step"
	fnClientNeidanPackSize        = "rpc_client_neidan_pack_size"
	fnClientNeidanPutOnSumm       = "rpc_client_neidan_put_on_summ"
	fnClientNeidanShowLianhuaBtn  = "rpc_client_neidan_show_lianhua_btn"
	fnClientNeidanUpInfo          = "rpc_client_neidan_up_info"
	fnClientNeidanZhaohuanResult  = "rpc_client_neidan_zhaohuan_result"
	fnClientNeidanZhaohuanYuanbao = "rpc_client_neidan_zhaohuan_yuanbao"
)

// 以下数值为占位（表里没有），均标注「待真机调」。
const (
	neidanMaxStep      int32 = 5
	neidanLianhuaCount int32 = 999
	// neidanAutoMaxProduce 一键炼化单次最多产出（用户口径 2026-12-12：最多 15 个）。
	neidanAutoMaxProduce        = 15
	neidanLianhuaCost    uint64 = 50
	neidanBuyLianhuaCash uint64 = 20
	neidanBuyLianhuaCnt  int32  = 8
	neidanBuyLianhuaLeft int32  = 15
	neidanZhaohuanYB     uint64 = 100 // 召唤符（flag=2）半价
)

// heroNeidanOwnerID 是「未装备内丹」的收纳 owner（客户端 hero_neidan_owner_id=-1），
// 不是英雄属性槽；收纳区内丹不参与面板/战斗。
const heroNeidanOwnerID = fs2server.NeidanStorageOwnerID

// neidanStepUpChance[i] 表示从火焰档 i 升到 i+1 的百分比。
// 5 档为最高档，炼化后必然结束并回到凡火（1）。
// 用户口径 2026-12-13：档位上限生效后（档 N 最多出 grow=N），
// 用升档率 83/70/30/13 把「一键炼化」每枚出橙色（grow4）的综合几率保持在约 2.00%
// （每轮平均产出约 2.61 枚）。
var neidanStepUpChance = [6]int{0, 83, 70, 30, 13, 0}

// neidanMutate 在 actor goroutine 内执行：读 st、改 st、经 hh 发 S2C。
// 状态写入一律走 actor In，handler 只投递，不跨 goroutine 直改 State。
type neidanMutate func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler)

type neidanApplyMsg struct {
	h  neidanHandler
	fn neidanMutate
}

func (m neidanApplyMsg) Apply(st *fs2server.PlayerState, a *fs2server.PlayerActor) {
	if st == nil || a == nil || m.fn == nil {
		return
	}
	m.fn(st, a, m.h)
	SaveAfter(a)
}

// neidanHandler 是 12 条 handler 共用的投递/回包出口。
type neidanHandler struct{ Cfg *proto.RpcConfig }

func (h neidanHandler) enqueue(a *fs2server.PlayerActor, fn neidanMutate) {
	if a == nil || a.In == nil || a.State == nil || fn == nil {
		return
	}
	// 走 Send：actor 关闭（玩家下线）时返回 false 而不是向已关闭 channel 发送 panic。
	a.Send(neidanApplyMsg{h: h, fn: fn})
}

// reply 按 S2C 函数名取 fid 后走公共 Send（PackCall + Out 非阻塞）。
func (h neidanHandler) reply(a *fs2server.PlayerActor, name string, values []interface{}) {
	if h.Cfg == nil || a == nil {
		return
	}
	fi := h.Cfg.ByName(name)
	if fi == nil {
		log.Printf("neidan: rpc.cfg 缺 %s", name)
		return
	}
	if err := Send(a, h.Cfg, fi.ID, values); err != nil {
		log.Printf("neidan: pack %s err=%v", name, err)
	}
}

// syncOwner 是归属/槽位变化的统一出口：先 1527（格子数）再 1518（该 owner 全量）。
func (h neidanHandler) syncOwner(a *fs2server.PlayerActor, st *fs2server.PlayerState, ownerID int32) {
	h.reply(a, fnClientNeidanPackSize, neidanPackSizeValues(ownerID, fs2server.NeidanOwnerCap(st, ownerID)))
	h.reply(a, fnClientNeidanAdd, neidanAddValues(ownerID, neidanSlotsOfOwner(st, ownerID)))
}

// neidanC2S 把「解析 + 状态变更」合成 Handler：parse 在 handler 线程解析
// wire 参数并返回纯 mutate 闭包，真正读写 State 的闭包只在 actor In 里跑。
type neidanC2S struct {
	neidanHandler
	parse   func(args []interface{}) (neidanMutate, bool)
	op      string
	minArgs int
	maxArgs int
}

func (h neidanC2S) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.parse == nil {
		return
	}
	if h.op != "" && !guardArgCount(a, h.op, args, h.minArgs, h.maxArgs) {
		return
	}
	fn, ok := h.parse(args)
	if !ok {
		reject(a, h.op, "invalid argument type or range")
		return
	}
	h.enqueue(a, fn)
}

// ---- 参数解析 ----

func neidanArgID(args []interface{}, i int) (uint32, bool) {
	n, ok := argInt32(args, i)
	if !ok || n < 0 {
		return 0, false
	}
	return uint32(n), true
}

// ---- state 辅助（只在 actor goroutine 内调用） ----

func neidanByID(st *fs2server.PlayerState, id uint32) *fs2server.NeidanSlot {
	if st == nil || id == 0 {
		return nil
	}
	for i := range st.NeidanPack {
		if st.NeidanPack[i].ID == id {
			return &st.NeidanPack[i]
		}
	}
	return nil
}

func neidanSlotAt(st *fs2server.PlayerState, ownerID, pos int32) *fs2server.NeidanSlot {
	if st == nil {
		return nil
	}
	for i := range st.NeidanPack {
		if st.NeidanPack[i].OwnerID == ownerID && st.NeidanPack[i].Pos == pos {
			return &st.NeidanPack[i]
		}
	}
	return nil
}

// neidanResolveOwner 把客户端传来的 owner 解析成灵兽实例 id。
// 客户端不同入口可能传实例 id（summid=10000801）或类型 id（typeid=11011）：
// 先按实例 id 精确匹配，再按类型 id 兜底（同类型只取第一只）。
func neidanResolveOwner(st *fs2server.PlayerState, raw int32) (int32, bool) {
	if raw == heroNeidanOwnerID {
		return heroNeidanOwnerID, true
	}
	if st == nil {
		return 0, false
	}
	for i := range st.Summons {
		if int32(st.Summons[i].SummonID) == raw {
			return raw, true
		}
	}
	for i := range st.Summons {
		if int32(st.Summons[i].TypeID) == raw {
			return int32(st.Summons[i].SummonID), true
		}
	}
	return 0, false
}

func neidanFirstOfOwner(st *fs2server.PlayerState, ownerID int32) *fs2server.NeidanSlot {
	if st == nil {
		return nil
	}
	var first *fs2server.NeidanSlot
	for i := range st.NeidanPack {
		s := &st.NeidanPack[i]
		if s.OwnerID != ownerID {
			continue
		}
		if first == nil || s.Pos < first.Pos {
			first = s
		}
	}
	return first
}

func nextNeidanID(st *fs2server.PlayerState) uint32 {
	var max uint32
	if st != nil {
		for _, s := range st.NeidanPack {
			if s.ID > max {
				max = s.ID
			}
		}
	}
	return max + 1
}

// neidanNewSlot 按 typeid 造一枚 1 级内丹（SType 从配置表回填）。
func neidanNewSlot(st *fs2server.PlayerState, typeID uint32, ownerID, pos int32) fs2server.NeidanSlot {
	slot := fs2server.NeidanSlot{
		ID: nextNeidanID(st), TypeID: typeID, OwnerID: ownerID, Pos: pos,
		Level: 1, Exp: 0,
	}
	if cfg, ok := neidancfg.NeidanItem(typeID); ok {
		slot.SType = cfg.SType
	}
	return slot
}

// neidanApplyExp 把当前经验按 info_neidan_exp 连续升级，12 级封顶且经验清零。
func neidanApplyExp(s *fs2server.NeidanSlot) {
	if s == nil {
		return
	}
	for s.Level < 12 {
		need := neidancfg.NeidanExpNeed(s.TypeID, s.Level)
		if need == 0 || s.Exp < need {
			break
		}
		s.Exp -= need
		s.Level++
	}
	if s.Level >= 12 {
		s.Level = 12
		s.Exp = 0
	}
}

// neidanTotalExp 把内丹的「等级 + 当前经验」折算成累计经验：
// 升级已经消耗掉的经验也要算进去，否则吃掉高等级副丹会丢失它的大部分经验。
func neidanTotalExp(s *fs2server.NeidanSlot) uint64 {
	if s == nil {
		return 0
	}
	total := uint64(s.Exp)
	for lvl := uint32(1); lvl < s.Level && lvl < 12; lvl++ {
		total += uint64(neidancfg.NeidanExpNeed(s.TypeID, lvl))
	}
	return total
}

// neidanMinMergeExp 被吞噬内丹提供经验的下限：即使 1 级 0 经验也至少折算 100 点。
const neidanMinMergeExp uint64 = 100

// neidanMergeDiscount 不同名（强制）合并时副丹经验的结算比例（百分比）。
const neidanMergeDiscount uint64 = 80

// neidanMergeGain 返回吞噬一枚普通内丹可获得的经验：
// 累计经验保底 100；不同名强制合并再按 80% 结算（向下取整）。
func neidanMergeGain(s *fs2server.NeidanSlot, sameType bool) uint64 {
	exp := neidanTotalExp(s)
	if exp < neidanMinMergeExp {
		exp = neidanMinMergeExp
	}
	if !sameType {
		exp = exp * neidanMergeDiscount / 100
	}
	return exp
}

func neidanClampExp(exp uint64) uint32 {
	if exp > uint64(^uint32(0)) {
		return ^uint32(0)
	}
	return uint32(exp)
}

// neidanSameType 判断两枚内丹是否同一类型：同名（4 个品质档）或同 TypeID。
func neidanSameType(a, b *fs2server.NeidanSlot) bool {
	if a == nil || b == nil {
		return false
	}
	ca, oka := neidancfg.NeidanItem(a.TypeID)
	cb, okb := neidancfg.NeidanItem(b.TypeID)
	if oka && okb && ca.Name != "" && ca.Name == cb.Name {
		return true
	}
	return a.TypeID == b.TypeID
}

// neidanRemoveByID 从包里删除指定 id 的内丹（保持其余顺序）。
func neidanRemoveByID(pack []fs2server.NeidanSlot, id uint32) []fs2server.NeidanSlot {
	out := pack[:0]
	for _, s := range pack {
		if s.ID == id {
			continue
		}
		out = append(out, s)
	}
	return out
}

// neidanStepAfter 根据 [0,100) 的随机数计算炼化后的火焰档：
// 按概率升一档；升级失败或已到最高档则回到凡火（1），本次炼化结束。
func neidanStepAfter(step int32, roll int) int32 {
	if step < 1 || step >= neidanMaxStep {
		return 1
	}
	if roll < neidanStepUpChance[step] {
		return step + 1
	}
	return 1
}

// neidanNextStep 用全局随机源推进火焰档位。
func neidanNextStep(step int32) int32 {
	return neidanStepAfter(step, rand.Intn(100))
}

// neidanProduceHero 在英雄包空位产出一枚 1 级内丹（炼化产出）。
// step 为当前火焰档（1..5）：档位越高，越可能产出高 grow 的高级内丹。
// 背包满或配置表为空时返回 false，不产生任何状态变更。
func neidanProduceHero(st *fs2server.PlayerState, step int32) (*fs2server.NeidanSlot, bool) {
	if st == nil {
		return nil, false
	}
	pos := fs2server.NeidanFreePos(st, heroNeidanOwnerID)
	if pos > fs2server.NeidanCapOf(st) {
		return nil, false
	}
	// 炼化产出池包含经验球/经验珠，它们同样是可吞噬的包裹物品。
	typeID, ok := neidancfg.NeidanRollTypeAtStep(step, nil)
	if !ok {
		return nil, false
	}
	slot := neidanNewSlot(st, typeID, heroNeidanOwnerID, pos)
	fs2server.AppendNeidanSlot(st, slot)
	return &st.NeidanPack[len(st.NeidanPack)-1], true
}

func neidanSummonByID(st *fs2server.PlayerState, summonID int32) *fs2server.SummonInstance {
	if st == nil {
		return nil
	}
	for i := range st.Summons {
		if int32(st.Summons[i].SummonID) == summonID {
			return &st.Summons[i]
		}
	}
	return nil
}

// pushSummonInfo 重推 406，让已打开的灵兽面板立刻按最新内丹重算属性。
// 技能激活/取消也是这么刷新面板的；只对灵兽有效（英雄没有 406）。
func (h neidanHandler) pushSummonInfo(a *fs2server.PlayerActor, st *fs2server.PlayerState, summonID int32) {
	if summonID == heroNeidanOwnerID {
		// 收纳区（未装备内丹）没有 406，也没有属性生效，直接返回。
		return
	}
	sum := neidanSummonByID(st, summonID)
	if sum == nil {
		return
	}
	h.reply(a, fnClientSummonInfo, summonInfoValues(st, sum))
}

// neidanEquipCheck 按设计 §5.5 的顺序校验能否装到灵兽；通过返回空槽位。
func neidanEquipCheck(st *fs2server.PlayerState, item *fs2server.NeidanSlot, summonID int32) (int32, bool) {
	if st == nil || item == nil {
		return 0, false
	}
	var sum *fs2server.SummonInstance
	for i := range st.Summons {
		if int32(st.Summons[i].SummonID) == summonID {
			sum = &st.Summons[i]
			break
		}
	}
	if sum == nil {
		return 0, false
	}
	cfg, ok := neidancfg.NeidanItem(item.TypeID)
	if !ok {
		return 0, false
	}
	// 经验球/经验珠是吞噬材料，不能装备到灵兽。
	if cfg.FeedExp > 0 {
		return 0, false
	}
	if fs2server.SummonJingjieByGrade(sum.Grade) < cfg.Jingjie {
		return 0, false
	}
	// 同 typeid 数量上限（排除自身，允许同一枚换位）。
	same := 0
	for i := range st.NeidanPack {
		o := &st.NeidanPack[i]
		if o.ID != item.ID && o.OwnerID == summonID && o.TypeID == item.TypeID {
			same++
		}
	}
	maxAmount := cfg.MaxAmount
	if maxAmount == 0 {
		maxAmount = 1
	}
	if uint32(same) >= maxAmount {
		return 0, false
	}
	// 互斥：desc「不可与#G名字#n共存于一只灵兽」。
	// 同名内丹有 4 个品质档（气吞山河 ND01001/ND02001/ND03001/ND04001），
	// 因此必须按「名字」比对，不能只用 NeidanTypeIDByName 的单一结果。
	if cfg.ConflictName != "" {
		for i := range st.NeidanPack {
			o := &st.NeidanPack[i]
			if o.ID == item.ID || o.OwnerID != summonID {
				continue
			}
			if oc, ok := neidancfg.NeidanItem(o.TypeID); ok && oc.Name == cfg.ConflictName {
				return 0, false
			}
		}
	}
	pos := fs2server.NeidanFreePos(st, summonID)
	if pos > fs2server.NeidanOwnerCap(st, summonID) {
		return 0, false
	}
	return pos, true
}

// ---- S2C 组包：数组元素统一装进 []interface{}，元素本身是 map ----

// neidanStructMap 按 rpc.cfg:359-364 的 struct70 neidan_t 字段顺序供值。
func neidanStructMap(s fs2server.NeidanSlot) map[string]interface{} {
	return map[string]interface{}{
		"id":     int32(s.ID),
		"iPos":   s.Pos,
		"sType":  s.SType,
		"iExp":   int32(s.Exp),
		"iLevel": int32(s.Level),
	}
}

// neidanAttrPairs 把内丹当前等级的属性打包成 struct237 数组（iKey 用 prop_rule 反查）。
// 百分比键（iHpMaxPct）需要灵兽基础值才能折算，1530 飘字不发，交给 406 面板展示。
func neidanAttrPairs(s *fs2server.NeidanSlot) []interface{} {
	out := []interface{}{}
	if s == nil {
		return out
	}
	attrs := neidancfg.NeidanLevelAttrs(s.TypeID, s.Level)
	keys := make([]string, 0, len(attrs))
	for k := range attrs {
		if strings.HasSuffix(k, "Pct") {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		keyID, ok := config.PropNameToID(k)
		if !ok {
			continue
		}
		out = append(out, map[string]interface{}{"iKey": keyID, "iValue": int32(attrs[k])})
	}
	return out
}

// 1530 up_info = neidan_id:int32 + struct237 数组（arg_count=3 → 2 值）。
func neidanUpValues(st *fs2server.PlayerState, id uint32) []interface{} {
	var attrs []interface{}
	if s := neidanByID(st, id); s != nil {
		attrs = neidanAttrPairs(s)
	} else {
		attrs = []interface{}{}
	}
	return []interface{}{int32(id), attrs}
}

// neidanUpEmptyValues：空包时 id=-1 + 空属性，客户端按无内丹处理。
func neidanUpEmptyValues() []interface{} {
	return []interface{}{int32(-1), []interface{}{}}
}

// 1518 add = owner_id:int32 + struct70 数组（arg_count=3 → 2 值）。
func neidanAddValues(ownerID int32, slots []fs2server.NeidanSlot) []interface{} {
	list := make([]interface{}, 0, len(slots))
	for _, s := range slots {
		list = append(list, neidanStructMap(s))
	}
	return []interface{}{ownerID, list}
}

// neidanSlotsOfOwner 按 Pos 升序返回某 owner 的内丹（客户端按 iPos 落位）。
func neidanSlotsOfOwner(st *fs2server.PlayerState, ownerID int32) []fs2server.NeidanSlot {
	out := []fs2server.NeidanSlot{}
	if st == nil {
		return out
	}
	for _, s := range st.NeidanPack {
		if s.OwnerID == ownerID {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Pos != out[j].Pos {
			return out[i].Pos < out[j].Pos
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// 1527 pack_size = owner_id + count（arg_count=3 → 2 值）。
func neidanPackSizeValues(ownerID int32, count int32) []interface{} {
	return []interface{}{ownerID, count}
}

// 1522 del = owner_id + int32 数组（arg_count=3 → 2 值）。
func neidanDelValues(ownerID int32, ids []uint32) []interface{} {
	list := make([]interface{}, 0, len(ids))
	for _, id := range ids {
		list = append(list, int32(id))
	}
	return []interface{}{ownerID, list}
}

// 1519 buy_lianhua_info = cost + count + leave_buy_count（arg_count=4 → 3 值）。
func neidanBuyInfoValues() []interface{} {
	return []interface{}{int32(neidanBuyLianhuaCash), neidanBuyLianhuaCnt, neidanBuyLianhuaLeft}
}
