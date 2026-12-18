package fs2server

// login_scene.go —— 场景重入与场景包推送（由 login.go 拆分，仅文件组织调整，语义不变）。

import (
	"encoding/binary"
	"fmt"
	equipcfg "fs2server/internal/equip"
	proto "fs2server/internal/protocol"
	skillpkg "fs2server/internal/skill"
	worldpkg "fs2server/internal/world"
	"log"
	"sort"
	"strings"
	"time"
)

// sceneReenterPackets 回城进场的包序列（纯构造，便于守卫测试）：
// first 必须在 600ms 前发（建 player_prop_cache），second 之后发。
// 顺序对齐 sendEnterGame：28 → 284 → 290 → [600ms] → 17 → 284(rebind) → 82。
func sceneReenterPackets(st *PlayerState) (first, second [][]byte) {
	uid := int32(st.UID)
	icon := st.Icon
	if icon == 0 {
		icon = defaultIcon
	}
	grade := int32(st.Level)
	if grade == 0 {
		grade = 1
	}
	name := st.Name
	if name == "" {
		name = fmt.Sprintf("hero%d", st.UID)
	}
	heroProp := func() []byte {
		// layout 字段 → 客户端 iResid（login/net.lua.dec:240）：story 对话气泡
		// photo_id="selfid" 时按它加载 photo_new/256/<iResid>.fsi。传 0 会拼出
		// 256/0.fsi 不存在 → 头像白块。与 add_player 同源 icon，保证头像与场景形象一致。
		return BuildHeroProp(uid, name, icon, icon, grade, st.Title, st.Faction,
			int32(st.Cash), int32(st.Yuanbao), 0, equipcfg.EquipVersionValue())
	}
	first = [][]byte{
		BuildEnterScene(st.SceneID, st.PosX*16, st.PosY*16),
		heroProp(),
		BuildPlayerDetail(uid, icon, PlayerDetailVersion, grade, name, st.Title, st.Faction,
			st.School, int32(st.JIngjie)),
	}
	second = [][]byte{
		BuildAddPlayer(uid, icon, packPos(st.PosX, st.PosY), 1),
		heroProp(), // rebind：set_control_char_id 才真正生效
		BuildPlayerInfo(uid, name),
	}
	return first, second
}

// reenterScene 战斗结束回城：按登录进场口径重建场景内角色实体。
//
// 只发 28 enter_scene 时客户端虽然切了场景，但**没有自己的 role 实体**——
// 真机表现：看不到角色、也无法移动（2026-12-03 用户报告）。顺序对齐
// sendEnterGame 的关键子序列（见 sceneReenterPackets）。登录专属的技能/
// 任务/宠物下发省略（客户端整场会话已持有，重复下发会打断当前 UI）。
func (svc *LoginService) reenterScene(sess *session, st *PlayerState) {
	first, second := sceneReenterPackets(st)
	for _, p := range first {
		svc.sendPacket(sess, p)
	}
	// 客户端建 player_prop_cache 需要时间（与登录同口径 600ms），否则
	// add_player 找不到 icon 映射会生成不可见实体。
	time.Sleep(600 * time.Millisecond)
	for _, p := range second {
		svc.sendPacket(sess, p)
	}
	// 本地重建（28/284/290 → 17/284/82）与 NPC/宠物栏全部完成之后，再补推同场景
	// 其他玩家（S0-8）。原则同 sendEnterGame：远端 add_player 等本地场景/角色彻底
	// 重建完成后再收，避免客户端在重建收尾阶段丢弃。
	svc.pushSceneNPCs(sess, st.SceneID)
	svc.pushSummonBar(sess, st)
	// 法宝栏与登录同口径重推：回城客户端会重建 UI，不推则入口/列表消失。
	svc.pushFabaoBar(sess, st)
	// 客户端 item_mgr 不读存档，只认 365；登录时把已有物品回放进物品栏。
	if svc.ItemReplay != nil {
		svc.ItemReplay(sess.actor)
	}
	svc.pushScenePlayers(sess, st)
	// 家园基础信息（回城客户端重建右侧菜单，不推则家园按钮消失）。
	svc.pushHomeBar(sess, st)
	// 队伍成员快照回写（S4 前置）：本函数被战斗回城（fightflow.go FinishFight）
	// 与召唤切场景（reenterSceneMsg.Apply）两条链路共用，权威坐标此刻已回 st，
	// 但 UpdateMemberPos 只挂在移动落点（quest.go 37/498）——不在此回写的话，
	// 回场成员的 341 蓝点停在进战斗前坐标、TeamMember.SceneID 不更新导致
	// 362 同场景过滤失真（fullstack-dev 核实）。召唤路径 Apply 里已写过一次，
	// 这里再写是幂等的（同值覆盖）。
	if svc.Teams != nil {
		svc.Teams.UpdateMemberPos(st.UID, st.SceneID, st.PosX, st.PosY)
	}
}

