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

// DailyFamilies 是可重复的日常类别：同一条任务每天能再做（受次数上限约束），
// 所以不吃「永久完成」，只在玩家状态里按天累计次数。
var DailyFamilies = []string{"【日行一善】", "【赏金任务】", "【日常任务】", "【每日随机】"}

// GuideFamilies 是新手引导类：一次性小目标（装备强化、培养灵兽…），每条独立、
// 不串链、做完永久完成。
var GuideFamilies = []string{"新手指引"}

// SideNode 是一条支线节点。
type SideNode struct {
	Family     string // 剧情族（id 里 M 号之前的部分，如 zhixian_11）
	Order      int    // 族内顺序（M 号）
	ID         string
	Name       string
	Background string
	Scene      int32  // 推断出的场景（0 = 推断失败）
	Kind       string // "side" / "daily"
	DailyLimit int32  // 日常每日次数上限（kind=daily 时生效）
	EquivIDs   []string
	Exp        int32
	Money      int32
	Items      []string
}

// foldableKind 判断该大类的「同族同名」是否要折叠成一条。
// 日常/活动的同名条目是等级档/变体；引导任务的同名条目是不同职业或场景的同一目标。
func foldableKind(kind string) bool {
	return kind == "daily" || kind == "guide"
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

// OwnedByOtherSystem 返回「由别的系统负责、生成器不得插手」的客户端任务 id。
// 目前三类：
//   - 护送 cg_hs*：由 escort_config.go 定义起点/终点/品质，接交走万兽护送流程；
//   - 序章二回 xuzhang1_jq*：走新手引路（newbie.go）的序章流程，按门派分支；
//   - 地宫探秘 / 十绝阵 tz_dgtm*、tz_sjz*：限时副本玩法，完成条件是「打到第几个首领」，
//     不是对话/击杀，硬接只会变成点一下就完成的假任务。
func OwnedByOtherSystem(id string) bool {
	switch {
	case strings.HasPrefix(id, "cg_hs"),
		strings.HasPrefix(id, "xuzhang"),
		strings.HasPrefix(id, "tz_dgtm"),
		strings.HasPrefix(id, "tz_sjz"):
		return true
	}
	return false
}

// ExtractSideNodes 抽取支线/日常节点：按 id 去重（同一 id 只算一条），
// 同 id 多行时取名字/背景最完整的一行。
func ExtractSideNodes(tasks map[string]ClientTask) []SideNode {
	byID := map[string]*SideNode{}
	ids := make([]string, 0, len(tasks))
	for id := range tasks {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		t := tasks[id]
		kind, ok := sideKindOf(t.Category, t.Name)
		if !ok {
			continue
		}
		if strings.HasPrefix(id, "tpl_test") {
			continue // 客户端测试数据，不实现
		}
		if OwnedByOtherSystem(id) {
			continue // 护送等由别的系统负责
		}
		n, ok2 := byID[id]
		if !ok2 {
			n = &SideNode{ID: id, Family: sideFamilyOf(id), Order: sideOrderOf(id), Kind: kind}
			if kind == "daily" {
				n.DailyLimit = 1
			}
			byID[id] = n
		}
		if txt := TaskText(t); len(txt) > len(n.Background) {
			n.Background = txt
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
	sorted := make([]*SideNode, 0, len(byID))
	for _, n := range byID {
		if n.Name == "" {
			n.Name = n.ID
		}
		sorted = append(sorted, n)
	}
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Family != sorted[j].Family {
			return sorted[i].Family < sorted[j].Family
		}
		if sorted[i].Order != sorted[j].Order {
			return sorted[i].Order < sorted[j].Order
		}
		return sorted[i].ID < sorted[j].ID
	})

	// 日常同族同名是**等级档变体**（如「[随机]大侠风范」M001–M009，奖励随档位不同），
	// 不是九个连续的日常。这里按「族 + 名字」折叠成一条，其余 id 记进 equiv，
	// 否则玩家会看到九条同名日常，且被串成一条九环长链。
	foldByName := map[string]*SideNode{}
	for _, n := range sorted {
		if !foldableKind(n.Kind) {
			continue
		}
		key := n.Family + "\x00" + n.Name
		if keep, ok := foldByName[key]; ok {
			// 保留首条的奖励（与客户端表逐条对齐，`TestQuestConfigRewardsMatchClientTable`
			// 会按 id 校验经验），只是把其余档位记进 equiv，不再各自成任务。
			keep.EquivIDs = append(keep.EquivIDs, n.ID)
			continue
		}
		foldByName[key] = n
	}
	for _, n := range sorted {
		if foldableKind(n.Kind) {
			if foldByName[n.Family+"\x00"+n.Name] != n {
				continue
			}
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

// sideKindOf 判断客户端类别属于支线还是日常；两者都不属于时 ok=false。
// 日常类别常写成「【日行一善】当归煲蛇」（方括号后跟子玩法名），所以按前缀匹配；
// 「【常规任务】」里的师门/农场/家族循环在名字里写「[常规-师门]…」，按名字前缀认。
func sideKindOf(category, name string) (string, bool) {
	c := strings.TrimSpace(category)
	for _, f := range DailyFamilies {
		if strings.HasPrefix(c, f) {
			return "daily", true
		}
	}
	// 传闻任务在客户端有两种写法：名字写成「[传闻任务]」，或类别【常规任务】+名字
	// 直接叫「传闻任务」（hd_macall_* 那一批）。
	if strings.HasPrefix(c, "【常规任务】") && (strings.HasPrefix(strings.TrimSpace(name), "[常规") ||
		strings.TrimSpace(name) == "[传闻任务]" || strings.TrimSpace(name) == "传闻任务") {
		return "daily", true
	}
	// 老版本用半角方括号写子玩法：「[常规任务]西岐历练」。
	if strings.HasPrefix(c, "[常规任务]") {
		return "daily", true
	}
	// 【升级推荐】修炼之路：不是剧情，是「今天该做什么」的清单（师门 N 次、
	// 战斗 N 场、日常 N 条），按日常结算、跨天重置。
	if strings.HasPrefix(c, "【升级推荐】") {
		return "daily", true
	}
	for _, f := range GuideFamilies {
		if c == f {
			return "guide", true
		}
	}
	for _, f := range SideFamilies {
		if c == f || strings.HasPrefix(c, f) {
			return "side", true
		}
	}
	// 任务脚本里的类别：传记（zj_*，按角色成链）、挑战任务（tz_*，缘生/旋照/筑基成链）。
	// 地宫探秘、十绝阵同属 tz_*，但它们不是对话剧情，已在 OwnedByOtherSystem 里挡掉。
	if strings.HasPrefix(c, "【传记】") || strings.HasPrefix(c, "【挑战任务】") {
		return "side", true
	}
	return "", false
}

func sideFamilyOf(id string) string {
	// 阵法修炼在客户端拆成 6 个族（bjzf/hlzf/jlzf/xkzf/yxzf/zgzf），
	// 文案与玩法完全一样，统一折成 cg_zf 一条，否则会出 6 条同名日常。
	switch {
	case strings.HasPrefix(id, "cg_bjzf"), strings.HasPrefix(id, "cg_hlzf"),
		strings.HasPrefix(id, "cg_jlzf"), strings.HasPrefix(id, "cg_xkzf"),
		strings.HasPrefix(id, "cg_yxzf"), strings.HasPrefix(id, "cg_zgzf"):
		return "cg_zf"
	}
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

// recommendGoal 是【升级推荐】清单里的一个条件。
type recommendGoal struct {
	Kind   string // daily_done / daily_kill
	Family string // daily_done 限定族（空 = 任意日常）
	Count  int32
	Hint   string
}

// recommendTemplates 是【升级推荐】「修炼之路」的步骤模板。
//
// 这批任务（cg_mrtj / cg_fs2tj / cg_fs2tj1 / cg_fs2zd）在客户端只有
// 「今天完成师门 N 次 / 常规练级 N 次」的文案，没有可绑定的 NPC，也没有地图坐标。
// 所以不合成剧情步骤，统一挂卫道（1002 常规任务使者）：接取对话 → 条件步 → 交付对话，
// 条件由服务端的每日计数判定（DailyDone / DailyKills）。
//
// 阈值是本项目自定口径（原版是 20 次师门 / 30 次练级，私服人少，按 3 / 20 折算）。
var recommendTemplates = map[string][]recommendGoal{
	"cg_mrtj":   {{Kind: "daily_done", Count: 5, Hint: "今天完成任意 5 条日常任务"}},
	"cg_fs2tj1": {{Kind: "daily_done", Family: "cg_smll", Count: 3, Hint: "今天完成 3 次师门历练"}},
	"cg_fs2tj":  {{Kind: "daily_kill", Count: 20, Hint: "今天赢下 20 场战斗"}},
	"cg_fs2zd":  {{Kind: "daily_kill", Count: 10, Hint: "今天赢下 10 场战斗（组队更快）"}},
	// 阵法修炼：原版要多人站阵，私服没有阵型系统，按「组队作战」折算：
	// 队伍≥2 人、普通战斗胜利 5 场。文案本来就是「阵法之道，在乎万众一心」。
	"cg_zf": {{Kind: "daily_party_kill", Count: 5, Hint: "组队赢下 5 场战斗（阵法需万众一心）"}},
}

// recommendSteps 按模板生成【升级推荐】任务步骤；不是推荐类任务时返回 nil。
func recommendSteps(n SideNode) []Step {
	goals, ok := recommendTemplates[n.Family]
	if !ok || len(goals) == 0 {
		return nil
	}
	const (
		scene = int32(1002)
		npc   = "卫道"
	)
	out := []Step{{Kind: "talk_npc", NPCScene: scene, NPCName: npc, Hint: "找卫道接取任务"}}
	for _, g := range goals {
		out = append(out, Step{Kind: g.Kind, Count: g.Count, DailyFamily: g.Family, Hint: g.Hint})
	}
	return append(out, Step{Kind: "talk_npc", NPCScene: scene, NPCName: npc, Hint: "回卫道领奖"})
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
		steps := recommendSteps(n)
		if steps == nil {
			steps = SynthesizeSteps(asNode, giver, target, anchor)
		}
		items := n.Items
		if items == nil {
			items = []string{}
		}
		levelReq := int32(1)
		if n.Kind == "daily" && n.Exp >= 200000 {
			// 【每日随机】这类档位日常的奖励是 32–96 万经验（客户端按等级档给的），
			// 门槛写 1 会让 1 级玩家接一条直接跳几十级，所以按高段日常放到 40 级。
			levelReq = 40
		}
		doc.Quests = append(doc.Quests, QuestOut{
			ID:          n.ID,
			Name:        n.Name,
			ClientKnown: true,
			Kind:        n.Kind,
			LevelReq:    levelReq,
			JingjieReq:  1,
			DailyLimit:  n.DailyLimit,
			Equiv:       n.EquivIDs,
			Steps:       steps,
			Reward:      reward{Exp: n.Exp, Money: n.Money, Items: items},
		})
		idx := len(doc.Quests) - 1
		// 日常互不串链：它们是并列可选的每日条目，串起来会变成「必须按顺序做完九条」。
		// 新手引导同理，每条都是独立小目标。
		if n.Kind == "daily" || n.Kind == "guide" {
			continue
		}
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


