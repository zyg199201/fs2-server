package fs2server

// shortcut_fill_internal_test.go —— 战斗快捷栏 F1..F9 补全口径。

import (
	"encoding/binary"
	"encoding/json"
	"testing"
)

func shortcutTestState(school, depart int32, skills []uint32, saved ShortcutData) *PlayerState {
	raw, _ := json.Marshal(saved)
	return &PlayerState{UID: 1, Name: "shortcut-test", School: school, Depart: depart, Skills: skills, Shortcuts: string(raw)}
}

// TestFightShortcutEntriesFillsAllLearned 从没摆过快捷栏（无 by_depart 也无 fight）时，
// 已学可放技能必须全部铺进 F1..F9；被动/其它职业系的技能不能占格。
func TestFightShortcutEntriesFillsAllLearned(t *testing.T) {
	skills := []uint32{
		1510103, 1510203, 1510303, 1510403, 1510502, 1510602, 1510702, 1510802, 1510902,
		1520103, 1530403, // 其它职业系
	}
	st := shortcutTestState(5, 11, skills, ShortcutData{})

	got := FightShortcutEntries(st)
	want := []string{"1510103", "1510303", "1510403", "1510602", "1510702", "1510802", "1510902"}
	if len(got) != len(want) {
		t.Fatalf("首次登录应铺 %d 格，实得 %d：%+v", len(want), len(got), got)
	}
	for i, e := range got {
		if e.Index != int32(i+1) {
			t.Fatalf("第 %d 项 index=%d，应为连续 1..N", i, e.Index)
		}
		if e.Link != "s,"+want[i] {
			t.Fatalf("第 %d 项=%q，want s,%s", i, e.Link, want[i])
		}
	}
}

// TestFightShortcutEntriesDropsOtherDepart 切到 13 系后，旧 fight 里只有上一系 151
// 的技能（过滤后为空），必须回落到自动铺满 153 的技能。
func TestFightShortcutEntriesDropsOtherDepart(t *testing.T) {
	skills := []uint32{1510103, 1510303, 1530103, 1530303, 1530403}
	saved := ShortcutData{Fight: []ShortcutEntry{
		{Index: 1, Link: "s,1510103"},
		{Index: 2, Link: "s,1510303"},
	}}
	st := shortcutTestState(5, 13, skills, saved)

	got := FightShortcutEntries(st)
	if len(got) != 3 {
		t.Fatalf("153 系应有 3 个技能，实得 %d：%+v", len(got), got)
	}
	for _, e := range got {
		if e.Link == "s,1510103" || e.Link == "s,1510303" {
			t.Fatalf("切系后仍残留上一系技能：%+v", got)
		}
	}
}

// TestFightShortcutEntriesReplaysSavedExactly 玩家摆过就严格回放：
// 物品不占战斗页，但技能的格子位置也不能被压缩/补齐。
func TestFightShortcutEntriesReplaysSavedExactly(t *testing.T) {
	skills := []uint32{1510103, 1510303}
	saved := ShortcutData{Fight: []ShortcutEntry{
		{Index: 1, Link: "i,HP00001"},
		{Index: 3, Link: "s,1510103"},
	}}
	st := shortcutTestState(5, 11, skills, saved)

	got := FightShortcutEntries(st)
	if len(got) != 1 {
		t.Fatalf("只应回放玩家摆的 1 个技能，实得 %d：%+v", len(got), got)
	}
	if got[0].Index != 3 || got[0].Link != "s,1510103" {
		t.Fatalf("技能必须留在玩家摆的 F3，且不能把未摆的 1510303 补进来：%+v", got)
	}
}

// TestFightShortcutEntriesUsesByDepart 每个系各存一份摆法，优先于旧 fight。
func TestFightShortcutEntriesUsesByDepart(t *testing.T) {
	skills := []uint32{1510103, 1510303}
	saved := ShortcutData{
		Fight: []ShortcutEntry{{Index: 1, Link: "s,1510103"}},
		ByDepart: map[string][]ShortcutEntry{
			"151": {{Index: 2, Link: "s,1510303"}},
		},
	}
	st := shortcutTestState(5, 11, skills, saved)

	got := FightShortcutEntries(st)
	if len(got) != 1 || got[0].Index != 2 || got[0].Link != "s,1510303" {
		t.Fatalf("应严格使用 by_depart[151] 的摆法（F2），且不补 F1：%+v", got)
	}
}