// leaveFightTo 战斗退出回场（S4-4，决策 5）：把 uid 送回 (scene,x,y) 并
// 复用 reenterScene 的完整重建序列（28/284/290 → 600ms → 17/284/82 + NPC +
// 406/395 宠物栏 + 场景其他玩家），最后清 sess.battle。
//
// 收场（FinishFight）/ 逃跑（settleEscape）/ 掉线（logout）三条链路共用本函数：
// 不再各自拼回城包，避免漏发宠物栏或漏清会话导致卡在战斗场景。
// 会话查不到（已掉线/顶号）时只更新 World 里的权威状态并告警，绝不 panic。
func (svc *LoginService) leaveFightTo(uid uint32, scene, x, y int32) {
	sess := svc.lookupSession(uid)
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		if svc.World != nil {
			if a := svc.World.ByUID(uid); a != nil && a.State != nil {
				a.State.SceneID, a.State.PosX, a.State.PosY = scene, x, y
			}
		}
		log.Printf("fight: leaveFightTo uid=%d 会话已离线，仅更新 World 状态 scene=%d", uid, scene)
		return
	}
	// 测试/手工构造的 session 可能没有启动 actor（In/runDone 为空）。
	// 这类环境没有并发 actor 读写 State，退回同步路径保持既有测试语义。
	if sess.actor.In == nil || sess.actor.runDone == nil {
		st := sess.actor.State
		// FinishFight/exitPlayerFromFight 已在调用前把回场坐标写进存档；
		// 同值时不再重复写，避免与测试/读方的并发读构成写竞争。
		if st.SceneID != scene || st.PosX != x || st.PosY != y {
			st.SceneID, st.PosX, st.PosY = scene, x, y
		}
		svc.reenterScene(sess, st)
		sess.setBattle(nil)
		return
	}
	// 回场坐标属于 PlayerState，必须由 actor goroutine 写入（H-7）。
	// 之前直接在这里改 st.SceneID/PosX/PosY，会与 actor/读循环并发访问同一字段。
	done := make(chan struct{})
	msg := reenterSceneMsg{
		s: svc.Server, sess: sess, sceneID: scene, x: x, y: y,
		clearBattle: true, done: done,
	}
	select {
	case sess.actor.In <- msg:
	case <-sess.actor.done:
		// actor 已退出：只发 28 兜底，不写 State；战斗引用用锁清空。
		svc.sendPacket(sess, BuildEnterScene(scene*16, x*16, y*16))
		sess.setBattle(nil)
		return
	case <-time.After(2 * time.Second):
		// 队列满：同样只发 28 兜底，由 actor 后续自行处理场景重建。
		svc.sendPacket(sess, BuildEnterScene(scene*16, x*16, y*16))
		sess.setBattle(nil)
		return
	}
	// 等待 actor 完成坐标写入 + 场景重建（内含 600ms 客户端缓冲）。
	// 这让调用方的后续读取与 actor 写入形成 happens-before，消除 -race 报告。
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		log.Printf("fight: leaveFightTo uid=%d 等待 actor 回场超时", uid)
	}
}

// ReenterSceneFor 把 uid 的客户端切换到 (sceneID, x, y) 并重建角色实体
// （S1-18/19 解耦注入的 Server 能力，组队召回 344 用）。
//
// 目标玩家 State 的写入与场景成员表迁移**不在这里做**：投递 reenterSceneMsg 到
// 目标 actor 的 In 通道，在其自己的 goroutine 内完成（actor.go 的约定——禁止
// 跨 goroutine 直改他人 State）。
// In 满时**带超时阻塞**而非立即丢弃：玩家移动/战斗中 In 很容易打满，旧的
// `select default` 会让召唤/归队静默失败且无任何日志。超时 2s 仍投递不进去说明
// actor 已卡死，此时返回 false 放弃切场景并留日志，便于下一次真机验证定位。
func (svc *LoginService) ReenterSceneFor(uid uint32, sceneID, x, y int32) bool {
	return svc.ReenterSceneForWithAfter(uid, sceneID, x, y, nil)
}

// PlayerPos 返回玩家当前场景与坐标（阶段引擎传送点站定复检用）。
// 直接读存档状态快照：坐标由 actor goroutine 更新，这里只做只读读取，
// 与 armPortalStay 的「延时后补一次判定」配合，不需要精确到帧。
func (svc *LoginService) PlayerPos(uid uint32) (sceneID, x, y int32, ok bool) {
	sess := svc.lookupSession(uid)
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return 0, 0, 0, false
	}
	st := sess.actor.State
	return st.SceneID, st.PosX, st.PosY, true
}

// ReenterSceneForWithAfter 在 ReenterSceneFor 的基础上，于 actor goroutine 内
// **写完权威坐标、重建实体之后、saveCoord 落盘之前**执行 after 回调。
// 杀劫退本用它在同一次落盘里清掉持久化副本字段，避免“先清状态后切场景”
// 造成磁盘上 SceneID 仍是副本地图（重登又回副本且没有离开入口）的竞态。
func (svc *LoginService) ReenterSceneForWithAfter(uid uint32, sceneID, x, y int32, after func()) bool {
	return svc.ReenterSceneForWithAfterTimeout(uid, sceneID, x, y, after, nil)
}

// ReenterSceneForWithAfterTimeout 额外提供 onTimeout：In 队列 2s 投递不进去时
// 只调用 onTimeout（发一个 pid=28 兜底），**绝不在调用方 goroutine 写 State**
// 或落盘。State 的写入只能由 reenterSceneMsg.Apply 在 actor goroutine 内完成。
func (svc *LoginService) ReenterSceneForWithAfterTimeout(uid uint32, sceneID, x, y int32, after, onTimeout func()) bool {
	sess := svc.lookupSession(uid)
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		log.Printf("team: ReenterSceneFor 投递跳过 uid=%d scene=%d（会话/actor 不存在）", uid, sceneID)
		if onTimeout != nil {
			onTimeout()
		}
		return false
	}
	// 这里保留「带超时的阻塞投递」语义（不能换成非阻塞 Send：队列暂时满时
	// 召唤/归队会静默失败）。同时监听 done：actor 已关闭时立刻走 onTimeout，
	// 而不是向可能已失效的队列干等 2 秒。
	select {
	case sess.actor.In <- reenterSceneMsg{s: svc.Server, sess: sess, sceneID: sceneID, x: x, y: y, after: after}:
		return true
	case <-sess.actor.done:
		log.Printf("team: ReenterSceneFor 跳过 uid=%d scene=%d（actor 已关闭）", uid, sceneID)
		if onTimeout != nil {
			onTimeout()
		}
		return false
	case <-time.After(2 * time.Second):
		log.Printf("team: ReenterSceneFor 投递超时 uid=%d scene=%d（actor In 队列满）", uid, sceneID)
		if onTimeout != nil {
			onTimeout()
		}
		return false
	}
}

