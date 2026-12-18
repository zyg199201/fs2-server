package fs2server

import (
	"encoding/binary"
	"log"
	"os"
	"sort"
)

// fightparty.go —— 战斗参战玩家状态（S2-A 单人等价重构）。
//
// 旧模型把玩家状态平铺在 BattleState 上（PlayerUID/PlayerHP/.../Back*），
// 天然只能承载一名玩家。本文件引入 FightPlayer + Players map，把「每名参战
// 玩家」的状态收拢到一个结构里，属性/血量/技能/实例查询统一走 owner 分派。
//
// 行为约束：本批只做状态层重构，单人路径必须与改造前逐字节等价；
// 发包分离 / 回合门控 / 324 门控 / 目标池多英雄化不在本批（S2-B/C/D）。

// FightPlayer 一名参战玩家的战斗内状态（设计 §4.3）。
type FightPlayer struct {
	UID uint32
	// St 是 PlayerState 的实时引用：Attrs/Skills/Summons/FabaoList 都从这里取，
	// 战斗中的血量/技能/实例写回对存档实时可见。
	St *PlayerState
	// HeroFID 英雄的战斗 fighter_id（当前恒等于 int32(UID)）。
	HeroFID int32
	// Order 62 站位号（同 force=1 内必须唯一）。
	Order int32
	// SummonOrder 出战灵兽的 62 站位号。无阵法时 = 旧槽位表值（3/5/7/9/11）；
	// 组队阵法下 = 该阵「宠k」阵眼号。62 灵兽条目与 Ctx 登记都读它，
	// 两者必须同源，否则客户端画的位置和服务端寻址对不上。
	SummonOrder int32

	HP, MaxHP int32
	MP, MaxMP int32
	// GearHPMax/GearMPMax 是装备 + 心法的 iHpMax/iMpMax 加成（C-8 口径 A）。
	// MaxHP/MaxMP 永远是存档基础值，收场写回只用它俩——装备加成绝不能并进
	// MaxHP，否则每次战斗结束都会把临时加成永久写进存档。
	GearHPMax int32
	GearMPMax int32

	// BackScene/BackX/BackY 战斗结束后的回场点（每名玩家各自记）。
	BackScene, BackX, BackY int32

	// BattleCritAttrs 装备提供的暴击类属性快照（等级/程度/抗暴击），
	// 开战时由 BattleCritEquipAttrs 计算一次；战斗内只读，不写回存档。
	BattleCritAttrs map[string]uint64

	// SummonFIDs 本场出战灵兽的战斗 fighter_id（含中途替补，供 S2-E 归属反查）。
	SummonFIDs []int32
	// FabaoFID 本场出战法宝的战斗 fighter_id（0 = 未出战）。
	FabaoFID int32
}

// addPlayer 登记一名参战玩家，并补齐 hero 的 owner 映射。
// OpOwner 可能为 nil（测试手工构造 BattleState），这里按需初始化。
func (fs *BattleState) addPlayer(p *FightPlayer) {
	if fs == nil || p == nil {
		return
	}
	if p.HeroFID == 0 {
		p.HeroFID = int32(p.UID)
	}
	if fs.Players == nil {
		fs.Players = map[uint32]*FightPlayer{}
	}
	if fs.OpOwner == nil {
		fs.OpOwner = map[int32]uint32{}
	}
	fs.Players[p.UID] = p
	fs.OpOwner[p.HeroFID] = p.UID
}

// playerOfUID 按玩家 uid 取 FightPlayer（未参战/nil map 返回 nil）。
func (fs *BattleState) playerOfUID(uid uint32) *FightPlayer {
	if fs == nil || fs.Players == nil || uid == 0 {
		return nil
	}
	return fs.Players[uid]
}

