package handlers

import (
	"log"
	"time"

	"fs2server"
)

// handlers/shajie_ai.go —— 杀劫副本潜行玩法（设计方案 §5.4 / §5.5 + §9 A2/A3/A4/A5）。
//
// 客户端**没有**怪物 AI、视野与区域触发（Grep 无 area/trigger/仇恨逻辑），所以：
//   - 巡逻与视野全部由服务端计算，只能从 rpc_server_move(37) / 498 的落点判定；
//   - 刍狗是明雷怪：玩家落点进入视野即开战，并给全队记「未避开刍狗」（31026）；
//   - 刍狗被破坏后工匠出现，RepairSec 秒后把刍狗修好；玩家用 307 攻击指令可把
//     工匠秒杀（即死判定，计入 31027 所需计数）；
//   - 赶官兵要求处于乔装状态，且只对监斩区内的官兵生效；每次赶走记录 unix 秒，
//     供 31028（同一秒 3 个）与 31029（首尾 20 秒内）判定。
//
// 数据驱动：巡逻路径 / 视野 / 速度 / 工匠 / 监斩区全部来自 shajie_flow_data.json，
// Go 侧不写死副本名、任务 id 与任何坐标。

// stagePatrolState 是一只巡逻实体在队伍局内的运行状态（跨成员共享）。
type stagePatrolState struct {
	copyName    string
	quest       string
	key         string
	x, y        int32
	target      int   // 当前走向的路径点下标
	dir         int   // 往返方向（+1 / -1）
	alive       bool  // false = 已被破坏，等工匠修复
	engaged     bool  // 正与玩家战斗
	repairer    bool  // 工匠是否在场
	repairAt    int64 // 工匠修好刍狗的 unix 秒（0 = 无）
	lastFightAt int64 // 上次开战的 unix 秒（触发冷却，防止修好后被原地反复打）
}

// clock 取当前时间；测试可注入 f.now 固定时钟。
func (f *ShajieFlow) clock() time.Time {
	if f != nil && f.now != nil {
		return f.now()
	}
	return time.Now()
}

// chebyshev 是格坐标的切比雪夫距离（与 reach 区域、监斩区判定同口径）。
func chebyshev(ax, ay, bx, by int32) int32 {
	dx, dy := ax-bx, ay-by
	if dx < 0 {
		dx = -dx
	}
	if dy < 0 {
		dy = -dy
	}
	if dx > dy {
		return dx
	}
	return dy
}

// ensurePatrolStates 惰性初始化队伍局的巡逻状态（首次见到节点时按 path[0] 落位）。
func (f *ShajieFlow) ensurePatrolStates(key stageRunKey, copyName string, node fs2server.ShajieFlowNode) {
	if f == nil || len(node.Patrols) == 0 {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stagePatrol == nil {
		f.stagePatrol = map[stageRunKey]map[string]*stagePatrolState{}
	}
	m := f.stagePatrol[key]
	if m == nil {
		m = map[string]*stagePatrolState{}
		f.stagePatrol[key] = m
	}
	for _, p := range node.Patrols {
		if _, ok := m[p.Key]; ok {
			continue
		}
		m[p.Key] = &stagePatrolState{
			copyName: copyName, quest: node.Quest, key: p.Key,
			x: p.Path[0].X, y: p.Path[0].Y, target: 1, dir: 1, alive: true,
		}
	}
}

// patrolSnapshot 锁内拷贝某只巡逻实体的状态。
func (f *ShajieFlow) patrolSnapshot(key stageRunKey, patrolKey string) (stagePatrolState, bool) {
	if f == nil {
		return stagePatrolState{}, false
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	st := f.stagePatrol[key][patrolKey]
	if st == nil {
		return stagePatrolState{}, false
	}
	return *st, true
}

// updatePatrol 锁内修改某只巡逻实体的状态。
func (f *ShajieFlow) updatePatrol(key stageRunKey, patrolKey string, fn func(*stagePatrolState)) {
	if f == nil || fn == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if st := f.stagePatrol[key][patrolKey]; st != nil {
		fn(st)
	}
}

// patrolKeys 列出队伍局当前登记的全部巡逻实体 key（快照）。
func (f *ShajieFlow) patrolKeys(key stageRunKey) []string {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.stagePatrol[key]))
	for k := range f.stagePatrol[key] {
		out = append(out, k)
	}
	return out
}