// SendEnterSceneToUID 只给客户端下发 pid=28（格坐标按登录口径 *16 转像素），
// 不改服务端 State、不落盘。仅用于退本投递超时兜底：让客户端先离开副本地图，
// 持久化副本状态保留到下次登录再由 actor 安全重试。
func (svc *LoginService) SendEnterSceneToUID(uid uint32, sceneID, x, y int32) bool {
	sess := svc.lookupSession(uid)
	if sess == nil {
		return false
	}
	svc.sendPacket(sess, BuildEnterScene(sceneID, x*16, y*16))
	return true
}

// ReenterSceneForAsync 是 ReenterSceneForWithAfterTimeout 的「绝不自等」版本：
// 用 PlayerActor.Send 非阻塞投递 reenterSceneMsg，允许**在该玩家自己的 actor
// goroutine 内**（也就是 handler 里）调用。
//
// 为什么必须单列：上面那三个同步入口都走 `sess.actor.In <- msg` 并带 2s 超时。
// 若调用方正运行在该 actor 的 goroutine 内，消息永远投不进去（自己等自己），
// 必然 2s 后走超时分支——只下发一个 28 兜底、**服务端 State 停在旧场景**。
// 杀劫退本（handlers 的 OnTempLeave → exitShajieCopy）与 356 归队
// （handlers 的 TeamReturnTeam → Hooks.ReenterSceneFor）都跑在 handler 里，
// 踩的正是这条路径，真机表现为「客户端看着回城了，服务端场景没跟着走，
// 队伍面板停在旧队长/暂离，重登才恢复」。
//
// In 缓冲 256（login.go 的 make(chan Msg, 256)），非阻塞 Send 在 In 满或
// actor 已关闭时返回 false——调用方据此走 onTimeout 兜底，与同步版语义一致。
func (svc *LoginService) ReenterSceneForAsync(uid uint32, sceneID, x, y int32, after func()) bool {
	sess := svc.lookupSession(uid)
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		log.Printf("team: ReenterSceneForAsync 跳过 uid=%d scene=%d（会话/actor 不存在）", uid, sceneID)
		return false
	}
	if !sess.actor.Send(reenterSceneMsg{s: svc.Server, sess: sess, sceneID: sceneID, x: x, y: y, after: after}) {
		log.Printf("team: ReenterSceneForAsync 投递失败 uid=%d scene=%d（actor In 满/已关闭）", uid, sceneID)
		return false
	}
	return true
}

// reenterSceneMsg 是"召回归队"的场景切换（S1-16）：在目标玩家自己的 goroutine 里
// 写权威坐标、迁移场景成员表、重建 28/284/290/600ms/17/284/82 实体序列并落盘坐标。
type reenterSceneMsg struct {
	s             *Server
	sess          *session
	sceneID, x, y int32
	after         func() // 可选：退本清状态，见 ReenterSceneForWithAfter
	clearBattle   bool   // true：战斗回场，场景重建前先清 sess.battle
	done          chan struct{}
}

func (m reenterSceneMsg) Apply(st *PlayerState, a *PlayerActor) {
	if m.done != nil {
		defer close(m.done)
	}
	if st == nil || a == nil || m.s == nil || m.sess == nil || m.sess.actor == nil {
		return
	}
	// 主体抽到 applySceneReenter：GM 传送（gmposition.go）在 actor goroutine 内
	// **同步**复用同一套权威重建序列，避免各自维护一份（会漂移）。
	m.s.Login().applySceneReenter(m.sess, st, a, m.sceneID, m.x, m.y, m.clearBattle, m.after)
}

