package questgen

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// emit.go —— 节点 → 服务端分片 JSON（P1 Task 4）。
//
// 产物：按「章」切分（一章 → main_ch1.json …），每章内按（章回顺序, M 号）
// 串成一条链（prev/next），章尾接下一章首个节点，末章尾 next=""。
//
// 字段与服务端 QuestConfig 一一对应；这些节点客户端本地表都有，
// 所以 client_known=true（不再下发 471，避免整表覆盖把奖励显示清 0）。

// EmitOptions 是生成选项。
type EmitOptions struct {
	// Pool 是 NPC 池（embed/data/npcs.json 摊平后的结果）。为空时全部走
	// 西岐告示牌兜底，仅用于单测。
	Pool []NPCRef
	// Base 是已手调过的任务（quest_config.json 里的人工节点，如 P0 的
	// jq_newM015–M070：真实怪物 id、真实坐标、482 LookNpc 链接）。
	// 命中时**保留人工步骤与奖励**，只把 prev/next 换成分片链，避免生成器
	// 的通用模板覆盖掉手调内容。
	Base map[string]QuestOut
}

// QuestOut 是分片里一条任务的 JSON 形状（字段名与服务端 QuestConfig 一致）。
type QuestOut struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	ClientKnown bool   `json:"client_known"`
	LevelReq    int32  `json:"level_req"`
	JingjieReq  int32  `json:"jingjie_req"`
	Prev        string `json:"prev"`
	Next        string `json:"next"`
	Steps       []Step `json:"steps"`
	Reward      reward `json:"reward"`
	Cancelable  bool   `json:"cancelable,omitempty"`
	// Kind 是任务大类：mainline / side / daily / event。服务端回归与面板按它分组。
	Kind string `json:"kind,omitempty"`
	// DailyLimit 日常/活动任务每日次数上限（kind=daily|event 时生效，0 = 不限）。
	DailyLimit int32 `json:"daily_limit,omitempty"`
	// 活动任务的投放窗口：event_kind=weekend（周末全天）或 rotate（按周轮换），
	// rotate 用 event_slot / event_cycle 表示「ISO 周号 % cycle == slot 时开放」。
	EventKind  string `json:"event_kind,omitempty"`
	EventSlot  int32  `json:"event_slot,omitempty"`
	EventCycle int32  `json:"event_cycle,omitempty"`
	// Equiv 是同一剧情的其它客户端 id（跨版本等价组）。服务端合并时要把这些
	// id 的基础配置丢掉，否则它们会以「链外的第二份剧情」留在配置里。
	Equiv []string `json:"equiv,omitempty"`
}

type reward struct {
	Exp   int32    `json:"exp"`
	Money int32    `json:"money"`
	Items []string `json:"items"`
}

type shardDoc struct {
	SchemaVersion int        `json:"_schema_version"`
	Source        string     `json:"_source"`
	Quests        []QuestOut `json:"quests"`
}