// playerOfFID 按战斗 fighter_id 反查 owner，再取该玩家的 FightPlayer。
// 英雄 fid 直接等于 int32(uid)（OpOwner 未登记时也能命中）；灵兽/法宝先经
// OpOwner 反查。注意：本函数只用于「玩家英雄」语义的属性/血量/技能分派，
// 灵兽/法宝的实例反查仍走 summonByID/fabaoByID（见 fightflow.go）。
func (fs *BattleState) playerOfFID(fid int32) *FightPlayer {
	if fs == nil || fs.Players == nil || fid <= 0 {
		return nil
	}
	if fs.OpOwner != nil {
		if uid, ok := fs.OpOwner[fid]; ok {
			if p := fs.Players[uid]; p != nil && p.HeroFID == fid {
				return p
			}
		}
	}
	for _, p := range fs.Players {
		if p != nil && p.HeroFID == fid {
			return p
		}
	}
	return nil
}

// ownerOfFID 战斗 fighter_id → 玩家 uid（英雄/灵兽/法宝统一经 OpOwner）。
func (fs *BattleState) ownerOfFID(fid int32) (uint32, bool) {
	if fs == nil {
		return 0, false
	}
	if fs.OpOwner != nil {
		if uid, ok := fs.OpOwner[fid]; ok {
			return uid, true
		}
	}
	// 英雄兜底：fid == int32(uid) 且该玩家参战。
	if p := fs.playerOfFID(fid); p != nil {
		return p.UID, true
	}
	return 0, false
}

// primaryUID 返回本场队长 uid（过渡期 owner 反查与单人语义的默认玩家）。
// LeaderUID 优先；未设时退回 Participants[0] / 唯一 Players 元素。
func (fs *BattleState) primaryUID() uint32 {
	if fs == nil {
		return 0
	}
	if fs.LeaderUID != 0 {
		return fs.LeaderUID
	}
	if len(fs.Participants) > 0 {
		return uint32(fs.Participants[0])
	}
	for uid := range fs.Players {
		return uid
	}
	return 0
}