// applySceneReenter 在**当前 goroutine（必须是该玩家的 actor goroutine）**内
// 执行"切场景 + 权威坐标 + 重建实体 + 落盘"的完整序列。
//
// 复用方：reenterSceneMsg.Apply（召回/退本，消息驱动）与 GM 传送（gmposition.go，
// GmApply 的 Fn 在 actor 内同步调用）。之所以抽出来：GM 传送若再投一条
// reenterSceneMsg 会向正在处理消息的同一个 actor 的 In 队列自投递，阻塞到 2s
// 超时（自死锁）；在 actor goroutine 内直接同步调用即可。
func (svc *LoginService) applySceneReenter(sess *session, st *PlayerState, a *PlayerActor, sceneID, x, y int32, clearBattle bool, after func()) {
	if clearBattle {
		// 在 actor 内清战斗引用，且早于 28/284/290 重建设包：调用方收到任何回场帧
		// 之前就已完成，便于测试/后续请求通过帧读取与这里形成 happens-before。
		sess.setBattle(nil)
	}
	// 传送/切场景前先结束飞行：客户端在飞行状态下收到 28 会把它当成"场景切换"，
	// 但角色的飞行轨迹仍在按旧坐标推进，结果既落不到新坐标、也飞不完。
	// 真机 2026-12-07 uid=100003 就是这样卡在 549,195 的
	//（10:42:21 召回送到 141,246，之后坐标反而一路漂回 549）。
	// 先发 784 让客户端走 do_landing 落地，再重建场景。
	// 无论是否登记在飞行态，切场景后都按未飞行处理：37 位移恢复走速积分。
	st.FlySpeed = 0
	if svc.Teams != nil && svc.Teams.IsFlying(st.UID) {
		svc.Teams.ClearFlying(st.UID)
		if svc.RpcCfg != nil {
			if fi := svc.RpcCfg.ByName("rpc_client_fly_end"); fi != nil {
				if pak, err := proto.PackCall(svc.RpcCfg, fi.ID,
					[]interface{}{[]int32{int32(st.UID)}, st.PosX, st.PosY}); err == nil {
					svc.sendPacket(sess, pak.Bytes())
					log.Printf("reenterScene: uid=%d 传送前先下发 784 结束飞行", st.UID)
				}
			}
		}
	}
	// 收场/逃跑路径已在调用前写好回场坐标；仅当真值不同才写，避免无谓的
	// 并发写竞争（H-7）。
	if st.SceneID != sceneID || st.PosX != x || st.PosY != y {
		st.SceneID, st.PosX, st.PosY = sceneID, x, y
	}
	if svc.World != nil {
		// 先离开旧场景（向旧场景广播 41 del_char），再加入新场景
		//（向新场景广播本人的 290/17/82——队长立即能看到被召唤者出现在身边）。
		svc.World.LeaveScene(st.UID)
		svc.World.JoinScene(sceneID, a, float32(x), float32(y))
	}
	// 召唤切场景后必须同步队伍成员快照（S1-16 缺陷补丁）：UpdateMemberPos
	// 只挂在移动落点（quest.go 的 37/498），本路径不经移动——不同步会让
	// 362 的同场景过滤与 341 蓝点继续用旧场景/旧坐标（fullstack-dev 核实）。
	if svc.Teams != nil {
		svc.Teams.UpdateMemberPos(st.UID, sceneID, x, y)
	}
	// 复用战斗回城的重建序列（reenterScene 内含 pushScenePlayers 补推，
	// 被召唤者进新场景后能看到已在场的其他队友）。
	svc.reenterScene(sess, st)
	// 护送任务：场景重建完成（28/284/290 → 600ms → 17/284/82 + NPC）后再判定
	// 是否到达目的地，避免 470/469 被重建序列冲掉。
	svc.escort().EscortOnSceneEntered(st, sess)
	// 序章：战斗回城/传送重建后重发当前环追踪（482）并按新步骤补推动态 NPC
	//——战斗清空客户端场景实体，动态 NPC（小灵宠/小蛇等）不补推就会"消失"；
	// 最后补一次 travel 到达判定（回城落点可能就在目标上）。
	svc.newbie().NewbieOnSceneEntered(st, sess)
	// 主线 travel 步骤：进入目标场景即判定到达（与序章场景钩子同一挂载点）。
	svc.Quest().QuestOnSceneEnter(sess, st)
	if after != nil {
		// 退本清状态与 ExitPos 坐标在**同一次 SavePlayer**里落盘。
		after()
	}
	svc.Quest().saveCoord(st, "team_call_back")
}

// pushScenePlayers 把当前场景内**除自己外**的其他玩家推给 sess（进场补推）。
//
// 这是 S0-8 "新登录者能看见已在场的人" 的实现：登录 / 战斗回城发完自己的
// 290+17+82 之后调用。每个他人按 290(建缓存) -> 17(add_player) -> 82(player_info)
// 的顺序发，坐标取场景成员表的快照（比自己读别人 State 安全）。
//
// 读他人 State 的 Icon/Level/Name/School 仅为封包字段（登录后基本不可变），
// 与 team.go 读取口径一致；位置一律用 SceneMember 的 X/Y 快照。
func (svc *LoginService) pushScenePlayers(sess *session, st *PlayerState) {
	if svc.Server == nil || sess == nil || st == nil || svc.World == nil {
		return
	}
	sc := svc.World.SceneOfID(st.SceneID)
	if sc == nil {
		log.Printf("scene: 补推 uid=%d 跳过（场景 %d 不存在）", st.UID, st.SceneID)
		return
	}
	snap := sc.memberSnapshot()
	log.Printf("scene: 补推 uid=%d scene=%d 场景已有=%d", st.UID, st.SceneID, len(snap))
	for _, m := range snap {
		if m.UID == st.UID {
			log.Printf("scene: 补推 uid=%d 跳过自己", st.UID)
			continue
		}
		other := svc.World.ByUID(m.UID)
		if other == nil || other.State == nil {
			log.Printf("scene: 补推 uid=%d 跳过他人 uid=%d（不在线）", st.UID, m.UID)
			continue
		}
		for _, pkt := range buildSceneAddPackets(other, m.X, m.Y) {
			pid := uint32(0)
			if len(pkt) >= 4 {
				pid = binary.LittleEndian.Uint32(pkt[:4])
			}
			svc.sendPacket(sess, pkt)
			log.Printf("scene: 补推 uid=%d 收到他人 uid=%d pid=%d", st.UID, m.UID, pid)
		}
	}
}