// spawnPatrols 推送节点内未被破坏的刍狗与在场工匠，并记下推给该玩家的实体 id。
func (f *ShajieFlow) spawnPatrols(uid uint32, node fs2server.ShajieFlowNode, copyName string) {
	if f == nil || f.PushEntities == nil || len(node.Patrols) == 0 {
		return
	}
	scene := f.stageSceneOf(copyName)
	if scene == 0 {
		return
	}
	key := f.stageKeyOf(uid)
	f.ensurePatrolStates(key, copyName, node)
	ents := make([]fs2server.ShajieStageEntity, 0, len(node.Patrols))
	ids := make([]int32, 0, len(node.Patrols))
	for i, p := range node.Patrols {
		st, ok := f.patrolSnapshot(key, p.Key)
		if !ok {
			continue
		}
		if st.alive {
			id := fs2server.ShajieStagePatrolEntityID(scene, i)
			ents = append(ents, fs2server.ShajieStageEntity{
				ID: id, Name: p.Name, Title: p.Title, Icon: p.Icon, X: st.x, Y: st.y, NoMenu: true,
			})
			ids = append(ids, id)
		}
		if st.repairer && p.Repairer != nil {
			id := fs2server.ShajieStageRepairerEntityID(scene, i)
			ents = append(ents, fs2server.ShajieStageEntity{
				ID: id, Name: p.Repairer.Name, Title: p.Repairer.Title, Icon: p.Repairer.Icon,
				X: p.Repairer.X, Y: p.Repairer.Y,
				Action: fs2server.ShajieEntityKill, Say: p.Repairer.Say,
			})
			ids = append(ids, id)
		}
	}
	if len(ents) == 0 {
		return
	}
	log.Printf("shajie_ai: 推送巡逻实体 uid=%d quest=%s 实体=%d（%s）",
		uid, node.Quest, len(ents), copyName)
	f.PushEntities(uid, scene, ents)
	f.mu.Lock()
	if f.stageSpawned == nil {
		f.stageSpawned = map[uint32][]int32{}
	}
	f.stageSpawned[uid] = append(f.stageSpawned[uid], ids...)
	f.mu.Unlock()
}

// patrolFightCooldownSec 是同一只巡逻实体两次开战的最小间隔（秒）。
// 战斗失败/工匠修好后玩家往往还站在视野内，没有冷却会被原地反复拉战（真机
// 2026-12-05 实测「刍狗战斗一直不停触发」的根因之一）。
const patrolFightCooldownSec int64 = 8

// stageFightBusy 判断队伍局是否已有进行中的阶段战斗（含全队任一成员在真实战斗中）。
// 触发判定按**队伍局**互斥：队友各自触发的移动帧会开出并发战斗（真机 2026-12-05
// 实测：uid=100005 的战斗未结束时 uid=100003 又触发另一只），全队同进退才开战。
func (f *ShajieFlow) stageFightBusy(key stageRunKey) bool {
	if f == nil {
		return false
	}
	f.mu.Lock()
	busy := false
	for uid := range f.stageFight {
		if f.stageKeyOf(uid) == key {
			busy = true
			break
		}
	}
	f.mu.Unlock()
	if busy {
		return true
	}
	for _, m := range f.stageMembers(key) {
		if f.IsInBattle != nil && f.IsInBattle(m) {
			return true
		}
	}
	return false
}