// aliveHeroes 返回存活英雄的战斗 fighter_id，按 Participants 顺序。
// Participants 为空时退回 Players 中 HeroFID 升序（兼容手工构造的测试状态）。
func (fs *BattleState) aliveHeroes() []int32 {
	if fs == nil {
		return nil
	}
	ids := fs.Participants
	if len(ids) == 0 && len(fs.Players) > 0 {
		ids = make([]int32, 0, len(fs.Players))
		for _, p := range fs.Players {
			if p != nil {
				ids = append(ids, p.HeroFID)
			}
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	}
	out := make([]int32, 0, len(ids))
	for _, fid := range ids {
		if p := fs.playerOfFID(fid); p != nil && p.HP > 0 {
			out = append(out, fid)
		}
	}
	return out
}

// allHeroesDead 全部参战英雄阵亡（无参战者时视作全灭，与旧 PlayerHP=0 同语义）。
func (fs *BattleState) allHeroesDead() bool {
	return len(fs.aliveHeroes()) == 0
}

// primaryHP 单人等价语义的「队长当前血量」：无玩家时返回 0（旧 PlayerHP 零值）。
// 仅用于本批尚未多玩家化的胜负/收场判定，S2-C 会替换为全员判定。
func (fs *BattleState) primaryHP() int32 {
	if p := fs.playerOfUID(fs.primaryUID()); p != nil {
		return p.HP
	}
	return 0
}

// playerStateOfOwner 取 owner 的 PlayerState 实时引用（实例反查入口）。
func (fs *BattleState) playerStateOfOwner(owner uint32) *PlayerState {
	if p := fs.playerOfUID(owner); p != nil {
		return p.St
	}
	return nil
}

// playerUIDs 返回本场参战玩家 uid，按 Participants 顺序去重；Participants 为空
// 时回退 Players 的 uid 升序（兼容手工构造的测试状态）。英雄 fid == int32(uid)，
// 若 OpOwner 有登记则优先用 owner（保持一致）。
func (fs *BattleState) playerUIDs() []uint32 {
	if fs == nil {
		return nil
	}
	seen := map[uint32]bool{}
	out := make([]uint32, 0, len(fs.Participants))
	for _, fid := range fs.Participants {
		uid := uint32(fid)
		if fs.OpOwner != nil {
			if o, ok := fs.OpOwner[fid]; ok && o != 0 {
				uid = o
			}
		}
		if uid == 0 || seen[uid] {
			continue
		}
		seen[uid] = true
		out = append(out, uid)
	}
	if len(out) == 0 {
		for uid := range fs.Players {
			if uid != 0 && !seen[uid] {
				seen[uid] = true
				out = append(out, uid)
			}
		}
		sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	}
	return out
}

// opOwnerUID 反查一个战斗 op（英雄/灵兽/法宝 fid）的归属玩家。0 表示无法
// 反查——调用方应保持旧口径（不过滤），避免误删测试里的哨兵 op。
// 单人战斗里中途注入的灵兽没有 OpOwner 登记，与 summonOwnedBy 同款兜底归
// 唯一玩家，保证单人等价。
func (fs *BattleState) opOwnerUID(op int32) uint32 {
	if fs == nil {
		return 0
	}
	if uid, ok := fs.ownerOfFID(op); ok && uid != 0 {
		return uid
	}
	for _, p := range fs.Players {
		if p != nil && fidInList(p.SummonFIDs, op) {
			return p.UID
		}
	}
	if len(fs.Players) == 1 {
		for uid := range fs.Players {
			return uid
		}
	}
	return 0
}

// activeParticipantUIDs 当前仍在线、未暂离的参战玩家 uid（S4-8 动态门控唯一
// 口径）。沿用 playerUIDs 的 Participants 顺序；Sessions 里有会话才算在线，
// Teams 判为 templeave 的成员摘除。Sessions/Teams 任一为 nil 时跳过对应过滤，
// 保证单人战斗与手工构图的既有语义逐项等价（成员中途增减不卡回合、不误推进）。
func (fs *BattleState) activeParticipantUIDs() []uint32 {
	uids := fs.playerUIDs()
	if len(uids) == 0 {
		return uids
	}
	out := make([]uint32, 0, len(uids))
	for _, uid := range uids {
		if fs.hasSessionTable() {
			if sess := fs.sessionOf(uid); sess == nil || sess.closed.Load() {
				continue // 已掉线/已摘除会话
			}
		}
		if fs.Teams != nil {
			if st, ok := fs.Teams.MemberStateOf(uid); ok && st == TeamMemberTempLeave {
				continue // 暂离者不参与门控
			}
		}
		out = append(out, uid)
	}
	return out
}

// hasSessionTable 报告本场是否建立了会话表（nil 表示手工构图/未登记）。
func (fs *BattleState) hasSessionTable() bool {
	if fs == nil {
		return false
	}
	fs.sessMu.RLock()
	defer fs.sessMu.RUnlock()
	return fs.Sessions != nil
}

// bindSession 开战登记一名参战玩家的下行会话。
func (fs *BattleState) bindSession(uid uint32, sess *session) {
	if fs == nil || uid == 0 || sess == nil {
		return
	}
	fs.sessMu.Lock()
	if fs.Sessions == nil {
		fs.Sessions = map[uint32]*session{}
	}
	fs.Sessions[uid] = sess
	fs.sessMu.Unlock()
}

// rebindSession 顶号迁移：把 uid 的战斗会话指向新连接。
// 已收场（!Active 或 Finishing）时不迁移——收场帧走 byUID 兜底。
func (fs *BattleState) rebindSession(uid uint32, sess *session) bool {
	if fs == nil || uid == 0 || sess == nil {
		return false
	}
	fs.sessMu.Lock()
	defer fs.sessMu.Unlock()
	if !fs.Active || fs.Finishing {
		return false
	}
	if fs.Sessions == nil {
		fs.Sessions = map[uint32]*session{}
	}
	fs.Sessions[uid] = sess
	return true
}

// dropSession 退出战斗时摘除该玩家的会话登记。
func (fs *BattleState) dropSession(uid uint32) {
	if fs == nil {
		return
	}
	fs.sessMu.Lock()
	delete(fs.Sessions, uid)
	fs.sessMu.Unlock()
}

// sessionOf 读取某玩家的战斗会话（不存在返回 nil）。
func (fs *BattleState) sessionOf(uid uint32) *session {
	if fs == nil {
		return nil
	}
	fs.sessMu.RLock()
	sess := fs.Sessions[uid]
	fs.sessMu.RUnlock()
	return sess
}

// sessionsSnapshot 返回会话表的浅拷贝，供遍历时避免持锁。
func (fs *BattleState) sessionsSnapshot() map[uint32]*session {
	if fs == nil {
		return nil
	}
	fs.sessMu.RLock()
	defer fs.sessMu.RUnlock()
	if len(fs.Sessions) == 0 {
		return nil
	}
	out := make(map[uint32]*session, len(fs.Sessions))
	for uid, sess := range fs.Sessions {
		out[uid] = sess
	}
	return out
}

// anySession 返回本场一个可用的下行会话（优先队长，其次任一参战者）。
// 超时结算定时器不绑定单一会话（S2-26）：闭包只捕获 fs，结算时用它取
// 收场/发包所需的会话。全部离线时返回 nil。
func (fs *BattleState) anySession() *session {
	if fs == nil {
		return nil
	}
	if sess := fs.sessionOf(fs.primaryUID()); sess != nil {
		return sess
	}
	for _, uid := range fs.playerUIDs() {
		if sess := fs.sessionOf(uid); sess != nil {
			return sess
		}
	}
	for _, sess := range fs.sessionsSnapshot() {
		if sess != nil {
			return sess
		}
	}
	return nil
}

// sendBattleTo 给指定玩家的下行会话发一帧战斗包。
// 优先查 BattleState.Sessions（战斗入口登记），兜底 Server.byUID；
// 两条都查不到就静默丢弃（离线/掉线玩家不该让战斗流程报错）。
func (svc *FightService) sendBattleTo(fs *BattleState, uid uint32, payload []byte) {
	if svc.Server == nil || payload == nil {
		return
	}
	if fightFrameTrace {
		log.Printf("FIGHTTRACE uid=%d %s", uid, traceFrameBody(payload))
	}
	if fs != nil {
		// 战斗登记表优先；命中的会话若已关闭（旧连接），继续走 byUID 兜底。
		if sess := fs.sessionOf(uid); sess != nil && !sess.closed.Load() {
			svc.sendPacket(sess, payload)
			return
		}
	}
	if sess := svc.lookupSession(uid); sess != nil {
		svc.sendPacket(sess, payload)
	}
}

// broadcastBattle 给本场所有参战玩家各发一帧同样的战斗包。
// 按 fs.playerUIDs（Participants 英雄 fid 反查 owner）去重后逐人下发。
func (svc *FightService) broadcastBattle(fs *BattleState, payload []byte) {
	if svc.Server == nil || fs == nil || payload == nil {
		return
	}
	for _, uid := range fs.playerUIDs() {
		svc.sendBattleTo(fs, uid, payload)
	}
}

// broadcastBattleActive 与 broadcastBattle 相同，但只发给当前在线未暂离的
// 参战者（回合段的 18/19/16 与 66/6 必须同口径，否则掉线者收得到回合帧、
// 收不到就绪帧，客户端一直卡「等待中」）。
func (svc *FightService) broadcastBattleActive(fs *BattleState, payload []byte) {
	if svc.Server == nil || fs == nil || payload == nil {
		return
	}
	for _, uid := range fs.activeParticipantUIDs() {
		svc.sendBattleTo(fs, uid, payload)
	}
}

// fightFrameTrace 帧流追踪开关（环境变量 FS2_FIGHT_TRACE=1 打开）。
// 用于真机排查「客户端演绎卡住」：把服务端实际下发的每条 321 战斗帧按
// 客户端协议解码后打进日志，与录像/客户端行为逐帧对照。
var fightFrameTrace = os.Getenv("FS2_FIGHT_TRACE") == "1"

// traceFrameBody 解开 [pid=321][u32 len][body] 只取 body 文本。
func traceFrameBody(payload []byte) string {
	const hdr = 8
	if len(payload) <= hdr {
		return ""
	}
	n := int(binary.LittleEndian.Uint32(payload[4:8]))
	if n <= 0 || hdr+n > len(payload) {
		n = len(payload) - hdr
	}
	return string(payload[hdr : hdr+n])
}
