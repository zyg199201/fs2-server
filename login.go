package fs2server

import (
	"encoding/binary"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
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
// **鉴权口径**：照抄 stub_login.py:60 的 `LAX = True`——未注册账号自动建号
// （这是局域网私服的定位，不是公网鉴权）。但**已存在账号会校验凭据**，
// 且必须按客户端的真实口径比：登录面板 60 verify 发的是 md5(明文)，
// 而注册面板 260 fast_register 与 cmd/setpasswd 写的是明文——
// 两边要能互换比较，见 password.go 的 passwordMatches()。

// 登录链路涉及的 pid（rpc_server_* 是 C2S，客户端发；应答是 rpc_client_*，S2C）。
const (
	pidVersionCheck    = 2   // rpc_server_version
	pidVerify          = 60  // rpc_server_verify
	pidRequestLoginKey = 62  // rpc_server_request_login_key
	pidUseLoginKey     = 63  // rpc_server_use_login_key
	pidLogin           = 64  // rpc_server_login
	pidNewUID          = 66  // rpc_server_new_uid
	pidFastRegister    = 71  // rpc_server_fast_register
	pidUpdatePlayer    = 80  // rpc_server_update_player
	pidClickNPC        = 36  // rpc_server_click_npc
	pidClickSysNPC     = 780 // rpc_server_click_sysnpc（点击 world NPC，LookNpc 寻路到达后自动触发）
	pidMenuReturn      = 331 // rpc_server_menu_return
	pidAcceptMission   = 488 // rpc_server_try_accept_mission
	pidFinishMission   = 489 // rpc_server_try_finish_mission
	// 护送面板（task/escort_belle/rpc_impl）：C2S 是 1483–1486。
	pidEscortAccept      = 1483 // rpc_server_accept_escort_task
	pidEscortAddRefresh  = 1484 // rpc_server_add_refresh_cnt
	pidEscortCallOrange  = 1485 // rpc_server_call_orange_task
	pidEscortRefresh     = 1486 // rpc_server_refresh_target
	pidMove              = 37   // rpc_server_player_move
	pidCancelMission     = 483  // rpc_server_cancel_mission（任务面板“放弃”）
	pidTransToMissionNPC = 487  // rpc_server_trans_to_mission_npc（面板点目标寻路）
	pidGoto              = 498  // rpc_server_goto_position
	pidFightCmd          = 325  // rpc_server_fight_cmd
	pidDrawDone          = 324  // rpc_server_draw_done（回合演绎完毕，推进下一回合的同步信号）
	pidGroupCurrent      = 635  // rpc_server_group_current（切换装备/天赋系）
	pidEndStory          = 485  // rpc_server_end_story（客户端开场动画播完的恢复信号）
	pidPing              = 1040 // rpc_server_ping
	// pidInitiativeLogout 是客户端主动登出（"退出游戏"）。
	// 审查 P1-4：这条一直没有 handler，导致正常退出也不触发服务端清理，
	// 与"无空闲超时"叠加放大成幽灵会话（在线人数虚高、场景里留不动的人）。
	pidInitiativeLogout = 318 // rpc_server_user_initiative_logout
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
// [i32 uid][i32 icon][i32 version][str title][str name][i32 grade][str school]
// [i32 jingjie][str org_name][str skill_class][i32 parts_weapon][i32 vip]。
// stub_login.py:1435 的 build_player_detail（字段顺序照 msg_player_detail_prop_s）。
// 作用：先把 uid->icon 映射写进客户端 player_prop_cache，之后 add_player 才有条目。
//
// version 语义（决定客户端会不会重新拉详情）：
//   - 真实详情（登录自己 / 任务刷新 / 315 应答）传 PlayerDetailVersion(1)；
//   - 进场景给"周围玩家"的**占位**详情传 0（scene.go buildSceneAddPackets）。
//
// 两者必须不同：客户端 get_player_prop 的规则是 `prop.detail_version < 339 里的
// version` 才发 315 重取。占位若是 1，打开队伍面板时 1 < 1 为假 → 客户端认定
// 缓存最新 → 永远用占位数据渲染 → 头像白块、名字空白（真机现象）。
func BuildPlayerDetail(uid, icon, version, grade int32, name, title, orgName string,
	school, jingjie int32) []byte {
	p := i32LE(290)
	p = append(p, i32LE(uid)...)
	p = append(p, i32LE(icon)...)
	p = append(p, i32LE(version)...) // detail_version
	p = append(p, strLE(title)...)
	p = append(p, strLE(name)...)
	p = append(p, i32LE(grade)...)
	p = append(p, i32LE(school)...)
	p = append(p, i32LE(jingjie)...)
	p = append(p, strLE(orgName)...)
	p = append(p, strLE("")...) // skill_class
	// parts_weapon 必须是 1 而不是 0。
	// 客户端 scene.lua rpc_client_player_detail_info 只要字段"为真"就调用
	// set_part_type(1, parts_weapon, true)；Lua 里 0 也是真值，于是 0 会被当成
	// 一个合法的"第 1 层外观编号"，把角色身体层换成不存在的 0 号外观 ——
	// 表现就是模型在、但整块画成白色（队伍头像/玩家信息头像全白）。
	// 客户端自己的缺省值就是 1（rpc_client_char_parts_equip_prop: weapon==nil -> 1）。
	p = append(p, i32LE(PlayerPartsWeapon)...) // parts_weapon
	p = append(p, i32LE(0)...)                 // iVipLv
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
	// 最后一个字段同样是 parts_weapon，理由见 BuildPlayerDetail：发 0 会让
	// 客户端把角色第 1 层外观换成 0 号，导致白块。
	for _, v := range []int32{uid, icon, pos, version, 0, 0, 0, 0, PlayerPartsWeapon} {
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
		pidEscortAccept, pidEscortAddRefresh, pidEscortCallOrange, pidEscortRefresh,
		pidMove, pidGoto, pidFightCmd, pidDrawDone, pidGroupCurrent, pidPing,
		pidInitiativeLogout, pidEndStory, pidCancelMission, pidTransToMissionNPC:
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
		result, msg := s.ensureAccount(sess, ums, pwd, utype)
		s.sendPacket(sess, BuildVerifyReturn(s.serverID(sess), int32(len(s.UIDsForUMS(sess.ums))), result, msg))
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
		st := s.PlayerOf(uid)
		if st == nil {
			log.Printf("login: uid=%d 不在 Players 表（无存档）", uid)
			s.sendPacket(sess, BuildEnterScene(defaultScene, 100*16, 100*16))
			return true
		}
		// 收口 Task 12 I1 + Task 17 concern C4：两处 uid 口径统一。
		st.UID = uid
		// 重登不应该继承上一次的飞行速度（FlySpeed 不落盘，这里再兜一层：
		// 同一进程内 PlayerOf 复用同一个 State 时内存里可能残留）。
		st.FlySpeed = 0
		// 旧档/脏档可能停在杀劫副本地图却没有副本身份，重登会既无任务也无出口。
		// 必须在 spawnActor（World.JoinScene 用 SceneID 登记）之前修正坐标。
		if s.ShajieStaleSceneFix != nil && s.ShajieStaleSceneFix(st) {
			log.Printf("login: uid=%d 存档无副本身份但场景为杀劫副本，已送回 ExitPos scene=%d pos=%d,%d",
				uid, st.SceneID, st.PosX, st.PosY)
		}
		// 背包超容量旧档拒绝登录（第一批设计 §4.2/§9）：先迁移出栏位明细，
		// 超过 144 格时写 GM 清单并拒绝进入游戏，绝不自动删除或移动物品。
		st.Normalize()
		if used, overflow := st.BagOverflow(); len(overflow) > 0 {
			s.writeBagOverflowReport(st, used, overflow)
			log.Printf("login: uid=%d 背包占用 %d 格超过上限 %d，拒绝登录", uid, used, bagMaxSlots())
			s.sendPacket(sess, BuildLoginReturn(-1, "背包物品超出容量，请联系GM处理"))
			return true
		}
		// 序章引擎：1 级号首次登录自动激活序章并改坐标（必须在 spawnActor 之前，
		// 否则 World.JoinScene 登记的场景是错的）。返回 true 表示首次激活，
		// 后续 sendEnterGame 会弹接任务对话框 + 推进到第一步。
		newbieFirstActivated := s.newbiePrepareLogin(st)
		s.spawnActor(sess, st)
		s.sendEnterGame(sess, st, newbieFirstActivated)
		// 序章首次激活：sendEnterGame 已发完所有登录包，现在发 pid=481 触发客户端
		// 播放开场过场。selfid 传 uid 字符串。
		if newbieFirstActivated {
			selfID := strconv.FormatUint(uint64(uid), 10)
			// 先发 storyfs2_1（封神2世界观开场 CG），再发 story_nb1_0（序章柏鉴之魂对话）。
			s.sendPacket(sess, BuildStoryStart("story_nb1_1", selfID, 0))
			log.Printf("login: uid=%d 首次激活序章，发 story_nb1_1 过场", uid)
		}
		// 战斗内顶号/快速重连：spawnActor 已把 BattleState 的会话登记迁到新连接，
		// 但客户端是新进程，只有收到 60 才会 create_fight。这里给新连接单独重放
		// 一次完整开场快照（60/62/64/15/67/70/66/6 + 当前回合 18/19/16），
		// 否则后续战斗帧会被客户端 fight_protocol 直接丢弃（H-1）。
		if b := sess.getBattle(); b != nil && b.Active && !b.Finishing {
			s.sendBattleOpenFrames(b, st.UID)
		}
	case pidFastRegister:
		// [str ums][str pwd][str licence][str real_name][str idcard]
		// stub_login.py:8282 parse_register：宽松模式只取 ums/pwd 落地。
		ums, pos := readStrLE(payload, 4)
		pwd, _ := readStrLE(payload, pos)
		result := int32(0)
		msg := ""
		if ums == "" || pwd == "" {
			result = -1
			msg = "账号或密码不能为空"
		} else {
			snapshot := map[string]*Account{}
			s.mu.Lock()
			if acc, ok := s.Accounts[ums]; ok {
				// 已注册账号不允许用注册接口改密码，必须与登录一致校验。
				if acc == nil || !passwordMatches(acc.Password, pwd) {
					result = -1
					msg = "账号已存在，密码不正确"
				}
			} else {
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
			if result == 0 && dir != "" {
				if err := SaveAccounts(dir, snapshot); err != nil {
					log.Printf("register: 账号落盘失败 ums=%q: %v", ums, err)
					result = -1
					msg = "注册失败，请稍后再试"
				}
			}
		}
		s.sendPacket(sess, BuildRegisterReturn(result, msg))
	case pidClickNPC:
		// [i32 npcnum] -> 326 菜单
		s.HandleClickNPC(sess, readI32(payload, 4))
	case pidClickSysNPC:
		// 780 rpc_server_click_sysnpc(ctx, npc_id)：客户端 look_npc 寻路到达/
		// 近距直达（<16 格）后对 world NPC（id<1000）的自动点击。序章任务追踪
		// 链接 LookNpc 带真实 NPC id，到达即弹菜单，形成「点任务 → 自动寻路 →
		// 自动对话」闭环。id<=0 是纯寻路链接（官方 cg_chiyou 传 0），忽略不弹兜底。
		if id := readI32(payload, 4); id > 0 {
			s.HandleClickNPC(sess, id)
		}
	case pidMenuReturn:
		// [i32 menuid(=npcid)][i32 index]
		s.HandleMenuReturn(sess, readI32(payload, 4), readI32(payload, 8))
	case pidAcceptMission:
		s.HandleAcceptMission(sess, payload)
	case pidFinishMission:
		s.HandleFinishMission(sess, payload)
	case pidEscortAccept:
		s.HandleEscortAccept(sess, payload)
	case pidEscortAddRefresh:
		s.HandleEscortAddRefresh(sess, payload)
	case pidEscortCallOrange:
		s.HandleEscortCallOrange(sess, payload)
	case pidEscortRefresh:
		s.HandleEscortRefresh(sess, payload)
	case pidMove:
		// [i32 x][i32 y]；37 是单向路径报告，不回包。
		s.HandleMove(sess, payload, false)
	case pidGoto:
		// 498 点地面：落库 + 回 494。
		s.HandleMove(sess, payload, true)
	case pidCancelMission:
		// 483 任务面板“放弃”：[str task_id]。
		s.HandleCancelMission(sess, payload)
	case pidTransToMissionNPC:
		// 487 任务面板点目标寻路：[str task_id][str npc_name]。
		s.HandleTransToMissionNPC(sess, payload)
	case pidEndStory:
		// 485 rpc_server_end_story(story_id)：开场动画播完/跳过后的恢复信号。
		// story_nb1_1 里的 u_set_scene 会切场景且 clear() 清空客户端所有实体
		// （玩家自己+NPC 全没），必须完整重建：enter_scene 切回存档坐标 →
		// hero_prop 预载 → player_detail 写缓存 → add_player 建实体 →
		// hero_prop rebind 控制角色 → 重推 NPC。缺玩家重推 = 人物都看不到、
		// 控制角色丢失走不动（对齐 stub_login.py push_scene_npcs/push_self_player）。
		storyID, _ := readStrLE(payload, 4)
		if sess.actor != nil && sess.actor.State != nil {
			st := sess.actor.State
			log.Printf("story: uid=%d end_story %q，切回场景 scene=%d (%d,%d) 重建实体",
				st.UID, storyID, st.SceneID, st.PosX, st.PosY)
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
				return BuildHeroProp(uid, name, icon, icon, grade, st.Title, st.Faction,
					int32(st.Cash), int32(st.Yuanbao), 0, EquipVersionValue())
			}
			s.sendPacket(sess, BuildEnterScene(st.SceneID, st.PosX*16, st.PosY*16))
			s.sendPacket(sess, heroProp())
			s.sendPlayerDetail(sess, st)
			time.Sleep(600 * time.Millisecond)
			s.sendPacket(sess, BuildAddPlayer(uid, icon, packPos(st.PosX, st.PosY), 1))
			s.sendPacket(sess, heroProp())
			s.pushSceneNPCs(sess, st.SceneID)
			// 序章动态 NPC（伯鉴之魂等）不在静态 NPC 表里，动画 clear() 后
			// 必须按当前序章步骤重新生成，否则任务一"与伯鉴之魂交谈"无目标可点。
			s.newbieSyncSpawn(sess, st)
			sess.newbieSpawnConfirm = true // 进图推蛇与场景重建帧同步，必达
		}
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
			// 614 先到（客户端切页/高亮），再刷新技能列表，最后 620 重建
			// 战斗页 F1..F9——顺序反了客户端会先按旧系渲染快捷栏。
			s.sendPacket(sess, append(u32LE(614), i32LE(dep)...))
			s.sendSkillList497(sess, castableSkillIDs(st))
			s.sendFightShortcut(sess, st)
			return true
		}
		s.sendPacket(sess, append(u32LE(614), i32LE(dep)...))
	case pidInitiativeLogout:
		// 318 rpc_server_user_initiative_logout：客户端主动退出。
		// rpc.cfg 里没有配对的 rpc_client_user_initiative_logout，**不能回包**
		//（回了客户端会因未知 fid 报错）。直接走 logout 同一路径清理。
		log.Printf("login: conn %d 客户端主动登出（318）", sess.cid)
		s.logout(sess)
		return true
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
		if st := s.PlayerOf(uid); st != nil {
			s.sendPlayerDetail(sess, st)
		}
	}
	return true
}

// writeBagOverflowReport 把超容量旧档的占用明细追加到 players/bag_overflow_gm.log，
// 供 GM 人工处理；服务端本身不删除、不移动任何物品。
func (s *Server) writeBagOverflowReport(st *PlayerState, used int32, overflow []string) {
	if st == nil {
		return
	}
	dir := ""
	if s.Cfg != nil {
		dir = s.Cfg.PlayersDir
	}
	if dir == "" {
		log.Printf("login: uid=%d 背包超容量但未配置存档目录，明细: %v", st.UID, overflow)
		return
	}
	path := filepath.Join(dir, "bag_overflow_gm.log")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		log.Printf("login: uid=%d 写背包超容量清单失败: %v", st.UID, err)
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "time=%s uid=%d name=%q used=%d overflow=%d\n",
		time.Now().Format("2006-01-02 15:04:05"), st.UID, st.Name, used, len(overflow))
	for _, line := range overflow {
		fmt.Fprintf(f, "  %s\n", line)
	}
}

