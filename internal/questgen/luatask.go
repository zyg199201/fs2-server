package questgen

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// luatask.go —— 从客户端解包出的任务脚本（`info/mission/*.lua.dec`）读任务全量文本。
//
// 为什么要这份数据：客户端导出的 tasks.json 里，一部分任务（传记 zj_*、挑战 tz_*、
// 序章 xuzhang*）只有 id 和奖励，**名字、类别、背景、任务描述全是空的**，
// 光靠它没法合成步骤。任务脚本里则是完整的 const_task_table：
//
//	zj_bajunM001 = {
//	    任务类别 = "【传记】 西岐八俊",
//	    任务名 = "八政",
//	    任务经验奖励 = 0,
//	    任务背景 = "…",
//	    任务描述 = { "", "前往#R西岐城#n向#R岐老#n打听…", "…" },
//	    任务物品奖励 = {},
//	}
//
// 本文件只做「读文本 → 结构体」，不做业务判断；类别归口仍在 side.go。

// LuaTask 是任务脚本里的一条任务。
type LuaTask struct {
	ID         string
	Category   string
	Name       string
	Background string
	Desc       []string
	Exp        int32
	Money      int32
	Items      []string
	// Source 记录来自哪个脚本文件（排查用）。
	Source string
}

// 带 #R/#n 之类客户端着色标记的文案，用前要洗掉。
var luaMarkupRe = regexp.MustCompile(`#[A-Za-z0-9]+`)

// CleanLuaText 去掉客户端着色/换行标记（#R、#n、#r、#G…），压缩空白。
func CleanLuaText(s string) string {
	s = strings.ReplaceAll(s, "#r", "。")
	s = luaMarkupRe.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "\u3000", " ")
	return strings.TrimSpace(s)
}

// entryRe 匹配 const_task_table 里一条任务的起始：制表符缩进 + id = {
var luaEntryRe = regexp.MustCompile(`(?m)^\t(\w+) = \{`)

// fieldRe 匹配一个字段的起始（缩进两级的 key = value）。
func luaFieldRe(key string) *regexp.Regexp {
	return regexp.MustCompile(`(?m)^\t\t` + key + ` = `)
}

var (
	luaCategoryKey   = luaFieldRe("任务类别")
	luaNameKey       = luaFieldRe("任务名")
	luaBackgroundKey = luaFieldRe("任务背景")
	luaDescKey       = luaFieldRe("任务描述")
	luaItemsKey      = luaFieldRe("任务物品奖励")
	luaExpKey        = regexp.MustCompile(`任务经验奖励 = (\d+)`)
	luaMoneyKey      = regexp.MustCompile(`任务金钱奖励 = (\d+)`)
	luaQuotedRe      = regexp.MustCompile(`"(?:\\.|[^"\\])*"`)
)

// unquoteLua 还原一个 Lua 字符串字面量（含 \" \\ \n 转义）。
func unquoteLua(lit string) string {
	if len(lit) < 2 {
		return ""
	}
	body := lit[1 : len(lit)-1]
	var b strings.Builder
	for i := 0; i < len(body); i++ {
		if body[i] != '\\' || i+1 >= len(body) {
			b.WriteByte(body[i])
			continue
		}
		i++
		switch body[i] {
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case 'r':
			b.WriteByte('\r')
		default:
			b.WriteByte(body[i])
		}
	}
	return b.String()
}

// firstQuotedAfter 取某个字段值里的第一个字符串（支持 TEXT("…") 包裹）。
func firstQuotedAfter(entry string, key *regexp.Regexp) string {
	loc := key.FindStringIndex(entry)
	if loc == nil {
		return ""
	}
	rest := entry[loc[1]:]
	if end := strings.Index(rest, "\n\t\t"); end >= 0 {
		rest = rest[:end] // 只看本字段这一行，避免读到下一个字段
	} else if end := strings.Index(rest, "\n\t}"); end >= 0 {
		rest = rest[:end]
	}
	if m := luaQuotedRe.FindString(rest); m != "" {
		return unquoteLua(m)
	}
	return ""
}

// tableStringsAfter 取某个表字段（如 任务描述 = { ... }）里的全部字符串。
func tableStringsAfter(entry string, key *regexp.Regexp) []string {
	loc := key.FindStringIndex(entry)
	if loc == nil {
		return nil
	}
	rest := entry[loc[1]:]
	open := strings.Index(rest, "{")
	if open < 0 {
		return nil
	}
	depth := 0
	end := -1
	for i := open; i < len(rest); i++ {
		switch rest[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				end = i
			}
		}
		if end >= 0 {
			break
		}
	}
	if end < 0 {
		return nil
	}
	var out []string
	for _, m := range luaQuotedRe.FindAllString(rest[open:end], -1) {
		out = append(out, unquoteLua(m))
	}
	return out
}

