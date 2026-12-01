package fs2server

import (
	"log"
	"os"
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

// saveCoord 在服务端权威点（战斗回城、NPC 传送）落盘坐标。
// 这些坐标由服务端自己构造，不依赖客户端上报，是重登录位置还原的最终来源。
func (s *Server) saveCoord(st *PlayerState, reason string) {
	if s == nil || s.Cfg == nil || st == nil {
		return
	}
	if err := SavePlayer(s.Cfg.PlayersDir, st.UID, st); err != nil {
		log.Printf("saveCoord(%s): uid=%d 落盘失败: %v", reason, st.UID, err)
	} else if os.Getenv("FS2_DUMP_MOVE") != "" {
		log.Printf("SAVE_COORD reason=%s uid=%d scene=%d (%d,%d)",
			reason, st.UID, st.SceneID, st.PosX, st.PosY)
	}
}

// 方向字节 1-8 对应的格坐标增量。
// Lua DIR_* 表（waiter.lua.dec:3-10）是 0-7：0=RIGHT_DOWN 1=LEFT_DOWN 2=LEFT_UP
// 3=RIGHT_UP 4=DOWN 5=LEFT 6=UP 7=RIGHT；抓包字节为 1-8（+1 编码，无 0）。
//   1 RIGHT_DOWN  2 LEFT_DOWN  3 LEFT_UP  4 RIGHT_UP
//   5 DOWN        6 LEFT       7 UP       8 RIGHT
//
// 方向表来自 C++ 客户端反编译（2026-12-01，权威）：
// fsrunner.exe 的 0xA44810 把 (dx,dy) 与全局表 0xC82DE0 的 9 组 [dx,dy] 逐一比对，
// 命中即返回方向字节 0..8；该表即 path 字节的编码定义。原样抄录：
//
//	dir:  0       1       2       3       4       5       6       7       8
//	dx:   0      +1      -1      -1      +1       0      -1       0      +1
//	dy:   0      -1      -1      +1      +1      -1       0      +1       0
//
// 即 8=RIGHT 只有 x 分量（dy=0）。此前按抓包过拟合曾把 dy[8] 误设为 +1，
// 反编译证实应回退为 0。y 轴与 Lua 语义相反（UP 使存档 y 增大）。
// 说明：37 包发送频率不稳定（timestamp 恒 0），按包数×固定步长估算有固有误差，
// 目标是重登录回到下线附近、不跳回固定点/边界即可，不追求逐格精确。
var moveDirDX = [9]int32{0, 1, -1, -1, 1, 0, -1, 0, 1}
var moveDirDY = [9]int32{0, -1, -1, 1, 1, -1, 0, 1, 0}

// envI32 读整数字段的环境变量，非法/缺省返回 def。
func envI32(key string, def int32) int32 {
	v := os.Getenv(key)
	if v == "" {
		return def
	}
	var x int32
	neg := false
	for i := 0; i < len(v); i++ {
		c := v[i]
		if i == 0 && (c == '-' || c == '+') {
			neg = c == '-'
			continue
		}
		if c < '0' || c > '9' {
			return def
		}
		x = x*10 + int32(c-'0')
	}
	if neg {
		x = -x
	}
	return x
}

// applyMovePath 从 37 包推算这一秒的位移。
// 关键（真机抓包 181 包证实）：path 恒为 11 个方向字节、timestamp 恒 0，
// 相邻包无规律重叠 —— 它是「客户端当前寻路方向序列」，不是「已走过的增量」。
// 直接把 11 个方向全累加 = 假设每秒走 11 格，必然漂到边界。
// 正确做法：对 11 个方向求净位移，再按 step（每秒实际格数，默认 2）缩放。
// step 校准（2026-12-01 真机）：走 25 格时 4 个 37 包 net 累计 -18，
// 默认 step=7（重登录回到下线附近即可，不追求逐格精确），可用 FS2_MOVE_STEP 覆盖。
func applyMovePath(st *PlayerState, payload []byte) (sx, sy int32, ok bool) {
	if len(payload) < 12 {
		return 0, 0, false
	}
	n := int(readI32(payload, 4))
	// 真机校准：n=1 的单方向包是转向/起步瞬间（如启程第一帧 07、02、06），
	// 不代表走过的位移；把它们计入会多算 20 格。真正寻路包恒为 11 字节。
	if n < 2 || n > 64 || 8+n+4 > len(payload) {
		return 0, 0, false
	}
	var dx, dy int32
	for _, d := range payload[8 : 8+n] {
		if d >= 1 && d <= 8 {
			dx += moveDirDX[d]
			dy += moveDirDY[d]
		}
	}
	if dx == 0 && dy == 0 {
		return 0, 0, false
	}
	step := envI32("FS2_MOVE_STEP", 7)
	if step < 1 {
		step = 1
	}
	// 按比例缩放：净方向 dx/n 是每步均值，乘 step 得这一秒的格数。
	sx = dx * step / int32(n)
	sy = dy * step / int32(n)
	// 缩放后为 0 但净方向非 0：至少走 1 格，保留方向。
	if sx == 0 && sy == 0 {
		if dx > 0 {
			sx = 1
		} else if dx < 0 {
			sx = -1
		}
		if dy > 0 {
			sy = 1
		} else if dy < 0 {
			sy = -1
		}
	}
	return sx, sy, true
}

// HandleMove 处理 37/498。
// 37：客户端寻路方向序列 → 按 FS2_MOVE_STEP 缩放推算坐标并落盘（重登录还原用）。
// 498：点地面，客户端上报绝对 x/y → 直接落库 + 回 494（权威坐标）。
func (s *Server) HandleMove(sess *session, payload []byte, reply bool) {
	dump := os.Getenv("FS2_DUMP_MOVE") != ""
	if dump {
		log.Printf("DUMP_MOVE reply=%v len=%d payload=%x", reply, len(payload), payload)
	}
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	st := sess.actor.State

	if !reply {
		oldX, oldY := st.PosX, st.PosY
		sx, sy, ok := applyMovePath(st, payload)
		if ok {
			st.PosX += sx
			st.PosY += sy
			// 格坐标保护（0 是合法边界值）
			if st.PosX < 0 {
				st.PosX = 0
			}
			if st.PosY < 0 {
				st.PosY = 0
			}
			if st.PosX >= 1000 {
				st.PosX = 999
			}
			if st.PosY >= 1000 {
				st.PosY = 999
			}
			if dump {
				log.Printf("MOVE_CALC uid=%d (%d,%d) -> (%d,%d) d=(%d,%d) net=(%d,%d)",
					st.UID, oldX, oldY, st.PosX, st.PosY, st.PosX-oldX, st.PosY-oldY, sx, sy)
			}
			s.saveCoord(st, "move_path")
		}
		return
	}

	// pid=498：点地面，客户端上报绝对坐标 [i32 x][i32 y]。
	x := readI32(payload, 4)
	y := readI32(payload, 8)
	if x < 0 || x >= 1000 || y < 0 || y >= 1000 {
		s.sendPacket(sess, BuildGotoPositionReturn(int32(st.UID), st.SceneID, st.PosX, st.PosY))
		return
	}
	st.PosX, st.PosY = x, y
	s.saveCoord(st, "goto_498")
	s.sendPacket(sess, BuildGotoPositionReturn(int32(st.UID), st.SceneID, x, y))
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
