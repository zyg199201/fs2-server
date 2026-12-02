package fs2server

import (
	"encoding/binary"
	"fmt"
	"log"
	"os"
	"time"

	"fs2server/proto"
)

// login.go —— 登录链路（握手之后的 rpc_server_* 主链路）与下行帧构造器。
//
// **手拼字节**，逐字节对齐 E:\封神2\fs2_emu_dev\tools\stub_login.py 的构造器。
// 这些帧的布局是 stub_login.py 实测确认的（例如 284 hero_prop 的字段顺序、
// 273 uid_list 的长度前缀、17 add_player 的 9 个 i32），不是从 rpc.cfg 反推的，
// 所以不走 proto.PackCall —— 那边有 `len(values) == len(arg_list)-2` 的硬约束，
// 套不上这些 C++ 直处理帧。
//
// **宽松鉴权（LAX）**：照抄 stub_login.py:60 的 `LAX = True`。密码不校验、
// 未注册账号自动建号。这是局域网私服的定位，不是公网鉴权，文件头写明以免误读。

// 登录链路涉及的 pid（rpc_server_* 是 C2S，客户端发；应答是 rpc_client_*，S2C）。
const (
	pidVersionCheck    = 2    // rpc_server_version
	pidVerify          = 60   // rpc_server_verify
	pidRequestLoginKey = 62   // rpc_server_request_login_key
	pidUseLoginKey     = 63   // rpc_server_use_login_key
	pidLogin           = 64   // rpc_server_login
	pidNewUID          = 66   // rpc_server_new_uid
	pidFastRegister    = 71   // rpc_server_fast_register
	pidUpdatePlayer    = 80   // rpc_server_update_player
	pidClickNPC        = 36   // rpc_server_click_npc
	pidMenuReturn      = 331  // rpc_server_menu_return
	pidAcceptMission   = 488  // rpc_server_try_accept_mission
	pidFinishMission   = 489  // rpc_server_try_finish_mission
	pidMove            = 37   // rpc_server_player_move
	pidGoto            = 498  // rpc_server_goto_position
	pidFightCmd        = 325  // rpc_server_fight_cmd
	pidDrawDone        = 324  // rpc_server_draw_done（回合演绎完毕，推进下一回合的同步信号）
	pidGroupCurrent    = 635  // rpc_server_group_current（切换装备/天赋系）
	pidPing            = 1040 // rpc_server_ping
)

// 登录链路的固定应答（见 stub_login.py 的 build_*_return）。
const (
	pidVersionReturn    = 3    // rpc_client_version_return
	pidRegisterReturn   = 260  // rpc_client_fast_register_return
	pidResponseLoginKey = 264  // rpc_client_response_login_key
	pidLoginReturn      = 270  // rpc_client_login_return
	pidNewUIDReturn     = 271  // rpc_client_new_uid_return
	pidUIDList          = 273  // rpc_client_uid_list
	pidUseLoginKeyRet   = 275  // rpc_client_use_login_key_return
	pidVerifyReturn     = 266  // rpc_client_verify_return
	pidPingReturn       = 1039 // rpc_client_ping
)

// loginKey 是 264 固定回的那个 key（stub_login.py:190 的默认值）。
const loginKey = "stubkey01"

// defaultIcon 是拿不到角色 icon 时的兜底（stub_login.py:7719 也是 10001）。
const defaultIcon = int32(10001)

// UIDEntry 是 273 uid_list 里的一条角色。
type UIDEntry struct {
	ID     int32
	Name   string
	Icon   int32
	Level  int32
	School int32
}

// i32LE 小端 int32。
func i32LE(v int32) []byte {
	b := make([]byte, 4)
	binary.LittleEndian.PutUint32(b, uint32(v))
	return b
}

// strLE 是 [u32 长度][UTF-8 字节] 的长度前缀字符串。
// stub_login.py 的 `_rd_str` / `struct.pack("<I", len(nb)) + nb` 就是这一对。
func strLE(s string) []byte {
	b := []byte(s)
	out := make([]byte, 4+len(b))
	binary.LittleEndian.PutUint32(out, uint32(len(b)))
	copy(out[4:], b)
	return out
}

// readI32 从 pos 处取一个小端 i32；越界返回 0。
func readI32(p []byte, pos int) int32 {
	if pos < 0 || pos+4 > len(p) {
		return 0
	}
	return int32(binary.LittleEndian.Uint32(p[pos:]))
}

