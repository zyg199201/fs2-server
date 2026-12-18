package fs2server

import (
	"fmt"
	equipcfg "fs2server/internal/equip"
	proto "fs2server/internal/protocol"
	"log"
	"time"
)

// shajie_entities.go —— 杀劫副本内动态实体的生成 / 广播 / 删除（根包侧）。
//
// 为什么在根包：实体推送要摸 session（sendPacket / lookupSession），handlers 包
// 拿不到；与 shajie_bridge.go 的 PushShajieTempExitNPCAt 同款薄包装。
//
// 实体 id 段：复用 NPCEntityID(scene, index) 规则，index 从 900 起，
// 避开 npcs.json 的真实 NPC 序号与临时离开入口（999）。
// 同一节点内实体的 id 由下标决定，跨成员一致，菜单表（menuTable）可全局登记。
//
// 三组 id 段互不重叠（每组上限 ShajieStageGroupMaxCount，启动期由数据层校验）：
//   - 900+：任务节点的交互实体；
//   - 930+：巡逻实体（刍狗）；
//   - 960+：修狗工匠；
//   - 984+：item_use 节点内有形的修复者（玲珑塔裂隙萤火）。

// 动态实体在场景内的起始序号。
const (
	shajieStageEntityIndexBase       = 900
	shajieStagePatrolIndexBase       = 930
	shajieStageRepairerIndexBase     = 960
	shajieStageItemRepairerIndexBase = 984
)

// ShajieStageGroupMaxCount 是每组动态实体的数量上限：保证三组 id 段互不重叠，
// 且全部落在临时离开入口（999）之前。
//
// 2026-12-05：午门法场 M006 需要额外一个「点击乔装」的白眼娘实体（20 官兵 + 1 = 21），
// 由 20 提到 24：按人段 5×24 = 120（100~219），节点段 900~923，均不与巡逻 930 冲突。
const ShajieStageGroupMaxCount = 24

// ShajieStageEntityID 返回副本场景内第 index 个节点交互实体的实体 id。
func ShajieStageEntityID(sceneID int32, index int) int32 {
	return NPCEntityID(sceneID, shajieStageEntityIndexBase+index)
}

// ShajieStagePatrolEntityID 返回副本场景内第 index 个巡逻实体的实体 id。
func ShajieStagePatrolEntityID(sceneID int32, index int) int32 {
	return NPCEntityID(sceneID, shajieStagePatrolIndexBase+index)
}

// ShajieStageRepairerEntityID 返回副本场景内第 index 个工匠实体的实体 id。
func ShajieStageRepairerEntityID(sceneID int32, index int) int32 {
	return NPCEntityID(sceneID, shajieStageRepairerIndexBase+index)
}

// ShajieStageItemRepairerEntityID 返回 item_use 节点内第 index 个有形修复者
// （玲珑塔裂隙萤火）的实体 id。984~997 段，最多 14 只。
func ShajieStageItemRepairerEntityID(sceneID int32, index int) int32 {
	return NPCEntityID(sceneID, shajieStageItemRepairerIndexBase+index)
}

// 按人派生的动态实体 id 段（A9 / A17）。
//
// 【为什么需要】
// item_use 节点的**作用点是按人独立**的（A9：珍珠点每人有自己的一组；
// A17：实体 id 必须按人派生，否则多人同场景撞 id）。
// 既有三段（900/930/960）都是「场景+下标」派生 —— 同一场景内所有玩家拿到**同一个 id**
// 的实体。用于 item_use 就会出问题：玩家 A 挖空珍珠点后实体被撤掉，
// 玩家 B 还没挖就点不到了 → 队友卡链。
//
// 【方案】
// index = 个人槽位基址 + 节点内实体下标。个人槽位由**队伍局内稳定分配的 slot** 决定
// （slot 分配见 handlers.ShajieFlow.stageSlotOf），slot → index 的映射固定，
// 因此同一个玩家在同一副本局里拿到的 id 恒定（重登可恢复）。
//
// 段位布局（每场景 index 空间 0~999）：
//   - 100 + slot*20 + subIndex：按人实体（slot 0~4，每槽 20 个下标）→ 100~199；
//   - 900~929：节点交互实体；930~959：巡逻；960~989：工匠；999：临时离开入口。
//
// 各段互不重叠。
const (
	// ShajiePerPlayerSlotCount 是一局里最多几个按人槽位（5 人队）。
	ShajiePerPlayerSlotCount = 5
	// ShajiePerPlayerIndexBase 是按人实体的 index 起点。
	ShajiePerPlayerIndexBase = 100
	// ShajiePerPlayerSlotStride 是每个槽位占用的 index 跨度。
	ShajiePerPlayerSlotStride = ShajieStageGroupMaxCount
)

