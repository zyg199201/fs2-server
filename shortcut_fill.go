package fs2server

// shortcut_fill.go —— 战斗快捷栏（F1..F9）按「当前职业系 + 已学技能」补全。
//
// 客户端 skill_panel 的快捷栏有两页（普通页/战斗页），每页 9 格，
// 快捷键 F1..F9（skill_panel.lua.dec count_per_page=9）。战斗页在战斗中显示，
// 内容只能由服务端下发：
//
//   - 293 rpc_client_shortcut_add_skill 只往**空格**里追加，不会覆盖或清空旧格；
//     历史实现只发前 6 个，第 7~9 格永远是空的。
//   - 620 rpc_client_shortcut(index, list) 会先 clear 再按 index 逐格写入；
//     客户端 net/equip.lua.dec：index==0 → import(list, true) 普通页，
//     非 0（战斗页用 1）→ import(list) 战斗页。旧实现把两页 index 写反了。
//
// 口径（2026-12-13 调整）：玩家摆过就以玩家为准。
//
//   - 当前系有 by_depart[前缀]（键存在，哪怕空数组）→ **严格按存档回放**：
//     保留玩家留的空格/删除的技能，不再自动补齐；只有存档里的技能全部失效
//     （忘技能/转系遗留）时才回落到自动铺满。
//   - 没有 by_depart 时，旧版 fight 存档同样严格回放（过滤到当前系可放技能）；
//     过滤后为空 → 自动铺满。
//   - 完全没摆过（新号/首次切到该系）→ 当前系可放技能按 id 顺序铺满 F1..F9。
//
// 这样拖拽/删除才会真正持久化：玩家把技能拖出快捷栏后，下次登录不会又被塞回来。

import (
	"sort"
	"strconv"
	"strings"
)

const (
	// ShortcutSlots 是客户端每页快捷栏的格数（skill_panel.lua.dec count_per_page=9）。
	ShortcutSlots = 9
	// ShortcutFightPage 是 620 的战斗页 index：非 0 才走 import(list) 战斗页。
	ShortcutFightPage = 1
	// ShortcutNormalPage 是 620 的普通页 index：0 走 import(list, true) 普通页。
	ShortcutNormalPage = 0
	// shortcutClearLink 是「清空但 count 不能为 0」时塞的无效项：
	// index 落在 1（避免客户端用 0 算出 nil 页），link 不是 i/s 前缀，不填任何格子。
	shortcutClearLink = "x"
)

// ShortcutSkillLink 返回客户端 export 口径的技能 link（"s,<id>"）。
func ShortcutSkillLink(sid uint32) string {
	return "s," + skillIDString(sid)
}

// ParseShortcutLink 解析客户端 export 的 link：
//   - "s,<id>" / "skill,<id>" → ('s', id)
//   - "i,<type>"              → ('i', type)
//   - 裸数字（旧存档）        → ('s', 原串)
func ParseShortcutLink(link string) (byte, string) {
	link = strings.TrimSpace(link)
	if link == "" {
		return 0, ""
	}
	if i := strings.IndexByte(link, ','); i >= 0 {
		switch strings.ToLower(link[:i]) {
		case "s", "skill":
			return 's', link[i+1:]
		case "i", "item":
			return 'i', link[i+1:]
		}
		return 0, ""
	}
	if _, err := strconv.ParseUint(link, 10, 32); err == nil {
		return 's', link
	}
	return 0, ""
}

// FightShortcutEntries 计算战斗页（F1..F9）内容：
//  1. 当前系有 by_depart[prefix] → 严格按存档回放，保留空位与被删除的技能；
//  2. 没有 by_depart 时回放旧 fight 存档（只保留当前系仍可放的技能）；
//  3. 完全没摆过，或存档里的技能已全部失效 → 按当前系可放技能 id 顺序铺满。
//
// 战斗页只放技能：物品走普通页（客户端 add_shortcut("item") 也只进普通页）。
func FightShortcutEntries(st *PlayerState) []ShortcutEntry {
	if st == nil {
		return nil
	}
	castable := castableSkillIDs(st)
	allowed := make(map[string]bool, len(castable))
	// allowedByBase：同一技能组升级后旧 id 会被替换（1430101→1430103），
	// 存档里还是旧等级时按 base 映射到当前最高级，避免"学完技能就从快捷栏消失"。
	allowedByBase := make(map[string]string, len(castable))
	order := make([]string, 0, len(castable))
	for _, sid := range castable {
		id := skillIDString(sid)
		if allowed[id] {
			continue
		}
		allowed[id] = true
		if base := shortcutSkillBase(id); base != "" {
			allowedByBase[base] = id
		}
		order = append(order, id)
	}

	d := ParseShortcuts(st.Shortcuts)
	if prefix := PlayerSkillPrefix(st); prefix != "" {
		if rows, ok := d.ByDepart[prefix]; ok {
			if len(rows) == 0 {
				// 玩家明确把这一系清空了：保持空栏，不自动补。
				return nil
			}
			if out := filterFightShortcutRows(rows, allowed, allowedByBase); len(out) > 0 {
				return out
			}
			// 存档里的技能全部失效（忘技能/转系遗留）→ 回落到自动铺满。
		}
	}
	if len(d.Fight) > 0 {
		if out := filterFightShortcutRows(d.Fight, allowed, allowedByBase); len(out) > 0 {
			return out
		}
	}

	// 没摆过：当前系可放技能按 id 顺序铺满 F1..F9。
	out := make([]ShortcutEntry, 0, ShortcutSlots)
	for i, id := range order {
		if i >= ShortcutSlots {
			break
		}
		out = append(out, ShortcutEntry{Index: int32(i + 1), Link: "s," + id})
	}
	return out
}