// readStrLE 从 pos 处取一个长度前缀字符串，返回 (值, 新偏移)；越界返回 ("", pos)。
// 等价于 stub_login.py:134 的 `_rd_str`。
func readStrLE(p []byte, pos int) (string, int) {
	if pos+4 > len(p) {
		return "", pos
	}
	n := int(binary.LittleEndian.Uint32(p[pos : pos+4]))
	pos += 4
	if pos+n > len(p) {
		return "", pos
	}
	return string(p[pos : pos+n]), pos + n
}

// BuildVersionReturn 构造 pid=3：[i32 ret][str encoding]。
// stub_login.py:169 的 build_version_return；encoding 恒传 "UTF-8"，客户端据此解码。
func BuildVersionReturn(ret int32, encoding string) []byte {
	p := i32LE(pidVersionReturn)
	p = append(p, i32LE(ret)...)
	p = append(p, strLE(encoding)...)
	return p
}

// BuildVerifyReturn 构造 pid=266：[i32 result][str msg][u32 hostCount=1][i32 hid][i32 uidCount]。
// stub_login.py:176 的 build_verify_return。
func BuildVerifyReturn(hid int32, uidCount int32, result int32, msg string) []byte {
	p := i32LE(pidVerifyReturn)
	p = append(p, i32LE(result)...)
	p = append(p, strLE(msg)...)
	p = append(p, i32LE(1)...) // host count
	p = append(p, i32LE(hid)...)
	p = append(p, i32LE(uidCount)...)
	return p
}

// BuildPingReturn 构造 pid=1039：[i32 time]（原样回显）。
// stub_login.py:8728-8733 的 ping_return；316 timeframe 是单向心跳，不回。
func BuildPingReturn(t int32) []byte {
	p := i32LE(pidPingReturn)
	return append(p, i32LE(t)...)
}

// BuildRegisterReturn 构造 pid=260：[i32 result][str msg]。stub_login.py:185。
func BuildRegisterReturn(result int32, msg string) []byte {
	p := i32LE(pidRegisterReturn)
	p = append(p, i32LE(result)...)
	p = append(p, strLE(msg)...)
	return p
}

// BuildResponseLoginKey 构造 pid=264：[i32 host_id][str key]。stub_login.py:190。
func BuildResponseLoginKey(hostID int32, key string) []byte {
	p := i32LE(pidResponseLoginKey)
	p = append(p, i32LE(hostID)...)
	p = append(p, strLE(key)...)
	return p
}

// BuildUseLoginKeyReturn 构造 pid=275：[i32 result][str msg]。stub_login.py:197。
func BuildUseLoginKeyReturn(result int32, msg string) []byte {
	p := i32LE(pidUseLoginKeyRet)
	p = append(p, i32LE(result)...)
	p = append(p, strLE(msg)...)
	return p
}

// BuildUIDList 构造 pid=273：[u32 count] + 每项 [i32 id][str name][i32 icon][i32 grade][i32 school]。
// stub_login.py:202 的 build_uid_list。
func BuildUIDList(chars []UIDEntry) []byte {
	p := i32LE(pidUIDList)
	p = append(p, i32LE(int32(len(chars)))...)
	for _, c := range chars {
		p = append(p, i32LE(c.ID)...)
		p = append(p, strLE(c.Name)...)
		p = append(p, i32LE(c.Icon)...)
		p = append(p, i32LE(c.Level)...)
		p = append(p, i32LE(c.School)...)
	}
	return p
}

// BuildLoginReturn 构造 pid=270：[i32 result][str msg]。stub_login.py:215。
func BuildLoginReturn(result int32, msg string) []byte {
	p := i32LE(pidLoginReturn)
	p = append(p, i32LE(result)...)
	p = append(p, strLE(msg)...)
	return p
}

// BuildNewUIDReturn 构造 pid=271：[i32 result][str msg]。stub_login.py:220。
func BuildNewUIDReturn(result int32, msg string) []byte {
	p := i32LE(pidNewUIDReturn)
	p = append(p, i32LE(result)...)
	p = append(p, strLE(msg)...)
	return p
}

// BuildEnterScene 构造 pid=28：3 个 i32（scene/x/y）。stub_login.py:6850。
// 注意 x/y 是**像素**：进图时按 格坐标*16 换算（stub_login.py:7716）。
func BuildEnterScene(scene, x, y int32) []byte {
	p := i32LE(28)
	p = append(p, i32LE(scene)...)
	p = append(p, i32LE(x)...)
	p = append(p, i32LE(y)...)
	return p
}

