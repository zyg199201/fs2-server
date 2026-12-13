package questgen

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// extract.go —— 客户端任务表 → 主线节点（P1 Task 1）。
//
// 客户端表（fs2_emu_dev/data/tasks.json）1683 条里有 750 条挂着「【X章Y回】」类别，
// 同一段剧情会有多个 id（跨版本等价组），去重后才是一条可玩的主线节点。
//
// 去重口径（与设计 §4 一致）：
//   - 键 = （归一后的章回类别, 任务名）；
//   - 组内以 jq_new 族为基准 id，其余进 EquivIDs；
//   - 章回内按 M 号升序，章回之间按（章号, 回号）升序。

// ClientTask 是客户端任务表里的一行（只取我们需要的字段）。
type ClientTask struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Category   string   `json:"category"`
	Background string   `json:"background"`
	Exp        int32    `json:"exp"`
	Money      int32    `json:"money"`
	Items      []string `json:"items"`
	// Desc 是任务脚本里的「任务描述」逐行文本（tasks.json 里没有这一列，
	// 由 MergeLuaTasks 从 info/mission/*.lua.dec 补进来）。步骤合成优先用它，
	// 因为它写的是「去哪、找谁、做什么」，比背景文案精确。
	Desc []string `json:"desc,omitempty"`
}

// Node 是一条去重后的主线节点。
type Node struct {
	Chapter    string   // 归一后的章回（含书名号与章回名）
	Order      int      // 章回内顺序（取 id 里的 M 号）
	ID         string   // 基准 id（等价组的代表）
	Name       string   // 任务名
	Background string   // 背景文案（步骤合成要用）
	EquivIDs   []string // 同剧情的其它 id
	Exp        int32
	Money      int32
	Items      []string
}

var (
	chapterRe = regexp.MustCompile(`【[^】]*(?:章)[^】]*(?:回)[^】]*】`)
	orderRe   = regexp.MustCompile(`M(\d+)$`)
)

// NormalizeChapter 归一化章回类别名。
//
// 只修括号脏写（客户端表里真实存在 `【四章二回]】姜子牙一上昆仑`），
// **保留章回名**：`【二章二回】妲己怒伤西岐城` 与 `【二章二回】哪咤闹东海`
// 是两个不同章回，砍掉名字会合并成一条。
// 不是主线类别（常规任务/支线剧情/活动…）返回 ""。
func NormalizeChapter(category string) string {
	s := strings.TrimSpace(category)
	if s == "" {
		return ""
	}
	// 括号脏写归一：先处理右括号前的半角/混写，再交给正则。
	s = strings.NewReplacer("]】", "】", "】]", "】", "]]", "】", "【【", "【").Replace(s)
	m := chapterRe.FindStringIndex(s)
	if m == nil {
		return ""
	}
	// 章回名跟在右书名号后面，必须一起保留（同章号不同名的回是不同章回）。
	// 客户端表里有「【三章三回】 斩候虎侯爷托孤」这类多一个空格的行，去掉全部空白，
	// 否则同一章回会因空格被当成两条。
	return stripSpaces(s[m[0]:])
}

// stripSpaces 删除字符串里的全部空白（半角/全角/不间断空格）。
func stripSpaces(s string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\t', '\n', '\r', '\u00a0', '\u3000':
			return -1
		}
		return r
	}, s)
}

// IsMainLine 判断一条任务是主线（有章回类别）。
func IsMainLine(category string) bool {
	return NormalizeChapter(category) != ""
}