// TestFightShortcutEntriesKeepsGapsAndRemovals 玩家把技能拖走/留空后，登录不能自动补回。
func TestFightShortcutEntriesKeepsGapsAndRemovals(t *testing.T) {
	skills := []uint32{1510103, 1510203, 1510303, 1510403}
	saved := ShortcutData{ByDepart: map[string][]ShortcutEntry{
		"151": {
			{Index: 1, Link: "s,1510103"},
			{Index: 5, Link: "s,1510403"},
		},
	}}
	st := shortcutTestState(5, 11, skills, saved)

	got := FightShortcutEntries(st)
	if len(got) != 2 {
		t.Fatalf("玩家只留了 2 个技能，不能补回 1510203/1510303：%+v", got)
	}
	if got[0].Index != 1 || got[1].Index != 5 {
		t.Fatalf("空位必须保留（F1、F5）：%+v", got)
	}
}

// TestFightShortcutEntriesUpgradesSkillInPlace 同一技能组学下一级后，
// 存档里的旧等级要换成当前等级并留在原格，不能从快捷栏消失。
func TestFightShortcutEntriesUpgradesSkillInPlace(t *testing.T) {
	skills := []uint32{1510103, 1510303}
	saved := ShortcutData{ByDepart: map[string][]ShortcutEntry{
		"151": {
			{Index: 2, Link: "s,1510101"}, // 存档还是 1 级，当前已是 3 级
			{Index: 6, Link: "s,1510303"},
		},
	}}
	st := shortcutTestState(5, 11, skills, saved)

	got := FightShortcutEntries(st)
	if len(got) != 2 {
		t.Fatalf("升级不应让技能消失，实得 %+v", got)
	}
	if got[0].Index != 2 || got[0].Link != "s,1510103" {
		t.Fatalf("F2 应换成当前 3 级技能：%+v", got[0])
	}
	if got[1].Index != 6 || got[1].Link != "s,1510303" {
		t.Fatalf("F6 应保持原样：%+v", got[1])
	}
}

// TestFightShortcutEntriesAllowsEmptyBar 玩家把整页清空并保存后，登录必须保持空栏。
func TestFightShortcutEntriesAllowsEmptyBar(t *testing.T) {
	skills := []uint32{1510103, 1510303}
	saved := ShortcutData{ByDepart: map[string][]ShortcutEntry{"151": {}}}
	st := shortcutTestState(5, 11, skills, saved)

	if got := FightShortcutEntries(st); len(got) != 0 {
		t.Fatalf("玩家主动清空后不应自动补技能：%+v", got)
	}
}

// TestBuildFightShortcutPacketIndex 620 战斗页 index 必须是 1（0 是普通页）。
func TestBuildFightShortcutPacketIndex(t *testing.T) {
	entries := []ShortcutEntry{{Index: 1, Link: "s,1510103"}}
	p := BuildFightShortcutPacket(entries)
	if len(p) < 12 || binary.LittleEndian.Uint32(p[:4]) != 620 {
		t.Fatalf("620 帧头错误：%x", p)
	}
	if got := int32(binary.LittleEndian.Uint32(p[4:8])); got != ShortcutFightPage {
		t.Fatalf("620 战斗页 index=%d，want %d", got, ShortcutFightPage)
	}
	if cnt := binary.LittleEndian.Uint32(p[8:12]); cnt != 1 {
		t.Fatalf("620 count=%d，want 1", cnt)
	}
}

// TestBuildFightShortcutPacketClearEmpty 空列表必须用无效项清空，不能 count=0。
func TestBuildFightShortcutPacketClearEmpty(t *testing.T) {
	p := BuildFightShortcutPacket(nil)
	if len(p) < 16 {
		t.Fatalf("清空帧太短：%x", p)
	}
	if got := int32(binary.LittleEndian.Uint32(p[4:8])); got != ShortcutFightPage {
		t.Fatalf("清空帧 index=%d，want %d", got, ShortcutFightPage)
	}
	if cnt := binary.LittleEndian.Uint32(p[8:12]); cnt != 1 {
		t.Fatalf("清空帧 count=%d，want 1", cnt)
	}
	// 无效项 index=1（0 会让客户端算出 nil 页），link 不是 i/s。
	if idx := int32(binary.LittleEndian.Uint32(p[12:16])); idx != 1 {
		t.Fatalf("清空帧占位 index=%d，want 1", idx)
	}
}

// TestNormalShortcutEntriesFilters 普通页只保留合法格子/可解析 link。
func TestNormalShortcutEntriesFilters(t *testing.T) {
	saved := ShortcutData{Normal: []ShortcutEntry{
		{Index: 1, Link: "i,HP00001"},
		{Index: 1, Link: "i,MP00001"}, // 重复格
		{Index: 10, Link: "i,X"},      // 超出 9 格
		{Index: 2, Link: "bad"},
		{Index: 3, Link: "s,1510103"},
	}}
	got := NormalShortcutEntries(shortcutTestState(5, 11, nil, saved))
	if len(got) != 2 || got[0].Link != "i,HP00001" || got[1].Link != "s,1510103" {
		t.Fatalf("普通页过滤结果不符：%+v", got)
	}
}