// BuildHeroProp 构造 pid=284：
// [i32 uid][str name][i32 icon][i32 layout][i32 grade][str title][str org]
// [i32 cash][i32 yuanbao][i32 vyuanbao][i32 equip_version]。
// stub_login.py:6856 的 build_hero_prop。
// 必须先发这一帧：客户端内部会调 fs2_preload_hero 异步预加载角色动作资源。
func BuildHeroProp(uid int32, name string, icon, layout, grade int32,
	title, org string, cash, yuanbao, vyuanbao, equipVersion int32) []byte {
	p := i32LE(284)
	p = append(p, i32LE(uid)...)
	p = append(p, strLE(name)...)
	p = append(p, i32LE(icon)...)
	p = append(p, i32LE(layout)...)
	p = append(p, i32LE(grade)...)
	p = append(p, strLE(title)...)
	p = append(p, strLE(org)...)
	p = append(p, i32LE(cash)...)
	p = append(p, i32LE(yuanbao)...)
	p = append(p, i32LE(vyuanbao)...)
	p = append(p, i32LE(equipVersion)...)
	return p
}

// BuildPlayerDetail 构造 pid=290：msg_player_detail_prop_s 的 12 个字段
// [i32 uid][i32 icon][i32 version][str title][str name][i32 grade][i32 school]
// [i32 jingjie][str org_name][str skill_class][i32 parts_weapon][i32 vip]。
// stub_login.py:1435 的 build_player_detail（字段顺序照 msg_player_detail_prop_s）。
// 作用：先把 uid->icon 映射写进客户端 player_prop_cache，之后 add_player 才有条目。
func BuildPlayerDetail(uid, icon, grade int32, name, title, orgName string,
	school, jingjie int32) []byte {
	p := i32LE(290)
	p = append(p, i32LE(uid)...)
	p = append(p, i32LE(icon)...)
	p = append(p, i32LE(0)...) // detail_version
	p = append(p, strLE(title)...)
	p = append(p, strLE(name)...)
	p = append(p, i32LE(grade)...)
	p = append(p, i32LE(school)...)
	p = append(p, i32LE(jingjie)...)
	p = append(p, strLE(orgName)...)
	p = append(p, strLE("")...) // skill_class
	p = append(p, i32LE(0)...)  // parts_weapon
	p = append(p, i32LE(0)...)  // iVipLv
	return p
}

// BuildAddPlayer 构造 pid=17：msg_new_player_s 的 9 个 i32
// [uid][icon][pos][version][addon][speed][flytoolid][timestamp][parts_weapon]。
// stub_login.py:6841。
//
// **pos 是打包坐标** (x<<16)|(y&0xFFFF)，不是两个 int —— C++ add_player 内部会
// eax>>16 / &0xFFFF 拆回 x,y（stub_login.py:6879 build_add_npc 有同款打包与警告）。
// 早期版本把 x/y 拆成两个 int，整包字段错位。
func BuildAddPlayer(uid, icon, pos, version int32) []byte {
	p := i32LE(17)
	for _, v := range []int32{uid, icon, pos, version, 0, 0, 0, 0, 0} {
		p = append(p, i32LE(v)...)
	}
	return p
}

// BuildUserLoginFinish 构造 pid=300：只有 pid，**无参数**。stub_login.py:6896。
func BuildUserLoginFinish() []byte {
	return i32LE(300)
}

// packPos 把格坐标打包成 add_player / add_npc 用的单 int。
func packPos(x, y int32) int32 {
	return (x << 16) | (y & 0xFFFF)
}