// checkPatrolVision 判定玩家落点是否进入某只刍狗的视野；进入即开战（明雷怪）
// 并给全队记「未避开刍狗」。返回 true 表示本次落点触发了战斗。
//
// 触发前置（真机 2026-12-05 实测教训）：
//   - 队伍局互斥：任一成员战斗中 / 有未结算阶段战斗，不再触发；
//   - 同一只狗冷却 8 秒：战斗失败或工匠修好后玩家往往还在视野内，防止原地循环开战。
func (f *ShajieFlow) checkPatrolVision(uid uint32, node fs2server.ShajieFlowNode, copyName string, x, y int32) bool {
	if f == nil || len(node.Patrols) == 0 {
		return false
	}
	if f.IsInBattle != nil && f.IsInBattle(uid) {
		return false
	}
	if f.StartFight == nil {
		return false
	}
	key := f.stageKeyOf(uid)
	if f.stageFightBusy(key) {
		return false
	}
	scene := f.stageSceneOf(copyName)
	f.ensurePatrolStates(key, copyName, node)
	now := f.clock().Unix()
	// 真眼识破（玲珑塔）：被识破后的一段时间内巡逻看不见玩家。
	if f.patrolBlindUntil(key, node.Quest) > now {
		return false
	}
	for i, p := range node.Patrols {
		st, ok := f.patrolSnapshot(key, p.Key)
		if !ok || !st.alive || st.engaged {
			continue
		}
		if now-st.lastFightAt < patrolFightCooldownSec {
			continue
		}
		if chebyshev(x, y, st.x, st.y) > p.Vision {
			continue
		}
		f.markDogSpotted(key)
		f.updatePatrol(key, p.Key, func(s *stagePatrolState) {
			s.engaged = true
			s.lastFightAt = now
		})
		f.startPatrolFight(uid, copyName, node, p, i, scene)
		return true
	}
	return false
}

// blindPatrolsFor 让本队伍局某任务节点的巡逻实体失明 sec 秒（玲珑塔「真眼识破」）：
// 玩家用真眼戳穿其中一只娃娃后，大傀儡暂时看不见人，给补位/重新易容留出窗口。
// 失明是按「队伍局 + 任务节点」记的墙钟，不随成员进出战斗重置。
func (f *ShajieFlow) blindPatrolsFor(uid uint32, quest string, sec int32) {
	if f == nil || sec <= 0 || quest == "" {
		return
	}
	key := f.stageKeyOf(uid)
	until := f.clock().Unix() + int64(sec)
	f.mu.Lock()
	if f.patrolBlind == nil {
		f.patrolBlind = map[stageRunKey]map[string]int64{}
	}
	m := f.patrolBlind[key]
	if m == nil {
		m = map[string]int64{}
		f.patrolBlind[key] = m
	}
	if until > m[quest] {
		m[quest] = until
	}
	f.mu.Unlock()
}

// patrolBlindUntil 读某任务节点巡逻的失明截止时刻（0 = 不失明）。
func (f *ShajieFlow) patrolBlindUntil(key stageRunKey, quest string) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.patrolBlind[key][quest]
}

// markDogSpotted 给队伍局全员记「未避开刍狗」（31026 的判定数据）。
func (f *ShajieFlow) markDogSpotted(key stageRunKey) {
	for _, m := range f.stageMembers(key) {
		a := f.actorOf(m)
		if a == nil || a.State == nil || a.State.ShajieDogSpotted {
			continue
		}
		fs2server.SetShajieDogSpotted(a.State, true)
		f.persistState(m)
	}
}

// startPatrolFight 开一场明雷怪战斗（胜利才算把刍狗破坏）。
func (f *ShajieFlow) startPatrolFight(uid uint32, copyName string, node fs2server.ShajieFlowNode, p fs2server.ShajieFlowPatrol, idx int, scene int32) {
	uids := f.partyParticipants(uid)
	parts := make([]int32, 0, len(uids))
	for _, u := range uids {
		parts = append(parts, int32(u))
	}
	f.mu.Lock()
	if f.stageFight == nil {
		f.stageFight = map[uint32]stagePendingFight{}
	}
	f.stageFight[uid] = stagePendingFight{
		copyName: copyName, quest: node.Quest, patrolKey: p.Key, kind: stageFightPatrol,
	}
	f.mu.Unlock()
	if p.Say != "" && f.Say != nil {
		f.Say(uid, fs2server.ShajieStagePatrolEntityID(scene, idx), p.Say, 5)
	}
	// 编成优先级（数据驱动）：巡逻实体自己的 fight 编成 → 通用模板。
	// 玲珑塔「大傀儡」在 patrols[].fight 指向娃娃守护编成，明雷战才能带邪视锁人。
	opts := fs2server.FightOpts{}
	enemies, ok := fs2server.BuildShajieFightEnemiesForParty(f.Flow, copyName, p.Fight, f.currentDifficulty(uid), len(parts))
	if ok {
		winMode, phases := fs2server.BuildShajieFightOptions(f.Flow, copyName, p.Fight, f.currentDifficulty(uid))
		opts.WinMode, opts.Phases = winMode, phases
		opts.PanelDesc = fightPanelDesc(f.Flow, copyName, p.Fight)
		opts.ArrowDamage = fs2server.BuildShajieArrowDamage(f.Flow, copyName, p.Fight)
	} else {
		enemies = fs2server.BuildShajieEnemies(copyName, p.Enemy)
	}
	f.StartFight(uid, parts, enemies, opts)
	log.Printf("shajie_ai: 撞见巡逻实体开战 uid=%d copy=%q quest=%s patrol=%s", uid, copyName, node.Quest, p.Key)
}