// Emit 生成分片：键是文件名，值是完整 JSON（含末尾换行）。
func Emit(nodes []Node, opts EmitOptions) (map[string][]byte, error) {
	// 按章分组（章号取「X章」），章内按章回顺序 + M 号排序。
	type entry struct {
		node Node
		cfg  ChapterCfg
	}
	byChapter := map[int][]entry{}
	for _, n := range nodes {
		cfg, ok := ChapterOf(n.Chapter)
		if !ok {
			// 未登记章回：按章号兜底，锚定西岐，等级 1，保证不漏节点。
			cfg = ChapterCfg{Chapter: n.Chapter, Anchor: 1002, LevelReq: 1, JingjieReq: 1}
		}
		ch := chapterNo(n.Chapter)
		byChapter[ch] = append(byChapter[ch], entry{node: n, cfg: cfg})
	}

	docs := map[int]*shardDoc{}
	for ch, list := range byChapter {
		sort.SliceStable(list, func(i, j int) bool {
			_, ri := chapterNums(list[i].node.Chapter)
			_, rj := chapterNums(list[j].node.Chapter)
			if ri != rj {
				return ri < rj
			}
			if list[i].node.Chapter != list[j].node.Chapter {
				return list[i].node.Chapter < list[j].node.Chapter
			}
			return list[i].node.Order < list[j].node.Order
		})
		doc := &shardDoc{
			SchemaVersion: 1,
			Source:        "cmd/questgen（生成物，勿手改）",
			Quests:        make([]QuestOut, 0, len(list)),
		}
		for _, e := range list {
			n := e.node
			// 人工节点只有「真有内容」时才保留（≥2 步）。P0 里有一批单步
			// talk_npc 的空壳节点（点一下就交），这些反而要按文案重新合成，
			// 否则玩家跑到一整段剧情只有对话、没有任何目标。
			if b, ok := opts.Base[n.ID]; ok && len(b.Steps) >= 2 {
				// 人工节点：步骤/奖励原样保留，chain 稍后统一串。
				// 等价组必须照样带上，否则旧 id（如 jq_newM020）会作为
				// 链外第二份剧情留在服务端配置里。
				if b.Name == "" {
					b.Name = n.Name
				}
				b.ClientKnown = true
				b.Kind = "mainline"
				// 门槛必须跟随章回表：人工节点里 level_req 大多留空（默认 1），
				// 若原样带出去，链上会出现「一章三回 lv=8 后接一章二回 lv=1」
				// 的假回落，接任务时门槛忽高忽低。
				b.LevelReq = e.cfg.LevelReq
				b.JingjieReq = e.cfg.JingjieReq
				b.Equiv = n.EquivIDs
				ensureFightSpots(b.Steps, opts.Pool)
				doc.Quests = append(doc.Quests, b)
				continue
			}
			giver, target := BindNPC(n, opts.Pool, e.cfg.Anchor)
			steps := SynthesizeSteps(n, giver, target, e.cfg.Anchor)
			ensureFightSpots(steps, opts.Pool)
			items := n.Items
			if items == nil {
				items = []string{}
			}
			doc.Quests = append(doc.Quests, QuestOut{
				ID:          n.ID,
				Name:        n.Name,
				ClientKnown: true,
				Kind:        "mainline",
				LevelReq:    e.cfg.LevelReq,
				JingjieReq:  e.cfg.JingjieReq,
				Steps:       steps,
				Reward:      reward{Exp: n.Exp, Money: n.Money, Items: items},
				Equiv:       n.EquivIDs,
			})
		}
		// 串链：章内顺序即链序。
		for i := range doc.Quests {
			if i > 0 {
				doc.Quests[i].Prev = doc.Quests[i-1].ID
			}
			if i+1 < len(doc.Quests) {
				doc.Quests[i].Next = doc.Quests[i+1].ID
			}
		}
		docs[ch] = doc
	}
	// 经验补平放在串链之后、写盘之前，且**跨章统一**处理：
	// 「一章三回末自然等级不够二章一回门槛」这类缺口也要在这里补。
	fillMainlineExpGaps(docs)
	out := map[string][]byte{}
	for ch, doc := range docs {
		raw, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			return nil, err
		}
		out[shardName(ch)] = append(raw, '\n')
	}
	linkChapters(out)
	return out, nil
}

// linkChapters 把上一章链尾接到下一章链首（按章号顺序）。
func linkChapters(shards map[string][]byte) {
	keys := make([]int, 0, len(shards))
	docs := map[int]*shardDoc{}
	for name, data := range shards {
		var ch int
		switch name {
		case "main_ch1.json":
			ch = 1
		case "main_ch2.json":
			ch = 2
		case "main_ch3.json":
			ch = 3
		case "main_ch4.json":
			ch = 4
		default:
			continue
		}
		var doc shardDoc
		if err := json.Unmarshal(data, &doc); err != nil {
			continue
		}
		docs[ch] = &doc
		keys = append(keys, ch)
	}
	sort.Ints(keys)
	for i := 0; i+1 < len(keys); i++ {
		prev, next := docs[keys[i]], docs[keys[i+1]]
		if len(prev.Quests) > 0 && len(next.Quests) > 0 {
			prev.Quests[len(prev.Quests)-1].Next = next.Quests[0].ID
			next.Quests[0].Prev = prev.Quests[len(prev.Quests)-1].ID
		}
	}
	for _, ch := range keys {
		raw, err := json.MarshalIndent(docs[ch], "", "  ")
		if err != nil {
			continue
		}
		shards[shardName(ch)] = append(raw, '\n')
	}
}