// handleLogin 处理 8 条登录主链路的 pid，**优先于** s.Dispatch。
// 它们的应答是手拼帧（本文件），不是走 handler。
// 返回 false 表示"这个 pid 不归登录链路管"，调用方继续走 Dispatch / 兜底。
func (s *Server) handleLogin(sess *session, pid uint32, payload []byte) bool {
	switch int(pid) {
	case pidVersionCheck, pidVerify, pidRequestLoginKey, pidUseLoginKey,
		pidLogin, pidNewUID, pidFastRegister, pidUpdatePlayer,
		pidClickNPC, pidMenuReturn, pidAcceptMission, pidFinishMission,
		pidMove, pidGoto, pidFightCmd, pidDrawDone, pidGroupCurrent, pidPing:
	default:
		return false
	}
	switch int(pid) {
	case pidVersionCheck:
		// [i32 version] -> 回 3（stub_login.py:7610）
		s.sendPacket(sess, BuildVersionReturn(0, "UTF-8"))
	case pidVerify:
		// [str ums][str passwd][i32 ums_type]（stub_login.py:144 parse_verify_t）
		ums, pos := readStrLE(payload, 4)
		pwd, pos := readStrLE(payload, pos)
		utype := readI32(payload, pos)
		result := s.ensureAccount(sess, ums, pwd, utype)
		s.sendPacket(sess, BuildVerifyReturn(s.serverID(sess), int32(len(s.UIDsForUMS(sess.ums))), result, ""))
	case pidRequestLoginKey:
		// [i32 host_id]（stub_login.py:7618）
		hostID := readI32(payload, 4)
		if len(payload) < 8 {
			hostID = s.serverID(sess)
		}
		s.sendPacket(sess, BuildResponseLoginKey(hostID, loginKey))
	case pidUseLoginKey:
		// 回 275，然后推 273 角色列表（stub_login.py:7872-7883）。
		// 游戏服连接不带 ums，必须按 Python ACTIVE_UMS 继承验证服的账号。
		ums := resolveUMS(sess.ums)
		sess.ums = ums
		s.sendPacket(sess, BuildUseLoginKeyReturn(0, ""))
		s.sendPacket(sess, BuildUIDList(s.UIDsForUMS(ums)))
	case pidLogin:
		// [i32 uid] -> 回 270 + 进图三连（stub_login.py:7670-7996）
		uid := uint32(readI32(payload, 4))
		s.sendPacket(sess, BuildLoginReturn(0, ""))
		st := s.Players[uid]
		if st == nil {
			log.Printf("login: uid=%d 不在 Players 表（无存档）", uid)
			s.sendPacket(sess, BuildEnterScene(defaultScene, 100*16, 100*16))
			return true
		}
		// 收口 Task 12 I1 + Task 17 concern C4：两处 uid 口径统一。
		st.UID = uid
		s.spawnActor(sess, st)
		s.sendEnterGame(sess, st)
	case pidFastRegister:
		// [str ums][str pwd][str licence][str real_name][str idcard]
		// stub_login.py:8282 parse_register：宽松模式只取 ums/pwd 落地。
		ums, pos := readStrLE(payload, 4)
		pwd, _ := readStrLE(payload, pos)
		result := int32(0)
		if ums == "" {
			result = -1
		} else {
			snapshot := map[string]*Account{}
			s.mu.Lock()
			if _, ok := s.Accounts[ums]; !ok {
				s.Accounts[ums] = &Account{UMS: ums, Password: pwd}
			}
			for k, v := range s.Accounts {
				snapshot[k] = v
			}
			dir := ""
			if s.Cfg != nil {
				dir = s.Cfg.AccountsDir
			}
			s.mu.Unlock()
			if dir != "" {
				if err := SaveAccounts(dir, snapshot); err != nil {
					log.Printf("register: 账号落盘失败 ums=%q: %v", ums, err)
					result = -1
				}
			}
		}
		s.sendPacket(sess, BuildRegisterReturn(result, ""))
	case pidClickNPC:
		// [i32 npcnum] -> 326 菜单
		s.HandleClickNPC(sess, readI32(payload, 4))
	case pidMenuReturn:
		// [i32 menuid(=npcid)][i32 index]
		s.HandleMenuReturn(sess, readI32(payload, 4), readI32(payload, 8))
	case pidAcceptMission:
		s.HandleAcceptMission(sess, payload)
	case pidFinishMission:
		s.HandleFinishMission(sess, payload)
	case pidMove:
		// [i32 x][i32 y]；37 是单向路径报告，不回包。
		s.HandleMove(sess, payload, false)
	case pidGoto:
		// 498 点地面：落库 + 回 494。
		s.HandleMove(sess, payload, true)
	case pidFightCmd:
		s.HandleFightCmd(sess, payload)
	case pidDrawDone:
		// 324 rpc_server_draw_done（客户端回合演绎队列执行到桶尾 normal_cmd_end
		// 时发出，紧邻 prepare_next_turn 的回合 +1）——下一回合 18/19/16 的
		// 精确推进信号，见 HandleDrawDone。arg_count=1（i32 演绎完成的回合号），
		// 必须把 payload 一起传下去：只按 fs.Turn 记会导致迟到 324 污染门控
		// （服务端已 +1 后收到旧回合 324 → DrawDoneTurn 记成新回合 → 下一回合
		// 结算时误判"客户端已演完"→ 连发两次 18 跳回合）。
		s.HandleDrawDone(sess, payload)
	case pidGroupCurrent:
		// 635 rpc_server_group_current(sel_index)：角色面板切换装备/天赋系。
		// payload = [i32 pid][i32 sel_index]，sel_index 就是真实系号（11/12/13，
		// 基线 stub_login.py:8487 实测注释：客户端 11/13 互换只发生在本地 UI，
		// 发出的参数不做反换）。流程：写 st.Depart → 落盘 → 回 614 [i32 depart]
		// → 按新系重发 497（客户端主面板按 497 内容分组显示，不重发就"切了没生效"）。
		dep := readI32(payload, 4)
		if dep < 11 || dep > 13 {
			dep = departDefault
		}
		if sess.actor != nil && sess.actor.State != nil {
			st := sess.actor.State
			st.Depart = dep
			if s.Cfg != nil {
				if err := SavePlayer(s.Cfg.PlayersDir, st.UID, st); err != nil {
					log.Printf("group_current: uid=%d 落盘 depart=%d 失败: %v", st.UID, dep, err)
				}
			}
			s.sendSkillList497(sess, castableSkillIDs(st))
		}
		s.sendPacket(sess, append(u32LE(614), i32LE(dep)...))
	case pidPing:
		// [i32 time][i32 fps] -> 1039 原样回显 time。
		s.sendPacket(sess, BuildPingReturn(readI32(payload, 4)))
	case pidNewUID:
		// [i32 icon][i32 unk][str name]（stub_login.py:8252-8255 实测布局）
		icon := readI32(payload, 4)
		namePos := 12
		name, _ := readStrLE(payload, namePos)
		ums := resolveUMS(sess.ums) // 游戏服连接须继承验证服账号
		sess.ums = ums
		result := int32(0)
		if name != "" {
			if _, err := s.NewCharacter(ums, icon, name); err != nil {
				log.Printf("new_uid: 建号失败 name=%q: %v", name, err)
				result = -1
			}
		} else {
			result = -1
		}
		s.sendPacket(sess, BuildNewUIDReturn(result, ""))
		s.sendPacket(sess, BuildUIDList(s.UIDsForUMS(ums)))
	case pidUpdatePlayer:
		// [i32 uid] -> 回 290（stub_login.py:7662-7669 是发 290，
		// 文件头那条"82/290"按 Python 真值取 290）
		uid := uint32(readI32(payload, 4))
		if st := s.Players[uid]; st != nil {
			s.sendPlayerDetail(sess, st)
		}
	}
	return true
}

