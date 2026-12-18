package bag

// item_meta.go —— 物品元数据索引（名称、叠加上限、可丢弃性等）。
//
// 数据源为客户端 info_*_item.lua.dec（普通/其它/任务/旧装备/新装备/宝石）。
// 背包栏位模型需要叠加上限与 cannotdrop 才能做发放合并、拆分和丢弃校验；
// 这些字段客户端各表都有，服务端不另做一份 JSON，直接解析同一份 Lua 数据，
// 避免两边口径漂移。启动时强校验：任一表读取失败直接退出。

import (
	"fmt"
	"fs2server/internal/assets"
	"io/fs"
	"log"
	"regexp"
	"sort"
	"strconv"
	"sync"
)

// 物品大类，仅用于背包内部区分存储与默认叠加上限。
const (
	ItemKindNormal   uint8 = 0 // 普通可叠加物品
	ItemKindGem      uint8 = 1 // 宝石/矿石实例
	ItemKindEquip    uint8 = 2 // 新版装备实例
	ItemKindOldEquip uint8 = 3 // 旧版装备（GE/BE/PE/OE/BT/PT）
	ItemKindTask     uint8 = 4 // 任务物品
)

// ItemMeta 一件物品的静态配置。
type ItemMeta struct {
	CType       string
	Name        string
	Desc        string // 物品描述，382/378 的 tips 来源
	MaxAmount   uint32 // 单堆叠加上限
	CannotDrop  bool   // cannotdrop=1：不可丢弃/出售
	IsImportant bool   // is_important=1
	Grow        int32  // 品质档
	Icon        int32  // 客户端图标 id（宝盒识别等 UI 用途）
	Kind        uint8
	// Cat 是功能分类（见 item_cat.go 的 Cat* 常量），GM 分类树按它筛选。
	Cat string
	// Source 是来源表路径（如 embed/info/info_drug_item.lua.dec），排障时看物品从哪张表来。
	Source string
}

var (
	itemMetaOnce   sync.Once
	itemMetaByType map[string]ItemMeta
	itemMetaErr    error

	// 物品块：键为 2~3 位字母 + 4~5 位数字，可带 1 位字母后缀
	// （CL01017 / RW01001 / GEA1101 / BS01010；兽笼表有 LS01052A/B/S 变体，
	// B=绑定版 iCanTrade=0、S=境界/稀有度组合变体——不带后缀会漏 141 条）。
	//
	// 块尾 `\},?` 的 `,?` 不能省：每张表**最后一条**没有尾逗号，旧正则（`,` 必选）
	// 会把每张表的最后一件物品漏掉（2026-12-11 实测：7 表少 6 条、16 表少 15 条，
	// 如回生散 YP02022 / 钻石公会礼包 LH00682 / 龙腾四海 FX00033）。
	// 块体用 [^{}]*?（不含花括号）：块内若出现 `\n\t},` 这样的字面量（嵌套表或
	// 字符串里恰好有），(.*?) 会把它当成块尾静默截断，且解析结果看起来"正常"。
	// 物品块本身没有嵌套花括号，限制在 "非花括号字符" 更安全。
	itemMetaBlockRe = regexp.MustCompile(`(?s)\n\t([A-Z]{2,3}\d{4,5}[A-Z]?)\s*=\s*\{([^{}]*?)\n\t\},?`)
	itemMetaNameRe  = regexp.MustCompile(`name\s*=\s*TEXT\("(.*?)"\)`)
	itemMetaDescRe  = regexp.MustCompile(`desc\s*=\s*TEXT\("(.*?)"\)`)
	// 字段名含大写字母（iMaxAmount / is_important），不能用 equip2_config 的小写正则。
	itemMetaFieldRe = regexp.MustCompile(`(?m)^\s*([A-Za-z][A-Za-z0-9_]*)\s*=\s*(.+?)\s*,?\s*$`)
)

type ItemMetaSource struct {
	path string
	kind uint8
	// cat 是默认功能分类；"other" 表示按 cType 前缀细分（info_other_item：
	// ZH=宝物、其余=普通），见 item_cat.go 的 itemCatFor。
	cat string
}