// pushSummonBar 宠物栏下发：406 rpc_client_summon_info（每个灵兽实例）+ 395
// rpc_client_set_summon_fight（出战标记）。登录与战斗回城共用——旧回城只重建
// 玩家实体，漏了这两条，真机表现为宠物头像白块、点击打不开属性面板。
//
// 395 的意义（真机 12-02 实证）：客户端 hero 数据 fight_summon_id 是灵兽头像
// 显隐的唯一开关，漏发后主界面与战斗内右上角灵兽头像都不显示、点不开。
// 法宝头像（1102）暂不发：还需 1098/1099 资料包先填充 fabao_prop_list。
func (svc *LoginService) pushSummonBar(sess *session, st *PlayerState) {
	// 424 灵兽栏上限先发：客户端 iMaxSummCount 只由该包写入，漏发会显示 N/0。
	svc.pushSummonMaxCount(sess, st)
	if svc.RpcCfg == nil || len(st.Summons) == 0 {
		return
	}
	for i := range st.Summons {
		pak, err := proto.PackCall(svc.RpcCfg, 406, BuildSummonInfoValuesWith(st, &st.Summons[i]))
		if err != nil {
			log.Printf("summon: uid=%d 打包 406(summid=%d) 失败: %v", st.UID, st.Summons[i].SummonID, err)
			continue
		}
		svc.sendPacket(sess, pak.Bytes())
	}
	for i := range st.Summons {
		if st.Summons[i].SummonID == st.FightSummonID && st.FightSummonID != 0 {
			pak, err := proto.PackCall(svc.RpcCfg, 395, []interface{}{int32(st.Summons[i].SummonID)})
			if err != nil {
				log.Printf("summon: uid=%d 打包 395(summon=%d) 失败: %v", st.UID, st.FightSummonID, err)
				continue
			}
			svc.sendPacket(sess, pak.Bytes())
			break
		}
	}
}

// pushSummonMaxCount 下发 424 rpc_client_summon_take_maxsize(max_size)。
// 登录、战斗回城与升级（境界变化）后调用；值见 SummonMaxCount。
func (svc *LoginService) pushSummonMaxCount(sess *session, st *PlayerState) {
	if svc.Server == nil || sess == nil || st == nil || svc.RpcCfg == nil {
		return
	}
	pak, err := proto.PackCall(svc.RpcCfg, 424, []interface{}{SummonMaxCount(st)})
	if err != nil {
		log.Printf("summon: uid=%d 打包 424 失败: %v", st.UID, err)
		return
	}
	svc.sendPacket(sess, pak.Bytes())
}

// pushFabaoBar 法宝栏下发：1098 + 1099 + 1096(cFazhou) + 1097(每个法阵槽)。
//
// 客户端从不主动发 1106，登录/回城必须主动推：否则 fabao_prop_list 永远为空，
// 角色面板的「法宝」按钮也不会出现（按钮依赖 1098 触发的 last_fabao_add_change，
// hero_panel.lua.dec:531-541）。与 pushSummonBar 同一阶段下发，顺序在其之后。
func (svc *LoginService) pushFabaoBar(sess *session, st *PlayerState) {
	if svc.RpcCfg == nil || st == nil || len(st.FabaoList) == 0 {
		return
	}
	fazhouKey := FabaoPropNameToID("cFazhou")
	send := func(fid int, values []interface{}, fabaoID uint32) {
		pak, err := proto.PackCall(svc.RpcCfg, fid, values)
		if err != nil {
			log.Printf("fabao: uid=%d 打包 %d(id=%d) 失败: %v", st.UID, fid, fabaoID, err)
			return
		}
		svc.sendPacket(sess, pak.Bytes())
	}

	for i := range st.FabaoList {
		f := &st.FabaoList[i]
		send(1098, BuildFabaoInfoValues(f.FabaoID), f.FabaoID)
		send(1099, BuildFabaoIPropValues(f), f.FabaoID)
		if f.Name != "" && fazhouKey > 0 {
			send(1096, BuildFabaoCPropValues(f.FabaoID, fazhouKey, f.Name), f.FabaoID)
		}
		slots := f.Fazhen
		if len(slots) == 0 {
			slots = []FazhenSlot{NewFazhenSlot(1), NewFazhenSlot(2), NewFazhenSlot(3)}
		}
		for j := range slots {
			send(1097, BuildFabaoFazhenValues(f.FabaoID, &slots[j]), f.FabaoID)
		}
	}
	// 1102 出战标记：客户端 fight_fabao_id 只由本包写入（net/fabao.lua.dec:129-137），
	// 不推则重新登录后「参战」勾选丢失（服务端 FightFabaoID 仍在存档里）。
	if st.FightFabaoID != 0 {
		send(1102, []interface{}{int32(st.FightFabaoID)}, st.FightFabaoID)
	}
}

// pushHomeBar 家园基础信息下发：1165/1167/1166/1179/1183。
//
// 客户端右侧「家园」按钮由 1165 点亮（net/home.lua.dec:101-111），登录不推则
// 按钮永远不出现、点「我的家园」也不会发 1206。建筑/研究列表在进入家园时下发。
func (svc *LoginService) pushHomeBar(sess *session, st *PlayerState) {
	if svc.RpcCfg == nil || st == nil || st.Home.LingqiDay == "" {
		return
	}
	send := func(fn string, values []interface{}) {
		fi := svc.RpcCfg.ByName(fn)
		if fi == nil {
			return
		}
		pak, err := proto.PackCall(svc.RpcCfg, fi.ID, values)
		if err != nil {
			log.Printf("home: uid=%d 打包 %s 失败: %v", st.UID, fn, err)
			return
		}
		svc.sendPacket(sess, pak.Bytes())
	}
	grade, cur, max := st.HomeGradeExp()
	send("rpc_client_home_info", []interface{}{grade, int32(cur), int32(max), int32(0)})
	send("rpc_client_home_name_info", []interface{}{st.Home.Name})
	if rules := HomeRule(); rules != nil {
		send("rpc_client_home_lingqi_info", []interface{}{int32(st.Home.Lingqi), int32(st.Home.LingqiMax), int32(rules.LingqiRecoverDay + st.HomeLingqiPerDay())})
	}
	b, l, total, cap := st.HomeCounts()
	send("rpc_client_home_yaopu_info", []interface{}{b, l, total, cap})
	send("rpc_client_today_count_info", []interface{}{int32(0)})
	// 上次在家园场景下线：登录已在 5025，客户端不会主动发 1206，需补推家园布局，
	// 否则重登后家园里看不到任何建筑/进度。
	if rules := HomeRule(); rules != nil && st.SceneID == rules.ZoneConfigID {
		send("rpc_client_enter_home", []interface{}{rules.ZoneConfigID, st.Home.Name})
		send("rpc_client_home_buildings", []interface{}{st.HomeBuildingRows()})
		// 1154 只填数据列表；场景模型必须逐座 1180 重建（enter 传了 none_building）。
		for i := range st.Home.Buildings {
			b := &st.Home.Buildings[i]
			send("rpc_client_lay_building", []interface{}{
				int32(b.ID),
				map[string]interface{}{
					"type": HomeLayicon(b.Type), "zoneid": b.ZoneID, "pixel_x": b.X, "pixel_y": b.Y, "dir": b.Dir,
				},
				b.State,
				HomeConstructName(b.Type),
			})
		}
		send("rpc_client_home_researchs", []interface{}{st.HomeResearchRows(time.Now().Unix())})
		send("rpc_client_home_science_info", []interface{}{st.HomeScienceValues()})
		// 与进入家园同口径：打开建造选择菜单（参数为字符串数组，客户端忽略）。
		send("rpc_client_pop_buildings_select_dlg", []interface{}{[]interface{}{}})
	}
}