// ensureAccount 是宽松模式（LAX）下的账号落地：密码不校验，没有就自动建号。
// 照抄 stub_login.py:7481 do_verify 的 `LAX and not exists -> register` 分支。
func (s *Server) ensureAccount(sess *session, ums, pwd string, umsType int32) int32 {
	if sess == nil {
		return -1
	}
	s.mu.Lock()
	_, exists := s.Accounts[ums]
	if !exists {
		s.Accounts[ums] = &Account{UMS: ums, Password: pwd, UMSType: umsType}
		log.Printf("lax: 自动建号 ums=%q type=%d", ums, umsType)
	}
	var snapshot map[string]*Account
	var dir string
	if !exists && s.Cfg != nil {
		snapshot = make(map[string]*Account, len(s.Accounts))
		for k, v := range s.Accounts {
			snapshot[k] = v
		}
		dir = s.Cfg.AccountsDir
	}
	s.mu.Unlock()
	SetActiveUMS(ums) // Python: ACTIVE_UMS = ums（游戏服连接靠它继承账号）
	if snapshot != nil {
		// 同步落盘：后台 goroutine 会在测试 TempDir 清理之后才写文件，
		// 造成 unlinkat 失败（与 logout 存档竞态同一类问题）。
		if err := SaveAccounts(dir, snapshot); err != nil {
			log.Printf("lax: 账号落盘失败 ums=%q: %v", ums, err)
		}
	}
	sess.ums = ums
	return 0
}

// Account 是一份宽松模式的账号记录（密码只存不校验）。
type Account struct {
	UMS      string
	Password string
	UMSType  int32
}

