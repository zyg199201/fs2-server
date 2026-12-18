package fs2server

import (
	"encoding/binary"
	"fmt"
	authpkg "fs2server/internal/auth"
	equipcfg "fs2server/internal/equip"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"time"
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
// 两边要能互换比较，见 password.go 的 authpkg.PasswordMatches()。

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
func (svc *LoginService) handleLogin(sess *session, pid uint32, payload []byte) bool {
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
		svc.sendPacket(sess, BuildVersionReturn(0, "UTF-8"))
	case pidVerify:
		// [str ums][str passwd][i32 ums_type]（stub_login.py:144 parse_verify_t）
		ums, pos := readStrLE(payload, 4)
		pwd, pos := readStrLE(payload, pos)
		utype := readI32(payload, pos)
		result, msg := svc.ensureAccount(sess, ums, pwd, utype)
		svc.sendPacket(sess, BuildVerifyReturn(svc.serverID(sess), int32(len(svc.UIDsForUMS(sess.ums))), result, msg))
	case pidRequestLoginKey:
		// [i32 host_id]（stub_login.py:7618）
		hostID := readI32(payload, 4)
		if len(payload) < 8 {
			hostID = svc.serverID(sess)
		}
		svc.sendPacket(sess, BuildResponseLoginKey(hostID, loginKey))
	case pidUseLoginKey:
		// 回 275，然后推 273 角色列表（stub_login.py:7872-7883）。
		// 游戏服连接不带 ums，必须按 Python ACTIVE_UMS 继承验证服的账号。
		ums := authpkg.ResolveUMS(sess.ums)
		sess.ums = ums
		svc.sendPacket(sess, BuildUseLoginKeyReturn(0, ""))
		svc.sendPacket(sess, BuildUIDList(svc.UIDsForUMS(ums)))
	case pidLogin:
		// [i32 uid] -> 回 270 + 进图三连（stub_login.py:7670-7996）
		uid := uint32(readI32(payload, 4))
		svc.sendPacket(sess, BuildLoginReturn(0, ""))
		st := svc.PlayerOf(uid)
		if st == nil {
			log.Printf("login: uid=%d 不在 Players 表（无存档）", uid)
			svc.sendPacket(sess, BuildEnterScene(defaultScene, 100*16, 100*16))
			return true
		}
		// 收口 Task 12 I1 + Task 17 concern C4：两处 uid 口径统一。
		st.UID = uid
		// 重登不应该继承上一次的飞行速度（FlySpeed 不落盘，这里再兜一层：
		// 同一进程内 PlayerOf 复用同一个 State 时内存里可能残留）。
		st.FlySpeed = 0
		// 旧档/脏档可能停在杀劫副本地图却没有副本身份，重登会既无任务也无出口。
		// 必须在 spawnActor（World.JoinScene 用 SceneID 登记）之前修正坐标。
		if svc.ShajieStaleSceneFix != nil && svc.ShajieStaleSceneFix(st) {
			log.Printf("login: uid=%d 存档无副本身份但场景为杀劫副本，已送回 ExitPos scene=%d pos=%d,%d",
				uid, st.SceneID, st.PosX, st.PosY)
		}
		// 背包超容量旧档拒绝登录（第一批设计 §4.2/§9）：先迁移出栏位明细，
		// 超过 144 格时写 GM 清单并拒绝进入游戏，绝不自动删除或移动物品。
		st.Normalize()
		if used, overflow := st.BagOverflow(); len(overflow) > 0 {
			svc.writeBagOverflowReport(st, used, overflow)
			log.Printf("login: uid=%d 背包占用 %d 格超过上限 %d，拒绝登录", uid, used, bagMaxSlots())
			svc.sendPacket(sess, BuildLoginReturn(-1, "背包物品超出容量，请联系GM处理"))
			return true
		}
		// 序章引擎：1 级号首次登录自动激活序章并改坐标（必须在 spawnActor 之前，
		// 否则 World.JoinScene 登记的场景是错的）。返回 true 表示首次激活，
		// 后续 sendEnterGame 会弹接任务对话框 + 推进到第一步。
		newbieFirstActivated := svc.newbie().newbiePrepareLogin(st)
		svc.spawnActor(sess, st)
		svc.sendEnterGame(sess, st, newbieFirstActivated)
		// 序章首次激活：sendEnterGame 已发完所有登录包，现在发 pid=481 触发客户端
		// 播放开场过场。selfid 传 uid 字符串。
		if newbieFirstActivated {
			selfID := strconv.FormatUint(uint64(uid), 10)
			// 先发 storyfs2_1（封神2世界观开场 CG），再发 story_nb1_0（序章柏鉴之魂对话）。
			svc.sendPacket(sess, BuildStoryStart("story_nb1_1", selfID, 0))
			log.Printf("login: uid=%d 首次激活序章，发 story_nb1_1 过场", uid)
		}
		// 战斗内顶号/快速重连：spawnActor 已把 BattleState 的会话登记迁到新连接，
		// 但客户端是新进程，只有收到 60 才会 create_fight。这里给新连接单独重放
		// 一次完整开场快照（60/62/64/15/67/70/66/6 + 当前回合 18/19/16），
		// 否则后续战斗帧会被客户端 fight_protocol 直接丢弃（H-1）。
		if b := sess.getBattle(); b != nil && b.Active && !b.Finishing {
			svc.Fight().sendBattleOpenFrames(b, st.UID)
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
			svc.mu.Lock()
			if acc, ok := svc.Accounts[ums]; ok {
				// 已注册账号不允许用注册接口改密码，必须与登录一致校验。
				if acc == nil || !authpkg.PasswordMatches(acc.Password, pwd) {
					result = -1
					msg = "账号已存在，密码不正确"
				}
			} else {
				svc.Accounts[ums] = &Account{UMS: ums, Password: pwd}
			}
			for k, v := range svc.Accounts {
				snapshot[k] = v
			}
			dir := ""
			if svc.Cfg != nil {
				dir = svc.Cfg.AccountsDir
			}
			svc.mu.Unlock()
			if result == 0 && dir != "" {
				if err := SaveAccounts(dir, snapshot); err != nil {
					log.Printf("register: 账号落盘失败 ums=%q: %v", ums, err)
					result = -1
					msg = "注册失败，请稍后再试"
				}
			}
		}
		svc.sendPacket(sess, BuildRegisterReturn(result, msg))
	case pidClickNPC:
		// [i32 npcnum] -> 326 菜单
		svc.NPC().HandleClickNPC(sess, readI32(payload, 4))
	case pidClickSysNPC:
		// 780 rpc_server_click_sysnpc(ctx, npc_id)：客户端 look_npc 寻路到达/
		// 近距直达（<16 格）后对 world NPC（id<1000）的自动点击。序章任务追踪
		// 链接 LookNpc 带真实 NPC id，到达即弹菜单，形成「点任务 → 自动寻路 →
		// 自动对话」闭环。id<=0 是纯寻路链接（官方 cg_chiyou 传 0），忽略不弹兜底。
		if id := readI32(payload, 4); id > 0 {
			svc.NPC().HandleClickNPC(sess, id)
		}
	case pidMenuReturn:
		// [i32 menuid(=npcid)][i32 index]
		svc.NPC().HandleMenuReturn(sess, readI32(payload, 4), readI32(payload, 8))
	case pidAcceptMission:
		svc.Quest().HandleAcceptMission(sess, payload)
	case pidFinishMission:
		svc.Quest().HandleFinishMission(sess, payload)
	case pidEscortAccept:
		svc.escort().HandleEscortAccept(sess, payload)
	case pidEscortAddRefresh:
		svc.escort().HandleEscortAddRefresh(sess, payload)
	case pidEscortCallOrange:
		svc.escort().HandleEscortCallOrange(sess, payload)
	case pidEscortRefresh:
		svc.escort().HandleEscortRefresh(sess, payload)
	case pidMove:
		// [i32 x][i32 y]；37 是单向路径报告，不回包。
		svc.Quest().HandleMove(sess, payload, false)
	case pidGoto:
		// 498 点地面：落库 + 回 494。
		svc.Quest().HandleMove(sess, payload, true)
	case pidCancelMission:
		// 483 任务面板“放弃”：[str task_id]。
		svc.Quest().HandleCancelMission(sess, payload)
	case pidTransToMissionNPC:
		// 487 任务面板点目标寻路：[str task_id][str npc_name]。
		svc.Quest().HandleTransToMissionNPC(sess, payload)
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
					int32(st.Cash), int32(st.Yuanbao), 0, equipcfg.EquipVersionValue())
			}
			svc.sendPacket(sess, BuildEnterScene(st.SceneID, st.PosX*16, st.PosY*16))
			svc.sendPacket(sess, heroProp())
			svc.sendPlayerDetail(sess, st)
			time.Sleep(600 * time.Millisecond)
			svc.sendPacket(sess, BuildAddPlayer(uid, icon, packPos(st.PosX, st.PosY), 1))
			svc.sendPacket(sess, heroProp())
			svc.pushSceneNPCs(sess, st.SceneID)
			// 序章动态 NPC（伯鉴之魂等）不在静态 NPC 表里，动画 clear() 后
			// 必须按当前序章步骤重新生成，否则任务一"与伯鉴之魂交谈"无目标可点。
			svc.newbie().newbieSyncSpawn(sess, st)
			sess.newbieSpawnConfirm = true // 进图推蛇与场景重建帧同步，必达
		}
	case pidFightCmd:
		svc.Fight().HandleFightCmd(sess, payload)
	case pidDrawDone:
		// 324 rpc_server_draw_done（客户端回合演绎队列执行到桶尾 normal_cmd_end
		// 时发出，紧邻 prepare_next_turn 的回合 +1）——下一回合 18/19/16 的
		// 精确推进信号，见 HandleDrawDone。arg_count=1（i32 演绎完成的回合号），
		// 必须把 payload 一起传下去：只按 fs.Turn 记会导致迟到 324 污染门控
		// （服务端已 +1 后收到旧回合 324 → DrawDoneTurn 记成新回合 → 下一回合
		// 结算时误判"客户端已演完"→ 连发两次 18 跳回合）。
		svc.Fight().HandleDrawDone(sess, payload)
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
			if svc.Cfg != nil {
				if err := SavePlayer(svc.Cfg.PlayersDir, st.UID, st); err != nil {
					log.Printf("group_current: uid=%d 落盘 depart=%d 失败: %v", st.UID, dep, err)
				}
			}
			// 614 先到（客户端切页/高亮），再刷新技能列表，最后 620 重建
			// 战斗页 F1..F9——顺序反了客户端会先按旧系渲染快捷栏。
			svc.sendPacket(sess, append(u32LE(614), i32LE(dep)...))
			// 497 发全部已学：客户端按三个系标签分页，只发新系会让另外两系的
			// 已学技能退回"尚未学习"（点学习还会重复扣钱，见 BuildDepartSkillPackets）。
			svc.sendSkillList497(sess, st.Skills)
			svc.sendFightShortcut(sess, st)
			return true
		}
		svc.sendPacket(sess, append(u32LE(614), i32LE(dep)...))
	case pidInitiativeLogout:
		// 318 rpc_server_user_initiative_logout：客户端主动退出。
		// rpc.cfg 里没有配对的 rpc_client_user_initiative_logout，**不能回包**
		//（回了客户端会因未知 fid 报错）。直接走 logout 同一路径清理。
		log.Printf("login: conn %d 客户端主动登出（318）", sess.cid)
		svc.logout(sess)
		return true
	case pidPing:
		// [i32 time][i32 fps] -> 1039 原样回显 time。
		svc.sendPacket(sess, BuildPingReturn(readI32(payload, 4)))
	case pidNewUID:
		// [i32 icon][i32 unk][str name]（stub_login.py:8252-8255 实测布局）
		icon := readI32(payload, 4)
		namePos := 12
		name, _ := readStrLE(payload, namePos)
		ums := authpkg.ResolveUMS(sess.ums) // 游戏服连接须继承验证服账号
		sess.ums = ums
		result := int32(0)
		if name != "" {
			if _, err := svc.NewCharacter(ums, icon, name); err != nil {
				log.Printf("new_uid: 建号失败 name=%q: %v", name, err)
				result = -1
			}
		} else {
			result = -1
		}
		svc.sendPacket(sess, BuildNewUIDReturn(result, ""))
		svc.sendPacket(sess, BuildUIDList(svc.UIDsForUMS(ums)))
	case pidUpdatePlayer:
		// [i32 uid] -> 回 290（stub_login.py:7662-7669 是发 290，
		// 文件头那条"82/290"按 Python 真值取 290）
		uid := uint32(readI32(payload, 4))
		if st := svc.PlayerOf(uid); st != nil {
			svc.sendPlayerDetail(sess, st)
		}
	}
	return true
}

