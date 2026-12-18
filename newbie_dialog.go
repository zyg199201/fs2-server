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
	"fs2server/internal/assets"
	questcfg "fs2server/internal/quest"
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
		raw, err := fs.ReadFile(assets.EmbedAll, "embed/mission/newbie_jq.lua.dec")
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

// newbieDialogSpeakers 序章对白说话人标注表（jq 编号 → 说话人）。
// 值语义：""（不在表内）= 当前步骤目标 NPC；"self" = 玩家自己；
// "sys" = 系统旁白（无说话人名）；其他 = 具名角色（按名字查 NPC 模型头像）。
// 依据 newbie_jq.lua.dec 全部 184 条被引用对白的语义逐条标注（2026-12-10）；
// 标错只影响该条显示的名字/头像，不影响流程。
var newbieDialogSpeakers = map[int]string{
	// M001 与柏鉴之魂的初次对话
	2: "柏鉴之魂", 3: "self", 4: "柏鉴之魂", 5: "柏鉴之魂", 6: "self", 7: "柏鉴之魂",
	// M002 轩辕古剑（剑灵讲述 + 玩家回应）
	8: "轩辕剑灵", 9: "轩辕剑灵", 10: "self", 11: "轩辕剑灵", 12: "self",
	13: "轩辕剑灵", 14: "self", 15: "sys", 16: "轩辕剑灵", 17: "self",
	18: "轩辕剑灵", 19: "轩辕剑灵",
	// M003 柏鉴之魂揭穿假象
	20: "self", 21: "柏鉴之魂", 22: "self", 23: "柏鉴之魂", 24: "self", 25: "柏鉴之魂",
	// 银月带飞 → 村长
	26: "银月", 27: "sys",
	28: "村长", 29: "村长", 30: "self", 31: "村长", 32: "self", 33: "村长",
	// 小颜
	34: "self", 35: "小颜", 36: "小颜", 37: "self", 38: "小颜", 39: "self",
	40: "小颜", 41: "小颜",
	// 小猫引路（旁白）→ 汉文
	42: "sys", 43: "sys",
	44: "汉文", 45: "汉文", 46: "self", 47: "汉文",
	48: "self", 49: "self", 50: "小颜", 51: "汉文", 52: "汉文", 53: "self", 54: "汉文",
	55: "sys", 56: "sys", 57: "小颜", 58: "汉文", 59: "self",
	// 颜妈妈获救
	60: "颜妈妈",
	61: "sys", 63: "汉文", 64: "self",
	// 小白蛇报恩
	65: "小白蛇", 66: "小白蛇", 67: "self", 68: "sys",
	69: "小白蛇", 70: "self", 71: "小白蛇", 72: "self", 73: "小颜", 74: "self", 75: "小颜",
	// 羽然仙子
	76: "羽然仙子", 77: "羽然仙子", 78: "self", 79: "羽然仙子", 80: "self", 81: "羽然仙子",
	82: "self", 83: "颜妈妈", 84: "self", 85: "汉文", 86: "self", 87: "汉文", 88: "self",
	// 蛇官
	89: "蛇官", 90: "蛇官", 91: "self", 92: "蛇官", 93: "self", 94: "蛇官",
	95: "小颜", 96: "self", 97: "蛇官",
	// 御官
	98: "御官", 99: "御官", 100: "self", 101: "御官", 102: "self", 103: "御官",
	// 铁匠
	104: "铁匠", 105: "铁匠", 106: "self", 107: "铁匠", 108: "self", 109: "铁匠",
	110: "self", 111: "铁匠",
	// 监工与劳工
	112: "监工", 113: "监工", 114: "self", 115: "监工", 116: "self", 117: "监工",
	118: "sys", 119: "监工", 120: "监工", 121: "self", 122: "监工", 123: "self",
	124: "监工", 125: "监工", 126: "self",
	127: "劳工", 128: "劳工", 129: "self", 130: "劳工", 131: "self", 132: "劳工",
	133: "self", 134: "劳工", 135: "self", 136: "劳工",
	137: "监工", 138: "监工", 139: "御官", 140: "劳工", 141: "劳工", 142: "self",
	143: "劳工", 144: "self", 145: "劳工", 146: "御官", 147: "劳工", 148: "self",
	// 149 是设计注释混入文本，sendNewbieDialog 里按 id 跳过
	150: "sys",
	// 宋异人授业
	151: "宋异人", 152: "宋异人", 153: "self", 154: "宋异人", 155: "宋异人",
	156: "宋异人", 157: "self", 158: "宋异人", 159: "self", 160: "宋异人",
	161: "self", 162: "宋异人",
	// 马氏与哪吒
	163: "马氏", 164: "宋异人", 165: "马氏", 166: "马氏", 167: "self",
	168: "马氏", 169: "self", 170: "马氏", 171: "马氏",
	// 车夫送行 → 轩辕坟伏击
	178: "车夫", 179: "车夫", 180: "self", 181: "车夫",
	182: "妖人", 183: "小白蛇", 184: "小白蛇", 185: "小白蛇", 186: "驿站老板",
	// 师叔传送
	187: "师叔", 188: "师叔", 189: "self", 190: "师叔",
}

// newbieDialogPage 把一条对白变成一页，按说话人表决定名字与头像。
// 返回 ok=false 表示该条应跳过（空文本/设计注释）。
func newbieDialogPage(id int, npcName string, npcIcon int32, npcScene int32,
	playerName string, playerIcon int32) (NPCTalkPage, bool) {
	txt := NewbieDialog(id)
	if id == 149 || replaceAll(txt, " ", "") == "" { // 149: 设计注释混入
		return NPCTalkPage{}, false
	}
	if playerName != "" {
		txt = replaceAll(txt, "$0", playerName)
	}
	who, ok := newbieDialogSpeakers[id]
	if !ok || who == "" {
		return NPCTalkPage{Icon: npcIcon, Name: npcName, Msg: txt}, true
	}
	if who == "sys" {
		// 旁白：不显示说话人名，头像用步骤 NPC。
		return NPCTalkPage{Icon: npcIcon, Msg: txt}, true
	}
	if who == "self" {
		return NPCTalkPage{Icon: playerIcon, Name: playerName, Msg: txt}, true
	}
	// 具名角色：按名字查动态 spawn 表 → 静态 NPC 表的头像，查不到用步骤 NPC 兜底。
	icon := npcIcon
	if f := questcfg.NewbieSpawnIconByName(who); f != 0 {
		icon = f
	} else if d, err := LoadNPCData(); err == nil {
		if n, ok2 := d.NPCByNameAndScene(who, npcScene); ok2 && n.Icon != 0 {
			icon = n.Icon
		} else if n, ok2 := d.NPCByNameAndScene(who, 0); ok2 && n.Icon != 0 {
			icon = n.Icon
		}
	}
	return NPCTalkPage{Icon: icon, Name: who, Msg: txt}, true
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