func shardName(chapter int) string {
	switch chapter {
	case 2:
		return "main_ch2.json"
	case 3:
		return "main_ch3.json"
	case 4:
		return "main_ch4.json"
	default:
		return "main_ch1.json"
	}
}

// chapterNo 取章号（【三章二回】→3），解析失败按 1 处理。
func chapterNo(chapter string) int {
	ch, _ := chapterNums(chapter)
	if ch <= 0 || ch > 4 {
		return 1
	}
	return ch
}

// ParseTasks 从 tasks.json 的原始字节解析出任务表（供 cmd 与测试共用）。
func ParseTasks(raw []byte) (map[string]ClientTask, error) {
	var doc struct {
		Tasks map[string]ClientTask `json:"tasks"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	return doc.Tasks, nil
}

// ParseNPCs 从 npcs.json 的原始字节摊平成 NPC 池。// ParseQuestConfig 从 quest_config.json 的原始字节解析出人工节点表
// （id → 节点），供 Emit 保留手调步骤。
func ParseQuestConfig(raw []byte) (map[string]QuestOut, error) {
	var doc struct {
		Quests []QuestOut `json:"quests"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	out := make(map[string]QuestOut, len(doc.Quests))
	for _, q := range doc.Quests {
		if q.ID != "" {
			out[q.ID] = q
		}
	}
	return out, nil
}

// ParseNPCs 从 npcs.json 的原始字节摊平成 NPC 池。
func ParseNPCs(raw []byte) ([]NPCRef, error) {
	var doc struct {
		Scenes map[string][]struct {
			NPCID   int32  `json:"npc_id"`
			Scene   int32  `json:"scene"`
			Name    string `json:"name"`
			SubType string `json:"sub_type"`
			X       int32  `json:"x"`
			Y       int32  `json:"y"`
		} `json:"scenes"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	pool := make([]NPCRef, 0, 300)
	for key, list := range doc.Scenes {
		for _, n := range list {
			scene := n.Scene
			if scene == 0 {
				// 顶层键是场景 id 的十进制串，个别条目 scene 字段缺失。
				if v, err := parseInt32(key); err == nil {
					scene = v
				}
			}
			pool = append(pool, NPCRef{ID: n.NPCID, Scene: scene, Name: n.Name,
				SubType: n.SubType, X: n.X, Y: n.Y})
		}
	}
	sort.SliceStable(pool, func(i, j int) bool {
		if pool[i].Scene != pool[j].Scene {
			return pool[i].Scene < pool[j].Scene
		}
		return pool[i].ID < pool[j].ID
	})
	return pool, nil
}

func parseInt32(s string) (int32, error) {
	var v int32
	_, err := fmt.Sscan(strings.TrimSpace(s), &v)
	return v, err
}

// ---- 主线战斗落点 ----
//
// 【2026-12-14】用户口径：主线战斗不能是「暗雷」（接完任务自动进战斗），
// 必须在场景里**刷出怪物 NPC**，玩家走过去点它才开战。
// 客户端 add_npc 只需要 scene + x/y，所以每个 fight step 都必须带坐标，
// 否则服务端没有落点可刷。合成器原先只填 enemy_id，这里统一补齐：
//   1. scene 缺失时取本任务第一个 talk_npc 的 npc_scene（其次 travel 的 scene）；
//   2. x/y 缺失时取该场景一个 NPC 的坐标，再偏移到 NPC 之外（避免与接取人重叠）。

// ensureFightSpots 原地补齐 fight step 的刷怪场景与坐标。
func ensureFightSpots(steps []Step, pool []NPCRef) {
	if len(steps) == 0 {
		return
	}
	scene := int32(0)
	for _, s := range steps {
		if s.Kind == "talk_npc" && s.NPCScene != 0 {
			scene = s.NPCScene
			break
		}
	}
	if scene == 0 {
		for _, s := range steps {
			if s.Scene != 0 {
				scene = s.Scene
				break
			}
		}
	}
	idx := 0
	for i := range steps {
		s := &steps[i]
		if s.Kind != "fight" {
			continue
		}
		if s.Scene == 0 {
			s.Scene = scene
		}
		if s.X == 0 || s.Y == 0 {
			s.X, s.Y = fightSpot(pool, s.Scene, idx)
		}
		idx++
	}
}

// fightSpot 返回某个场景里可刷怪的落点：借用该场景一个 NPC 的坐标，
// 按序号往右下错开，避免多个怪物（以及接取人）叠在一起。
func fightSpot(pool []NPCRef, scene int32, idx int) (int32, int32) {
	var base NPCRef
	found := false
	for _, p := range pool {
		if p.Scene == scene && p.X != 0 && p.Y != 0 {
			base, found = p, true
			break
		}
	}
	if !found {
		// 场景里没有带坐标的 NPC（多为兜底告示牌场景）：用西岐广场的固定点。
		return 520 + int32(idx%3)*8, 300 + int32(idx/3)*8
	}
	return base.X + 16 + int32(idx%3)*7, base.Y + 10 + int32(idx/3)*7
}

// ---- 主线经验补平 ----
//
// 客户端任务表里「四章二回」起四个章回共 38 个主线节点，经验/金钱/道具全为 0
// （导出脚本里就是 `任务经验奖励 = 0`），但章节门槛一路写到 40/45/50 级：
// 玩家做完整条主线到四章二回末只有 37 级，接不到 40 级的三回，
// 四章三回 1.8 万经验也填不满 40->45。这是原表的数据缺口，不是难度设计。
//
// 处理口径：以「一章回一段」为单位走链序，段末自然等级够不到下一段门槛时，
// 把缺口均摊到该段的节点上（只动 exp=0 的缺口，已有经验原值不覆盖）。
// 升级公式必须与服务端 quest.go 的 ExpNextForLevel 一致（100 + lv²×100），
// 否则这里算的「自然等级」和玩家真实进度会对不上。

const (
	mainExpBase  = 100
	mainMaxLevel = 150
)

// expNextMain 返回从 level 升到 level+1 所需经验。
func expNextMain(level int32) int64 {
	if level <= 0 {
		return mainExpBase
	}
	return mainExpBase + int64(level)*int64(level)*100
}

// expNeedTo 返回从 (level, cur) 升到 target 级还差多少经验。
func expNeedTo(level int32, cur int64, target int32) int64 {
	need := -cur
	for lv := level; lv < target && lv < mainMaxLevel; lv++ {
		need += expNextMain(lv)
	}
	if need < 0 {
		return 0
	}
	return need
}

// consumeMainExp 把 amount 经验灌进 (level, cur)，返回新的等级与级内进度。
func consumeMainExp(level int32, cur, amount int64) (int32, int64) {
	for amount > 0 && level < mainMaxLevel {
		need := expNextMain(level) - cur
		if amount >= need {
			amount -= need
			level++
			cur = 0
			continue
		}
		cur += amount
		amount = 0
	}
	return level, cur
}

// fillMainlineExpGaps 按链序补平主线经验缺口（原地修改 docs 里的 reward.exp）。
func fillMainlineExpGaps(docs map[int]*shardDoc) {
	if len(docs) == 0 {
		return
	}
	keys := make([]int, 0, len(docs))
	for ch := range docs {
		keys = append(keys, ch)
	}
	sort.Ints(keys)
	var all []*QuestOut
	for _, ch := range keys {
		for i := range docs[ch].Quests {
			all = append(all, &docs[ch].Quests[i])
		}
	}
	var level int32 = 1
	var cur int64
	i := 0
	for i < len(all) {
		j := i
		for j+1 < len(all) && all[j+1].LevelReq == all[i].LevelReq {
			j++
		}
		startLevel, startCur := level, cur
		var segExp int64
		for k := i; k <= j; k++ {
			segExp += int64(all[k].Reward.Exp)
		}
		level, cur = consumeMainExp(startLevel, startCur, segExp)
		if j+1 < len(all) {
			nextLevel := all[j+1].LevelReq
			if level < nextLevel {
				if need := expNeedTo(level, cur, nextLevel); need > 0 {
					n := int64(j - i + 1)
					per, rem := need/n, need%n
					for k := i; k <= j; k++ {
						add := per
						if k == j {
							add += rem
						}
						all[k].Reward.Exp += int32(add)
					}
					level, cur = consumeMainExp(startLevel, startCur, segExp+need)
				}
			}
		}
		i = j + 1
	}
}
