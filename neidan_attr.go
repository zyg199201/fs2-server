package fs2server

// neidan_attr.go —— 内丹属性聚合。
//
// 口径：把某只灵兽身上所有内丹「当前等级」的属性累加，返回 attr → 增量。
// 只影响下发/查询（406 面板、战斗 SummonAttrMods），**不写回存档字段**——
// 公式基数就是裸值，写回会让战斗叠加层再算一次（双算）。
//
// 百分比属性（iHpMaxPct / iMpMaxPct）按灵兽基础气血/法力折算成绝对值，
// 与 info_neidan_tips 里「气血最大值：17%」的语义一致。
//
// 折算基数（2026-12-09 用户拍板方案 A）：裸值 + statMods 里同键的**绝对**加成。
// 即百分比作用于「当前总上限」而非裸值——神兽 910 圣血这类 stat_mod 已先提升
// iHpMax 的场景下，内丹百分比理应跟着放大。statMods 由调用方传入（战斗侧
// collectSummonStatMods、面板侧 SummonPanelAttrs），三处同源保证面板与战斗一致。
// statMods 传 nil 时退化为裸值基数。

import (
	neidancfg "fs2server/internal/neidan"
	"log"
	"strings"
)

// NeidanStorageOwnerID 是「未装备内丹」的收纳 owner 标识（客户端
// summon_neidan_panel 的 hero_neidan_owner_id = -1，20 格收纳区）。
// 它不对应任何英雄属性槽：内丹只装备给灵兽，收纳区的内丹不参与面板/战斗。
const NeidanStorageOwnerID int32 = -1

// NeidanBonus 返回召唤兽 summonID 身上内丹的属性增量；无内丹/未知灵兽返回 nil。
//
// statMods 是该灵兽已激活技能的 stat_mod 增量（**不含内丹自身**），仅用作
// 百分比键的折算基数；传 nil 表示按裸值折算。
func NeidanBonus(st *PlayerState, summonID uint32, statMods map[string]int64) map[string]int64 {
	if st == nil || summonID == 0 {
		return nil
	}
	var sum *SummonInstance
	for i := range st.Summons {
		if st.Summons[i].SummonID == summonID {
			sum = &st.Summons[i]
			break
		}
	}
	if sum == nil {
		return nil
	}
	out := map[string]int64{}
	for i := range st.NeidanPack {
		s := &st.NeidanPack[i]
		if s.OwnerID != int32(summonID) {
			continue
		}
		for k, v := range neidancfg.NeidanLevelAttrs(s.TypeID, s.Level) {
			if !strings.HasSuffix(k, "Pct") {
				out[k] += v
				continue
			}
			base := strings.TrimSuffix(k, "Pct")
			var total int64
			switch base {
			case "iHpMax":
				total = int64(sum.MaxHP) + statMods["iHpMax"]
			case "iMpMax":
				total = int64(sum.MaxMP) + statMods["iMpMax"]
			default:
				// 实测内丹只有 iHpMaxPct（typeID 1009/2010/3012/4010），
				// 未识别的 Pct 键不应静默丢弃——记录后跳过，便于发现新配置。
				logUnknownNeidanPctKey(k)
				continue
			}
			out[base] += total * v / 100
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// logUnknownNeidanPctKey 记录内丹配置里出现、但折算规则未覆盖的 Pct 键。
// 实测当前配置不会触发（只有 iHpMaxPct）；留作新配置上线时的发现手段。
func logUnknownNeidanPctKey(key string) {
	if unknownNeidanPctKeys == nil {
		unknownNeidanPctKeys = map[string]bool{}
	}
	if !unknownNeidanPctKeys[key] {
		unknownNeidanPctKeys[key] = true
		log.Printf("neidan: 未知百分比属性键 %q 无法折算，已跳过（需补折算规则）", key)
	}
}

var unknownNeidanPctKeys map[string]bool