// UIDsForUMS 把一个账号的角色列表变成 273 uid_list 的条目。
func (s *Server) UIDsForUMS(ums string) []UIDEntry {
	if ums == "" {
		return nil
	}
	out := []UIDEntry{}
	for _, st := range s.Players {
		if st.UMS != ums {
			continue
		}
		icon := st.Icon
		if icon == 0 {
			icon = defaultIcon
		}
		out = append(out, UIDEntry{
			ID:     int32(st.UID),
			Name:   st.Name,
			Icon:   icon,
			Level:  int32(st.Level),
			School: st.School,
		})
	}
	return out
}

// defaultScene 是拿不到角色场景时的兜底（stub_login.py:7711 也是 1001）。
const defaultScene = int32(1001)

// defaultGrid 是拿不到角色坐标时的兜底格坐标（stub_login.py:7712 的 100,100）。
const defaultGrid = int32(100)

// spawnActor 登录成功后把角色变成 actor：
// **必须设 a.UID == a.State.UID**（Task 12 I1 裁决 + Task 17 concern C4 的收口），
// 否则 World.Register / Scene.Members / chat 广播的键会不一致。
func (s *Server) spawnActor(sess *session, st *PlayerState) {
	a := &PlayerActor{
		UID:   st.UID,
		State: st,
		// 养成 handler 拿不到 Server.Cfg，注入存档目录供 SaveMsg 在 Dir 留空时回退。
		PlayersDir: s.Cfg.PlayersDir,
		// Conn 是**下行包装器** wireConn，不是原始 net.Conn：
		// actor.Run() 的 `a.Conn.Write(b)` 原样写的是 handler 打的裸 FPacket，
		// EncodeChunk 与发送锁都在 wireConn.Write 里（见 server.go 的 wireConn 说明），
		// 因此 actor.go 与 handlers/*.go 一行都不用改。
		Conn: sess.wire,
		In:   make(chan Msg, 10),
		Out:  make(chan []byte, 32),
	}
	go a.Run()
	if s.World != nil {
		s.World.Register(a)
		s.World.JoinScene(st.SceneID, a, float32(st.PosX), float32(st.PosY))
	}
	sess.actor = a
	log.Printf("login: uid=%d 上线 name=%q scene=%d", st.UID, st.Name, st.SceneID)
}