// ensureAccount 负责登录界面「注册 + 登录」的账号落地：
//   - 账号不存在：直接注册（密码取本次输入）并放行；
//   - 账号已存在：必须密码正确，否则返回 -1 与提示文案；
//   - 账号或密码为空直接拒绝。
func (s *Server) ensureAccount(sess *session, ums, pwd string, umsType int32) (int32, string) {
	if sess == nil {
		return -1, "登录失败"
	}
	if ums == "" {
		return -1, "账号不能为空"
	}
	if pwd == "" {
		return -1, "密码不能为空"
	}
	s.mu.Lock()
	acc, exists := s.Accounts[ums]
	if exists {
		ok := acc != nil && passwordMatches(acc.Password, pwd)
		s.mu.Unlock()
		if !ok {
			// 不打密码本身：只记口径（明文/摘要），便于对着日志排查
			// 「注册发明文、登录发 md5」这类前后端口径不一致的问题。
			log.Printf("verify: 密码错误 ums=%q 提交=%s 存档=%s", ums, credentialKind(pwd), credentialKind(acc.Password))
			return -1, "账号或密码错误"
		}
		SetActiveUMS(ums) // Python: ACTIVE_UMS = ums（游戏服连接靠它继承账号）
		sess.ums = ums
		return 0, ""
	}
	s.Accounts[ums] = &Account{UMS: ums, Password: pwd, UMSType: umsType}
	log.Printf("verify: 自动注册 ums=%q type=%d 凭据=%s", ums, umsType, credentialKind(pwd))
	var snapshot map[string]*Account
	var dir string
	if s.Cfg != nil {
		snapshot = make(map[string]*Account, len(s.Accounts))
		for k, v := range s.Accounts {
			snapshot[k] = v
		}
		dir = s.Cfg.AccountsDir
	}
	s.mu.Unlock()
	SetActiveUMS(ums)
	if snapshot != nil {
		// 同步落盘：后台 goroutine 会在测试 TempDir 清理之后才写文件，
		// 造成 unlinkat 失败（与 logout 存档竞态同一类问题）。
		if err := SaveAccounts(dir, snapshot); err != nil {
			log.Printf("verify: 账号落盘失败 ums=%q: %v", ums, err)
			return -1, "注册失败，请稍后再试"
		}
	}
	sess.ums = ums
	return 0, ""
}