// ShajiePerPlayerEntityID 返回副本场景内「slot 号玩家的第 index 个按人实体」的 id。
// slot 超出上限时按最后一个槽位处理（不会 panic，也不会撞 900+ 段）。
func ShajiePerPlayerEntityID(sceneID int32, slot int, index int) int32 {
	if slot < 0 {
		slot = 0
	}
	if slot >= ShajiePerPlayerSlotCount {
		slot = ShajiePerPlayerSlotCount - 1
	}
	if index < 0 {
		index = 0
	}
	if index >= ShajiePerPlayerSlotStride {
		index = ShajiePerPlayerSlotStride - 1
	}
	return NPCEntityID(sceneID, ShajiePerPlayerIndexBase+slot*ShajiePerPlayerSlotStride+index)
}

// ShajieStageEntity 是一条待推送的副本内动态实体。
type ShajieStageEntity struct {
	ID     int32
	Name   string
	Title  string
	Icon   int32
	X, Y   int32
	Action string // talk / fight / kill / drive / teleport（见 shajie_flow_data.go 常量）
	Say    string // 处理完成后的权威台词（可为空）
	// MenuLabel 菜单文案（数据驱动，官方口径「点击对话解救线人」这类语义）。
	// 空 = 按 Action 默认（talk→说说话 / fight→挑战 / kill→攻击 / drive→驱赶）。
	MenuLabel string
	// NoMenu：只显示不挂菜单（巡逻刍狗是明雷怪，只能靠走进视野触发开战）。
	NoMenu bool
}

// stageEntityMenu 按交互方式生成菜单；第一项是处理动作，第二项固定「算了」。
func stageEntityMenu(e ShajieStageEntity) NPCMenu {
	label := "说说话"
	switch e.Action {
	case ShajieEntityFight:
		label = "挑战"
	case ShajieEntityKill:
		label = "攻击"
	case ShajieEntityDrive:
		label = "驱赶"
	case ShajieEntityTeleport:
		label = "传送"
	}
	if e.MenuLabel != "" {
		label = e.MenuLabel
	}
	m := NPCMenu{NPCID: e.ID, Name: e.Name, Icon: e.Icon}
	m.Title = "要" + label + "「" + e.Name + "」吗？"
	m.Options = []MenuOption{
		{Type: "text", Text: label, State: 0},
		{Type: "text", Text: "算了", State: 0},
	}
	m.Actions = []MenuAction{
		{Kind: "shajie_stage_entity", Args: []interface{}{e.ID, e.Action}},
		{Kind: "nothing"},
	}
	return m
}

// PushShajieStageEntities 给 uid 推一批副本内动态实体并登记菜单。
// 推送顺序与静态 NPC 一致：290 player_detail（建 icon 缓存）→ 16 add_npc
// → 82 player_info → 21 名字色。ids 为 0 的实体跳过。
func (svc *ShajieService) PushShajieStageEntities(uid uint32, sceneID int32, ents []ShajieStageEntity) {
	if svc.Server == nil || len(ents) == 0 {
		return
	}
	sess := svc.lookupSession(uid)
	if sess == nil {
		return
	}
	for _, e := range ents {
		if e.ID == 0 {
			continue
		}
		svc.sendPacket(sess, BuildPlayerDetail(e.ID, e.Icon, PlayerDetailVersion, 1, e.Name, e.Title, "", 1, 1))
		svc.sendPacket(sess, BuildAddNPC(e.ID, e.Icon, e.Name, e.X, e.Y, e.Title, NpcDirFor(sess, e.X, e.Y)))
		svc.sendPacket(sess, BuildPlayerInfoFull(e.ID, 0, e.Title, e.Name, 0))
		svc.sendPacket(sess, BuildNameTitleColor(e.ID, npcNameColorDefault))
		if e.NoMenu {
			continue
		}
		menu := stageEntityMenu(e)
		menuMu.Lock()
		menuTable[e.ID] = menu
		menuMu.Unlock()
	}
}

// MoveShajieStageEntity 给 uid 推一帧 30 rpc_client_move，让副本内动态实体移动
// （巡逻刍狗 / 被赶跑的官兵）。坐标是格坐标，包内按 (x<<16)|y 打包。
func (svc *ShajieService) MoveShajieStageEntity(uid uint32, id, fromX, fromY, toX, toY int32) {
	if svc.Server == nil || id == 0 {
		return
	}
	sess := svc.lookupSession(uid)
	if sess == nil {
		return
	}
	p := u32LE(30)
	p = append(p, i32LE(id)...)
	p = append(p, i32LE(packPos(fromX, fromY))...)
	p = append(p, i32LE(packPos(toX, toY))...)
	svc.sendPacket(sess, p)
}

