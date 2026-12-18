package fs2server

import (
	"fmt"
	"time"
)

// fight_bubble.go —— 战斗内头顶喊话（设计 §13 提示系统）。
//
// 东海三场 BOSS 战的骨架是「机制」，而机制必须被玩家**看见**才算数：器魂在给谁
// 加成、70% 之后刀从哪来、40% 之后治疗为什么突然不灵——这些只能由单位本人在头顶
// 喊出来（389 rpc_client_npc_say）。只改数值不喊话，玩家看到的就只是「血条在跳、
// 人莫名变硬」，机制等于不存在。
//
// 去重是硬要求：每个单位的每类事件（开场 / 每个血量档 / 死亡）全场只喊一次。
// 血量档在回合末按「当前 hp/maxhp ≤ 档位」判定，一次暴跌跨两档时会连带补喊，
// 因此必须按 (单位, 档位) 记账，不能只看「有没有喊过」。

// battleBubbleSec 单条喊话在客户端头顶停留的秒数（BOSS 台词偏长，给足 4 秒）。
const battleBubbleSec int32 = 4

// bubbleItem 一条待喊话：谁喊、喊什么。
type bubbleItem struct {
	ID   int32
	Text string
}

// bubbleOnce 记一次事件，返回 true 表示这是本场第一次触发。
// BattleState 零值（手工构图的测试）下惰性建表，无需额外初始化。
func (fs *BattleState) bubbleOnce(key string) bool {
	fs.bubbleMu.Lock()
	defer fs.bubbleMu.Unlock()
	if fs.bubbleSaid == nil {
		fs.bubbleSaid = map[string]bool{}
	}
	if fs.bubbleSaid[key] {
		return false
	}
	fs.bubbleSaid[key] = true
	return true
}

// sendBubbles 广播一组喊话：首条立即发，其余在后台按 0.8s 错开，
// 避免后一条把前一条直接盖掉（与 SendBattleSays 同款节奏）。
// 参战者集合在起 goroutine 前快照，防止与战斗会话变更竞态。
func (svc *FightService) sendBubbles(fs *BattleState, items []bubbleItem) {
	if fs == nil || len(items) == 0 {
		return
	}
	sessions := fs.sessionsSnapshot()
	if len(sessions) == 0 {
		return
	}
	uids := make([]uint32, 0, len(sessions))
	for uid := range sessions {
		uids = append(uids, uid)
	}
	first := items[0]
	for _, uid := range uids {
		svc.Shajie().SendBattleSay(uid, first.ID, first.Text, battleBubbleSec)
	}
	if len(items) == 1 {
		return
	}
	rest := append([]bubbleItem(nil), items[1:]...)
	go func() {
		for i, it := range rest {
			time.Sleep(time.Duration(i+1) * battleSayGap)
			for _, uid := range uids {
				svc.Shajie().SendBattleSay(uid, it.ID, it.Text, battleBubbleSec)
			}
		}
	}()
}

// fireBattleOpenBubbles 开战喊话：编成里配了 bubble 的单位各喊一句（按编成顺序，
// 主怪放第一位喊，因为编成数据里 BOSS 通常第一个给）。
func (svc *FightService) fireBattleOpenBubbles(fs *BattleState) {
	if fs == nil {
		return
	}
	var items []bubbleItem
	for _, e := range fs.Enemies {
		if e == nil || e.Bubble == "" || e.HP <= 0 {
			continue
		}
		if !fs.bubbleOnce(fmt.Sprintf("open:%d", e.ID)) {
			continue
		}
		items = append(items, bubbleItem{ID: e.ID, Text: e.Bubble})
	}
	svc.sendBubbles(fs, items)
}

