package fs2server

// gem_attr.go —— 宝石实例属性：属性池随机、属性文本、镶嵌门槛/孔色/费用与旧档迁移。
//
// 客户端（panel2/gem/*）只渲染服务端文本（382 的 dyn_tips、gem_info_t 的 attr_tips），
// 属性种类与数值全部由服务端决定。属性池、每级数值、等级门槛、孔色全部来自
// embed/data/equip_rules.json 的 growth.gem 段与 info_gem_item，Go 不写死业务数值。

import (
	"encoding/binary"
	"fmt"
	"fs2server/internal/assets"
	equipcfg "fs2server/internal/equip"
	"hash/fnv"
	"io/fs"
	"log"
	"math/rand/v2"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// GemAttr 一颗宝石的实例属性。Value 为最终数值（含负向），Quality 为由数值反算的极品度百分比。
type GemAttr struct {
	AttrID  string `msgpack:"AttrID"`
	Quality int32  `msgpack:"Quality"`
	Value   int64  `msgpack:"Value"`
}

// 宝石操作会话类型。
const (
	GemSessionRime   uint8 = 1 // 普通/高级结晶确认
	GemSessionMulti  uint8 = 2 // 批量结晶选择
	GemSessionChange uint8 = 3 // 切换属性确认
	GemSessionAdv    uint8 = 4 // 旧版高级结晶确认
)

// GemSession 一次待确认的宝石操作；只存内存，重启即失效。
type GemSession struct {
	ID         uint32
	ItemID     uint32
	CType      string
	Kind       uint8
	UsePro     int32
	Old        GemAttr
	New        GemAttr
	Candidates []GemAttr
	ExpireAt   int64
}

var (
	suitEquipOnce sync.Once
	suitEquipSet  map[string]bool

	suitEquipKeyRe = regexp.MustCompile(`\n\t([A-Z]{2}\d{5})\s*=\s*\{`)
)

// EquipIsSuit 判断装备 key 是否在 info_suit_equip（旧套装装备，镶嵌多一孔）。
func EquipIsSuit(key string) bool {
	suitEquipOnce.Do(func() {
		suitEquipSet = map[string]bool{}
		raw, err := fs.ReadFile(assets.EmbedAll, "embed/info/info_suit_equip.lua.dec")
		if err != nil {
			log.Printf("gem_attr: 读取 info_suit_equip 失败: %v", err)
			return
		}
		for _, m := range suitEquipKeyRe.FindAllStringSubmatch(string(raw), -1) {
			suitEquipSet[m[1]] = true
		}
	})
	return suitEquipSet[key]
}

// gemPoolPrefix 返回宝石颜色前缀（BS1C）；矿石（BS0C）返回空。
func gemPoolPrefix(cType string) string {
	if len(cType) != 7 || cType[2] != '1' {
		return ""
	}
	return cType[:4]
}

// gemAttrPool 返回 cType 对应颜色的属性池。
func gemAttrPool(cType string) ([]string, bool) {
	rules := EquipGrowthRulesTable()
	if rules == nil {
		return nil, false
	}
	prefix := gemPoolPrefix(cType)
	if prefix == "" {
		return nil, false
	}
	pool, ok := rules.Gem.AttrPools[prefix]
	return pool, ok && len(pool) > 0
}

// rollGemAttrBySeed 用确定性种子从池内选属性；用于旧档迁移，保证多次登录一致。
func rollGemAttrBySeed(cType string, seed uint32) (GemAttr, bool) {
	pool, ok := gemAttrPool(cType)
	if !ok {
		return GemAttr{}, false
	}
	rules := EquipGrowthRulesTable()
	quality := int32(100)
	if rules != nil && rules.Gem.Quality.Default > 0 {
		quality = rules.Gem.Quality.Default
	}
	return GemAttr{AttrID: pool[int(seed)%len(pool)], Quality: quality}, true
}

// gemAttrSeed 由实例 id 与 cType 生成稳定种子。
func gemAttrSeed(id uint32, key string) uint32 {
	h := fnv.New32a()
	var buf [4]byte
	binary.LittleEndian.PutUint32(buf[:], id)
	_, _ = h.Write(buf[:])
	_, _ = h.Write([]byte(key))
	return h.Sum32()
}

// RandomGemAttr 新建宝石时从池内随机选属性；池缺失返回 false。
func RandomGemAttr(cType string) (GemAttr, bool) {
	pool, ok := gemAttrPool(cType)
	if !ok {
		return GemAttr{}, false
	}
	rules := EquipGrowthRulesTable()
	quality := int32(100)
	if rules != nil && rules.Gem.Quality.Default > 0 {
		quality = rules.Gem.Quality.Default
	}
	id := pool[rand.IntN(len(pool))]
	value := int64(0)
	if max := GemAttrMaxValue(cType); max > 0 {
		value = max
		if def, ok := rules.Gem.AttrDefs[id]; ok && def.Scale < 0 {
			value = -value
		}
	}
	return GemAttr{AttrID: id, Quality: quality, Value: value}, true
}

// GemAttrFallback 用实例 id/孔位生成稳定属性；用于属性缺失的兜底（幂等）。
func GemAttrFallback(cType string, id uint32, hole int32) (GemAttr, bool) {
	return rollGemAttrBySeed(cType, gemAttrSeed(id*100+uint32(hole), cType))
}

// GemAttrFallbackBag 背包宝石的稳定兜底属性，与 Normalize 的种子保持一致。
func GemAttrFallbackBag(cType string, id uint32) (GemAttr, bool) {
	return rollGemAttrBySeed(cType, gemAttrSeed(id, cType))
}

// GrantGemInstance 创建一颗宝石实例放入背包（不发协议帧）：分配栏位、写三张实例表
// 并在 attr 为空时按颜色池随机补齐属性。背包满或栏位分配失败返回 false。
func GrantGemInstance(st *PlayerState, cType string, attr GemAttr) (uint32, bool) {
	if st == nil || cType == "" {
		return 0, false
	}
	if st.GemItems == nil {
		st.GemItems = map[uint32]string{}
	}
	if st.GemSlots == nil {
		st.GemSlots = map[uint32]int32{}
	}
	if st.GemAttrs == nil {
		st.GemAttrs = map[uint32]GemAttr{}
	}
	slot, ok := st.AllocateSlot(0)
	if !ok {
		return 0, false
	}
	if attr.AttrID == "" {
		if rolled, ok := RandomGemAttr(cType); ok {
			attr = rolled
		}
	}
	instID := st.NewBagInstanceID()
	st.GemItems[instID] = cType
	st.GemSlots[instID] = slot
	if attr.AttrID != "" {
		st.GemAttrs[instID] = attr
	}
	st.SlotIndex[slot] = BagRef{Kind: BagRefGem, CType: cType, InstID: instID}
	return instID, true
}

// GemAttrValue 计算一颗宝石的属性标签、数值与属性键。
// 数值 = 等级 × 颜色 perLevel × scale × 极品度/100；属性组内每个键都加该值。
func GemAttrValue(cType string, attr GemAttr) (label string, val int64, keys []string, ok bool) {
	rules := EquipGrowthRulesTable()
	if rules == nil {
		return "", 0, nil, false
	}
	def, ok := rules.Gem.AttrDefs[attr.AttrID]
	if !ok || def.Label == "" || len(def.Keys) == 0 {
		return "", 0, nil, false
	}
	item, ok := EquipGemItem(cType)
	if !ok || item.Gem == 0 || item.Level <= 0 {
		return "", 0, nil, false
	}
	scale := def.Scale
	if scale == 0 {
		scale = 1
	}
	max := GemAttrMaxValue(cType)
	if max <= 0 {
		return "", 0, nil, false
	}
	if attr.Value != 0 {
		// 以随机数值为准；负向属性存负值。
		val = attr.Value
		if val > max {
			val = max
		}
		if val < -max {
			val = -max
		}
		return def.Label, val, def.Keys, true
	}
	// 旧档只有百分比：按百分比换算出数值。
	quality := attr.Quality
	if quality <= 0 {
		quality = rules.Gem.Quality.Default
	}
	if quality > 100 {
		quality = 100
	}
	val = (max*int64(quality) + 50) / 100
	if val == 0 {
		val = 1
	}
	if scale < 0 {
		val = -val
	}
	return def.Label, val, def.Keys, true
}

// GemAttrMaxValue 返回该宝石在当前颜色/等级下的满值（取绝对值）。
func GemAttrMaxValue(cType string) int64 {
	rules := EquipGrowthRulesTable()
	if rules == nil {
		return 0
	}
	item, ok := EquipGemItem(cType)
	if !ok || item.Gem == 0 || item.Level <= 0 {
		return 0
	}
	prefix := gemPoolPrefix(cType)
	typeRule, ok := rules.Gem.Types[prefix]
	if !ok || typeRule.PerLevel <= 0 {
		return 0
	}
	return int64(item.Level) * typeRule.PerLevel
}

// GemAttrQuality 由数值反算极品度百分比；旧档无 Value 时直接使用 Quality。
func GemAttrQuality(cType string, attr GemAttr) int32 {
	max := GemAttrMaxValue(cType)
	if max <= 0 {
		q := attr.Quality
		if q <= 0 {
			q = 100
		}
		if q > 100 {
			q = 100
		}
		return q
	}
	v := attr.Value
	if v < 0 {
		v = -v
	}
	if v == 0 {
		q := attr.Quality
		if q <= 0 {
			q = 100
		}
		if q > 100 {
			q = 100
		}
		return q
	}
	q := int32((v*100 + max/2) / max)
	if q < 1 {
		q = 1
	}
	if q > 100 {
		q = 100
	}
	return q
}

// GemQualityColor 极品度百分比 → 客户端颜色标记（#c 后的 6 位 RGB）。
// 0-25 白、26-50 蓝、51-75 绿、76-99 紫、100 金。
func GemQualityColor(quality int32) string {
	switch {
	case quality >= 100:
		return "FFD700"
	case quality >= 76:
		return "BF5FFF"
	case quality >= 51:
		return "33CC66"
	case quality >= 26:
		return "66CCFF"
	default:
		return "FFFFFF"
	}
}

// GemAttrTips 生成背包 tips 文本，始终附带极品度，并按极品度着色。
func GemAttrTips(cType string, attr GemAttr) string {
	label, val, _, ok := GemAttrValue(cType, attr)
	if !ok {
		return ""
	}
	quality := GemAttrQuality(cType, attr)
	s := fmt.Sprintf("%s %+d（极品度 %d%%）", label, val, quality)
	return "#c" + GemQualityColor(quality) + s + "#n"
}

// GemAttrPoolContains 判断属性是否在该颜色的属性池内。
func GemAttrPoolContains(cType, attrID string) bool {
	pool, ok := gemAttrPool(cType)
	if !ok {
		return false
	}
	for _, id := range pool {
		if id == attrID {
			return true
		}
	}
	return false
}

// GemAttrWithQuality 按指定极品度生成属性数值（用于焕彩换色后按新颜色满值换算）。
func GemAttrWithQuality(cType, attrID string, quality int32) (GemAttr, bool) {
	rules := EquipGrowthRulesTable()
	if rules == nil {
		return GemAttr{}, false
	}
	def, ok := rules.Gem.AttrDefs[attrID]
	if !ok {
		return GemAttr{}, false
	}
	max := GemAttrMaxValue(cType)
	if max <= 0 {
		return GemAttr{}, false
	}
	if quality <= 0 {
		quality = rules.Gem.Quality.Default
	}
	if quality > 100 {
		quality = 100
	}
	v := (max*int64(quality) + 50) / 100
	if v == 0 {
		v = 1
	}
	if def.Scale < 0 {
		v = -v
	}
	attr := GemAttr{AttrID: attrID, Value: v}
	attr.Quality = GemAttrQuality(cType, attr)
	return attr, true
}

// RandomGemAttrID 从颜色池随机选一个属性；exclude 非空时尽量避开。
func RandomGemAttrID(cType, exclude string) string {
	pool, ok := gemAttrPool(cType)
	if !ok || len(pool) == 0 {
		return ""
	}
	candidates := make([]string, 0, len(pool))
	for _, id := range pool {
		if id != exclude {
			candidates = append(candidates, id)
		}
	}
	if len(candidates) == 0 {
		candidates = pool
	}
	return candidates[rand.IntN(len(candidates))]
}

// GemAttrDetail 生成结晶/切换属性确认面板的文本，始终显示极品度。
func GemAttrDetail(cType string, attr GemAttr) string {
	label, val, _, ok := GemAttrValue(cType, attr)
	if !ok {
		return ""
	}
	return fmt.Sprintf("%s %+d（极品度 %d%%）", label, val, GemAttrQuality(cType, attr))
}

// GemAttrDetailMultiLine 属性数值与极品度分两行，用于会被“保留”按钮遮挡的切换属性面板。
func GemAttrDetailMultiLine(cType string, attr GemAttr) string {
	label, val, _, ok := GemAttrValue(cType, attr)
	if !ok {
		return ""
	}
	return fmt.Sprintf("%s %+d#r（极品度 %d%%）", label, val, GemAttrQuality(cType, attr))
}

// normalizeGemAttrValue 把旧档的“百分比”换算成数值，并把数值反算成百分比。
func normalizeGemAttrValue(cType string, attr GemAttr) GemAttr {
	rules := EquipGrowthRulesTable()
	if rules == nil {
		return attr
	}
	def, ok := rules.Gem.AttrDefs[attr.AttrID]
	if !ok {
		return attr
	}
	max := GemAttrMaxValue(cType)
	if max <= 0 {
		return attr
	}
	if attr.Value != 0 {
		attr.Quality = GemAttrQuality(cType, attr)
		return attr
	}
	q := attr.Quality
	if q <= 0 {
		q = rules.Gem.Quality.Default
	}
	if q > 100 {
		q = 100
	}
	v := (max*int64(q) + 50) / 100
	if v == 0 {
		v = 1
	}
	if def.Scale < 0 {
		v = -v
	}
	attr.Value = v
	attr.Quality = GemAttrQuality(cType, attr)
	return attr
}

// RollGemAttrValue 直接随机数值：普通一次，高级（pro）多次取最大值；
// 极品度由随机出的数值反算，保证“满值 = 100%”。
func RollGemAttrValue(cType, attrID string, pro bool) (GemAttr, bool) {
	rules := EquipGrowthRulesTable()
	if rules == nil {
		return GemAttr{}, false
	}
	def, ok := rules.Gem.AttrDefs[attrID]
	if !ok {
		return GemAttr{}, false
	}
	max := GemAttrMaxValue(cType)
	if max <= 0 {
		return GemAttr{}, false
	}
	rolls := 1
	if pro {
		rolls = int(rules.Gem.Rime.ProRolls)
		if rolls < 1 {
			rolls = 1
		}
	}
	best := int64(1)
	for i := 0; i < rolls; i++ {
		v := 1 + rand.Int64N(max)
		if v > best {
			best = v
		}
	}
	quality := int32((best*100 + max/2) / max)
	if quality < 1 {
		quality = 1
	}
	if quality > 100 {
		quality = 100
	}
	value := best
	if def.Scale < 0 {
		value = -value
	}
	return GemAttr{AttrID: attrID, Quality: quality, Value: value}, true
}

// GemIsGoodQuality 判断极品度是否达到“极品”阈值。
func GemIsGoodQuality(quality int32) bool {
	rules := EquipGrowthRulesTable()
	if rules == nil {
		return false
	}
	good := rules.Gem.Rime.GoodQuality
	return good > 0 && quality >= good
}

// RollGemAttrExcluding 从颜色池换一种属性（尽量不同于当前），并直接随机数值。
func RollGemAttrExcluding(cType, current string, pro bool) (GemAttr, bool) {
	pool, ok := gemAttrPool(cType)
	if !ok {
		return GemAttr{}, false
	}
	candidates := make([]string, 0, len(pool))
	for _, id := range pool {
		if id != current {
			candidates = append(candidates, id)
		}
	}
	if len(candidates) == 0 {
		candidates = pool
	}
	return RollGemAttrValue(cType, candidates[rand.IntN(len(candidates))], pro)
}

// RollGemColorType 焕彩：随机换一个不同颜色，保留等级与绑定标记。
func RollGemColorType(cType string) (string, bool) {
	if len(cType) != 7 || cType[2] != '1' {
		return "", false
	}
	cur := int(cType[3] - '0')
	order := rand.Perm(7)
	for _, v := range order {
		color := v + 1
		if color == cur {
			continue
		}
		candidate := cType[:3] + strconv.Itoa(color) + cType[4:]
		if _, ok := EquipGemItem(candidate); ok {
			return candidate, true
		}
	}
	return "", false
}

// GemCostAmount 按宝石等级换算一次操作的铜钱与道具数量。
func GemCostAmount(cType string, c equipcfg.EquipGemCostRules) (cash int64, count int64) {
	item, ok := EquipGemItem(cType)
	if !ok || item.Level <= 0 {
		return 0, 0
	}
	level := int64(item.Level)
	return c.CashPerLevel * level, c.ItemCount + c.ItemCountPerLevel*level
}

// GemRimeCost 返回普通/高级结晶消耗。
func GemRimeCost(cType string, pro bool) (cash int64, itemType string, count int64) {
	rules := EquipGrowthRulesTable()
	if rules == nil {
		return 0, "", 0
	}
	c := rules.Gem.Rime.Normal
	if pro {
		c = rules.Gem.Rime.Pro
	}
	cash, count = GemCostAmount(cType, c)
	return cash, rules.Gem.Rime.ItemType, count
}

// GemMultiRimeCost 返回批量结晶消耗。
func GemMultiRimeCost(cType string, pro bool) (cash int64, itemType string, count int64) {
	rules := EquipGrowthRulesTable()
	if rules == nil {
		return 0, "", 0
	}
	c := rules.Gem.Rime.Multi
	if pro {
		c = rules.Gem.Rime.MultiPro
	}
	cash, count = GemCostAmount(cType, c)
	return cash, rules.Gem.Rime.ItemType, count
}

// GemChangeAttrCost 返回切换属性（old=true 为旧版高级结晶）消耗。
func GemChangeAttrCost(cType string, old bool) (cash int64, itemType string, count int64) {
	rules := EquipGrowthRulesTable()
	if rules == nil {
		return 0, "", 0
	}
	c := rules.Gem.ChangeAttr.NewCost
	if old {
		c = rules.Gem.ChangeAttr.OldCost
	}
	cash, count = GemCostAmount(cType, c)
	return cash, rules.Gem.ChangeAttr.ItemType, count
}

// GemReplaceColorCost 返回焕彩消耗。
func GemReplaceColorCost(cType string) (cash int64, itemType string, count int64) {
	rules := EquipGrowthRulesTable()
	if rules == nil {
		return 0, "", 0
	}
	cash, count = GemCostAmount(cType, rules.Gem.ReplaceColor.Cost)
	return cash, rules.Gem.ReplaceColor.ItemType, count
}

// NewGemSession 新建待确认会话；返回会话 id。
func (st *PlayerState) NewGemSession(s GemSession) uint32 {
	if st.GemSessions == nil {
		st.GemSessions = map[uint32]GemSession{}
	}
	st.GemSessionSeq++
	s.ID = st.GemSessionSeq
	s.ExpireAt = time.Now().Unix() + 300
	st.GemSessions[s.ID] = s
	return s.ID
}

// UpdateGemSession 更新已有会话并刷新过期时间。
func (st *PlayerState) UpdateGemSession(s GemSession) {
	if st.GemSessions == nil {
		st.GemSessions = map[uint32]GemSession{}
	}
	s.ExpireAt = time.Now().Unix() + 300
	st.GemSessions[s.ID] = s
}

// GetGemSession 取未过期会话；过期项顺手清理。
func (st *PlayerState) GetGemSession(id uint32) (GemSession, bool) {
	if st.GemSessions == nil {
		return GemSession{}, false
	}
	s, ok := st.GemSessions[id]
	if !ok {
		return GemSession{}, false
	}
	if s.ExpireAt > 0 && s.ExpireAt < time.Now().Unix() {
		delete(st.GemSessions, id)
		return GemSession{}, false
	}
	return s, true
}

// DropGemSession 删除会话。
func (st *PlayerState) DropGemSession(id uint32) {
	if st.GemSessions != nil {
		delete(st.GemSessions, id)
	}
}

// GemEmbedLevel 返回该宝石要求的装备等级；非宝石返回 0。
func GemEmbedLevel(cType string) int32 {
	rules := EquipGrowthRulesTable()
	if rules == nil {
		return 0
	}
	item, ok := EquipGemItem(cType)
	if !ok || item.Gem == 0 || item.Level <= 0 {
		return 0
	}
	idx := int(item.Level) - 1
	if idx < 0 || idx >= len(rules.Gem.EmbedLevelByGemLevel) {
		return 0
	}
	return rules.Gem.EmbedLevelByGemLevel[idx]
}

// GemEmbedCash 返回镶嵌该宝石需要的铜钱（等级² × 系数）。
func GemEmbedCash(cType string) int64 {
	rules := EquipGrowthRulesTable()
	if rules == nil {
		return 0
	}
	item, ok := EquipGemItem(cType)
	if !ok || item.Gem == 0 || item.Level <= 0 {
		return 0
	}
	return int64(item.Level) * int64(item.Level) * rules.Gem.EmbedCashPerLevelSquare
}

// GemHoleColor 返回指定部位/孔位的颜色；配置缺失返回 0。
func GemHoleColor(place, hole int32) int32 {
	rules := EquipGrowthRulesTable()
	if rules == nil {
		return 0
	}
	p, h := int(place)-1, int(hole)-1
	if p < 0 || p >= len(rules.Gem.HoleColorsByPlace) {
		return 0
	}
	colors := rules.Gem.HoleColorsByPlace[p]
	if h < 0 || h >= len(colors) {
		return 0
	}
	return colors[h]
}

// GemColorAllowed 判断宝石颜色能否镶入该孔；多彩（7）任意孔可用。
func GemColorAllowed(cType string, place, hole int32) bool {
	item, ok := EquipGemItem(cType)
	if !ok || item.Gem == 0 {
		return false
	}
	if item.Color == 7 {
		return true
	}
	need := GemHoleColor(place, hole)
	return need > 0 && item.Color == need
}

// GemBindType 把宝石 cType 的末位改成绑定（0）；格式不符返回原值。
func GemBindType(cType string) string {
	if len(cType) != 7 {
		return cType
	}
	return cType[:6] + "0"
}

// GemTradeable 判断宝石 cType 是否可交易（末位 1）。
func GemTradeable(cType string) bool {
	return len(cType) == 7 && cType[6] == '1'
}

// EquipGemSlotCount 返回装备可镶嵌孔数：品质档孔数 + 套装额外孔。
func EquipGemSlotCount(key string) int32 {
	rules := equipcfg.EquipRulesTable()
	if rules == nil || key == "" {
		return 0
	}
	grow, ok := rules.Legacy.GrowByQuality[strings.ToUpper(key[:1])]
	if !ok || grow <= 0 {
		grow = 1
	}
	holes := int32(0)
	if idx := int(grow) - 1; idx >= 0 && idx < len(rules.Growth.Gem.HolesByGrow) {
		holes = rules.Growth.Gem.HolesByGrow[idx]
	}
	if EquipIsSuit(key) {
		holes += rules.Growth.Gem.SuitEquipBonusHole
	}
	return holes
}

// normalizeGemAttrs 登录/存档归一：补属性、清理悬空项。幂等。
func normalizeGemAttrs(st *PlayerState) {
	if st == nil {
		return
	}
	if st.GemAttrs == nil {
		st.GemAttrs = map[uint32]GemAttr{}
	}
	if st.EquipGemAttrs == nil {
		st.EquipGemAttrs = map[uint32]map[int32]GemAttr{}
	}
	// 宝石实例：缺属性/引用失效时按稳定种子补。
	attrDefs := map[string]equipcfg.EquipGemAttrDef{}
	if rules := EquipGrowthRulesTable(); rules != nil {
		attrDefs = rules.Gem.AttrDefs
	}
	for id, cType := range st.GemItems {
		if cType == "" {
			continue
		}
		attr, ok := st.GemAttrs[id]
		if ok && attr.AttrID != "" {
			if _, exists := attrDefs[attr.AttrID]; exists {
				st.GemAttrs[id] = normalizeGemAttrValue(cType, attr)
				continue
			}
		}
		if rolled, ok := rollGemAttrBySeed(cType, gemAttrSeed(id, cType)); ok {
			st.GemAttrs[id] = normalizeGemAttrValue(cType, rolled)
		}
	}
	for id := range st.GemAttrs {
		if _, ok := st.GemItems[id]; !ok {
			delete(st.GemAttrs, id)
		}
	}
	// 装备孔位：缺属性时补齐；清理空孔与不存在实例。
	for id, inst := range st.EquipInstances {
		byHole := st.EquipGemAttrs[id]
		if len(inst.Holes) == 0 {
			delete(st.EquipGemAttrs, id)
			continue
		}
		if byHole == nil {
			byHole = map[int32]GemAttr{}
		}
		for i, cType := range inst.Holes {
			hole := int32(i + 1)
			if cType == "" {
				delete(byHole, hole)
				continue
			}
			if attr, ok := byHole[hole]; ok && attr.AttrID != "" {
				if _, exists := attrDefs[attr.AttrID]; exists {
					byHole[hole] = normalizeGemAttrValue(cType, attr)
					continue
				}
			}
			if rolled, ok := rollGemAttrBySeed(cType, gemAttrSeed(id*100+uint32(hole), cType)); ok {
				byHole[hole] = normalizeGemAttrValue(cType, rolled)
			}
		}
		for hole := range byHole {
			if hole <= 0 || int(hole) > len(inst.Holes) || inst.Holes[hole-1] == "" {
				delete(byHole, hole)
			}
		}
		if len(byHole) == 0 {
			delete(st.EquipGemAttrs, id)
		} else {
			st.EquipGemAttrs[id] = byHole
		}
	}
	for id := range st.EquipGemAttrs {
		if _, ok := st.EquipInstances[id]; !ok {
			delete(st.EquipGemAttrs, id)
		}
	}
}
