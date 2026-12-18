package questgen

import (
	"encoding/json"
	"regexp"
	"sort"
	"strings"
)

// event.go —— 活动类任务（节日 / 周末 / 公测庆典）抽取与投放窗口。
//
// 为什么单独一类：这些任务在客户端属于「活动」页签，原版靠真实节日的开放时间
// 生效；私服没有运营日历，若照抄则不开放的年份里 140+ 条内容永久锁死。
// 这里给出两档投放：
//   - weekend：周六、周日全天开放（【周末活动】原意如此）；
//   - rotate ：历史节日/庆典活动按**周轮换**开放（ISO 周号 % 组数 == slot），
//     保证每个活动都能轮到，又不会一次性把 140 条全摊开。
// 口径写在 docs/questgen.md，属于本项目自定规则，不是客户端数据。

// EventFamilies 活动类任务的客户端类别。
var EventFamilies = []string{"【节日活动】", "【周末活动】", "【公测庆典】"}

// 节日族的名字形如「[六一活动]集市儿童失踪事件」，方括号里就是活动组名。
var eventGroupRe = regexp.MustCompile(`^\[([^\]]+)\]`)

// EventNode 一条活动任务。
type EventNode struct {
	SideNode
	EventKind string // weekend / rotate
	Group     string // 活动组名（同一组的任务一起放）
}

func isEventCategory(category string) (bool, string) {
	c := strings.TrimSpace(category)
	for _, f := range EventFamilies {
		if c == f {
			return true, c
		}
	}
	return false, ""
}

// eventGroupOf 取活动组名：优先名字里的「[六一活动]」，否则用类别名。
func eventGroupOf(t ClientTask) string {
	if m := eventGroupRe.FindStringSubmatch(strings.TrimSpace(t.Name)); len(m) == 2 {
		return m[1]
	}
	if g, ok := strings.CutPrefix(strings.TrimSpace(t.Name), "【"); ok {
		if i := strings.Index(g, "】"); i > 0 {
			return g[:i]
		}
	}
	return strings.TrimSpace(t.Category)
}

// ExtractEventNodes 抽取活动节点：按「组 + 名字」折叠同名档位，其余 id 记 equiv。
func ExtractEventNodes(tasks map[string]ClientTask) []EventNode {
	byKey := map[string]*EventNode{}
	ids := make([]string, 0, len(tasks))
	for id := range tasks {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		t := tasks[id]
		ok, category := isEventCategory(t.Category)
		if !ok || strings.HasPrefix(id, "tpl_test") {
			continue
		}
		group := eventGroupOf(t)
		name := strings.TrimSpace(t.Name)
		if name == "" {
			name = id
		}
		kind := "rotate"
		if category == "【周末活动】" {
			kind = "weekend"
		}
		key := group + "\x00" + name
		if keep, ok := byKey[key]; ok {
			keep.EquivIDs = append(keep.EquivIDs, id)
			if len(t.Background) > len(keep.Background) {
				keep.Background = t.Background
			}
			continue
		}
		byKey[key] = &EventNode{
			SideNode: SideNode{
				ID:         id,
				Name:       name,
				Background: t.Background,
				Kind:       "event",
				DailyLimit: 1,
				Family:     group,
				Exp:        t.Exp,
				Money:      t.Money,
				Items:      append([]string(nil), t.Items...),
			},
			EventKind: kind,
			Group:     group,
		}
	}
	out := make([]EventNode, 0, len(byKey))
	for _, n := range byKey {
		n.Scene = InferScene(n.Name + "。" + n.Background)
		out = append(out, *n)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].EventKind != out[j].EventKind {
			return out[i].EventKind < out[j].EventKind
		}
		if out[i].Group != out[j].Group {
			return out[i].Group < out[j].Group
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// EventSlot 活动组在轮换表里的位置。
type EventSlot struct {
	Group string
	Slot  int32
}

// EventPerWeek 每个轮换周同时开放的活动组数。29 个历史节日组如果一周只开一组，
// 最冷的组要等半年多才轮到；按每周 3 组摊开，整轮约 10 周，玩家一个季度能全见到。
const EventPerWeek = 3

// AssignEventSlots 给 rotate 组排轮换位（按组名排序，保证可复现）。
func AssignEventSlots(nodes []EventNode) map[string]EventSlot {
	groups := map[string]bool{}
	for _, n := range nodes {
		if n.EventKind == "rotate" {
			groups[n.Group] = true
		}
	}
	sorted := make([]string, 0, len(groups))
	for g := range groups {
		sorted = append(sorted, g)
	}
	sort.Strings(sorted)
	out := make(map[string]EventSlot, len(sorted))
	for i, g := range sorted {
		out[g] = EventSlot{Group: g, Slot: int32(i / EventPerWeek)}
	}
	return out
}

// EmitEvent 生成 event.json。
func EmitEvent(nodes []EventNode, pool []NPCRef) (map[string][]byte, error) {
	slots := AssignEventSlots(nodes)
	cycle := int32(0)
	for _, s := range slots {
		if s.Slot+1 > cycle {
			cycle = s.Slot + 1
		}
	}
	doc := shardDoc{
		SchemaVersion: 1,
		Source:        "cmd/questgen -event（生成物，勿手改）",
		Quests:        make([]QuestOut, 0, len(nodes)),
	}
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
		out := QuestOut{
			ID:          n.ID,
			Name:        n.Name,
			ClientKnown: true,
			Kind:        "event",
			LevelReq:    1,
			JingjieReq:  1,
			DailyLimit:  n.DailyLimit,
			Equiv:       n.EquivIDs,
			Steps:       steps,
			Reward:      reward{Exp: n.Exp, Money: n.Money, Items: items},
			EventKind:   n.EventKind,
		}
		if n.EventKind == "rotate" {
			if s, ok := slots[n.Group]; ok {
				out.EventSlot = s.Slot
				out.EventCycle = cycle
			}
		}
		doc.Quests = append(doc.Quests, out)
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return map[string][]byte{"event.json": append(raw, '\n')}, nil
}