// RebuildShajiePlayerIcon 乔装变身的外形重建（设计方案 §5.3）：
// del_char(41) + player_detail(290) + add_player(17) 换 icon 重建**同一 id**。
//
// 客户端能否重建同一 id 属 C++ 行为，Lua 侧无法验证：是否启用由数据字段
// shajie_flow_data.json 的 disguise.rebuild 控制；真机验证不通过时把该字段置
// false 即降级为纯逻辑层乔装（PlayerState.ShajieDisguise + 389 喊话），Go 侧零改动。
//
// 顺序对齐登录进场（sceneReenterPackets）：41 → 290 → [600ms 建缓存] → 17 →
// 284(rebind) → 82；同场景其他人同步收 41 + 290 + 17 + 82。
func (svc *ShajieService) RebuildShajiePlayerIcon(uid uint32, icon int32) {
	if svc.Server == nil || uid == 0 || icon == 0 {
		return
	}
	sess := svc.lookupSession(uid)
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	st := sess.actor.State
	grade := int32(st.Level)
	if grade == 0 {
		grade = 1
	}
	name := st.Name
	if name == "" {
		name = fmt.Sprintf("hero%d", st.UID)
	}
	// layout=icon：客户端把 284 的 layout 存为 iResid，story selfid 头像按它取
	// photo_new/256/<iResid>.fsi；传 0 → 256/0.fsi 不存在 → 头像白块。
	heroProp := BuildHeroProp(int32(uid), name, icon, icon, grade, st.Title, st.Faction,
		int32(st.Cash), int32(st.Yuanbao), 0, equipcfg.EquipVersionValue())
	first := [][]byte{
		buildDelCharPacketByID(int32(uid)),
		BuildPlayerDetail(int32(uid), icon, PlayerDetailVersion, grade, name, st.Title, st.Faction,
			st.School, int32(st.JIngjie)),
	}
	second := [][]byte{
		BuildAddPlayer(int32(uid), icon, packPos(st.PosX, st.PosY), 1),
		heroProp, // rebind：set_control_char_id 才真正生效
		BuildPlayerInfo(int32(uid), name),
	}
	// 同场景其他人：先撤旧实体再按新 icon 重建（占位详情 version=0，见 scene.go）。
	if svc.World != nil {
		if sc := svc.World.SceneOf(uid); sc != nil {
			others := [][]byte{
				buildDelCharPacketByID(int32(uid)),
				BuildPlayerDetail(int32(uid), icon, 0, 1, name, "", "", 0, 1),
				BuildAddPlayer(int32(uid), icon, packPos(st.PosX, st.PosY), 1),
				BuildPlayerInfo(int32(uid), name),
			}
			for _, pkt := range others {
				sc.Broadcast(nil, uid, pkt)
			}
		}
	}
	go func() {
		for _, p := range first {
			svc.sendPacket(sess, p)
		}
		// 客户端建 player_prop_cache 需要时间（与登录同口径 600ms），
		// 否则 add_player 找不到 icon 映射会生成不可见实体。
		time.Sleep(600 * time.Millisecond)
		for _, p := range second {
			svc.sendPacket(sess, p)
		}
	}()
}

// RemoveShajieStageEntities 给 uid 删除一批动态实体（41 del_char + 菜单注销）。
func (svc *ShajieService) RemoveShajieStageEntities(uid uint32, ids []int32) {
	if svc.Server == nil || len(ids) == 0 {
		return
	}
	sess := svc.lookupSession(uid)
	for _, id := range ids {
		if id == 0 {
			continue
		}
		if sess != nil {
			svc.sendPacket(sess, buildDelCharPacketByID(id))
		}
		RemoveNPCMenu(id)
	}
}

// SendShajieStageSay 给 uid 发 389 rpc_client_npc_say（实体头顶喊话）。
// wire 3 值：npc_id / message / sec（rpc.cfg 389 arg_count=4，首个声明参不上线）。
func (svc *ShajieService) SendShajieStageSay(uid uint32, npcID int32, msg string, sec int32) {
	if svc.Server == nil || svc.RpcCfg == nil || msg == "" {
		return
	}
	sess := svc.lookupSession(uid)
	if sess == nil {
		return
	}
	fi := svc.RpcCfg.ByName("rpc_client_npc_say")
	if fi == nil {
		log.Printf("shajie_entities: rpc.cfg 缺 rpc_client_npc_say")
		return
	}
	pak, err := proto.PackCall(svc.RpcCfg, fi.ID, []interface{}{npcID, msg, sec})
	if err != nil {
		log.Printf("shajie_entities: 389 打包失败 uid=%d npc=%d: %v", uid, npcID, err)
		return
	}
	svc.sendPacket(sess, pak.Bytes())
}