// sendEnterGame 是进图全量下发，顺序严格对齐 stub_login.py:7920-8250：
//
//	270 -> 28 enter_scene -> 284 hero_prop -> 290 player_detail
//	    -> sleep(600ms) -> 17 add_player -> 284 rebind
//	    -> [406 pets] -> 497 skill_list -> 293 shortcut
//	    -> 471/467/482 任务三连 -> 82 player_info -> NPC 推送
//	    -> 495/491 属性 -> 300 user_login_finish -> 472 mission_login_finish
//
// 坑（PROJECT.md §10）：不推 29（goto 会让角色漂移、名字消失）；
// 284 必须发两次（第一次 add_player 前预加载，第二次 rebind 控制角色）；
// 497/293 有技能才发（空表卡"正在进入游戏"）；472 必须补（否则任务追踪不生效）。
func (s *Server) sendEnterGame(sess *session, st *PlayerState) {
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
	st.Normalize()

	// 1) enter_scene：坐标是像素 = 格坐标 * 16，取存档坐标
	s.sendPacket(sess, BuildEnterScene(st.SceneID, st.PosX*16, st.PosY*16))
	// 2) hero_prop 必须先于 290：客户端内部异步预加载角色动作资源
	s.sendPacket(sess, BuildHeroProp(uid, name, icon, 0, grade, st.Title, st.Faction,
		int32(st.Cash), int32(st.Yuanbao), 0, 1))
	// 3) player_detail：先把 uid->icon 映射写进 player_prop_cache
	s.sendPlayerDetail(sess, st)
	// 4) 给客户端建缓存条目的时间（原 15 秒缩到 0.6 秒）
	time.Sleep(600 * time.Millisecond)
	// 5) add_player：pos 是打包坐标，取存档坐标
	s.sendPacket(sess, BuildAddPlayer(uid, icon, packPos(st.PosX, st.PosY), 1))
	// 6) hero_prop rebind：让 set_control_char_id 真正生效（第一次时角色实体还不存在）
	s.sendPacket(sess, BuildHeroProp(uid, name, icon, 0, grade, st.Title, st.Faction,
		int32(st.Cash), int32(st.Yuanbao), 0, 1))

	// 6.5) 406 宠物栏：rebind 之后、497 之前，对每个灵兽实例主动下发一次
	// rpc_client_summon_info（stub_login.py 有宠才发，所以空栏一帧都不发）。
	// 主包能直连 proto.PackCall（Server.RpcCfg 由 main.go 注入），不必走
	// handlers.Send —— 那条路会形成 fs2server ↔ handlers 循环依赖。
	if s.RpcCfg != nil {
		for i := range st.Summons {
			pak, err := proto.PackCall(s.RpcCfg, 406, BuildSummonInfoValues(&st.Summons[i]))
			if err != nil {
				log.Printf("login: uid=%d 打包 406(summid=%d) 失败: %v", st.UID, st.Summons[i].SummonID, err)
				continue
			}
			s.sendPacket(sess, pak.Bytes())
		}
		// 6.6) 出战灵兽"参战"标记（fid 395 rpc_client_set_summon_fight，单参数
		// summon_id）：客户端 hero 数据 fight_summon_id 是灵兽头像显隐的唯一开关
		// ——主界面 hero_panel.lua.dec:415 监听 fight_summon_id_change，战斗内
		// fight_prop_wnd.init 再从 hero_panel 拷贝可见性（fight_prop_wnd.lua.dec
		// "wnd_summon_bg…btn_summon_image" 那段）。漏发 395 → 主界面与战斗里
		// 右上角灵兽头像都不显示、点不开（真机 12-02 实证）。
		// 法宝头像（1102 rpc_client_fabao_setfight）暂不发：它还要 1098/1099
		// 法宝资料包先填充 hero.fabao_prop_list 才有图可显，属法宝上线补全。
		for i := range st.Summons {
			if st.Summons[i].SummonID == st.FightSummonID && st.FightSummonID != 0 {
				pak, err := proto.PackCall(s.RpcCfg, 395, []interface{}{int32(st.Summons[i].SummonID)})
				if err != nil {
					log.Printf("login: uid=%d 打包 395(summon=%d) 失败: %v", st.UID, st.FightSummonID, err)
					continue
				}
				s.sendPacket(sess, pak.Bytes())
				break
			}
		}
	}

	// 7) 技能列表 + 快捷栏（每组只发最高级，客户端按 sub(skill_id,1,-3) 聚合）
	s.sendSkillList497(sess, st.Skills)

	// 8) 任务三连：登录时只给面板显示用的测试任务；
	//    真正的斩妖任务由 NPC 菜单 488 接取（见 Task 7）。
	s.sendPacket(sess, BuildMissionInfo("stub_test_mission_1", "初入封神", "【主线剧情】",
		"来自本地 Go 服务端的测试任务。", [][2]interface{}{{0, "去找守卫聊聊"}}))
	s.sendPacket(sess, BuildAddMission("stub_test_mission_1", 0))
	s.sendPacket(sess, BuildTrackDesc("stub_test_mission_1", 0, "去找守卫聊聊",
		[]string{"去找守卫聊聊"}, []TrackTarget{{8002, 78, 104, "守卫"}}))

	// 9) player_info
	s.sendPacket(sess, BuildPlayerInfo(uid, name))

	// 10) 场景 NPC 推送（Task 6 实装，当前留空）
	s.pushSceneNPCs(sess, st.SceneID)

	// 11) 属性
	s.sendPacket(sess, BuildIAttribute(CharAttributes(st)))
	s.sendPacket(sess, BuildCAttribute([][2]interface{}{
		{propCName, st.Name}, {propCTitle, st.Title}, {propCFaction, st.Faction},
	}))

	// 12) user_login_finish + mission_login_finish（472 必须补，否则任务追踪不切换类型）
	s.sendPacket(sess, BuildUserLoginFinish())
	s.sendPacket(sess, BuildMissionLoginFinish())
}

