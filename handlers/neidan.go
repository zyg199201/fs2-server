package handlers

import (
	"log"
	"math/rand"
	"sort"
	"strconv"
	"strings"

	"fs2server"
	"fs2server/proto"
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
// Pos 统一 1 起；英雄格数取 PlayerState.NeidanCap（缺省 8），灵兽格数按境界派生。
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
	neidanMaxStep        int32  = 5
	neidanLianhuaCount   int32  = 999
	neidanLianhuaCost    uint64 = 50
	neidanBuyLianhuaCash uint64 = 20
	neidanBuyLianhuaCnt  int32  = 8
	neidanBuyLianhuaLeft int32  = 15
	neidanZhaohuanYB      uint64 = 100 // 召唤符（flag=2）半价
)

// heroNeidanOwnerID 是「未装备内丹」的收纳 owner（客户端 hero_neidan_owner_id=-1），
// 不是英雄属性槽；收纳区内丹不参与面板/战斗。
const heroNeidanOwnerID = fs2server.NeidanStorageOwnerID

// neidanStepUpChance[i] 表示从火焰档 i 升到 i+1 的百分比。
// 5 档为最高档，炼化后必然结束并回到凡火（1）。数值待真机调。
var neidanStepUpChance = [6]int{0, 70, 55, 40, 25, 0}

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
	parse func(args []interface{}) (neidanMutate, bool)
}