// SendBattleSay 战斗内头顶喊话（设计 §7.1）：复用 389 rpc_client_npc_say，
// npcID 传战斗 fighter_id，客户端在该单位头顶显示文本 sec 秒。
func (svc *ShajieService) SendBattleSay(uid uint32, fighterID int32, msg string, sec int32) {
	svc.SendShajieStageSay(uid, fighterID, msg, sec)
}

// battleSayGap 多条喊话之间的错开间隔（设计 §7.1）。
const battleSayGap = 800 * time.Millisecond

// SendBattleSayAll 向战斗内全部在线参战者广播一条头顶喊话（单人不特殊化）。
func (svc *ShajieService) SendBattleSayAll(fs *BattleState, fighterID int32, msg string, sec int32) {
	if fs == nil || msg == "" {
		return
	}
	for uid := range fs.sessionsSnapshot() {
		svc.SendBattleSay(uid, fighterID, msg, sec)
	}
}

// SendBattleSays 依次发送多条头顶喊话：首条立即发，其余在后台按 0.8s 错开，
// 避免后一条盖掉前一条。参与者集合在进入后台前快照，避免与战斗会话变更竞态。
func (svc *ShajieService) SendBattleSays(fs *BattleState, fighterID int32, msgs []string, sec int32) {
	if fs == nil || len(msgs) == 0 {
		return
	}
	sessions := fs.sessionsSnapshot()
	uids := make([]uint32, 0, len(sessions))
	for uid := range sessions {
		uids = append(uids, uid)
	}
	for _, uid := range uids {
		svc.SendBattleSay(uid, fighterID, msgs[0], sec)
	}
	if len(msgs) == 1 {
		return
	}
	rest := append([]string(nil), msgs[1:]...)
	go func() {
		for i, msg := range rest {
			time.Sleep(time.Duration(i+1) * battleSayGap)
			for _, uid := range uids {
				svc.SendBattleSay(uid, fighterID, msg, sec)
			}
		}
	}()
}

// SetShajieShortcutItems 用 620 rpc_client_shortcut **整体替换**快捷栏（先清空再填充）。
//
// 【与背包的先后关系】
// 客户端快捷栏点击走 find_least_item_id_by_type，**物品必须已在背包**，
// 否则弹「物品数量不足!」且 383 根本不发 —— 所以调用方必须先发道具进背包。
//
// 【为什么用 620 而不是 292】
// 292（shortcut_add_item）只会往**空格子**里追加，不会清掉上一个节点的道具；
// 东海要求「先清空快捷栏，再填充快捷栏」，所以改走 620 rpc_client_shortcut：
// 客户端 import(index=0) 会先 clear 普通页、再按 list 重建（前两格被 lock_sepecial
// 固定占用，道具从第 3 格开始放）。
func (svc *ShajieService) SetShajieShortcutItems(uid uint32, types []string) {
	if svc.Server == nil || svc.RpcCfg == nil {
		return
	}
	sess := svc.lookupSession(uid)
	if sess == nil {
		return
	}
	fi := svc.RpcCfg.ByName("rpc_client_shortcut")
	if fi == nil {
		log.Printf("shajie: rpc.cfg 缺 rpc_client_shortcut")
		return
	}
	list := make([]interface{}, 0, len(types))
	for i, t := range types {
		if t == "" {
			continue
		}
		list = append(list, map[string]interface{}{
			"index": int32(i + 3),
			"link":  "i," + t,
		})
	}
	send := func(items []interface{}) bool {
		pak, err := proto.PackCall(svc.RpcCfg, fi.ID, []interface{}{int32(0), items})
		if err != nil {
			log.Printf("shajie: 620 打包失败 uid=%d: %v", uid, err)
			return false
		}
		svc.sendPacket(sess, pak.Bytes())
		return true
	}
	// 先发一帧空列表清空快捷栏，再发实际列表填充（用户明确要求「先清空再填充」）。
	if !send([]interface{}{}) {
		return
	}
	if len(list) > 0 {
		send(list)
	}
}