// shortcutSkillBase 取技能组 base：客户端按 string.sub(id,1,-3) 分组，
// 即去掉末 2 位等级（1430103 → 14301）。长度不足 3 返回空。
func shortcutSkillBase(id string) string {
	if len(id) <= 2 {
		return ""
	}
	return id[:len(id)-2]
}

// filterFightShortcutRows 严格回放存档：保留玩家原来的格子位置（允许空位），
// 只丢弃非法格子、物品项、非当前系/被动/已忘技能；不压缩、不补齐。
//
// 同一技能组升级（1430101→1430103）时，存档里的旧等级按 base 换成当前等级，
// 技能留在原格，不会因为"学了一级"从快捷栏消失。
func filterFightShortcutRows(rows []ShortcutEntry, allowed map[string]bool, allowedByBase map[string]string) []ShortcutEntry {
	sorted := append([]ShortcutEntry(nil), rows...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Index < sorted[j].Index })
	usedIdx := make(map[int32]bool, ShortcutSlots)
	usedSkill := make(map[string]bool, ShortcutSlots)
	out := make([]ShortcutEntry, 0, len(sorted))
	for _, e := range sorted {
		if e.Index < 1 || e.Index > ShortcutSlots || usedIdx[e.Index] {
			continue
		}
		kind, id := ParseShortcutLink(e.Link)
		if kind != 's' || id == "" {
			continue
		}
		if !allowed[id] {
			id = allowedByBase[shortcutSkillBase(id)]
			if id == "" {
				continue
			}
		}
		if usedSkill[id] {
			continue
		}
		usedIdx[e.Index] = true
		usedSkill[id] = true
		out = append(out, ShortcutEntry{Index: e.Index, Link: "s," + id})
	}
	return out
}

// NormalShortcutEntries 过滤普通页存档：只保留合法格子与可解析 link。
// 普通页由玩家自己摆（药品/回城等），服务端不改内容。
func NormalShortcutEntries(st *PlayerState) []ShortcutEntry {
	if st == nil {
		return nil
	}
	d := ParseShortcuts(st.Shortcuts)
	saved := append([]ShortcutEntry(nil), d.Normal...)
	sort.SliceStable(saved, func(i, j int) bool { return saved[i].Index < saved[j].Index })
	used := make(map[int32]bool, ShortcutSlots)
	out := make([]ShortcutEntry, 0, ShortcutSlots)
	for _, e := range saved {
		if e.Index < 1 || e.Index > ShortcutSlots || used[e.Index] {
			continue
		}
		kind, id := ParseShortcutLink(e.Link)
		if id == "" {
			continue
		}
		switch kind {
		case 'i':
			out = append(out, ShortcutEntry{Index: e.Index, Link: "i," + id})
		case 's':
			out = append(out, ShortcutEntry{Index: e.Index, Link: "s," + id})
		default:
			continue
		}
		used[e.Index] = true
	}
	return out
}

// ShortcutSkillIDs 从快捷栏项里取出技能 id（293 顺序与 620 保持一致）。
func ShortcutSkillIDs(entries []ShortcutEntry) []string {
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		if kind, id := ParseShortcutLink(e.Link); kind == 's' && id != "" {
			out = append(out, id)
		}
	}
	return out
}

// BuildFightShortcutPacket 构造 620 战斗页重建帧。
// 空列表时塞一个无效项用于清空：客户端收到 count=0 会协议错误。
func BuildFightShortcutPacket(entries []ShortcutEntry) []byte {
	if len(entries) == 0 {
		return BuildShortcut(ShortcutFightPage, []ShortcutEntry{{Index: 1, Link: shortcutClearLink}})
	}
	return BuildShortcut(ShortcutFightPage, entries)
}