var itemMetaSources = []ItemMetaSource{
	{"embed/info/info_normal_item.lua.dec", ItemKindNormal, CatNormal},
	{"embed/info/info_other_item.lua.dec", ItemKindNormal, "other"},
	// 兽笼表（LS 键，225 条）：抓宠/灵兽相关物品，此前漏配导致 GM 搜"兽笼"
	// 只能命中 info_other_item 里的 1 条小狐狸精兽笼。
	{"embed/info/info_shoulong_item.lua.dec", ItemKindNormal, CatNormal},
	{"embed/info/info_task_item.lua.dec", ItemKindTask, CatTask},
	{"embed/info/info_equip_item.lua.dec", ItemKindOldEquip, CatEquip},
	{"embed/info/info_newequip_item.lua.dec", ItemKindEquip, CatEquip},
	{"embed/info/info_gem_item.lua.dec", ItemKindGem, CatGem},
	// ── 2026-12-11 补全：以下 9 张表此前完全没进索引，GM 搜不到 ──
	// 药品（YP 键，谷神丸/活血丹…）、礼包（LH 键，首充礼包…）、内丹（ND 键）、
	// 修行增益道具（BF 键）、飞行器（FX 键）、图饰（TS 键）、装备升级材料（TZ 键）、
	// 装备兑换（DH 键）、灵材（MS 键）。字段与键格式与上面 7 张一致，同一条正则可解析。
	// 注：共享同一 map，同名 cType 后加载的覆盖先加载的（本文档范围内不存在重复键）。
	{"embed/info/info_drug_item.lua.dec", ItemKindNormal, CatDrug},
	{"embed/info/info_gift_item.lua.dec", ItemKindNormal, CatGift},
	{"embed/info/info_neidan_item.lua.dec", ItemKindNormal, CatNeidan},
	{"embed/info/info_buff_item.lua.dec", ItemKindNormal, CatBuff},
	{"embed/info/info_fly_item.lua.dec", ItemKindNormal, CatFly},
	{"embed/info/info_tattoo_item.lua.dec", ItemKindNormal, CatTattoo},
	{"embed/info/info_equip_upgrade_item.lua.dec", ItemKindNormal, CatUpgrade},
	{"embed/info/info_equip_exchange_item.lua.dec", ItemKindNormal, CatExchange},
	{"embed/info/info_client_item.lua.dec", ItemKindNormal, CatMaterial},
	// 明确不加载 info_item_exchange_ticket / info_paypoint_exchange_item /
	// info_ticket_exchange_item：它们的键是别处物品的 cType，本身只记兑换点数，没有 name，
	// 当物品源加载会得到一批无名条目（详见设计 §9）。
}

func loadItemMeta() {
	itemMetaByType = map[string]ItemMeta{}

	defaultMax := uint32(999)
	if rules := BagRule(); rules != nil {
		defaultMax = rules.DefaultStackMax
	}

	for _, src := range itemMetaSources {
		raw, err := fs.ReadFile(assets.EmbedAll, src.path)
		if err != nil {
			itemMetaErr = fmt.Errorf("读 %s: %w", src.path, err)
			return
		}
		for _, m := range itemMetaBlockRe.FindAllStringSubmatch(string(raw), -1) {
			key := m[1]
			body := m[2]
			meta := ItemMeta{CType: key, Kind: src.kind, Cat: itemCatFor(src, key), Source: src.path}
			if nm := itemMetaNameRe.FindStringSubmatch(body); nm != nil {
				meta.Name = nm[1]
			}
			if dm := itemMetaDescRe.FindStringSubmatch(body); dm != nil {
				meta.Desc = dm[1]
			}
			var maxAmount uint32
			for _, f := range itemMetaFieldRe.FindAllStringSubmatch(body, -1) {
				switch f[1] {
				case "iMaxAmount":
					if v := parseSmallInt(f[2]); v > 0 {
						maxAmount = uint32(v)
					}
				case "cannotdrop":
					meta.CannotDrop = parseSmallInt(f[2]) != 0
				case "is_important":
					meta.IsImportant = parseSmallInt(f[2]) != 0
				case "grow":
					meta.Grow = parseSmallInt(f[2])
				case "icon":
					meta.Icon = parseSmallInt(f[2])
				}
			}
			if maxAmount == 0 {
				// 装备/宝石按实例占格，叠加上限固定 1；其余回落到规则表默认值。
				if src.kind == ItemKindEquip || src.kind == ItemKindOldEquip || src.kind == ItemKindGem {
					maxAmount = 1
				} else {
					maxAmount = defaultMax
				}
			}
			meta.MaxAmount = maxAmount
			itemMetaByType[key] = meta
		}
	}
}