// ParseLuaTasks 解析一个任务脚本里的 const_task_table。
func ParseLuaTasks(src string) map[string]LuaTask {
	out := map[string]LuaTask{}
	base := strings.Index(src, "table.merge(const_task_table")
	if base < 0 {
		return out
	}
	src = src[base:]
	locs := luaEntryRe.FindAllStringSubmatchIndex(src, -1)
	for i, loc := range locs {
		id := src[loc[2]:loc[3]]
		start := loc[1]
		stop := len(src)
		if i+1 < len(locs) {
			stop = locs[i+1][0]
		}
		entry := src[start:stop]
		t := LuaTask{
			ID:         id,
			Category:   CleanLuaText(firstQuotedAfter(entry, luaCategoryKey)),
			Name:       CleanLuaText(firstQuotedAfter(entry, luaNameKey)),
			Background: CleanLuaText(firstQuotedAfter(entry, luaBackgroundKey)),
		}
		for _, d := range tableStringsAfter(entry, luaDescKey) {
			if c := CleanLuaText(d); c != "" {
				t.Desc = append(t.Desc, c)
			}
		}
		t.Items = tableStringsAfter(entry, luaItemsKey)
		if m := luaExpKey.FindStringSubmatch(entry); len(m) == 2 {
			if n, err := strconv.Atoi(m[1]); err == nil {
				t.Exp = int32(n)
			}
		}
		if m := luaMoneyKey.FindStringSubmatch(entry); len(m) == 2 {
			if n, err := strconv.Atoi(m[1]); err == nil {
				t.Money = int32(n)
			}
		}
		if prev, ok := out[id]; ok && len(prev.Desc) >= len(t.Desc) {
			continue // 同一 id 在多个文件里重复时保留描述更全的
		}
		out[id] = t
	}
	return out
}

// ParseLuaTaskDir 读一个目录下所有任务脚本（优先 .lua.dec，没有再用 .lua）。
func ParseLuaTaskDir(dir string) (map[string]LuaTask, error) {
	dec, err := filepath.Glob(filepath.Join(dir, "*.lua.dec"))
	if err != nil {
		return nil, err
	}
	files := dec
	if len(files) == 0 {
		files, err = filepath.Glob(filepath.Join(dir, "*.lua"))
		if err != nil {
			return nil, err
		}
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("目录 %s 下没有任务脚本（*.lua.dec）", dir)
	}
	sort.Strings(files)
	out := map[string]LuaTask{}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			return nil, fmt.Errorf("读任务脚本 %s: %w", f, err)
		}
		for id, t := range ParseLuaTasks(string(raw)) {
			if prev, ok := out[id]; ok && len(prev.Desc) >= len(t.Desc) {
				continue
			}
			t.Source = filepath.Base(f)
			out[id] = t
		}
	}
	return out, nil
}

// TaskText 返回一条客户端任务的可读文本：优先用任务脚本的「任务描述」
// （写的是去哪、找谁、做什么），没有描述时退回背景。
func TaskText(t ClientTask) string {
	if len(t.Desc) == 0 {
		return t.Background
	}
	parts := make([]string, 0, len(t.Desc))
	for _, d := range t.Desc {
		parts = append(parts, strings.TrimSuffix(strings.TrimSpace(d), "。"))
	}
	return strings.Join(parts, "。") + "。"
}

// MergeLuaTasks 用任务脚本补全客户端任务表：名字/类别/背景/描述/奖励缺什么补什么，
// 客户端表里没有的 id（传记、挑战等导出缺项）直接新增。
func MergeLuaTasks(tasks map[string]ClientTask, lua map[string]LuaTask) (added, filled int) {
	for id, t := range lua {
		cur, ok := tasks[id]
		if !ok {
			if t.Name == "" {
				continue // 没有名字的任务不落配置，避免出现「无标题」条目
			}
			tasks[id] = ClientTask{
				ID:         id,
				Name:       t.Name,
				Category:   t.Category,
				Background: t.Background,
				Desc:       t.Desc,
				Exp:        t.Exp,
				Money:      t.Money,
				Items:      append([]string(nil), t.Items...),
			}
			added++
			continue
		}
		changed := false
		if cur.Name == "" && t.Name != "" {
			cur.Name, changed = t.Name, true
		}
		if cur.Category == "" && t.Category != "" {
			cur.Category, changed = t.Category, true
		}
		if cur.Background == "" && t.Background != "" {
			cur.Background, changed = t.Background, true
		}
		if len(t.Desc) > len(cur.Desc) {
			cur.Desc, changed = t.Desc, true
		}
		if cur.Exp == 0 && t.Exp != 0 {
			cur.Exp, changed = t.Exp, true
		}
		if cur.Money == 0 && t.Money != 0 {
			cur.Money, changed = t.Money, true
		}
		if len(cur.Items) == 0 && len(t.Items) > 0 {
			cur.Items, changed = append([]string(nil), t.Items...), true
		}
		if changed {
			tasks[id] = cur
			filled++
		}
	}
	return added, filled
}