// SetShajieCharAlpha 给 viewer 下发 764 char_alpha_prop，设置 charUID 的角色透明度。
//
// 东海入土用 alpha=0 隐藏模型、保留脚下阴影；出土恢复 255。
// 【为什么不用 771 char_show】show(false) 会把阴影一起隐藏，不符合「只留阴影」口径。
func (svc *ShajieService) SetShajieCharAlpha(viewerUID, charUID uint32, alpha int32) {
	if svc.Server == nil || svc.RpcCfg == nil {
		return
	}
	sess := svc.lookupSession(viewerUID)
	if sess == nil {
		return
	}
	fi := svc.RpcCfg.ByName("rpc_client_char_alpha_prop")
	if fi == nil {
		log.Printf("shajie: rpc.cfg 缺 rpc_client_char_alpha_prop")
		return
	}
	pak, err := proto.PackCall(svc.RpcCfg, fi.ID, []interface{}{int32(charUID), alpha})
	if err != nil {
		log.Printf("shajie: 764 打包失败 viewer=%d char=%d: %v", viewerUID, charUID, err)
		return
	}
	svc.sendPacket(sess, pak.Bytes())
}

// RemoveShajieShortcutItems 删掉玩家背包里指定类型的道具实例，并同步清存档。
//
// 【为什么必须用 367 而不是 366 置 0】
// 客户端 find_least_item_id_by_type 取的是**数量最小**的实例。若用 366 把数量置 0，
// 客户端 item_list 里会残留一个 count=0 的僵尸实例 —— 0 恰好是最小值，
// 于是快捷栏点击永远选中这个僵尸，383 带着已失效的实例 id 发出 →
// 服务端反查失败 → **道具永久失效**。
// 367 会走 item_mgr.del_item，把实例彻底从 item_list 删除并触发 item_change 事件，
// 客户端的 RW 数量归零监听随之移除快捷栏图标。
//
// 【必须同步清存档的两处】
// ① st.Items[cType]：不删则存档里道具还在，重登又出现；
// ② st.ItemInst[cType]：不删则服务端仍认为该实例存在，下次进副本发 365 时会
// 复用已失效的 id，客户端 add_item 拒绝重复 id → 道具回不来。
func (svc *ShajieService) RemoveShajieShortcutItems(uid uint32, types []string) {
	if svc.Server == nil || svc.RpcCfg == nil || len(types) == 0 {
		return
	}
	sess := svc.lookupSession(uid)
	if sess == nil {
		return
	}
	st := sess.actor.State
	if st == nil {
		return
	}
	fi := svc.RpcCfg.ByName("rpc_client_item_del")
	if fi == nil {
		log.Printf("shajie: rpc.cfg 缺 rpc_client_item_del")
		return
	}
	// 新版背包模型道具在 BagStacks（GrantItem 只写这里）；同时兼容旧存档的
	// Items/ItemInst，两处都要清，避免退本后道具残留或重进复用时 id 冲突。
	removeStack := func(stack BagStack) {
		if stack.InstID != 0 {
			// wire 2 值：[item_id][owner_uid]。owner 必须与 365 下发时的 iOwner 一致，
			// 否则客户端 item_owner_map 查不到归属，del_item 不会执行。
			pak, err := proto.PackCall(svc.RpcCfg, fi.ID, []interface{}{int32(stack.InstID), int32(uid)})
			if err == nil {
				svc.sendPacket(sess, pak.Bytes())
			} else {
				log.Printf("shajie: 367 打包失败 uid=%d type=%s: %v", uid, stack.CType, err)
			}
		}
		delete(st.SlotIndex, stack.Slot)
	}
	for _, cType := range types {
		kept := st.BagStacks[:0]
		for _, stack := range st.BagStacks {
			if stack.CType == cType {
				removeStack(stack)
				continue
			}
			kept = append(kept, stack)
		}
		st.BagStacks = kept
		delete(st.Items, cType)
		delete(st.ItemInst, cType)
	}
	st.SyncItemTotals()
}

// ShajieBossTrackTarget 按副本场景 + BOSS 名查权威世界 NPC 坐标，供追踪栏寻路。
// 只认 npcs.json 里 sub_type=副本 的条目（info_world_npc 权威导出），查不到返回 false。
func ShajieBossTrackTarget(sceneID int32, bossName string) (TrackTarget, bool) {
	if bossName == "" {
		return TrackTarget{}, false
	}
	for _, n := range NPCsInScene(sceneID) {
		if n.SubType == "副本" && n.Name == bossName {
			return TrackTarget{SceneID: sceneID, X: n.X, Y: n.Y, Name: n.Name}, true
		}
	}
	return TrackTarget{}, false
}
