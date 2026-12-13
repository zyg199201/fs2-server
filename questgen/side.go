package questgen

import (
	"encoding/json"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// side.go —— 支线剧情（【支线剧情】等非章回类别）→ side.json（P2 前的可玩内容）。
//
// 与主线的差别：
//   - 没有章回，也就没有「章回锚定场景」，场景要靠文案里的地名/NPC 推断；
//   - 不是一条长链，而是按「剧情族」各自成链（zhixian_11M001→M008 是一族）；
//   - 族内按 M 号升序串链，族头 prev=""、族尾 next=""，多个族 = 多个链头，正常。

// SideFamilies 是要收编的客户端类别（与设计 P3 的支线口径一致）。
var SideFamilies = []string{"【支线剧情】"}

// SideNode 是一条支线节点。
type SideNode struct {
	Family     string // 剧情族（id 里 M 号之前的部分，如 zhixian_11）
	Order      int    // 族内顺序（M 号）
	ID         string
	Name       string
	Background string
	Scene      int32 // 推断出的场景（0 = 推断失败）
	EquivIDs   []string
	Exp        int32
	Money      int32
	Items      []string
}

var (
	sideFamilyRe = regexp.MustCompile(`^(.+?)M\d+$`)
	mNumRe       = regexp.MustCompile(`M(\d+)$`)
)

// 地名 → 场景 id。客户端文案里写的是地名，服务端场景表用数字。
var placeScenes = []struct {
	words []string
	scene int32
}{
	{[]string{"西岐", "文王", "姬发", "渭水"}, 1002},
	{[]string{"朝歌", "商纣", "妲己", "午门", "法场"}, 1005},
	{[]string{"安阳", "轩辕坟"}, 1003},
	{[]string{"陈塘关", "哪吒", "东海"}, 1006},
	{[]string{"首阳山", "绝龙岭"}, 1007},
	{[]string{"崇城", "崇侯虎"}, 1008},
	{[]string{"岐山"}, 1009},
	{[]string{"昆仑", "玉虚宫"}, 1011},
	{[]string{"西岐城郊", "界海"}, 1002},
}

// ExtractSideNodes 抽取支线节点：按 id 去重（同一 id 只算一条），
// 同 id 多行时取名字/背景最完整的一行。
func ExtractSideNodes(tasks map[string]ClientTask) []SideNode {
	byID := map[string]*SideNode{}
	families := map[string]bool{}
	for _, f := range SideFamilies {
		families[f] = true
	}
	ids := make([]string, 0, len(tasks))
	for id := range tasks {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		t := tasks[id]
		if !families[strings.TrimSpace(t.Category)] {
			continue
		}
		if strings.HasPrefix(id, "tpl_test") {
			continue // 客户端测试数据，不实现
		}
		n, ok := byID[id]
		if !ok {
			n = &SideNode{ID: id, Family: sideFamilyOf(id), Order: sideOrderOf(id)}
			byID[id] = n
		}
		if len(t.Background) > len(n.Background) {
			n.Background = t.Background
		}
		if n.Name == "" {
			n.Name = t.Name
		}
		if n.Exp == 0 {
			n.Exp, n.Money = t.Exp, t.Money
			n.Items = append([]string(nil), t.Items...)
		}
	}
	out := make([]SideNode, 0, len(byID))
	for _, n := range byID {
		if n.Name == "" {
			n.Name = n.ID
		}
		n.Scene = InferScene(n.Name + "。" + n.Background)
		out = append(out, *n)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Family != out[j].Family {
			return out[i].Family < out[j].Family
		}
		if out[i].Order != out[j].Order {
			return out[i].Order < out[j].Order
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// InferScene 从文案推场景；推不出返回 0（调用方回落到西岐告示牌）。
func InferScene(text string) int32 {
	for _, p := range placeScenes {
		for _, w := range p.words {
			if strings.Contains(text, w) {
				return p.scene
			}
		}
	}
	return 0
}

func sideFamilyOf(id string) string {
	if m := sideFamilyRe.FindStringSubmatch(id); len(m) == 2 {
		return m[1]
	}
	return id
}

func sideOrderOf(id string) int {
	m := mNumRe.FindStringSubmatch(id)
	if len(m) != 2 {
		return 0
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return 0
	}
	return n
}

// EmitSide 生成 side.json：每个剧情族内部串链，族间不连。
// 场景推断失败或场景里没有 NPC 时，挂到西岐告示牌（1002/321）。
func EmitSide(nodes []SideNode, pool []NPCRef) (map[string][]byte, error) {
	doc := shardDoc{
		SchemaVersion: 1,
		Source:        "cmd/questgen -side（生成物，勿手改）",
		Quests:        make([]QuestOut, 0, len(nodes)),
	}
	// 族内顺序即链序（nodes 已按族 + M 号排序）。
	lastOfFamily := map[string]int{}
	for _, n := range nodes {
		anchor := n.Scene
		if anchor == 0 {
			anchor = 1002
		}
		asNode := Node{ID: n.ID, Name: n.Name, Background: n.Background}
		giver, target := BindNPC(asNode, pool, anchor)
		steps := SynthesizeSteps(asNode, giver, target, anchor)
		items := n.Items
		if items == nil {
			items = []string{}
		}
		doc.Quests = append(doc.Quests, QuestOut{
			ID:          n.ID,
			Name:        n.Name,
			ClientKnown: true,
			Kind:        "side",
			LevelReq:    1,
			JingjieReq:  1,
			Steps:       steps,
			Reward:      reward{Exp: n.Exp, Money: n.Money, Items: items},
		})
		idx := len(doc.Quests) - 1
		if prev, ok := lastOfFamily[n.Family]; ok {
			doc.Quests[idx].Prev = doc.Quests[prev].ID
			doc.Quests[prev].Next = doc.Quests[idx].ID
		}
		lastOfFamily[n.Family] = idx
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return map[string][]byte{"side.json": append(raw, '\n')}, nil
}
