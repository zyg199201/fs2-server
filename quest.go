package fs2server

import (
	"log"
)

// quest.go —— 斩妖任务链（Python stub_login.py:8663-8711 / 1592-1700 移植）。
// 任务 id / 经验取自 embed/data/tasks.json 的 zhixian_zyM001（exp=10000）。

const (
	zhanmoTask  = "zhixian_zyM001"
	zhanmoNeed  = int32(5)
	zhanmoExp   = uint32(10000)
	questIDTest = "stub_test_mission_1"
)

// HandleAcceptMission 处理 pid=488：接任务。
// payload: [str task_id][i32 npcid]。
func (s *Server) HandleAcceptMission(sess *session, payload []byte) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	taskID, _ := readStrLE(payload, 4)
	st := sess.actor.State
	st.QuestID = taskID
	if taskID == zhanmoTask {
		st.ZhanmoKills = 0
		st.ZhanmoNeed = zhanmoNeed
		// 刷一只斩妖怪实体（可点击战斗，见 Task 9）
		s.spawnZhanmoMonster(sess)
		// 入栏 + 追踪（不发 471：客户端本地 const_task_table 已有定义，
		// 发 471 会整表覆盖并把奖励清 0，Python 踩过这个坑）
		s.sendPacket(sess, BuildAddMission(taskID, 0))
		s.sendPacket(sess, BuildTrackDesc(taskID, 0, "找到斩妖怪并击杀",
			[]string{"击杀斩妖怪，然后回来复命"}, []TrackTarget{{st.SceneID, st.PosX, st.PosY, "斩妖怪"}}))
		return
	}
	// 其它任务：入栏 + 追踪
	s.sendPacket(sess, BuildAddMission(taskID, 0))
	s.sendPacket(sess, BuildTrackDesc(taskID, 0, "到安阳各处走走，然后回来复命",
		[]string{"到安阳各处走走，然后回来复命"}, []TrackTarget{{1001, 179, 80, "铁匠默风"}}))
}

// HandleFinishMission 处理 pid=489：交任务。
// payload: [str task_id][i32 npcid][...]。
func (s *Server) HandleFinishMission(sess *session, payload []byte) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	taskID, _ := readStrLE(payload, 4)
	st := sess.actor.State
	if taskID == zhanmoTask && st.ZhanmoKills < st.ZhanmoNeed {
		s.sendPacket(sess, BuildNPCTalk(10001, "", "",
			"斩妖还没完成，还需击杀 "+itoaI32(st.ZhanmoNeed-st.ZhanmoKills)+" 只斩妖怪。"))
		return
	}
	s.sendPacket(sess, BuildFinishMission(taskID))
	s.sendPacket(sess, BuildDelMission(taskID, 1))
	st.QuestID = ""
	st.ZhanmoKills = 0
	// 发经验
	exp := uint32(0)
	if taskID == zhanmoTask {
		exp = zhanmoExp
	}
	GrantExp(sess, exp)
}

// GrantExp 给玩家加经验，满 exp_next 则升级（可能连升多级）。
func GrantExp(sess *session, exp uint32) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil || exp == 0 {
		return
	}
	st := sess.actor.State
	st.Exp += exp
	levels := 0
	for st.ExpNext > 0 && st.Exp >= st.ExpNext {
		st.Exp -= st.ExpNext
		st.Level++
		levels++
		// exp_next 保持配置值（Python grant_exp 也是固定 exp_next，
		// 真正的下一级门槛由客户端本地配置表决定，服务端只负责扣经验升级）
	}
	if levels > 0 {
		st.Normalize() // 境界校正
		// 刷新面板：290 + 495
		s := sess.s
		if s != nil {
			s.sendPacket(sess, BuildPlayerDetail(int32(st.UID), st.Icon, int32(st.Level),
				st.Name, st.Title, st.Faction, st.School, int32(st.JIngjie)))
			s.sendPacket(sess, BuildIAttribute(CharAttributes(st)))
		}
		log.Printf("quest: uid=%d 升 %d 级 -> Lv%d", st.UID, levels, st.Level)
	}
}

// spawnZhanmoMonster 在玩家附近刷一只斩妖怪实体（NPC 段，特殊 type）。
func (s *Server) spawnZhanmoMonster(sess *session) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	st := sess.actor.State
	id := int32(299999) // 斩妖怪专用实体 id，避开普通 NPC 与玩家
	n := NPC{Scene: st.SceneID, X: st.PosX + 2, Y: st.PosY, Icon: 21001, Type: "zhanmo", Name: "斩妖怪", Title: ""}
	s.sendPacket(sess, BuildPlayerDetail(id, n.Icon, 1, n.Name, n.Title, "", 1, 1))
	s.sendPacket(sess, BuildAddNPC(id, n.Icon, n.Name, n.X, n.Y, n.Title))
	s.sendPacket(sess, BuildPlayerInfoFull(id, 0, n.Title, n.Name, 0))
	s.sendPacket(sess, BuildNameTitleColor(id, npcNameColorDefault))
	menu := NPCMenuFor(id, n)
	// 覆盖斩妖怪菜单为"攻击它"
	menu.Title = "一只斩妖怪拦住了去路！"
	menu.Options = []MenuOption{{Type: "text", Text: "攻击它", State: 0}, {Type: "text", Text: "算了", State: 0}}
	menu.Actions = []MenuAction{{Kind: "zhanmo_fight"}, {Kind: "nothing"}}
	menuMu.Lock()
	menuTable[id] = menu
	menuMu.Unlock()
}

// BuildGotoPositionReturn 构造 pid=494：[i32 uid][i32 scene][i32 x][i32 y]。
func BuildGotoPositionReturn(uid, scene, x, y int32) []byte {
	p := u32LE(494)
	for _, v := range []int32{uid, scene, x, y} {
		p = append(p, i32LE(v)...)
	}
	return p
}

// HandleMove 处理 37/498：客户端点地面/移动路径回报。
// 37 是单向路径报告（无回包）；498 落库 + 回 494（Python 踩坑：不落库会导致
// 战斗结束/换图回场景时坐标回退）。
func (s *Server) HandleMove(sess *session, payload []byte, reply bool) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	x := readI32(payload, 4)
	y := readI32(payload, 8)
	if x < 0 || x >= 1000 || y < 0 || y >= 1000 {
		return
	}
	st := sess.actor.State
	st.PosX, st.PosY = x, y
	// 坐标落盘（走 actor 之外的直接 SavePlayer，与 Python 一致）
	if s.Cfg != nil {
		if err := SavePlayer(s.Cfg.PlayersDir, st.UID, st); err != nil {
			log.Printf("move: uid=%d 坐标落盘失败: %v", st.UID, err)
		}
	}
	// 498 才回 494；37 是单向路径报告，不回（回多会让客户端反复寻路）
	if reply {
		s.sendPacket(sess, BuildGotoPositionReturn(int32(st.UID), st.SceneID, x, y))
	}
}

// itoaI32 简单 int32 -> 十进制字符串（避免 strconv 导入冲突）。
func itoaI32(v int32) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	buf := [12]byte{}
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