// Account 是一份账号记录（密码用于登录校验）。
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
	// 必须走快照遍历：登录高峰时这里会被每次 60/63 调用，直接 range 裸 map 会
	// 与并发建号撞成 fatal error（审查 P1-1）。
	s.RangePlayers(func(_ uint32, st *PlayerState) {
		if st.UMS != ums {
			return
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
	})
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
	if st == nil {
		return
	}
	// 先归一化（旧档 scene/pos 兜底为 1001/(100,100)），再 JoinScene：
	// 否则旧档 SceneID=0 会先把 actor 挂进 0 号场景，随后 sendEnterGame 的
	// Normalize 又把它改成 1001，场景成员表与实体包不一致（S0-8 补推会找不到人）。
	st.Normalize()
	// 暴击基础属性（配置 baseRatePct=5%）：旧档首次登录补齐，之后随存档持久化。
	changed := EnsureCombatBaseCrit(st)
	// 历史穿错的系别装备归位（按 department 放回对应系别组，幂等）。
	if st.ReconcileEquipDepartments() {
		changed = true
	}
	if changed {
		if err := SavePlayer(s.Cfg.PlayersDir, st.UID, st); err != nil {
			log.Printf("login: uid=%d 基础属性/装备归位落盘失败: %v", st.UID, err)
		}
	}
	// 法宝/飞行器一次性补发（用户决策 C）：只给现有账号补发，GiftDone 幂等。
	// 法宝 id 迁移/去重/位号/法阵槽修复对所有账号幂等执行（RepairFabaoState），
	// 就地修正旧档（100008 型只有 1 件未初始化默认件时只修好这一件）。
	// 必须在 actor 启动前完成并同步落盘：本次登录的 1102 法宝面板与 785 飞行面板
	// 都要读到完整数据，不能等下一次登录。
	gotFabao, gotFly := EnsureFabaoGrant(st), EnsureFlyGrant(st)
	repaired := RepairFabaoState(st)
	if gotFabao || gotFly || repaired {
		if err := SavePlayer(s.Cfg.PlayersDir, st.UID, st); err != nil {
			log.Printf("login: uid=%d 法宝/飞行器补发或法宝迁移落盘失败: %v", st.UID, err)
		}
	}
	// 每次登录重置"申请单已补推"标记：FriendInbox 是持久化的离线申请单，
	// 每次上线都应当在客户端第一次拉好友列表(560 -1)时补弹一次 527。
	// 放在 actor 启动前，避免 560 与登录流程竞争。
	st.FriendApplyDelivered = false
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
		// In/Out 缓冲必须容纳「整理背包」这类突发：客户端 sort_item 按每件物品
		// 各发一条 379，一次最多 144 条。旧值 10/32 会把大部分移动静默丢弃
		//（真机日志 "actor In 满，丢 pid=379"），导致服务端只整理了一部分。
		In:  make(chan Msg, 256),
		Out: make(chan []byte, 256),
		Rpc: s.RpcCfg,
	}
	go a.Run()
	if s.World != nil {
		s.World.Register(a)
		s.World.JoinScene(st.SceneID, a, float32(st.PosX), float32(st.PosY))
	}
	// 好友上线广播（541）：必须在 Register 之后 —— 好友收到帧后会立刻发 560 查详情，
	// 那时 World 里必须已经能查到自己，否则 537 会回一个空名/兜底头像。
	if s.FriendStatePush != nil {
		s.FriendStatePush(st, true)
	}
	sess.actor = a
	// 登记 uid -> 连接（S1-2）：组队/战斗的 S2C 广播要按 uid 找到 session，
	// World 里只有 actor，下行连接握在 session 手里。
	//
	// 顶号（S1-4）：同 uid 重登录踢掉旧连接。**顺序必须是"先覆盖登记、后踢"**：
	// 若先踢再登记，旧连接的 logout 是异步的，可能正好撞在"World/场景已换成
	// 新 actor、byUID 还指旧连接"的窗口上——此时 owned 守卫会判它仍是属主，
	// 反而把新 actor 从 World/场景里踢出去（uid 键相同）。先覆盖登记，旧连接
	// 的 logout 无论何时跑都看到 owned=false，只清自己的 actor，新状态不动。
	old := s.lookupSession(st.UID)
	s.registerSession(st.UID, sess)
	// 战斗内顶号：把共享 BattleState 的会话登记迁到新连接，并回填 sess.battle。
	// 必须在关旧连接之前做——旧连接关闭触发的异步 logout 不能抢在前面。
	if old != nil && old != sess && old.getBattle() != nil {
		if fs := old.getBattle(); fs != nil && fs.rebindSession(st.UID, sess) {
			sess.setBattle(fs)
		}
	}
	if old != nil && old != sess && old.conn != nil {
		log.Printf("login: uid=%d 顶号，踢掉旧连接 cid=%d", st.UID, old.cid)
		old.conn.Close()
	}
	log.Printf("login: uid=%d 上线 name=%q scene=%d", st.UID, st.Name, st.SceneID)
}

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
			int32(st.Cash), int32(st.Yuanbao), 0, EquipVersionValue())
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
func (s *Server) reenterScene(sess *session, st *PlayerState) {
	first, second := sceneReenterPackets(st)
	for _, p := range first {
		s.sendPacket(sess, p)
	}
	// 客户端建 player_prop_cache 需要时间（与登录同口径 600ms），否则
	// add_player 找不到 icon 映射会生成不可见实体。
	time.Sleep(600 * time.Millisecond)
	for _, p := range second {
		s.sendPacket(sess, p)
	}
	// 本地重建（28/284/290 → 17/284/82）与 NPC/宠物栏全部完成之后，再补推同场景
	// 其他玩家（S0-8）。原则同 sendEnterGame：远端 add_player 等本地场景/角色彻底
	// 重建完成后再收，避免客户端在重建收尾阶段丢弃。
	s.pushSceneNPCs(sess, st.SceneID)
	s.pushSummonBar(sess, st)
	// 法宝栏与登录同口径重推：回城客户端会重建 UI，不推则入口/列表消失。
	s.pushFabaoBar(sess, st)
	// 客户端 item_mgr 不读存档，只认 365；登录时把已有物品回放进物品栏。
	if s.ItemReplay != nil {
		s.ItemReplay(sess.actor)
	}
	s.pushScenePlayers(sess, st)
	// 家园基础信息（回城客户端重建右侧菜单，不推则家园按钮消失）。
	s.pushHomeBar(sess, st)
	// 队伍成员快照回写（S4 前置）：本函数被战斗回城（fightflow.go FinishFight）
	// 与召唤切场景（reenterSceneMsg.Apply）两条链路共用，权威坐标此刻已回 st，
	// 但 UpdateMemberPos 只挂在移动落点（quest.go 37/498）——不在此回写的话，
	// 回场成员的 341 蓝点停在进战斗前坐标、TeamMember.SceneID 不更新导致
	// 362 同场景过滤失真（fullstack-dev 核实）。召唤路径 Apply 里已写过一次，
	// 这里再写是幂等的（同值覆盖）。
	if s.Teams != nil {
		s.Teams.UpdateMemberPos(st.UID, st.SceneID, st.PosX, st.PosY)
	}
}