// finishPatrolFight 结算一场巡逻实体战斗：胜利 → 刍狗被破坏（工匠出场）；
// 失败 → 解除交战状态，刍狗仍在，可无限重试。
func (f *ShajieFlow) finishPatrolFight(uid uint32, p stagePendingFight, win bool) {
	key := f.stageKeyOf(uid)
	if !win {
		f.updatePatrol(key, p.patrolKey, func(s *stagePatrolState) { s.engaged = false })
		return
	}
	node, _, ok := f.Flow.Node(p.copyName, p.quest)
	if !ok {
		return
	}
	patrol, idx, ok := node.PatrolByKey(p.patrolKey)
	if !ok {
		return
	}
	scene := f.stageSceneOf(p.copyName)
	dogID := fs2server.ShajieStagePatrolEntityID(scene, idx)
	now := f.clock().Unix()
	f.updatePatrol(key, p.patrolKey, func(s *stagePatrolState) {
		s.alive, s.engaged = false, false
		if patrol.Repairer != nil {
			s.repairer, s.repairAt = true, now+int64(patrol.Repairer.RepairSec)
		}
	})
	f.removeStageEntityForAll(key, dogID)
	if patrol.Repairer == nil {
		log.Printf("shajie_ai: 巡逻实体被破坏 uid=%d patrol=%s（无工匠，刍狗不再出现）", uid, p.patrolKey)
		return
	}
	repairerID := fs2server.ShajieStageRepairerEntityID(scene, idx)
	for _, m := range f.stageMembers(key) {
		f.PushEntities(m, scene, []fs2server.ShajieStageEntity{{
			ID: repairerID, Name: patrol.Repairer.Name, Title: patrol.Repairer.Title,
			Icon: patrol.Repairer.Icon, X: patrol.Repairer.X, Y: patrol.Repairer.Y,
			Action: fs2server.ShajieEntityKill, Say: patrol.Repairer.Say,
		}})
		f.mu.Lock()
		f.stageSpawned[m] = append(f.stageSpawned[m], repairerID)
		f.mu.Unlock()
	}
	log.Printf("shajie_ai: 巡逻实体被破坏 uid=%d patrol=%s，工匠 %s 出场（%d 秒后修复）",
		uid, p.patrolKey, patrol.Repairer.Key, patrol.Repairer.RepairSec)
}

// removeStageEntityForAll 给队伍局全员撤掉一个动态实体（41 del_char + 菜单注销）。
func (f *ShajieFlow) removeStageEntityForAll(key stageRunKey, entityID int32) {
	for _, m := range f.stageMembers(key) {
		if f.RemoveEntities != nil {
			f.RemoveEntities(m, []int32{entityID})
		}
		f.mu.Lock()
		if ids := f.stageSpawned[m]; len(ids) > 0 {
			rest := make([]int32, 0, len(ids))
			for _, id := range ids {
				if id != entityID {
					rest = append(rest, id)
				}
			}
			f.stageSpawned[m] = rest
		}
		f.mu.Unlock()
	}
}

// repairerByID 按实体 id 反查节点内的工匠与其巡逻下标。
func (f *ShajieFlow) repairerByID(node fs2server.ShajieFlowNode, scene, entityID int32) (fs2server.ShajieFlowPatrol, int, bool) {
	for i, p := range node.Patrols {
		if p.Repairer != nil && fs2server.ShajieStageRepairerEntityID(scene, i) == entityID {
			return p, i, true
		}
	}
	return fs2server.ShajieFlowPatrol{}, -1, false
}