// ExtractNodes 抽取全部主线节点。
func ExtractNodes(tasks map[string]ClientTask) []Node {
	type group struct {
		node  Node
		order int
	}
	byKey := map[string]*group{}
	// 遍历顺序固定：Go 的 map 迭代随机，若同一剧情组里有多个 jq_new id，
	// 基准 id 会随运行变化（生成物不可复现）。按 id 升序保证确定性。
	ids := make([]string, 0, len(tasks))
	for id := range tasks {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		t := tasks[id]
		ch := NormalizeChapter(t.Category)
		if ch == "" {
			continue
		}
		key := ch + "|" + t.Name
		g, ok := byKey[key]
		if !ok {
			g = &group{node: Node{
				Chapter:    ch,
				ID:         id,
				Name:       t.Name,
				Background: t.Background,
				Exp:        t.Exp,
				Money:      t.Money,
				Items:      append([]string(nil), t.Items...),
			}, order: orderOf(id)}
			byKey[key] = g
			continue
		}
		// 基准 id 优先级：jq_new 族 > 其它；同为 jq_new 时取 M 号最小（剧情首次出现）。
		// 基准行的展示数据/奖励才是权威（客户端表里同一段剧情多行，经验/奖励不同，
		// 测试按 id 行对表）。
		if betterBase(id, g.node.ID) {
			g.node.EquivIDs = append(g.node.EquivIDs, g.node.ID)
			g.node.ID = id
			g.order = orderOf(id)
			g.node.Background = t.Background
			g.node.Exp, g.node.Money = t.Exp, t.Money
			g.node.Items = append([]string(nil), t.Items...)
			continue
		}
		g.node.EquivIDs = append(g.node.EquivIDs, id)
	}
	out := make([]Node, 0, len(byKey))
	for _, g := range byKey {
		g.node.Order = g.order
		sort.Strings(g.node.EquivIDs)
		out = append(out, g.node)
	}
	sort.Slice(out, func(i, j int) bool {
		ci, ri := chapterNums(out[i].Chapter)
		cj, rj := chapterNums(out[j].Chapter)
		if ci != cj {
			return ci < cj
		}
		if ri != rj {
			return ri < rj
		}
		if out[i].Chapter != out[j].Chapter {
			return out[i].Chapter < out[j].Chapter
		}
		if out[i].Order != out[j].Order {
			return out[i].Order < out[j].Order
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// Chapters 返回节点里出现的章回（按推进顺序，已去重）。
func Chapters(nodes []Node) []string {
	seen := map[string]bool{}
	out := make([]string, 0, 16)
	for _, n := range nodes {
		if seen[n.Chapter] {
			continue
		}
		seen[n.Chapter] = true
		out = append(out, n.Chapter)
	}
	return out
}

func isBaseID(id string) bool { return strings.HasPrefix(id, "jq_new") }

// baseRank 给 id 排基准优先级：越小越该当代表。
func baseRank(id string) (int, int) {
	if !isBaseID(id) {
		return 1, 0
	}
	return 0, orderOf(id)
}

// betterBase 判断 candidate 是否应取代 current 当剧情组的代表 id。
func betterBase(candidate, current string) bool {
	cr, co := baseRank(candidate)
	nr, no := baseRank(current)
	if cr != nr {
		return cr < nr
	}
	if co != no {
		return co < no
	}
	return candidate < current
}

func orderOf(id string) int {
	m := orderRe.FindStringSubmatch(id)
	if len(m) != 2 {
		return 0
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return 0
	}
	return n
}

// chapterNums 解析「【三章二回】…」里的章号/回号（中文数字），失败返回 999。
func chapterNums(chapter string) (int, int) {
	m := regexp.MustCompile(`【(.*?)章(.*?)回`).FindStringSubmatch(chapter)
	if len(m) != 3 {
		return 999, 999
	}
	return cnNum(m[1]), cnNum(m[2])
}

var cnDigits = map[rune]int{'一': 1, '二': 2, '两': 2, '三': 3, '四': 4, '五': 5,
	'六': 6, '七': 7, '八': 8, '九': 9, '十': 10}

// cnNum 解析 1–99 的中文数字（"十二"→12，"二十"→20，"三"→3）。
func cnNum(s string) int {
	if s == "" {
		return 0
	}
	total, cur := 0, 0
	for _, r := range s {
		if r == '十' {
			if cur == 0 {
				cur = 1
			}
			total += cur * 10
			cur = 0
			continue
		}
		d, ok := cnDigits[r]
		if !ok {
			return 0
		}
		cur = d
	}
	return total + cur
}