// leaveFightTo 战斗退出回场（S4-4，决策 5）：把 uid 送回 (scene,x,y) 并
// 复用 reenterScene 的完整重建序列（28/284/290 → 600ms → 17/284/82 + NPC +
// 406/395 宠物栏 + 场景其他玩家），最后清 sess.battle。
//
// 收场（FinishFight）/ 逃跑（settleEscape）/ 掉线（logout）三条链路共用本函数：
// 不再各自拼回城包，避免漏发宠物栏或漏清会话导致卡在战斗场景。
// 会话查不到（已掉线/顶号）时只更新 World 里的权威状态并告警，绝不 panic。
func (s *Server) leaveFightTo(uid uint32, scene, x, y int32) {
	sess := s.lookupSession(uid)
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		if s.World != nil {
			if a := s.World.ByUID(uid); a != nil && a.State != nil {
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
		s.reenterScene(sess, st)
		sess.setBattle(nil)
		return
	}
	// 回场坐标属于 PlayerState，必须由 actor goroutine 写入（H-7）。
	// 之前直接在这里改 st.SceneID/PosX/PosY，会与 actor/读循环并发访问同一字段。
	done := make(chan struct{})
	msg := reenterSceneMsg{
		s: s, sess: sess, sceneID: scene, x: x, y: y,
		clearBattle: true, done: done,
	}
	select {
	case sess.actor.In <- msg:
	case <-sess.actor.done:
		// actor 已退出：只发 28 兜底，不写 State；战斗引用用锁清空。
		s.sendPacket(sess, BuildEnterScene(scene*16, x*16, y*16))
		sess.setBattle(nil)
		return
	case <-time.After(2 * time.Second):
		// 队列满：同样只发 28 兜底，由 actor 后续自行处理场景重建。
		s.sendPacket(sess, BuildEnterScene(scene*16, x*16, y*16))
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
func (s *Server) ReenterSceneFor(uid uint32, sceneID, x, y int32) bool {
	return s.ReenterSceneForWithAfter(uid, sceneID, x, y, nil)
}

// PlayerPos 返回玩家当前场景与坐标（阶段引擎传送点站定复检用）。
// 直接读存档状态快照：坐标由 actor goroutine 更新，这里只做只读读取，
// 与 armPortalStay 的「延时后补一次判定」配合，不需要精确到帧。
func (s *Server) PlayerPos(uid uint32) (sceneID, x, y int32, ok bool) {
	sess := s.lookupSession(uid)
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
func (s *Server) ReenterSceneForWithAfter(uid uint32, sceneID, x, y int32, after func()) bool {
	return s.ReenterSceneForWithAfterTimeout(uid, sceneID, x, y, after, nil)
}

// ReenterSceneForWithAfterTimeout 额外提供 onTimeout：In 队列 2s 投递不进去时
// 只调用 onTimeout（发一个 pid=28 兜底），**绝不在调用方 goroutine 写 State**
// 或落盘。State 的写入只能由 reenterSceneMsg.Apply 在 actor goroutine 内完成。
func (s *Server) ReenterSceneForWithAfterTimeout(uid uint32, sceneID, x, y int32, after, onTimeout func()) bool {
	sess := s.lookupSession(uid)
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
	case sess.actor.In <- reenterSceneMsg{s: s, sess: sess, sceneID: sceneID, x: x, y: y, after: after}:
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
func (s *Server) SendEnterSceneToUID(uid uint32, sceneID, x, y int32) bool {
	sess := s.lookupSession(uid)
	if sess == nil {
		return false
	}
	s.sendPacket(sess, BuildEnterScene(sceneID, x*16, y*16))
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
func (s *Server) ReenterSceneForAsync(uid uint32, sceneID, x, y int32, after func()) bool {
	sess := s.lookupSession(uid)
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		log.Printf("team: ReenterSceneForAsync 跳过 uid=%d scene=%d（会话/actor 不存在）", uid, sceneID)
		return false
	}
	if !sess.actor.Send(reenterSceneMsg{s: s, sess: sess, sceneID: sceneID, x: x, y: y, after: after}) {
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
	m.s.applySceneReenter(m.sess, st, a, m.sceneID, m.x, m.y, m.clearBattle, m.after)
}

// applySceneReenter 在**当前 goroutine（必须是该玩家的 actor goroutine）**内
// 执行"切场景 + 权威坐标 + 重建实体 + 落盘"的完整序列。
//
// 复用方：reenterSceneMsg.Apply（召回/退本，消息驱动）与 GM 传送（gmposition.go，
// GmApply 的 Fn 在 actor 内同步调用）。之所以抽出来：GM 传送若再投一条
// reenterSceneMsg 会向正在处理消息的同一个 actor 的 In 队列自投递，阻塞到 2s
// 超时（自死锁）；在 actor goroutine 内直接同步调用即可。
func (s *Server) applySceneReenter(sess *session, st *PlayerState, a *PlayerActor, sceneID, x, y int32, clearBattle bool, after func()) {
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
	if s.Teams != nil && s.Teams.IsFlying(st.UID) {
		s.Teams.ClearFlying(st.UID)
		if s.RpcCfg != nil {
			if fi := s.RpcCfg.ByName("rpc_client_fly_end"); fi != nil {
				if pak, err := proto.PackCall(s.RpcCfg, fi.ID,
					[]interface{}{[]int32{int32(st.UID)}, st.PosX, st.PosY}); err == nil {
					s.sendPacket(sess, pak.Bytes())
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
	if s.World != nil {
		// 先离开旧场景（向旧场景广播 41 del_char），再加入新场景
		//（向新场景广播本人的 290/17/82——队长立即能看到被召唤者出现在身边）。
		s.World.LeaveScene(st.UID)
		s.World.JoinScene(sceneID, a, float32(x), float32(y))
	}
	// 召唤切场景后必须同步队伍成员快照（S1-16 缺陷补丁）：UpdateMemberPos
	// 只挂在移动落点（quest.go 的 37/498），本路径不经移动——不同步会让
	// 362 的同场景过滤与 341 蓝点继续用旧场景/旧坐标（fullstack-dev 核实）。
	if s.Teams != nil {
		s.Teams.UpdateMemberPos(st.UID, sceneID, x, y)
	}
	// 复用战斗回城的重建序列（reenterScene 内含 pushScenePlayers 补推，
	// 被召唤者进新场景后能看到已在场的其他队友）。
	s.reenterScene(sess, st)
	// 护送任务：场景重建完成（28/284/290 → 600ms → 17/284/82 + NPC）后再判定
	// 是否到达目的地，避免 470/469 被重建序列冲掉。
	s.EscortOnSceneEntered(st, sess)
	// 序章：战斗回城/传送重建后重发当前环追踪（482）并按新步骤补推动态 NPC
	//——战斗清空客户端场景实体，动态 NPC（小灵宠/小蛇等）不补推就会"消失"；
	// 最后补一次 travel 到达判定（回城落点可能就在目标上）。
	s.NewbieOnSceneEntered(st, sess)
	// 主线 travel 步骤：进入目标场景即判定到达（与序章场景钩子同一挂载点）。
	s.QuestOnSceneEnter(sess, st)
	if after != nil {
		// 退本清状态与 ExitPos 坐标在**同一次 SavePlayer**里落盘。
		after()
	}
	s.saveCoord(st, "team_call_back")
}

// pushScenePlayers 把当前场景内**除自己外**的其他玩家推给 sess（进场补推）。
//
// 这是 S0-8 "新登录者能看见已在场的人" 的实现：登录 / 战斗回城发完自己的
// 290+17+82 之后调用。每个他人按 290(建缓存) -> 17(add_player) -> 82(player_info)
// 的顺序发，坐标取场景成员表的快照（比自己读别人 State 安全）。
//
// 读他人 State 的 Icon/Level/Name/School 仅为封包字段（登录后基本不可变），
// 与 team.go 读取口径一致；位置一律用 SceneMember 的 X/Y 快照。
func (s *Server) pushScenePlayers(sess *session, st *PlayerState) {
	if s == nil || sess == nil || st == nil || s.World == nil {
		return
	}
	sc := s.World.SceneOfID(st.SceneID)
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
		other := s.World.ByUID(m.UID)
		if other == nil || other.State == nil {
			log.Printf("scene: 补推 uid=%d 跳过他人 uid=%d（不在线）", st.UID, m.UID)
			continue
		}
		for _, pkt := range buildSceneAddPackets(other, m.X, m.Y) {
			pid := uint32(0)
			if len(pkt) >= 4 {
				pid = binary.LittleEndian.Uint32(pkt[:4])
			}
			s.sendPacket(sess, pkt)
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
func (s *Server) pushSummonBar(sess *session, st *PlayerState) {
	// 424 灵兽栏上限先发：客户端 iMaxSummCount 只由该包写入，漏发会显示 N/0。
	s.pushSummonMaxCount(sess, st)
	if s.RpcCfg == nil || len(st.Summons) == 0 {
		return
	}
	for i := range st.Summons {
		pak, err := proto.PackCall(s.RpcCfg, 406, BuildSummonInfoValuesWith(st, &st.Summons[i]))
		if err != nil {
			log.Printf("summon: uid=%d 打包 406(summid=%d) 失败: %v", st.UID, st.Summons[i].SummonID, err)
			continue
		}
		s.sendPacket(sess, pak.Bytes())
	}
	for i := range st.Summons {
		if st.Summons[i].SummonID == st.FightSummonID && st.FightSummonID != 0 {
			pak, err := proto.PackCall(s.RpcCfg, 395, []interface{}{int32(st.Summons[i].SummonID)})
			if err != nil {
				log.Printf("summon: uid=%d 打包 395(summon=%d) 失败: %v", st.UID, st.FightSummonID, err)
				continue
			}
			s.sendPacket(sess, pak.Bytes())
			break
		}
	}
}

// pushSummonMaxCount 下发 424 rpc_client_summon_take_maxsize(max_size)。
// 登录、战斗回城与升级（境界变化）后调用；值见 SummonMaxCount。
func (s *Server) pushSummonMaxCount(sess *session, st *PlayerState) {
	if s == nil || sess == nil || st == nil || s.RpcCfg == nil {
		return
	}
	pak, err := proto.PackCall(s.RpcCfg, 424, []interface{}{SummonMaxCount(st)})
	if err != nil {
		log.Printf("summon: uid=%d 打包 424 失败: %v", st.UID, err)
		return
	}
	s.sendPacket(sess, pak.Bytes())
}

// pushFabaoBar 法宝栏下发：1098 + 1099 + 1096(cFazhou) + 1097(每个法阵槽)。
//
// 客户端从不主动发 1106，登录/回城必须主动推：否则 fabao_prop_list 永远为空，
// 角色面板的「法宝」按钮也不会出现（按钮依赖 1098 触发的 last_fabao_add_change，
// hero_panel.lua.dec:531-541）。与 pushSummonBar 同一阶段下发，顺序在其之后。
func (s *Server) pushFabaoBar(sess *session, st *PlayerState) {
	if s.RpcCfg == nil || st == nil || len(st.FabaoList) == 0 {
		return
	}
	fazhouKey := FabaoPropNameToID("cFazhou")
	send := func(fid int, values []interface{}, fabaoID uint32) {
		pak, err := proto.PackCall(s.RpcCfg, fid, values)
		if err != nil {
			log.Printf("fabao: uid=%d 打包 %d(id=%d) 失败: %v", st.UID, fid, fabaoID, err)
			return
		}
		s.sendPacket(sess, pak.Bytes())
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
func (s *Server) pushHomeBar(sess *session, st *PlayerState) {
	if s.RpcCfg == nil || st == nil || st.Home.LingqiDay == "" {
		return
	}
	send := func(fn string, values []interface{}) {
		fi := s.RpcCfg.ByName(fn)
		if fi == nil {
			return
		}
		pak, err := proto.PackCall(s.RpcCfg, fi.ID, values)
		if err != nil {
			log.Printf("home: uid=%d 打包 %s 失败: %v", st.UID, fn, err)
			return
		}
		s.sendPacket(sess, pak.Bytes())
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
func (s *Server) pushMaterialCounts(sess *session, st *PlayerState) {
	if s.RpcCfg == nil || st == nil || len(st.Items) == 0 {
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
	fi := s.RpcCfg.ByName("rpc_client_material_count")
	if fi == nil {
		log.Printf("login: uid=%d rpc.cfg 缺 rpc_client_material_count", st.UID)
		return
	}
	pak, err := proto.PackCall(s.RpcCfg, fi.ID, []interface{}{list})
	if err != nil {
		log.Printf("login: uid=%d 打包材料数量失败: %v", st.UID, err)
		return
	}
	s.sendPacket(sess, pak.Bytes())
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
func (s *Server) sendEnterGame(sess *session, st *PlayerState, newbieFirstActivated bool) {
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

	// 1) enter_scene：坐标是像素 = 格坐标 * 16，取存档坐标
	s.sendPacket(sess, BuildEnterScene(st.SceneID, st.PosX*16, st.PosY*16))
	// hero_prop 的 icon 字段在客户端是 iPhoto（头像照，login/net.lua.dec:237），
	// 必须推玩家真实头像（photo1|photo_new 全尺寸都有 10000 系基础头像）。
	// 曾经用 storySelfIcon=32063 兜底——photo_new 的 60/113x124 小尺寸目录
	// 没有 32063.fsi，导致全部账号小尺寸头像界面白块（2026-12-10 用户实测）。
	// layout=icon（→ 客户端 iResid，story selfid 头像用它，见 sceneReenterPackets 内注释）。
	s.sendPacket(sess, BuildHeroProp(uid, name, icon, icon, grade, st.Title, st.Faction,
		int32(st.Cash), int32(st.Yuanbao), 0, EquipVersionValue()))
	// 3) player_detail：先把 uid->icon 映射写进 player_prop_cache
	s.sendPlayerDetail(sess, st)
	// 4) 给客户端建缓存条目的时间（原 15 秒缩到 0.6 秒）
	time.Sleep(600 * time.Millisecond)
	// 5) add_player：pos 是打包坐标，取存档坐标
	s.sendPacket(sess, BuildAddPlayer(uid, icon, packPos(st.PosX, st.PosY), 1))
	// 6) hero_prop rebind：让 set_control_char_id 真正生效（第一次时角色实体还不存在）
	s.sendPacket(sess, BuildHeroProp(uid, name, icon, icon, grade, st.Title, st.Faction,
		int32(st.Cash), int32(st.Yuanbao), 0, EquipVersionValue()))

	// 6.5) 406 宠物栏 + 6.6) 395 出战标记：登录与回城共用（回城漏发会让
	// 宠物头像变白块、属性面板点不开——2026-12-03 用户截图实证）。
	s.pushSummonBar(sess, st)
	// 6.7) 法宝栏 1098/1099/1096/1097 + 1102 出战标记：客户端不主动发 1106，
	// 必须服务端推，否则角色面板的「法宝」入口、列表与参战勾选都会丢失。
	s.pushFabaoBar(sess, st)
	// 6.8) 618 材料总量：兑换/强化/祭炼面板只在收到本包后显示真实数量。
	s.pushMaterialCounts(sess, st)

	// 7) 技能列表 + 快捷栏（每组只发最高级，客户端按 sub(skill_id,1,-3) 聚合）
	s.sendSkillList497(sess, st.Skills)
	// 7.1) 战斗页 F1..F9：按当前职业系 + 已学技能完整重建（620 清空重排）。
	s.sendFightShortcut(sess, st)
	// 7.2) 普通页：恢复玩家自己摆的药品/物品。
	s.sendNormalShortcut(sess, st)

	// 8) 任务三连：恢复优先级——杀劫 > 护送 > 序章 > 主线 QuestEngine > stub。
	//    钩子在 spawnActor 之后调用，lookupSession 已能找到本连接。
	restored := s.ShajieLoginRestore != nil && s.ShajieLoginRestore(st)
	if !restored {
		switch {
		case st.EscortTaskID != "":
			// 有未完成的护送任务：恢复护送（467+482）。
			s.restoreEscortMission(sess, st)
		case newbieActive(st):
			// 在序章链里：序章任务必须补 471（客户端本地 newbie_jq.lua 有本地表，
			// 471 下发服务端权威数据，确保追踪条和任务详情正确）。
			// 467 每次登录都要发：客户端重登后任务列表是空的，471/482 是"更新"语义，
			// 没有任务条目可挂——必须 467 入栏后任务栏/追踪栏才显示（2026-12-10 用户实测：
			// 重登后点击 NPC 能交任务但任务栏看不见）。Python 原版登录序列就是
			// 每次都发 471→467→482 三连（stub_login.py:8172 "定义->添加->追踪"）。
			// 首次激活（newbieFirstActivated）另由外层触发 481 开场动画。
			s.newbieSendTask(sess, st, true)
		case st.ActiveQuestID != "":
			// 主线 QuestEngine：登录恢复 467+482（含 LookNpc 链接）。
			s.restoreMainQuest(sess, st)
			// 登录落点可能已经在目标场景（例如已走到安阳后小退）：进场即判定
			// travel step，否则要再走一步才触发 QuestOnMove（2026-12-11 用户反馈）。
			s.QuestOnSceneEnter(sess, st)
		default:
			// 序章已结束却没有任何进行中的任务（例如历史上序章后误接了活动
			// 任务、交完就断链的存档）：先把主线链头（kind=mainline）接回来，
			// 让老存档重登即可回到主线，不再落到占位 stub「初入封神」。
			if st.NewbieStage >= 18 {
				QuestAutoAcceptAfterNewbie(s, sess, st)
				if st.ActiveQuestID != "" {
					break
				}
			}
			// 无进行中的任务：若任务链里存在“前置已完成”的下一环（例如刚补的
			// 后续主线），自动接上，避免“交完就断链、不会自己领任务”。
			if s.autoAcceptNextQuest(sess, st) {
				break
			}
			// 占位 stub：只在没有任何真实任务时用。
			s.sendPacket(sess, BuildMissionInfo("stub_test_mission_1", "初入封神", "【主线剧情】",
				"来自本地 Go 服务端的测试任务。", [][2]interface{}{{0, "去找守卫聊聊"}}))
			s.sendPacket(sess, BuildAddMission("stub_test_mission_1", 0))
			s.sendPacket(sess, BuildTrackDesc("stub_test_mission_1", 0, "去找守卫聊聊",
				[]string{"去找守卫聊聊"}, []TrackTarget{{8002, 78, 104, "守卫"}}))
		}
	}

	// 9) player_info
	s.sendPacket(sess, BuildPlayerInfo(uid, name))

	// 10) 场景 NPC 推送（静态 23 个）
	s.pushSceneNPCs(sess, st.SceneID)
	// 10.5) 序章动态 NPC：小蛇、抓蛇官等只在序章特定步骤出现。
	//   必须在静态 NPC 之后，客户端能正确合并两张表。
	if newbieActive(st) {
		s.newbieSpawnScene(sess, st)
		sess.newbieSpawnConfirm = true // 登录推蛇与场景重建帧同步，必达
	}

	// 11) 属性
	s.sendPacket(sess, BuildIAttribute(CharAttributes(st)))
	s.sendPacket(sess, BuildCAttribute([][2]interface{}{
		{propCName, st.Name}, {propCTitle, st.Title}, {propCFaction, st.Faction},
	}))

	// 12) user_login_finish + mission_login_finish（472 必须补，否则任务追踪不切换类型）
	s.sendPacket(sess, BuildUserLoginFinish())
	s.sendPacket(sess, BuildMissionLoginFinish())

	// 12.5) 杀劫重登 Post：648/647/649/650 或临时离开 NPC 必须在 300/472
	// 之后发，早于此窗口客户端可能丢弃 648，导致“离开副本”按钮不出现。
	if s.ShajieLoginPost != nil {
		s.ShajieLoginPost(st)
	}

	// 12.6) 成就补发：517 全量 + 522 statslimit。客户端成就面板不读存档，
	// 只认 517/516；不补发的话重登后已达成的成就在面板里全部消失。
	if s.AchievementReplay != nil {
		s.AchievementReplay(sess.actor)
	}

	// 12.7) 队伍补发：重登后客户端 team_data 是空的，若玩家仍在队伍里，
	// 必须补发 339（内部先推 290 成员详情），否则队伍面板空白、队员头像不显示。
	if s.TeamReplay != nil {
		s.TeamReplay(sess.actor)
	}

	// 12.8) 背包补发：客户端 item_mgr 不读存档，只认 365；登录时把已有物品回放，
	// 否则重登后背包为空（杀劫奖励等存档物品全部不可见）。
	if s.ItemReplay != nil {
		s.ItemReplay(sess.actor)
	}

	// 12.9) 飞行器补发：客户端飞行面板不读存档，只认 785。
	if s.FlyReplay != nil {
		s.FlyReplay(sess.actor)
	}

	// 12.9b) 邮箱补发：客户端邮箱面板不读存档，只认 727；不补推会"登录后邮箱空白"。
	if s.MailReplay != nil {
		s.MailReplay(sess.actor)
	}
	// 12.10) 成汤之乱活动提示：常驻玩法上线即知（妖仆位置与可挑战性），
	// 不让玩家干等第一个随机播报点。钩子未接线时静默跳过。
	s.sendChengtangLoginTip(sess.actor)
	// 13) 补推同场景其他玩家（S0-8）：必须放在 300/472 之后（本机登录彻底完成）。
	// 旧位置在步骤 9.5，远端 add_player 早于 login_finish，真机表现为"后登录者
	// 看不到先登录者"（E2E 帧序曾实测 A 的 17 早于 300）。放到函数最末最稳。
	s.pushScenePlayers(sess, st)
	// 14) 家园基础信息：放在登录主序列末尾，避免插入既有帧序中间。
	//     客户端右侧「家园」按钮由 1165 点亮。
	s.pushHomeBar(sess, st)
}

// sendSkillList497 下发 497 技能列表（登录全量、635 切系按新系过滤——
// 调用方决定传 st.Skills 还是 castableSkillIDs(st)）。
// 客户端主面板按 497 内容分组显示，切系不重发就"切了没生效"。
// 快捷栏由 sendFightShortcut 单独下发（620 清空重排，见 shortcut_fill.go）。
func (s *Server) sendSkillList497(sess *session, sids []uint32) {
	data, err := LoadSkillData()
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
	s.sendPacket(sess, BuildSkillList(entries))
}

// sendFightShortcut 下发战斗页（F1..F9）：只发 620(index=1) 清空整页后按存档回放。
//
// 不再先发 293：293 只往空格追加，会把玩家刻意留空/删除的技能又补回去，
// 导致拖拽配置无法真正生效。620 是整页重建，空列表时用无效项清空。
func (s *Server) sendFightShortcut(sess *session, st *PlayerState) {
	if sess == nil || st == nil {
		return
	}
	s.sendPacket(sess, BuildFightShortcutPacket(FightShortcutEntries(st)))
}

// sendNormalShortcut 下发普通页（620 index=0）。内容由玩家自己摆，
// 服务端只做合法格子过滤；空列表不发，避免 count=0。
func (s *Server) sendNormalShortcut(sess *session, st *PlayerState) {
	if sess == nil || st == nil {
		return
	}
	if entries := NormalShortcutEntries(st); len(entries) > 0 {
		s.sendPacket(sess, BuildShortcut(ShortcutNormalPage, entries))
	}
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
		int32(st.UID), icon, PlayerDetailVersion, int32(st.Level),
		st.Name, st.Title, st.Faction,
		st.School, int32(st.JIngjie),
	))
}

// logout 下线：存档 + 注销在线表 + 关 actor。只跑一次。
//
// 场景成员清理（S0-8）：先 World.LeaveScene 广播 pid=41 del_char 并删 uidScene，
// 再 Unregister。顺序不能反——LeaveScene 靠 uidScene 反查场景，Unregister 会删索引。
func (s *Server) logout(sess *session) {
	if sess == nil {
		return
	}
	sess.logoutOnce.Do(func() {
		// 标记连接已死：sendBattleTo 据此跳过战斗会话表里的陈旧条目。
		sess.closed.Store(true)
		a := sess.actor
		if a == nil {
			return
		}
		// 属主判定（S1-4 顶号）：同 uid 重登录会覆盖登记表。旧连接迟到的 logout
		// 只允许清理"仍归自己所有"的状态——若表里登记的已是新连接，则存档/场景/
		// 在线表/byUID 都归新连接，这里一概不能动：LeaveScene/Unregister 会把
		// **新 actor** 从场景成员表与在线表里踢出去（uid 键相同），别人的屏幕上
		// 新登录的玩家会凭空消失。
		owned := a.State != nil && s.lookupSession(a.State.UID) == sess
		// 掉线/顶号退战（S4-7，决策 8）：必须在存档之前、byUID 注销之前做——
		// exitPlayerFromFight 要靠 lookupSession 找会话并单独回写该玩家满血蓝/
		// 入战前坐标，其余玩家仍在战斗，不能等整场 FinishFight。
		// 只有属主连接才动战斗状态：旧连接迟到 logout 不得改新连接的战斗。
		if owned {
			if fs := sess.getBattle(); fs != nil {
				s.exitPlayerFromFight(fs, a.State.UID, "disconnect")
			}
		}
		// 存档在 handler goroutine 同步完成：actor 此时即将 Close，若绕一圈
		// In/ack 反而拉长窗口，让测试的 TempDir 清理抢在落盘前（已实测）。
		// 运行期的 HP/MP/exp 变更另走 SaveMsg（actor 内落盘），两者不并发。
		// 非属主（顶号旧连接）不存档：新旧 actor 共享同一 *PlayerState，
		// 此时存档会与新连接的 actor goroutine 并发读写同一状态。
		if owned && s.Cfg != nil {
			// 测试 TempDir 可能在异步 logout 之前就被清理；此时目录不存在，
			// 写进去反而会让 cleanup 报 "directory not empty"。生产环境目录
			// 由启动流程创建，恒存在，故这里跳过是安全的。
			if _, statErr := os.Stat(s.Cfg.PlayersDir); statErr == nil {
				if err := SavePlayer(s.Cfg.PlayersDir, a.State.UID, a.State); err != nil {
					log.Printf("logout: 存档失败 uid=%d: %v", a.State.UID, err)
				}
			}
		}
		if owned && s.World != nil && a.State != nil {
			// 好友下线广播（541）：必须在 Unregister **之前** —— 广播内部要看
			// 自己是否还在在线表里来定 state，且好友可能立刻回查（560）需要看到自己。
			if s.FriendStatePush != nil {
				s.FriendStatePush(a.State, false)
			}
			// 先广播离开（需要 uidScene 索引），再删在线表。
			s.World.LeaveScene(a.State.UID)
			s.World.Unregister(a.State.UID)
			// 清飞行标记：日志显示 10:47:09 起飞后 10:47:39 直接下线、
			// 从未发 789/793 落地回报，脏标记会一直留着。虽然 uid 重用概率低，
			// 但残留会让该 uid 下次登录后的跟随永久失效，必须清。
			if s.Teams != nil {
				s.Teams.ClearFlying(a.State.UID)
			}
		}
		// byUID 注销（S1-3）：只在"表里登记的仍是本连接"时删——同 uid 重登录会
		// 覆盖成新连接，旧连接迟到的 logout 若无条件删，会把新连接从表里踢掉，
		// 之后所有按 uid 的广播都投不出去。
		if owned {
			s.unregisterSession(a.State.UID, sess)
		}
		// 掉线/顶号退出战斗的钩子（S1-3 先置空；收场/结算/回场由 S4-7 接全）。
		// killTurnTimer 是"测试断链"工具，生产只在战斗已收场时调用：
		// 多人战斗里一个玩家先掉线（战斗仍 Active），若在此永久置位
		// TurnTimerKilled，剩余玩家的回合超时会被一起杀死，整场僵死。
		if fs := sess.getBattle(); fs != nil && owned && (fs.Finishing || !fs.Active) {
			fs.killTurnTimer()
		}
		sess.setBattle(nil)
		a.Close()
		if a.State != nil {
			if owned {
				log.Printf("logout: uid=%d 下线", a.State.UID)
			} else {
				log.Printf("logout: uid=%d 顶号旧连接退出（状态归新连接）", a.State.UID)
			}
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