// pushMaterialCounts 618 rpc_client_material_count：把 QC/ZH 材料总量同步到
// 客户端 tEquipStuffList。登录不推时，兑换/强化/祭炼面板一律显示 0
// （net/equip.lua.dec:280-295 只靠本包更新该表）。
func (svc *LoginService) pushMaterialCounts(sess *session, st *PlayerState) {
	if svc.RpcCfg == nil || st == nil || len(st.Items) == 0 {
		return
	}
	keys := make([]string, 0, len(st.Items))
	for k, n := range st.Items {
		if n == 0 {
			continue
		}
		if strings.HasPrefix(k, "QC") || strings.HasPrefix(k, "ZH") {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return
	}
	sort.Strings(keys)
	list := make([]interface{}, 0, len(keys))
	for _, k := range keys {
		list = append(list, map[string]interface{}{"material": k, "count": int32(st.Items[k])})
	}
	fi := svc.RpcCfg.ByName("rpc_client_material_count")
	if fi == nil {
		log.Printf("login: uid=%d rpc.cfg 缺 rpc_client_material_count", st.UID)
		return
	}
	pak, err := proto.PackCall(svc.RpcCfg, fi.ID, []interface{}{list})
	if err != nil {
		log.Printf("login: uid=%d 打包材料数量失败: %v", st.UID, err)
		return
	}
	svc.sendPacket(sess, pak.Bytes())
}

// sendEnterGame 是进图全量下发，顺序严格对齐 stub_login.py:7920-8250：//
//
//	270 -> 28 enter_scene -> 284 hero_prop -> 290 player_detail
//	    -> sleep(600ms) -> 17 add_player -> 284 rebind
//	    -> [406 pets] -> 497 skill_list -> 293 shortcut
//	    -> 471/467/482 任务三连 -> 82 player_info -> NPC 推送
//	    -> 495/491 属性 -> 300 user_login_finish -> 472 mission_login_finish
//	    -> [杀劫重登 Post：648/647/649/650 或临时离开 NPC] -> 同场景玩家补推
//
// 坑（PROJECT.md §10）：不推 29（goto 会让角色漂移、名字消失）；
// 284 必须发两次（第一次 add_player 前预加载，第二次 rebind 控制角色）；
// 497/293 有技能才发（空表卡"正在进入游戏"）；472 必须补（否则任务追踪不生效）。
func (svc *LoginService) sendEnterGame(sess *session, st *PlayerState, newbieFirstActivated bool) {
	uid := int32(st.UID)
	icon := st.Icon
	if icon == 0 {
		icon = defaultIcon
	}
	// BuildAddPlayer 用 icon（玩家模型），避免 NPC 模型卡 loading。
	grade := int32(st.Level)
	if grade == 0 {
		grade = 1
	}
	name := st.Name
	if name == "" {
		name = fmt.Sprintf("hero%d", st.UID)
	}
	st.Normalize()
	// 存档坐标可能是历史遗留的越界值（客户端 M1 不做边界钳制时能把人写出去），
	// 进场景前先钳进格网，否则客户端一进来就站在没有瓦片的地方（画面全黑）。
	st.PosX, st.PosY = worldpkg.ClampToScene(st.SceneID, st.PosX, st.PosY)

	// 1) enter_scene：坐标是像素 = 格坐标 * 16，取存档坐标
	svc.sendPacket(sess, BuildEnterScene(st.SceneID, st.PosX*16, st.PosY*16))
	// hero_prop 的 icon 字段在客户端是 iPhoto（头像照，login/net.lua.dec:237），
	// 必须推玩家真实头像（photo1|photo_new 全尺寸都有 10000 系基础头像）。
	// 曾经用 storySelfIcon=32063 兜底——photo_new 的 60/113x124 小尺寸目录
	// 没有 32063.fsi，导致全部账号小尺寸头像界面白块（2026-12-10 用户实测）。
	// layout=icon（→ 客户端 iResid，story selfid 头像用它，见 sceneReenterPackets 内注释）。
	svc.sendPacket(sess, BuildHeroProp(uid, name, icon, icon, grade, st.Title, st.Faction,
		int32(st.Cash), int32(st.Yuanbao), 0, equipcfg.EquipVersionValue()))
	// 3) player_detail：先把 uid->icon 映射写进 player_prop_cache
	svc.sendPlayerDetail(sess, st)
	// 4) 给客户端建缓存条目的时间（原 15 秒缩到 0.6 秒）
	time.Sleep(600 * time.Millisecond)
	// 5) add_player：pos 是打包坐标，取存档坐标
	svc.sendPacket(sess, BuildAddPlayer(uid, icon, packPos(st.PosX, st.PosY), 1))
	// 6) hero_prop rebind：让 set_control_char_id 真正生效（第一次时角色实体还不存在）
	svc.sendPacket(sess, BuildHeroProp(uid, name, icon, icon, grade, st.Title, st.Faction,
		int32(st.Cash), int32(st.Yuanbao), 0, equipcfg.EquipVersionValue()))

	// 6.5) 406 宠物栏 + 6.6) 395 出战标记：登录与回城共用（回城漏发会让
	// 宠物头像变白块、属性面板点不开——2026-12-03 用户截图实证）。
	svc.pushSummonBar(sess, st)
	// 6.7) 法宝栏 1098/1099/1096/1097 + 1102 出战标记：客户端不主动发 1106，
	// 必须服务端推，否则角色面板的「法宝」入口、列表与参战勾选都会丢失。
	svc.pushFabaoBar(sess, st)
	// 6.8) 618 材料总量：兑换/强化/祭炼面板只在收到本包后显示真实数量。
	svc.pushMaterialCounts(sess, st)

	// 7) 技能列表 + 快捷栏（每组只发最高级，客户端按 sub(skill_id,1,-3) 聚合）
	svc.sendSkillList497(sess, st.Skills)
	// 7.1) 战斗页 F1..F9：按当前职业系 + 已学技能完整重建（620 清空重排）。
	svc.sendFightShortcut(sess, st)
	// 7.2) 普通页：恢复玩家自己摆的药品/物品。
	svc.sendNormalShortcut(sess, st)

	// 8) 任务三连：恢复优先级——杀劫 > 护送 > 序章 > 主线 QuestEngine > stub。
	//    钩子在 spawnActor 之后调用，lookupSession 已能找到本连接。
	restored := svc.ShajieLoginRestore != nil && svc.ShajieLoginRestore(st)
	if !restored {
		switch {
		case st.EscortTaskID != "":
			// 有未完成的护送任务：恢复护送（467+482）。
			svc.escort().restoreEscortMission(sess, st)
		case newbieActive(st):
			// 在序章链里：序章任务必须补 471（客户端本地 newbie_jq.lua 有本地表，
			// 471 下发服务端权威数据，确保追踪条和任务详情正确）。
			// 467 每次登录都要发：客户端重登后任务列表是空的，471/482 是"更新"语义，
			// 没有任务条目可挂——必须 467 入栏后任务栏/追踪栏才显示（2026-12-10 用户实测：
			// 重登后点击 NPC 能交任务但任务栏看不见）。Python 原版登录序列就是
			// 每次都发 471→467→482 三连（stub_login.py:8172 "定义->添加->追踪"）。
			// 首次激活（newbieFirstActivated）另由外层触发 481 开场动画。
			svc.newbie().newbieSendTask(sess, st, true)
		case st.ActiveQuestID != "":
			// 主线 QuestEngine：登录恢复 467+482（含 LookNpc 链接）。
			svc.Quest().restoreMainQuest(sess, st)
			// 登录落点可能已经在目标场景（例如已走到安阳后小退）：进场即判定
			// travel step，否则要再走一步才触发 QuestOnMove（2026-12-11 用户反馈）。
			svc.Quest().QuestOnSceneEnter(sess, st)
		default:
			// 序章已结束却没有任何进行中的任务（例如历史上序章后误接了活动
			// 任务、交完就断链的存档）：先把主线链头（kind=mainline）接回来，
			// 让老存档重登即可回到主线，不再落到占位 stub「初入封神」。
			if st.NewbieStage >= 18 {
				QuestAutoAcceptAfterNewbie(svc.Server, sess, st)
				if st.ActiveQuestID != "" {
					break
				}
			}
			// 无进行中的任务：若任务链里存在“前置已完成”的下一环（例如刚补的
			// 后续主线），自动接上，避免“交完就断链、不会自己领任务”。
			if svc.Quest().autoAcceptNextQuest(sess, st) {
				break
			}
			// 占位 stub：只在没有任何真实任务时用。
			svc.sendPacket(sess, BuildMissionInfo("stub_test_mission_1", "初入封神", "【主线剧情】",
				"来自本地 Go 服务端的测试任务。", [][2]interface{}{{0, "去找守卫聊聊"}}))
			svc.sendPacket(sess, BuildAddMission("stub_test_mission_1", 0))
			svc.sendPacket(sess, BuildTrackDesc("stub_test_mission_1", 0, "去找守卫聊聊",
				[]string{"去找守卫聊聊"}, []TrackTarget{{8002, 78, 104, "守卫"}}))
		}
	}

	// 9) player_info
	svc.sendPacket(sess, BuildPlayerInfo(uid, name))

	// 10) 场景 NPC 推送（静态 23 个）
	svc.pushSceneNPCs(sess, st.SceneID)
	// 10.5) 序章动态 NPC：小蛇、抓蛇官等只在序章特定步骤出现。
	//   必须在静态 NPC 之后，客户端能正确合并两张表。
	if newbieActive(st) {
		svc.newbie().newbieSpawnScene(sess, st)
		sess.newbieSpawnConfirm = true // 登录推蛇与场景重建帧同步，必达
	}

	// 11) 属性
	svc.sendPacket(sess, BuildIAttribute(CharAttributes(st)))
	svc.sendPacket(sess, BuildCAttribute([][2]interface{}{
		{propCName, st.Name}, {propCTitle, st.Title}, {propCFaction, st.Faction},
	}))

	// 12) user_login_finish + mission_login_finish（472 必须补，否则任务追踪不切换类型）
	svc.sendPacket(sess, BuildUserLoginFinish())
	svc.sendPacket(sess, BuildMissionLoginFinish())

	// 12.5) 杀劫重登 Post：648/647/649/650 或临时离开 NPC 必须在 300/472
	// 之后发，早于此窗口客户端可能丢弃 648，导致“离开副本”按钮不出现。
	if svc.ShajieLoginPost != nil {
		svc.ShajieLoginPost(st)
	}

	// 12.6) 成就补发：517 全量 + 522 statslimit。客户端成就面板不读存档，
	// 只认 517/516；不补发的话重登后已达成的成就在面板里全部消失。
	if svc.AchievementReplay != nil {
		svc.AchievementReplay(sess.actor)
	}

	// 12.7) 队伍补发：重登后客户端 team_data 是空的，若玩家仍在队伍里，
	// 必须补发 339（内部先推 290 成员详情），否则队伍面板空白、队员头像不显示。
	if svc.TeamReplay != nil {
		svc.TeamReplay(sess.actor)
	}

	// 12.8) 背包补发：客户端 item_mgr 不读存档，只认 365；登录时把已有物品回放，
	// 否则重登后背包为空（杀劫奖励等存档物品全部不可见）。
	if svc.ItemReplay != nil {
		svc.ItemReplay(sess.actor)
	}

	// 12.9) 飞行器补发：客户端飞行面板不读存档，只认 785。
	if svc.FlyReplay != nil {
		svc.FlyReplay(sess.actor)
	}

	// 12.9b) 邮箱补发：客户端邮箱面板不读存档，只认 727；不补推会"登录后邮箱空白"。
	if svc.MailReplay != nil {
		svc.MailReplay(sess.actor)
	}
	// 12.10) 成汤之乱活动提示：常驻玩法上线即知（妖仆位置与可挑战性），
	// 不让玩家干等第一个随机播报点。钩子未接线时静默跳过。
	svc.Chengtang().sendChengtangLoginTip(sess.actor)
	// 13) 补推同场景其他玩家（S0-8）：必须放在 300/472 之后（本机登录彻底完成）。
	// 旧位置在步骤 9.5，远端 add_player 早于 login_finish，真机表现为"后登录者
	// 看不到先登录者"（E2E 帧序曾实测 A 的 17 早于 300）。放到函数最末最稳。
	svc.pushScenePlayers(sess, st)
	// 14) 家园基础信息：放在登录主序列末尾，避免插入既有帧序中间。
	//     客户端右侧「家园」按钮由 1165 点亮。
	svc.pushHomeBar(sess, st)
}

// sendSkillList497 下发 497 技能列表（登录/切系/GM 一律传 **st.Skills 全量已学**）。
// 客户端拿 497 标记"每个技能学到几级"，按门派三个系标签分页显示；只发当前系
// 可放的那批会让另两系已学技能退回"尚未学习"（还会重复扣钱）。
// 当前系可放集合另由 620（战斗页）与战斗内 67 帧下发，见 shortcut_fill.go。
// 快捷栏由 sendFightShortcut 单独下发（620 清空重排，见 shortcut_fill.go）。
func (svc *LoginService) sendSkillList497(sess *session, sids []uint32) {
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		return
	}
	entries := []SkillEntry{}
	for _, sid := range sids {
		// id 用自然长度（客户端本地技能表键同款）；等级取 id 末位。
		// 不能用 info.Req（需求等级）——6455 的 Req=0 会被钳成 1（反馈第 7 条）。
		sidStr := skillIDString(sid)
		lv := int32(sid % 10)
		if lv < 1 {
			lv = 1
		}
		desc := ""
		if info := data.ByID[sidStr]; info != nil {
			desc = info.Name
		}
		entries = append(entries, SkillEntry{ID: sidStr, Level: lv, Desc: desc})
	}
	if len(entries) == 0 {
		return
	}
	svc.sendPacket(sess, BuildSkillList(entries))
}

