package questgen

import (
	"regexp"
	"strings"
)

// steps.go —— 文案 → 步骤模板（P1 Task 2）。
//
// 客户端任务表只有展示文案（名字/背景），没有「接交 NPC / 目标条件 / 坐标」。
// 所以步骤是**合成**出来的：把背景文案里的动作词与 NPC 名解析成
// talk_npc / fight / collect / travel 的组合，并保证单节点 3 分钟内可完成。
//
// 模板规则（顺序即优先级，中间最多 2 步）：
//  1. 首步 talk_npc = 接取人；末步 talk_npc = 交付人；
//  2. 命中「妖|怪|魔|杀|斩|战|斗|击」→ fight；
//  3. 命中「寻|找|取|采|收集|带回」→ collect；
//  4. 章回锚定场景与当前位置不同 → travel（放中间步最后）；
//  5. 都没命中 → 纯对话两步（talk → talk）。

// Step 与服务端 QuestStepCfg 的 JSON 字段完全一致（quest_config.go）。
type Step struct {
	Kind        string `json:"kind"`
	NPCScene    int32  `json:"npc_scene,omitempty"`
	NPCName     string `json:"npc_name,omitempty"`
	EnemyID     string `json:"enemy_id,omitempty"`
	EnemyCount  int32  `json:"enemy_count,omitempty"`
	FightHP     int32  `json:"fight_hp,omitempty"`
	EnemyName   string `json:"enemy_name,omitempty"`
	Scene       int32  `json:"scene,omitempty"`
	X           int32  `json:"x,omitempty"`
	Y           int32  `json:"y,omitempty"`
	ItemID      string `json:"item_id,omitempty"`
	Count       int32  `json:"count,omitempty"`
	DailyFamily string `json:"daily_family,omitempty"`
	Hint        string `json:"hint,omitempty"`
}

// NPCRef 是 NPC 池里的一个实体（来自 embed/data/npcs.json）。
type NPCRef struct {
	ID      int32
	Scene   int32
	Name    string
	SubType string
	X, Y    int32
}

var (
	fightWords = regexp.MustCompile(`妖|怪|魔|杀|斩|战|斗|击|讨伐|剿`)
	// collectWords 只认真实「捡东西」的说法：早先包含「找/取」，导致「找岐老打听」
	// 也被判成收集，玩家被要求交 RW01 才能推进（传记任务的假步骤）。
	collectWords = regexp.MustCompile(`采|收集|拾取|带回|找回|寻获`)
	enemyNameRe  = regexp.MustCompile(`([\p{Han}]{2,6})的([\p{Han}]{2,6})`)
)

// BindNPC 三级挂载：文案点名（且在该场景存在）→ 该场景任务使者 → 西岐告示牌。
//
// giver 取文案里**最早**被提到的 NPC（「姬发让你去…」），target 取**最晚**被提到的
// （「…然后向姜子牙复命」）。两者都没点到时都回落到该场景的任务使者。
func BindNPC(n Node, pool []NPCRef, anchor int32) (giver, target NPCRef) {
	text := n.Name + "。" + n.Background
	giver = matchNPC(text, pool, anchor, true)
	target = matchNPC(text, pool, anchor, false)
	if giver.Name == "" {
		giver = anchorMessenger(pool, anchor, n.ID)
	}
	if target.Name == "" || target.Name == giver.Name {
		target = anchorMessenger(pool, anchor, n.ID+"_target")
	}
	return giver, target
}

// matchNPC 在文案里扫 NPC 名；earliest=true 取最靠前的，否则取最靠后的。
// 同一位置命中多个名字时取最长的（避免「姜」抢「姜子牙」）。
// 先只在 anchor 场景里找；该场景没有这个 NPC 时再跨场景找（传记任务里
// 「找仲突」这类 NPC 不在西岐城，玩家需要跑去别的场景，不能就此回落到告示牌）。
func matchNPC(text string, pool []NPCRef, anchor int32, earliest bool) NPCRef {
	if p := scanNPC(text, pool, anchor, earliest); p.Name != "" {
		return p
	}
	if p := scanNPC(text, pool, 0, earliest); p.Name != "" {
		return p
	}
	return NPCRef{}
}