// killRepairer 处理 307 攻击指令打在工匠身上：即死判定并计数（§5.4 + §9 A3）。
// 计数按队伍局全队共享（与「未避开刍狗」「赶走时间戳」同口径）。
//
// 工匠被秒杀后**刍狗仍会自行恢复**（保留 repairAt 计时）：刍狗恢复后可再次被破坏，
// 工匠随之重新出场——这是 31027「秒杀 7 个工匠」可达的前提（用户 2026-12-05 拍板
// 工匠可重复出场；配置里只有 3 只刍狗带工匠，不重复出场最多只能杀 3 个）。
func (f *ShajieFlow) killRepairer(uid uint32, node fs2server.ShajieFlowNode, copyName string, entityID int32) bool {
	scene := f.stageSceneOf(copyName)
	p, _, ok := f.repairerByID(node, scene, entityID)
	if !ok {
		return false
	}
	key := f.stageKeyOf(uid)
	st, ok := f.patrolSnapshot(key, p.Key)
	if !ok || !st.repairer {
		return false
	}
	// 只撤工匠实体；repairAt 保留，刍狗到点自行恢复（tickPatrol 里不再要求工匠在场）。
	f.updatePatrol(key, p.Key, func(s *stagePatrolState) { s.repairer = false })
	members := f.stageMembers(key)
	for _, m := range members {
		if a := f.actorOf(m); a != nil && a.State != nil {
			fs2server.IncShajieCraftKills(a.State)
		}
	}
	if p.Repairer.Say != "" && f.Say != nil {
		f.Say(uid, entityID, p.Repairer.Say, 5)
	}
	f.removeStageEntityForAll(key, entityID)
	for _, m := range members {
		f.persistState(m)
	}
	log.Printf("shajie_ai: 307 秒杀工匠 uid=%d patrol=%s repairer=%s（全队计数）", uid, p.Key, p.Repairer.Key)
	return true
}

// PatrolTick 每秒推进一次巡逻与工匠修复（由 main.go 起 ticker 调用）。
func (f *ShajieFlow) PatrolTick() {
	if f == nil {
		return
	}
	f.patrolTick(f.clock().Unix())
}

// patrolTick 是 PatrolTick 的可控时钟版本（测试直接注入 unix 秒）。
func (f *ShajieFlow) patrolTick(now int64) {
	if f == nil || f.Flow == nil {
		return
	}
	f.mu.Lock()
	keys := make([]stageRunKey, 0, len(f.stagePatrol))
	for k := range f.stagePatrol {
		keys = append(keys, k)
	}
	f.mu.Unlock()
	for _, key := range keys {
		// 队伍局已无在副本成员（全员退本/掉线）：丢弃巡逻状态，避免跨局残留与泄漏。
		if len(f.stageMembers(key)) == 0 {
			f.mu.Lock()
			delete(f.stagePatrol, key)
			f.mu.Unlock()
			f.clearGuard(key)
			continue
		}
		for _, patrolKey := range f.patrolKeys(key) {
			f.tickPatrol(key, patrolKey, now)
		}
	}
	// 守卫倒计时（官方 2011-05 玩法口径）：到点触发守卫战。
	f.checkGuardTick(now)
	// item_use 每秒玩法：幻化倒计时、掘土龟危险区、蚌精修复。
	f.tickItemUse(now)
}