// sendSkillList497 下发 497 技能列表 + 前 6 格快捷栏（登录全量、635 切系
// 按新系过滤——调用方决定传 st.Skills 还是 castableSkillIDs(st)）。
// 客户端主面板按 497 内容分组显示，切系不重发就"切了没生效"。
func (s *Server) sendSkillList497(sess *session, sids []uint32) {
	data, err := LoadSkillData()
	if err != nil {
		return
	}
	entries := []SkillEntry{}
	for _, sid := range sids {
		sidStr := fmt.Sprintf("%07d", sid)
		info := data.ByID[sidStr]
		lv := int32(1)
		if info != nil {
			lv = int32(info.Req)
			if lv < 1 {
				lv = 1
			}
		}
		desc := ""
		if info != nil {
			desc = info.Name
		}
		entries = append(entries, SkillEntry{ID: sidStr, Level: lv, Desc: desc})
	}
	if len(entries) == 0 {
		return
	}
	s.sendPacket(sess, BuildSkillList(entries))
	ids := make([]string, 0, len(entries))
	for i, e := range entries {
		if i >= 6 { // 快捷栏先填前 6 格
			break
		}
		ids = append(ids, e.ID)
	}
	s.sendPacket(sess, BuildShortcutAddSkill(ids))
}

// pushSceneNPCs 委托给 npcs.go 的真实实现（NPC 实体 + 金名 + 菜单登记）。
func (s *Server) pushSceneNPCs(sess *session, sceneID int32) {
	if s.DisableNPCPush {
		return
	}
	s.pushSceneNPCsImpl(sess, sceneID)
}

// sendPlayerDetail 发 290。80 update_player 与进图三连共用。
func (s *Server) sendPlayerDetail(sess *session, st *PlayerState) {
	icon := st.Icon
	if icon == 0 {
		icon = defaultIcon
	}
	s.sendPacket(sess, BuildPlayerDetail(
		int32(st.UID), icon, int32(st.Level),
		st.Name, st.Title, st.Faction,
		st.School, int32(st.JIngjie),
	))
}

// logout 下线：存档 + 注销在线表 + 关 actor。只跑一次。
//
// 注意 World.Unregister 只删 uidScene 索引、不调 Scene.Leave（Task 17 concern C6），
// 场景成员表的清理仍是未闭合项，本任务不修。
func (s *Server) logout(sess *session) {
	if sess == nil {
		return
	}
	sess.logoutOnce.Do(func() {
		a := sess.actor
		if a == nil {
			return
		}
		// 存档在 handler goroutine 同步完成：actor 此时即将 Close，若绕一圈
		// In/ack 反而拉长窗口，让测试的 TempDir 清理抢在落盘前（已实测）。
		// 运行期的 HP/MP/exp 变更另走 SaveMsg（actor 内落盘），两者不并发。
		if a.State != nil && s.Cfg != nil {
			// 测试 TempDir 可能在异步 logout 之前就被清理；此时目录不存在，
			// 写进去反而会让 cleanup 报 "directory not empty"。生产环境目录
			// 由启动流程创建，恒存在，故这里跳过是安全的。
			if _, statErr := os.Stat(s.Cfg.PlayersDir); statErr == nil {
				if err := SavePlayer(s.Cfg.PlayersDir, a.State.UID, a.State); err != nil {
					log.Printf("logout: 存档失败 uid=%d: %v", a.State.UID, err)
				}
			}
		}
		if s.World != nil && a.State != nil {
			s.World.Unregister(a.State.UID)
		}
		a.Close()
		if a.State != nil {
			log.Printf("logout: uid=%d 下线", a.State.UID)
		}
	})
}

// popFrame 从 buf 取一帧上行 payload：[4:len][pid][args...]。
// 长度不合法或数据不足时返回 nil，**buf 原样保留**（TCP 会粘包，半包不能吞字节）。
// 等价于 stub_login.py:110 的 pop_frame。
func popFrame(buf *[]byte) []byte {
	if len(*buf) < 4 {
		return nil
	}
	n := int(binary.LittleEndian.Uint32((*buf)[:4]))
	// pop_frame 的下限是 n >= 4（至少装得下 pid），上限 1 MiB
	if n < 4 || n > (1<<20) || len(*buf) < 4+n {
		return nil
	}
	payload := (*buf)[4 : 4+n]
	// **只推进起点，不能原地左移尾部。** 下面这行看似等价但会毁掉 payload：
	//   *buf = append((*buf)[:0], (*buf)[4+n:]...)
	// 它把后续字节覆写进 backing array 的 [0, 4+n)，而 payload 正指向这段内存，
	// 于是"本帧 payload 变成下一帧的密文"。一次 TCP Read 带回多帧时（粘包，重要 4），
	// 除最后一帧外每帧都解成乱码 —— 上行 pid 全变成随机大数。
	// 推进起点后 payload 与剩余 buf 在内存里前后不相交，天然安全；
	// 代价是偶尔多一次 append 扩容，可读性换来正确性。
	*buf = (*buf)[4+n:]
	return payload
}