// sendFightShortcut 下发战斗页（F1..F9）：只发 620(index=1) 清空整页后按存档回放。
//
// 不再先发 293：293 只往空格追加，会把玩家刻意留空/删除的技能又补回去，
// 导致拖拽配置无法真正生效。620 是整页重建，空列表时用无效项清空。
func (svc *LoginService) sendFightShortcut(sess *session, st *PlayerState) {
	if sess == nil || st == nil {
		return
	}
	svc.sendPacket(sess, BuildFightShortcutPacket(FightShortcutEntries(st)))
}

// sendNormalShortcut 下发普通页（620 index=0）。内容由玩家自己摆，
// 服务端只做合法格子过滤；空列表不发，避免 count=0。
func (svc *LoginService) sendNormalShortcut(sess *session, st *PlayerState) {
	if sess == nil || st == nil {
		return
	}
	if entries := NormalShortcutEntries(st); len(entries) > 0 {
		svc.sendPacket(sess, BuildShortcut(ShortcutNormalPage, entries))
	}
}

// pushSceneNPCs 委托给 npcs.go 的真实实现（NPC 实体 + 金名 + 菜单登记）。
func (svc *LoginService) pushSceneNPCs(sess *session, sceneID int32) {
	if svc.DisableNPCPush {
		return
	}
	svc.NPC().pushSceneNPCsImpl(sess, sceneID)
}
