package fs2server

// newbie_dialog.go —— 序章任务链的数据解析（2026-12-10）。
//
// 数据源：embed/mission/newbie_jq.lua.dec
//   - const_string_table：newbie_jq1..newbie_jq192 的对白文本；
//   - const_task_table：newbie_jqM001..M017 的任务名/经验/背景/描述。
//
// 不在 Go 里硬编码 192 条中文：客户端任务脚本已在 embed 内，启动时解析一次。

import (
	"fmt"
	"io/fs"
	"regexp"
	"strconv"
	"sync"
)

// NewbieTask 是一环序章任务。
type NewbieTask struct {
	No    int32
	ID    string
	Name  string
	Exp   uint32
	Money uint32
	Bg    string
	Descs []string
}

var (
	newbieOnce  sync.Once
	newbieErr   error
	newbieTasks map[int32]*NewbieTask
	newbieTexts map[int]string

	newbieTaskBlockRe = regexp.MustCompile(`(?s)newbie_jqM(\d+)\s*=\s*\{(.*?)\n\t\},?`)
	newbieTextRe      = regexp.MustCompile(`newbie_jq(\d+)\s*=\s*"((?:[^"\\]|\\.)*)"`)
	newbieTaskNameRe  = regexp.MustCompile(`任务名\s*=\s*"([^"]*)"`)
	newbieTaskExpRe   = regexp.MustCompile(`任务经验奖励\s*=\s*(-?\d+)`)
	newbieTaskMoneyRe = regexp.MustCompile(`任务金钱奖励\s*=\s*(-?\d+)`)
	newbieTaskBgRe    = regexp.MustCompile(`任务背景\s*=\s*"([^"]*)"`)
	newbieTaskDescRe  = regexp.MustCompile(`(?s)任务描述\s*=\s*\{(.*?)\}`)
)

// LoadNewbieData 解析序章任务与对白（进程内单例）。
func LoadNewbieData() (map[int32]*NewbieTask, map[int]string, error) {
	newbieOnce.Do(func() {
		raw, err := fs.ReadFile(embedAll, "embed/mission/newbie_jq.lua.dec")
		if err != nil {
			newbieErr = fmt.Errorf("读 newbie_jq: %w", err)
			return
		}
		s := string(raw)
		newbieTexts = map[int]string{}
		for _, m := range newbieTextRe.FindAllStringSubmatch(s, -1) {
			n, _ := strconv.Atoi(m[1])
			txt := unescapeLuaString(m[2])
			newbieTexts[n] = txt
		}
		newbieTasks = map[int32]*NewbieTask{}
		for _, m := range newbieTaskBlockRe.FindAllStringSubmatch(s, -1) {
			no, _ := strconv.ParseInt(m[1], 10, 32)
			body := m[2]
			t := &NewbieTask{No: int32(no), ID: fmt.Sprintf("newbie_jqM%03d", no)}
			if v := newbieTaskNameRe.FindStringSubmatch(body); v != nil {
				t.Name = v[1]
			}
			if v := newbieTaskExpRe.FindStringSubmatch(body); v != nil {
				n, _ := strconv.ParseUint(v[1], 10, 32)
				t.Exp = uint32(n)
			}
			if v := newbieTaskMoneyRe.FindStringSubmatch(body); v != nil {
				n, _ := strconv.ParseUint(v[1], 10, 32)
				t.Money = uint32(n)
			}
			if v := newbieTaskBgRe.FindStringSubmatch(body); v != nil {
				t.Bg = unescapeLuaString(v[1])
			}
			if v := newbieTaskDescRe.FindStringSubmatch(body); v != nil {
				for _, dm := range regexp.MustCompile(`"((?:[^"\\]|\\.)*)"`).FindAllStringSubmatch(v[1], -1) {
					t.Descs = append(t.Descs, unescapeLuaString(dm[1]))
				}
			}
			newbieTasks[t.No] = t
		}
		if len(newbieTasks) < 17 {
			newbieErr = fmt.Errorf("序章任务只解析到 %d 环（要 17）", len(newbieTasks))
			return
		}
		if len(newbieTexts) < 190 {
			newbieErr = fmt.Errorf("序章对白只解析到 %d 条（要 192）", len(newbieTexts))
		}
	})
	return newbieTasks, newbieTexts, newbieErr
}

// MustLoadNewbieData 启动时强校验。
func MustLoadNewbieData() {
	if _, _, err := LoadNewbieData(); err != nil {
		panic(err)
	}
}

// NewbieTaskByNo 按环号取任务（1..17）。
func NewbieTaskByNo(no int32) *NewbieTask {
	tasks, _, err := LoadNewbieData()
	if err != nil {
		return nil
	}
	return tasks[no]
}

// NewbieDialog 取一条对白文本；不存在返回空。
func NewbieDialog(id int) string {
	_, texts, err := LoadNewbieData()
	if err != nil {
		return ""
	}
	return texts[id]
}

// unescapeLuaString 处理 Lua 字符串里的 \n、\"、\\。
func unescapeLuaString(s string) string {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			switch s[i] {
			case 'n':
				out = append(out, '\n')
			case 'r':
				out = append(out, '\r')
			case 't':
				out = append(out, '\t')
			case '"':
				out = append(out, '"')
			case '\\':
				out = append(out, '\\')
			default:
				out = append(out, s[i])
			}
			continue
		}
		out = append(out, s[i])
	}
	return string(out)
}

// newbieDialogPages 把一组对白 id 变成可直接下发的页面文本；
// 空文本页跳过，$0 替换成玩家名。
func newbieDialogPages(ids []int, playerName string) []string {
	pages := make([]string, 0, len(ids))
	for _, id := range ids {
		txt := NewbieDialog(id)
		if txt == "" {
			continue
		}
		if playerName != "" {
			txt = replaceAll(txt, "$0", playerName)
		}
		pages = append(pages, txt)
	}
	return pages
}

// replaceAll 是 strings.ReplaceAll 的小包装（避免本文件多一个 import）。
func replaceAll(s, old, new string) string {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); {
		if i+len(old) <= len(s) && s[i:i+len(old)] == old {
			out = append(out, new...)
			i += len(old)
			continue
		}
		out = append(out, s[i])
		i++
	}
	return string(out)
}