func (h neidanC2S) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.parse == nil {
		return
	}
	fn, ok := h.parse(args)
	if !ok {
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
	if cfg, ok := fs2server.NeidanItem(typeID); ok {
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
		need := fs2server.NeidanExpNeed(s.TypeID, s.Level)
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
		total += uint64(fs2server.NeidanExpNeed(s.TypeID, lvl))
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
	ca, oka := fs2server.NeidanItem(a.TypeID)
	cb, okb := fs2server.NeidanItem(b.TypeID)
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
	typeID, ok := fs2server.NeidanRollTypeAtStep(step, nil)
	if !ok {
		return nil, false
	}
	slot := neidanNewSlot(st, typeID, heroNeidanOwnerID, pos)
	st.NeidanPack = append(st.NeidanPack, slot)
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
	cfg, ok := fs2server.NeidanItem(item.TypeID)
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
			if oc, ok := fs2server.NeidanItem(o.TypeID); ok && oc.Name == cfg.ConflictName {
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
	attrs := fs2server.NeidanLevelAttrs(s.TypeID, s.Level)
	keys := make([]string, 0, len(attrs))
	for k := range attrs {
		if strings.HasSuffix(k, "Pct") {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		keyID, ok := fs2server.PropNameToID(k)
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

// ---- 12 条 C2S handler ----

// RegisterNeidanHandlers 把 12 条 C2S 按 rpc.cfg 函数名注册进 dispatch 表。
// 找不到 fid 的名字静默跳过（与 RegisterFabaoHandlers 同策略）。
func RegisterNeidanHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig) {
	if dispatch == nil || cfg == nil {
		return
	}
	base := neidanHandler{Cfg: cfg}
	reg := map[string]Handler{}

	// 1533 auto_lianhua [0 参] → 一键炼化：从凡火起炼，断火即止。
	reg["rpc_server_neidan_auto_lianhua"] = neidanC2S{base, func(args []interface{}) (neidanMutate, bool) {
		_ = args
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler) {
			var slot *fs2server.NeidanSlot
			step := int32(1) // 凡火起炼
			count := 0
			for i := 0; i < int(neidanMaxStep); i++ {
				s, ok := neidanProduceHero(st, step)
				if !ok {
					break // 背包满 / 配置表不可用
				}
				slot = s
				count++
				step = neidanNextStep(step)
				if step == 1 {
					break // 升档失败，本次炼化结束
				}
			}
			log.Printf("neidan: auto_lianhua uid=%d produced=%d", st.UID, count)
			// 一键炼化结束一律回到凡火，客户端显示「本次炼化结束」。
			hh.reply(a, fnClientNeidanLianhuaStep, []interface{}{int32(1)})
			hh.reply(a, fnClientNeidanLianhuaCash, []interface{}{int32(neidanLianhuaCost)})
			hh.reply(a, fnClientNeidanLianhuaCnt, []interface{}{neidanLianhuaCount, int32(1)})
			hh.syncOwner(a, st, heroNeidanOwnerID)
			if slot != nil {
				hh.reply(a, fnClientNeidanUpInfo, neidanUpValues(st, slot.ID))
			} else {
				hh.reply(a, fnClientNeidanUpInfo, neidanUpEmptyValues())
			}
		}, true
	}}

	// 1534 buy_lianhua [0 参] → 扣 Cash 并回 1519 buy_lianhua_info（3 值）。
	reg["rpc_server_neidan_buy_lianhua"] = neidanC2S{base, func(args []interface{}) (neidanMutate, bool) {
		_ = args
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler) {
			if st != nil && st.Cash >= neidanBuyLianhuaCash {
				st.Cash -= neidanBuyLianhuaCash // 待真机调：购买单价
			}
			hh.reply(a, fnClientNeidanBuyLianhuaInfo, neidanBuyInfoValues())
		}, true
	}}

	// 1535 can_auto_lianhua [0 参] → 1520 = 1 值（1=可一键炼化）。
	reg["rpc_server_neidan_can_auto_lianhua"] = neidanC2S{base, func(args []interface{}) (neidanMutate, bool) {
		_ = args
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler) {
			hh.reply(a, fnClientNeidanCanAutoLianhua, []interface{}{int32(1)})
		}, true
	}}

	// 1536 drag [内丹id, owner_id, idx] → 校验后改归属/槽位，同步目标与源 owner。
	reg["rpc_server_neidan_drag"] = neidanC2S{base, func(args []interface{}) (neidanMutate, bool) {
		id, ok1 := neidanArgID(args, 0)
		rawOwner, ok2 := argInt32(args, 1)
		idx, ok3 := argInt32(args, 2)
		if !ok1 || !ok2 || !ok3 || idx < 0 {
			return nil, false
		}
		if idx == 0 {
			idx = 1 // 容错：部分入口按 0 起格子索引传
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler) {
			s := neidanByID(st, id)
			ownerID, okOwner := neidanResolveOwner(st, rawOwner)
			log.Printf("neidan: drag uid=%d id=%d rawOwner=%d owner=%d idx=%d found=%v okOwner=%v",
				st.UID, id, rawOwner, ownerID, idx, s != nil, okOwner)
			if s == nil {
				if okOwner {
					hh.syncOwner(a, st, ownerID)
				}
				return
			}
			if !okOwner || idx > fs2server.NeidanOwnerCap(st, ownerID) {
				hh.syncOwner(a, st, s.OwnerID)
				return
			}
			oldOwner, oldPos := s.OwnerID, s.Pos
			// 拖到另一枚内丹上：拖拽的是副丹，目标格是主丹。
			// 经验球/经验珠被任意普通内丹吞噬，加固定经验；
			// 同名普通内丹按累计经验合并。两种情况都删除副丹。
			if other := neidanSlotAt(st, ownerID, idx); other != nil && other.ID != s.ID {
				subCfg, subOK := fs2server.NeidanItem(s.TypeID)
				mainCfg, mainOK := fs2server.NeidanItem(other.TypeID)
				subIsOrb := subOK && subCfg.FeedExp > 0
				mainIsOrb := mainOK && mainCfg.FeedExp > 0

				var gain uint64
				var doMerge bool
				switch {
				case subIsOrb && !mainIsOrb:
					gain, doMerge = subCfg.FeedExp, true // 经验球喂给普通内丹
				case !subIsOrb && !mainIsOrb:
					// 普通内丹一律合并：同名直接合；不同名由客户端弹框确认后才发请求，经验按 80% 结算。
					gain, doMerge = neidanMergeGain(s, neidanSameType(s, other)), true
				}
				if doMerge {
					mainID, subID := other.ID, s.ID
					other.Exp = neidanClampExp(uint64(other.Exp) + gain)
					neidanApplyExp(other)
					mainExp, mainLevel := other.Exp, other.Level
					// neidanRemoveByID 会原地复用底层数组，s 指针随后失效，必须用 subID。
					st.NeidanPack = neidanRemoveByID(st.NeidanPack, subID)
					log.Printf("neidan: drag merge uid=%d sub=%d main=%d gain=%d exp=%d lvl=%d owner=%d",
						st.UID, subID, mainID, gain, mainExp, mainLevel, ownerID)
					hh.reply(a, fnClientNeidanDel, neidanDelValues(oldOwner, []uint32{subID}))
					hh.syncOwner(a, st, ownerID)
					if oldOwner != ownerID {
						hh.syncOwner(a, st, oldOwner)
					}
					hh.reply(a, fnClientNeidanUpInfo, neidanUpValues(st, mainID))
					hh.pushSummonInfo(a, st, ownerID)
					hh.pushSummonInfo(a, st, oldOwner)
					return
				}
			}
			if ownerID != heroNeidanOwnerID {
				// 拖到灵兽与右键装备同一套规则。
				pos, ok := neidanEquipCheck(st, s, ownerID)
				if !ok {
					hh.syncOwner(a, st, oldOwner)
					if oldOwner != ownerID {
						hh.syncOwner(a, st, ownerID)
					}
					log.Printf("neidan: 拖拽装备被拒绝 uid=%d id=%d summon=%d", st.UID, s.ID, ownerID)
					return
				}
				_ = pos // 拖拽尊重玩家指定格（已校验在 cap 内）
			}
			if other := neidanSlotAt(st, ownerID, idx); other != nil && other.ID != s.ID {
				if ownerID == oldOwner {
					other.Pos = oldPos
				} else {
					other.OwnerID = oldOwner
					other.Pos = oldPos
					if other.Pos > fs2server.NeidanOwnerCap(st, oldOwner) {
						other.Pos = fs2server.NeidanFreePos(st, oldOwner)
					}
				}
			}
			s.OwnerID, s.Pos = ownerID, idx
			hh.syncOwner(a, st, ownerID)
			if oldOwner != ownerID {
				hh.syncOwner(a, st, oldOwner)
			}
			// 内丹增减会改变灵兽属性：重推 406 让已打开的面板立即刷新。
			hh.pushSummonInfo(a, st, ownerID)
			hh.pushSummonInfo(a, st, oldOwner)
		}, true
	}}

	// 1537 lianhua [idx] → 按当前火焰档炼化内丹，并按概率开启下一档真火。
	reg["rpc_server_neidan_lianhua"] = neidanC2S{base, func(args []interface{}) (neidanMutate, bool) {
		idx, ok := argInt32(args, 0)
		if !ok || idx < 1 {
			return nil, false
		}
		if idx > neidanMaxStep {
			idx = neidanMaxStep
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler) {
			step := idx
			slot, ok := neidanProduceHero(st, step)
			if !ok {
				// 背包满/配置不可用：本次不推进火焰，保持当前档让玩家可重试。
				hh.reply(a, fnClientNeidanLianhuaStep, []interface{}{step})
				hh.reply(a, fnClientNeidanLianhuaCash, []interface{}{int32(neidanLianhuaCost)})
				hh.reply(a, fnClientNeidanLianhuaCnt, []interface{}{neidanLianhuaCount, int32(1)})
				hh.reply(a, fnClientNeidanUpInfo, neidanUpEmptyValues())
				return
			}
			next := neidanNextStep(step)
			log.Printf("neidan: lianhua uid=%d step=%d next=%d type=%d", st.UID, step, next, slot.TypeID)
			hh.reply(a, fnClientNeidanLianhuaStep, []interface{}{next})
			hh.reply(a, fnClientNeidanLianhuaCash, []interface{}{int32(neidanLianhuaCost)})
			hh.reply(a, fnClientNeidanLianhuaCnt, []interface{}{neidanLianhuaCount, int32(1)})
			hh.syncOwner(a, st, heroNeidanOwnerID)
			hh.reply(a, fnClientNeidanUpInfo, neidanUpValues(st, slot.ID))
		}, true
	}}

	// 1538 lianhua_info [0 参] → 面板初始化：1519 + 1524 + 1525 + 1526 + 1527 + 1518。
	reg["rpc_server_neidan_lianhua_info"] = neidanC2S{base, func(args []interface{}) (neidanMutate, bool) {
		_ = args
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler) {
			hh.reply(a, fnClientNeidanBuyLianhuaInfo, neidanBuyInfoValues())
			hh.reply(a, fnClientNeidanLianhuaCash, []interface{}{int32(neidanLianhuaCost)})
			hh.reply(a, fnClientNeidanLianhuaCnt, []interface{}{neidanLianhuaCount, int32(1)})
			hh.reply(a, fnClientNeidanLianhuaStep, []interface{}{int32(1)})
			// 客户端不会主动发 1535 询问，打开面板时直接允许一键炼化，按钮才会显示。
			hh.reply(a, fnClientNeidanCanAutoLianhua, []interface{}{int32(1)})
			hh.syncOwner(a, st, heroNeidanOwnerID)
		}, true
	}}

	// 1539 merge_all [0 参] → 同类型只留最高等级主丹，吸收其余经验。
	reg["rpc_server_neidan_merge_all"] = neidanC2S{base, func(args []interface{}) (neidanMutate, bool) {
		_ = args
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler) {
			var removed []uint32
			var main *fs2server.NeidanSlot
			if st != nil {
				// 按「内丹名」分组：同名有 4 个品质档（如 ND01001/ND02001/ND03001/
				// ND04001 都叫气吞山河），玩家视角是同一类型，必须能互相合并。
				groups := map[string][]int{}
				for i := range st.NeidanPack {
					s := &st.NeidanPack[i]
					if s.OwnerID != heroNeidanOwnerID {
						continue
					}
					cfg, hasCfg := fs2server.NeidanItem(s.TypeID)
					if hasCfg && cfg.FeedExp > 0 {
						continue // 经验球只能手动拖拽吞噬，不参与一键合并
					}
					key := "t:" + strconv.FormatUint(uint64(s.TypeID), 10)
					if hasCfg && cfg.Name != "" {
						key = "n:" + cfg.Name
					}
					groups[key] = append(groups[key], i)
				}
				drop := map[uint32]bool{}
				for _, idxs := range groups {
					if len(idxs) < 2 {
						continue
					}
					best := idxs[0]
					for _, j := range idxs[1:] {
						if neidanBetter(st.NeidanPack[j], st.NeidanPack[best]) {
							best = j
						}
					}
					exp := uint64(st.NeidanPack[best].Exp)
					for _, j := range idxs {
						if j == best {
							continue
						}
						exp += neidanMergeGain(&st.NeidanPack[j], true)
						drop[st.NeidanPack[j].ID] = true
						removed = append(removed, st.NeidanPack[j].ID)
					}
					st.NeidanPack[best].Exp = neidanClampExp(exp)
					neidanApplyExp(&st.NeidanPack[best])
				}
				if len(drop) > 0 {
					kept := st.NeidanPack[:0]
					for _, s := range st.NeidanPack {
						if drop[s.ID] {
							continue
						}
						kept = append(kept, s)
					}
					st.NeidanPack = kept
				}
				if len(removed) > 0 {
					main = neidanFirstOfOwner(st, heroNeidanOwnerID)
				}
				log.Printf("neidan: merge_all uid=%d hero=%d removed=%d", st.UID,
					len(neidanSlotsOfOwner(st, heroNeidanOwnerID)), len(removed))
			}
			hh.reply(a, fnClientNeidanDel, neidanDelValues(heroNeidanOwnerID, removed))
			hh.syncOwner(a, st, heroNeidanOwnerID)
			if main != nil {
				hh.reply(a, fnClientNeidanUpInfo, neidanUpValues(st, main.ID))
			} else {
				hh.reply(a, fnClientNeidanUpInfo, neidanUpEmptyValues())
			}
		}, true
	}}

	// 1540 open_pack [idx] → 扩容英雄内丹格（不扣费），回 1527 + 1518。
	reg["rpc_server_neidan_open_pack"] = neidanC2S{base, func(args []interface{}) (neidanMutate, bool) {
		idx, ok := argInt32(args, 0)
		if !ok || idx < 0 {
			return nil, false
		}
		if idx == 0 {
			idx = 1 // 容错：部分入口按 0 起格子索引传
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler) {
			if st != nil {
				if idx > fs2server.NeidanMaxCap {
					idx = fs2server.NeidanMaxCap
				}
				if idx > st.NeidanCap {
					st.NeidanCap = idx
				}
			}
			hh.syncOwner(a, st, heroNeidanOwnerID)
		}, true
	}}

	// 1541 pack_info [owner_id]（-1=英雄，其余=summon_id）→ 1527 + 1518 + 1530。
	reg["rpc_server_neidan_pack_info"] = neidanC2S{base, func(args []interface{}) (neidanMutate, bool) {
		rawOwner, ok := argInt32(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler) {
			ownerID, okOwner := neidanResolveOwner(st, rawOwner)
			if !okOwner {
				log.Printf("neidan: pack_info 未知 owner uid=%d raw=%d", st.UID, rawOwner)
				hh.syncOwner(a, st, rawOwner)
				return
			}
			hh.syncOwner(a, st, ownerID)
			if first := neidanFirstOfOwner(st, ownerID); first != nil {
				hh.reply(a, fnClientNeidanUpInfo, neidanUpValues(st, first.ID))
			} else {
				hh.reply(a, fnClientNeidanUpInfo, neidanUpEmptyValues())
			}
		}, true
	}}

	// 1542 right_click_summ_neidan [内丹id] → 从灵兽取回英雄背包；英雄满格则复位。
	reg["rpc_server_neidan_right_click_summ_neidan"] = neidanC2S{base, func(args []interface{}) (neidanMutate, bool) {
		id, ok := neidanArgID(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler) {
			s := neidanByID(st, id)
			if s == nil {
				hh.syncOwner(a, st, heroNeidanOwnerID)
				return
			}
			pos := fs2server.NeidanFreePos(st, heroNeidanOwnerID)
			if pos > fs2server.NeidanCapOf(st) {
				hh.syncOwner(a, st, heroNeidanOwnerID)
				log.Printf("neidan: 取回失败（英雄包已满）uid=%d id=%d", st.UID, id)
				return
			}
			oldOwner := s.OwnerID
			s.OwnerID, s.Pos = heroNeidanOwnerID, pos
			hh.syncOwner(a, st, heroNeidanOwnerID)
			if oldOwner != heroNeidanOwnerID {
				hh.syncOwner(a, st, oldOwner)
			}
			hh.reply(a, fnClientNeidanUpInfo, neidanUpValues(st, id))
			// 灵兽少了一枚内丹，重推 406 刷属性面板。
			hh.pushSummonInfo(a, st, oldOwner)
		}, true
	}}

	// 1543 right_click_user_neidan [内丹id, summon_id] → 按装备规则装到灵兽。
	reg["rpc_server_neidan_right_click_user_neidan"] = neidanC2S{base, func(args []interface{}) (neidanMutate, bool) {
		id, ok1 := neidanArgID(args, 0)
		rawSummon, ok2 := argInt32(args, 1)
		if !ok1 || !ok2 {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler) {
			s := neidanByID(st, id)
			summonID, okOwner := neidanResolveOwner(st, rawSummon)
			log.Printf("neidan: equip uid=%d id=%d rawSummon=%d summon=%d found=%v okOwner=%v",
				st.UID, id, rawSummon, summonID, s != nil, okOwner)
			if s == nil || !okOwner {
				if okOwner {
					hh.syncOwner(a, st, summonID)
				} else {
					hh.syncOwner(a, st, heroNeidanOwnerID)
				}
				return
			}
			pos, ok := neidanEquipCheck(st, s, summonID)
			if !ok {
				hh.syncOwner(a, st, summonID)
				log.Printf("neidan: 装备被拒绝 uid=%d id=%d summon=%d", st.UID, id, summonID)
				return
			}
			oldOwner := s.OwnerID
			s.OwnerID, s.Pos = summonID, pos
			hh.syncOwner(a, st, summonID)
			if oldOwner != summonID {
				hh.syncOwner(a, st, oldOwner)
			}
			hh.reply(a, fnClientNeidanPutOnSumm, []interface{}{int32(id)})
			// 装备后重推 406：客户端面板属性随内丹即时变化。
			hh.pushSummonInfo(a, st, summonID)
		}, true
	}}

	// 1544 zhaohuan [flag]（1=元宝，2=召唤符半价）→ 扣费新增内丹，回 1523 + 1531。
	reg["rpc_server_neidan_zhaohuan"] = neidanC2S{base, func(args []interface{}) (neidanMutate, bool) {
		flag, ok := argInt32(args, 0)
		if !ok {
			return nil, false
		}
		return func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh neidanHandler) {
			cost := neidanZhaohuanYB
			if flag == 2 {
				cost /= 2 // 待真机调
			}
			if st == nil {
				hh.reply(a, fnClientNeidanZhaohuanResult, []interface{}{int32(0)})
				return
			}
			free := fs2server.NeidanFreePos(st, heroNeidanOwnerID)
			if st.Yuanbao < cost || free > fs2server.NeidanCapOf(st) {
				hh.reply(a, fnClientNeidanZhaohuanResult, []interface{}{int32(0)})
				return
			}
			typeID, ok := fs2server.NeidanRollType(nil)
			if !ok {
				hh.reply(a, fnClientNeidanZhaohuanResult, []interface{}{int32(0)})
				return
			}
			st.Yuanbao -= cost
			slot := neidanNewSlot(st, typeID, heroNeidanOwnerID, free)
			st.NeidanPack = append(st.NeidanPack, slot)
			hh.reply(a, fnClientNeidanGetNewNeidan, []interface{}{neidanStructMap(slot)})
			hh.reply(a, fnClientNeidanZhaohuanResult, []interface{}{int32(1)})
		}, true
	}}

	for name, h := range reg {
		fi := cfg.ByName(name)
		if fi == nil {
			log.Printf("neidan: rpc.cfg 缺 %s", name)
			continue
		}
		dispatch[fi.ID] = h
	}
}

// neidanBetter 判断 a 是否比 b 更适合当合并主丹：等级高 → 经验多 → ID 小。
func neidanBetter(a, b fs2server.NeidanSlot) bool {
	if a.Level != b.Level {
		return a.Level > b.Level
	}
	if a.Exp != b.Exp {
		return a.Exp > b.Exp
	}
	return a.ID < b.ID
}