// MustLoadItemMeta 启动强校验：任一物品表读取失败直接退出。
func MustLoadItemMeta() {
	itemMetaOnce.Do(loadItemMeta)
	if itemMetaErr != nil {
		log.Fatalf("item_meta: 加载失败: %v", itemMetaErr)
	}
	if len(itemMetaByType) == 0 {
		log.Fatalf("item_meta: 物品表为空")
	}
}

// ItemMetaOf 查询物品元数据；未知 cType 返回 ok=false。
func ItemMetaOf(cType string) (ItemMeta, bool) {
	itemMetaOnce.Do(loadItemMeta)
	if itemMetaErr != nil {
		return ItemMeta{}, false
	}
	meta, ok := itemMetaByType[cType]
	return meta, ok
}

// ItemMaxStack 返回单堆叠加上限；未知物品回落规则表默认值。
func ItemMaxStack(cType string) uint32 {
	meta, ok := ItemMetaOf(cType)
	if ok && meta.MaxAmount > 0 {
		return meta.MaxAmount
	}
	if rules := BagRule(); rules != nil && rules.DefaultStackMax > 0 {
		return rules.DefaultStackMax
	}
	return 999
}

// ItemCannotDrop 判断物品是否禁止丢弃/出售。
func ItemCannotDrop(cType string) bool {
	meta, ok := ItemMetaOf(cType)
	return ok && meta.CannotDrop
}

// ItemMetaIcon 返回物品图标 id；未知物品返回 0。
func ItemMetaIcon(cType string) int32 {
	itemMetaOnce.Do(loadItemMeta)
	if m, ok := itemMetaByType[cType]; ok {
		return m.Icon
	}
	return 0
}

// equipBoxIconIDs 是「装备宝盒」的客户端图标 id 集合：
//
//	62374 精良装备宝盒 / 62375 珍稀装备宝盒 / 62377 精良套装宝盒 / 62378 珍稀套装宝盒。
//
// 用它识别宝盒族，便于做规则覆盖度校验（漏一条规则玩家就点不动）。
// 注意不含 62380（ZH00044「装备宝盒」）——那是「查看详情」类占位，右键语义不同。
var equipBoxIconIDs = map[int32]bool{
	62374: true,
	62375: true,
	62377: true,
	62378: true,
}

// EquipBoxCTypes 返回所有装备宝盒类物品的 cType（升序）。
func EquipBoxCTypes() []string {
	itemMetaOnce.Do(loadItemMeta)
	out := make([]string, 0, 16)
	for cType, m := range itemMetaByType {
		if equipBoxIconIDs[m.Icon] {
			out = append(out, cType)
		}
	}
	sort.Strings(out)
	return out
}

// parseSmallInt 解析表内的小整数；失败返回 0。
func parseSmallInt(raw string) int32 {
	v, err := strconv.ParseInt(raw, 10, 32)
	if err != nil {
		return 0
	}
	return int32(v)
}

// EnsureItemMeta 供 GM 检索等调用方安全触发物品表加载。
func EnsureItemMeta() error {
	itemMetaOnce.Do(loadItemMeta)
	if itemMetaErr != nil {
		return itemMetaErr
	}
	if len(itemMetaByType) == 0 {
		return fmt.Errorf("物品表为空")
	}
	return nil
}

// ItemMetaMap 返回只读的物品元数据全表（调用方不得修改）。
func ItemMetaMap() map[string]ItemMeta {
	itemMetaOnce.Do(loadItemMeta)
	return itemMetaByType
}