// fireSpawnBubbles 阶段增援登场喊话：新单位各喊一句（「奉三太子令，取尔等首级！」
// 「毒染碧波，碰者皆腐！」）。与开场喊话分开记账（spawn:<id>），因为同一单位
// 既可能在开战就在场，也可能中途才被补进来。
func (svc *FightService) fireSpawnBubbles(fs *BattleState, ids []int32) {
	if fs == nil || len(ids) == 0 {
		return
	}
	var items []bubbleItem
	for _, id := range ids {
		e := fs.enemyByID(id)
		if e == nil || e.Bubble == "" {
			continue
		}
		if !fs.bubbleOnce(fmt.Sprintf("spawn:%d", id)) {
			continue
		}
		items = append(items, bubbleItem{ID: id, Text: e.Bubble})
	}
	svc.sendBubbles(fs, items)
}

// firePhaseBubble 阶段喊话：BOSS 血量跌破 phases[].hp_ratio 时的台词（「龙鳞已开！
// 刀来——三将出阵！」）。喊话者是 BOSS 本人；若 BOSS 已不在场（被变身替换），
// 退到本阶段第一个增援单位，保证机制提示不丢。
func (svc *FightService) firePhaseBubble(fs *BattleState, idx int, spec FightPhaseSpec) {
	if fs == nil || spec.Bubble == "" {
		return
	}
	key := fmt.Sprintf("phase:%d", idx)
	if !fs.bubbleOnce(key) {
		return
	}
	who := int32(0)
	for _, e := range fs.Enemies {
		if e != nil && e.IsBoss && e.HP > 0 {
			who = e.ID
			break
		}
	}
	if who == 0 {
		for _, u := range spec.Units {
			if u != nil {
				who = u.ID
				break
			}
		}
	}
	if who == 0 {
		return
	}
	svc.sendBubbles(fs, []bubbleItem{{ID: who, Text: spec.Bubble}})
}

// fireDeathBubbles 死亡喊话：本批死亡里有配 death_bubble 的单位各喊一句
// （「哪吒小儿……你赢了……」「碎！」）。
func (svc *FightService) fireDeathBubbles(fs *BattleState, died []int32) {
	if fs == nil || len(died) == 0 {
		return
	}
	var items []bubbleItem
	for _, id := range died {
		e := fs.enemyByID(id)
		if e == nil || e.DeathBubble == "" {
			continue
		}
		if !fs.bubbleOnce(fmt.Sprintf("die:%d", id)) {
			continue
		}
		items = append(items, bubbleItem{ID: id, Text: e.DeathBubble})
	}
	// 同伴阵亡：存活的 BOSS 若配了 rally_bubble，看到自己人倒下就喊一次
	// （「少了半边翅膀，也要拖你们下水！」「……护我之物，竟碎了。」）。
	// 只认「其他单位」——自己死的时候不该给自己配台词。
	for _, e := range fs.Enemies {
		if e == nil || e.HP <= 0 || e.RallyBubble == "" {
			continue
		}
		other := false
		for _, id := range died {
			if id != e.ID {
				other = true
				break
			}
		}
		if !other || !fs.bubbleOnce(fmt.Sprintf("rally:%d", e.ID)) {
			continue
		}
		items = append(items, bubbleItem{ID: e.ID, Text: e.RallyBubble})
	}
	svc.sendBubbles(fs, items)
}

// tickBubbles 回合末血量档喊话。判定口径是「当前比例是否已跌破档位」，不是
// 「本回合是否跨档」——一次被打掉 60% 会连同 70%/40% 两档一起补喊，玩家才不会
// 漏掉中间那句提示。已喊过的档不会重喊。
func (svc *FightService) tickBubbles(fs *BattleState) {
	if fs == nil {
		return
	}
	var items []bubbleItem
	for _, e := range fs.Enemies {
		if e == nil || e.HP <= 0 || e.MaxHP <= 0 || len(e.HPBubble) == 0 {
			continue
		}
		cur := float64(e.HP) / float64(e.MaxHP)
		for _, b := range e.HPBubble {
			if b.Text == "" || cur > b.Pct {
				continue
			}
			if !fs.bubbleOnce(fmt.Sprintf("hp:%d:%.2f", e.ID, b.Pct)) {
				continue
			}
			items = append(items, bubbleItem{ID: e.ID, Text: b.Text})
		}
	}
	svc.sendBubbles(fs, items)
}