// writeBagOverflowReport 把超容量旧档的占用明细追加到 players/bag_overflow_gm.log，
// 供 GM 人工处理；服务端本身不删除、不移动任何物品。
func (svc *LoginService) writeBagOverflowReport(st *PlayerState, used int32, overflow []string) {
	if st == nil {
		return
	}
	dir := ""
	if svc.Cfg != nil {
		dir = svc.Cfg.PlayersDir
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
func (svc *LoginService) ensureAccount(sess *session, ums, pwd string, umsType int32) (int32, string) {
	if sess == nil {
		return -1, "登录失败"
	}
	if ums == "" {
		return -1, "账号不能为空"
	}
	if pwd == "" {
		return -1, "密码不能为空"
	}
	svc.mu.Lock()
	acc, exists := svc.Accounts[ums]
	if exists {
		ok := acc != nil && authpkg.PasswordMatches(acc.Password, pwd)
		svc.mu.Unlock()
		if !ok {
			// 不打密码本身：只记口径（明文/摘要），便于对着日志排查
			// 「注册发明文、登录发 md5」这类前后端口径不一致的问题。
			log.Printf("verify: 密码错误 ums=%q 提交=%s 存档=%s", ums, authpkg.CredentialKind(pwd), authpkg.CredentialKind(acc.Password))
			return -1, "账号或密码错误"
		}
		authpkg.SetActiveUMS(ums) // Python: ACTIVE_UMS = ums（游戏服连接靠它继承账号）
		sess.ums = ums
		return 0, ""
	}
	svc.Accounts[ums] = &Account{UMS: ums, Password: pwd, UMSType: umsType}
	log.Printf("verify: 自动注册 ums=%q type=%d 凭据=%s", ums, umsType, authpkg.CredentialKind(pwd))
	var snapshot map[string]*Account
	var dir string
	if svc.Cfg != nil {
		snapshot = make(map[string]*Account, len(svc.Accounts))
		for k, v := range svc.Accounts {
			snapshot[k] = v
		}
		dir = svc.Cfg.AccountsDir
	}
	svc.mu.Unlock()
	authpkg.SetActiveUMS(ums)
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
func (svc *LoginService) UIDsForUMS(ums string) []UIDEntry {
	if ums == "" {
		return nil
	}
	out := []UIDEntry{}
	// 必须走快照遍历：登录高峰时这里会被每次 60/63 调用，直接 range 裸 map 会
	// 与并发建号撞成 fatal error（审查 P1-1）。
	svc.RangePlayers(func(_ uint32, st *PlayerState) {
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
func (svc *LoginService) spawnActor(sess *session, st *PlayerState) {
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
		if err := SavePlayer(svc.Cfg.PlayersDir, st.UID, st); err != nil {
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
		if err := SavePlayer(svc.Cfg.PlayersDir, st.UID, st); err != nil {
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
		PlayersDir: svc.Cfg.PlayersDir,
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
		Rpc: svc.RpcCfg,
	}
	go a.Run()
	if svc.World != nil {
		svc.World.Register(a)
		svc.World.JoinScene(st.SceneID, a, float32(st.PosX), float32(st.PosY))
	}
	// 好友上线广播（541）：必须在 Register 之后 —— 好友收到帧后会立刻发 560 查详情，
	// 那时 World 里必须已经能查到自己，否则 537 会回一个空名/兜底头像。
	if svc.FriendStatePush != nil {
		svc.FriendStatePush(st, true)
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
	old := svc.lookupSession(st.UID)
	svc.registerSession(st.UID, sess)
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