// tickPatrol 推进一只巡逻实体：工匠到点修复，或沿路径走一步并复查视野。
func (f *ShajieFlow) tickPatrol(key stageRunKey, patrolKey string, now int64) {
	st, ok := f.patrolSnapshot(key, patrolKey)
	if !ok {
		return
	}
	node, _, ok := f.Flow.Node(st.copyName, st.quest)
	if !ok {
		return
	}
	p, idx, ok := node.PatrolByKey(patrolKey)
	if !ok {
		return
	}
	scene := f.stageSceneOf(st.copyName)
	dogID := fs2server.ShajieStagePatrolEntityID(scene, idx)

	// 到点修复：刍狗修好回原位。工匠可能已被秒杀（repairer=false）——此时刍狗
	// 自行恢复，不再撤工匠实体（它早已撤掉）。
	if st.repairAt > 0 && now >= st.repairAt {
		f.updatePatrol(key, patrolKey, func(s *stagePatrolState) {
			s.repairer, s.repairAt = false, 0
			s.alive, s.engaged = true, false
			s.x, s.y = p.Path[0].X, p.Path[0].Y
			s.target, s.dir = 1, 1
		})
		if st.repairer {
			f.removeStageEntityForAll(key, fs2server.ShajieStageRepairerEntityID(scene, idx))
		}
		for _, m := range f.stageMembers(key) {
			f.PushEntities(m, scene, []fs2server.ShajieStageEntity{{
				ID: dogID, Name: p.Name, Title: p.Title, Icon: p.Icon,
				X: p.Path[0].X, Y: p.Path[0].Y, NoMenu: true,
			}})
			f.mu.Lock()
			f.stageSpawned[m] = append(f.stageSpawned[m], dogID)
			f.mu.Unlock()
		}
		log.Printf("shajie_ai: 工匠修好刍狗 patrol=%s", patrolKey)
		return
	}
	if !st.alive || st.engaged {
		return
	}
	// 沿路径走一步（每轴最多 speed 格，切比雪夫口径）。
	tx, ty := p.Path[st.target].X, p.Path[st.target].Y
	nx, ny := st.x, st.y
	if d := tx - nx; d != 0 {
		step := p.Speed
		if step > absI32(d) {
			step = absI32(d)
		}
		nx += signI32(d) * step
	}
	if d := ty - ny; d != 0 {
		step := p.Speed
		if step > absI32(d) {
			step = absI32(d)
		}
		ny += signI32(d) * step
	}
	nextTarget, nextDir := st.target, st.dir
	if nx == tx && ny == ty {
		next := st.target + st.dir
		if next < 0 || next >= len(p.Path) {
			nextDir = -st.dir
			next = st.target + nextDir
		}
		nextTarget = next
	}
	f.updatePatrol(key, patrolKey, func(s *stagePatrolState) {
		s.x, s.y = nx, ny
		s.target, s.dir = nextTarget, nextDir
	})
	if nx == st.x && ny == st.y {
		return
	}
	if f.MoveEntity != nil {
		for _, m := range f.stageMembers(key) {
			f.MoveEntity(m, dogID, st.x, st.y, nx, ny)
		}
	}
	// 刍狗走到玩家身上同样算进入视野。
	for _, m := range f.stageMembers(key) {
		a := f.actorOf(m)
		if a == nil || a.State == nil || a.State.SceneID != scene {
			continue
		}
		if f.checkPatrolVision(m, node, st.copyName, a.State.PosX, a.State.PosY) {
			return
		}
	}
}

// recordDrive 记录一次赶官兵：全队追加赶走时间戳，并发一帧「逃出监斩区」的移动表现。
// 时间戳是 31028（同一秒 3 个不同官兵）与 31029（首个起 20 秒内全部）的判定数据。
func (f *ShajieFlow) recordDrive(key stageRunKey, node fs2server.ShajieFlowNode, ent fs2server.ShajieFlowEntity, entityID int32) {
	now := f.clock().Unix()
	members := f.stageMembers(key)
	for _, m := range members {
		if a := f.actorOf(m); a != nil && a.State != nil {
			fs2server.AppendShajieDriveTime(a.State, now)
		}
	}
	if node.Zone != nil && f.MoveEntity != nil {
		tx, ty := fleePoint(*node.Zone, ent.X, ent.Y)
		for _, m := range members {
			f.MoveEntity(m, entityID, ent.X, ent.Y, tx, ty)
		}
	}
	for _, m := range members {
		f.persistState(m)
	}
}

// fleePoint 按监斩区推算官兵被赶走时的逃窜落点：从区域中心沿实体方向推到区域外
// 4 格。不另立权威坐标（§9 A4 只批了区域中心与半径）。
func fleePoint(zone fs2server.ShajieFlowZone, x, y int32) (int32, int32) {
	sx, sy := signI32(x-zone.X), signI32(y-zone.Y)
	if sx == 0 && sy == 0 {
		sx = 1
	}
	reach := zone.Radius + 4
	out := func(v int32) int32 {
		if v < 0 {
			return 0
		}
		if v > 999 {
			return 999
		}
		return v
	}
	return out(zone.X + sx*reach), out(zone.Y + sy*reach)
}

func absI32(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}

func signI32(v int32) int32 {
	switch {
	case v > 0:
		return 1
	case v < 0:
		return -1
	default:
		return 0
	}
}