// scanNPC 只在指定场景（0 = 不限）里扫 NPC 名。
func scanNPC(text string, pool []NPCRef, scene int32, earliest bool) NPCRef {
	best := NPCRef{}
	bestIdx := -1
	for _, p := range pool {
		if p.Name == "" || (scene != 0 && p.Scene != scene) {
			continue
		}
		idx := strings.Index(text, p.Name)
		if idx < 0 {
			continue
		}
		better := bestIdx < 0
		if !better {
			if earliest {
				better = idx < bestIdx || (idx == bestIdx && len(p.Name) > len(best.Name))
			} else {
				better = idx > bestIdx || (idx == bestIdx && len(p.Name) > len(best.Name))
			}
		}
		if better {
			best, bestIdx = p, idx
		}
	}
	return best
}

// anchorMessenger 返回该场景的任务使者：在 sub_type 含「任务」的 NPC 里按 seed
// 哈希挑一个（同一节点每次生成都挑同一个人，但不同剧情会分散到不同使者）；
// 场景里没有任务使者时用该场景任意 NPC；一个 NPC 都没有时退回西岐告示牌
// （id=321，1002 场景真实存在）。
func anchorMessenger(pool []NPCRef, anchor int32, seed string) NPCRef {
	var sceneNPCs, messengers []NPCRef
	for _, p := range pool {
		if p.Scene != anchor {
			continue
		}
		sceneNPCs = append(sceneNPCs, p)
		if strings.Contains(p.SubType, "任务") {
			messengers = append(messengers, p)
		}
	}
	sum := 0
	for _, b := range []byte(seed) {
		sum += int(b)
	}
	if len(messengers) > 0 {
		return messengers[sum%len(messengers)]
	}
	if len(sceneNPCs) > 0 {
		return sceneNPCs[sum%len(sceneNPCs)]
	}
	return NPCRef{ID: 321, Scene: 1002, Name: "西岐告示牌", SubType: "常规任务"}
}

// SynthesizeSteps 按模板合成步骤。
func SynthesizeSteps(n Node, giver, target NPCRef, anchor int32) []Step {
	text := n.Name + "。" + n.Background
	giverStep := Step{Kind: "talk_npc", NPCScene: giver.Scene, NPCName: giver.Name,
		Hint: "找" + giver.Name + "接取任务"}
	finishStep := Step{Kind: "talk_npc", NPCScene: target.Scene, NPCName: target.Name,
		Hint: "向" + target.Name + "复命"}

	var mid []Step
	switch {
	case fightWords.MatchString(text):
		name := "妖物"
		if m := enemyNameRe.FindStringSubmatch(n.Background); len(m) == 3 {
			name = m[2]
		}
		mid = append(mid, Step{Kind: "fight", EnemyID: "shiguan", EnemyName: name,
			EnemyCount: 3, FightHP: 220, Hint: "击败" + name, Scene: giver.Scene})
	case collectWords.MatchString(text):
		mid = append(mid, Step{Kind: "collect", ItemID: "RW01", Count: 2,
			Hint: "收集任务物品"})
	}
	// travel 只在「目标与接取人不在同一场景」时插，且必须有真实坐标
	// （服务端 validateStep 要求 scene/x/y 均非 0），避免无意义跑腿与启动期报错。
	if len(mid) < 2 && giver.Scene != target.Scene && target.Scene != 0 &&
		target.X != 0 && target.Y != 0 {
		mid = append(mid, Step{Kind: "travel", Scene: target.Scene, X: target.X, Y: target.Y,
			Hint: "前往" + target.Name + "所在之地"})
	}
	out := make([]Step, 0, len(mid)+2)
	out = append(out, giverStep)
	out = append(out, mid...)
	out = append(out, finishStep)
	return out
}
