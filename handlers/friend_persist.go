package handlers

import (
	"log"
	"os"
	"sort"
	"strconv"
	"sync"

	"fs2server"
)

// handlers/friend_persist.go 解决好友关系的**单向写入**问题。
//
// 背景（真机实测故障）：九黎的好友列表里有河洛，河洛的列表里没有九黎。
// 原因不是协议错，而是双向写入依赖"对方此刻在线"：
//
//	FriendAcceptMsg.Apply 只写自己这一侧，另一侧靠往对方 In 投递 FriendAddedMsg；
//	对方不在线时那句 `if other == nil { log; return }` 就把反向关系丢掉了 ——
//	于是确认方有好友、申请方永远没有，且**没有任何补写路径**，重启也治不好。
//
// 修法：对方不在线时，直接 load-modify-save 它的存档文件，把关系写进去。
// 加一把进程级互斥锁，避免两个玩家同时确认时对同一份存档并发读改写。
//
// 为什么可以直接改别人的存档文件：玩家不在线 ⇒ 没有 actor 持有该 *PlayerState
// （在线表里查不到），此时磁盘文件是唯一事实源，load-modify-save 是安全的。
// 若对方在线则不落盘 —— 直接投递消息，让它自己的 goroutine 改内存态，等它
// 正常下线时随存档一起写回（避免"内存态覆盖刚落盘的数据"）。

var friendDiskMu sync.Mutex

// addFriendOnDisk 把 peer 写进 uid 的存档（uid 必须不在线）。
// 返回 (是否真的写了, error)。已是好友或存档不存在时返回 (false, nil)。
func addFriendOnDisk(dir string, uid, peer uint32, peerName string) (bool, error) {
	if dir == "" || uid == 0 || peer == 0 || uid == peer {
		return false, nil
	}
	friendDiskMu.Lock()
	defer friendDiskMu.Unlock()

	st, err := fs2server.LoadPlayer(dir, uid)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if st.Friends == nil {
		st.Friends = map[uint32]string{}
	}
	if _, ok := st.Friends[peer]; ok {
		return false, nil
	}
	st.Friends[peer] = peerName
	return true, fs2server.SavePlayer(dir, uid, st)
}

// delFriendOnDisk 把 peer 从 uid 的存档好友表里去掉（uid 必须不在线）。
func delFriendOnDisk(dir string, uid, peer uint32) (bool, error) {
	if dir == "" || uid == 0 || peer == 0 || uid == peer {
		return false, nil
	}
	friendDiskMu.Lock()
	defer friendDiskMu.Unlock()

	st, err := fs2server.LoadPlayer(dir, uid)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if _, ok := st.Friends[peer]; !ok {
		return false, nil
	}
	delete(st.Friends, peer)
	delete(st.FriendComments, peer)
	delete(st.FriendSectionOf, peer)
	return true, fs2server.SavePlayer(dir, uid, st)
}

// loadPlayerName 从存档里取某个角色的名字（角色离线时唯一可靠的来源）。
// 取不到就回空串，调用方自己决定兜底显示。
func loadPlayerName(dir string, uid uint32) string {
	if dir == "" || uid == 0 {
		return ""
	}
	friendDiskMu.Lock()
	defer friendDiskMu.Unlock()
	st, err := fs2server.LoadPlayer(dir, uid)
	if err != nil || st == nil {
		return ""
	}
	return st.Name
}

// SymmetrizeFriends 在服务启动时把所有存档里的好友关系做一次对称化修补。
//
// 判据：好友关系按定义是双向的。若 A 的 Friends 里有 B 而 B 的没有 A，
// 说明历史版本（反向写入依赖对方在线）漏写了，这里补上。修补是幂等的，
// 没有单向关系时不写盘、不刷日志。
//
// 在启动阶段调用是安全的：此时没有任何 actor，全部角色都只存在于磁盘。
// 启用前提是**删除好友也已双向落盘**（FriendDelMsg 同样有离线补写），
// 否则"一方删了、另一方离线"会在这里被误判成漏写而复活。
func SymmetrizeFriends(dir string) (int, error) {
	if dir == "" {
		return 0, nil
	}
	all, err := fs2server.ScanPlayers(dir)
	if err != nil {
		return 0, err
	}
	uids := make([]uint32, 0, len(all))
	for uid := range all {
		uids = append(uids, uid)
	}
	sort.Slice(uids, func(i, j int) bool { return uids[i] < uids[j] })

	fixed := 0
	dirty := map[uint32]bool{}
	for _, uid := range uids {
		st := all[uid]
		if st == nil || len(st.Friends) == 0 {
			continue
		}
		for peer := range st.Friends {
			if peer == 0 || uid == peer {
				continue
			}
			pst := all[peer]
			if pst == nil {
				// 对方没有存档（角色已删）：保留单向关系不动，删不删是产品决策。
				continue
			}
			if pst.Friends == nil {
				pst.Friends = map[uint32]string{}
			}
			if _, ok := pst.Friends[uid]; ok {
				continue
			}
			// 写进对方好友表的名字是**我自己**的名字（对方列表里怎么显示我）。
			back := st.Name
			if back == "" {
				back = strconv.FormatUint(uint64(uid), 10)
			}
			pst.Friends[uid] = back
			dirty[peer] = true
			fixed++
			log.Printf("friend: 修补单向好友 %d(%s) ← %d(%s)", peer, pst.Name, uid, st.Name)
		}
	}
	if fixed == 0 {
		return 0, nil
	}
	for uid := range dirty {
		if pst := all[uid]; pst != nil {
			if err := fs2server.SavePlayer(dir, uid, pst); err != nil {
				return fixed, err
			}
		}
	}
	return fixed, nil
}

// addApplyOnDisk 把一条好友申请写进 uid 的存档（uid 必须不在线）。
//
// 这是 U01 的落点：原来目标离线时申请被直接丢弃（只打一行日志），对方上线
// 永远收不到。现在写进它的 FriendInbox + FriendRequests，登录后客户端拉
// 好友列表(560 -1)时由 QueryInfoHandler 补推 527 弹窗。
//
// 为什么同时写 FriendRequests：它是"是否已答复"的判据 —— 接受/拒绝时会被删掉，
// 而 FriendInbox 里的条目也一并删。只写 Inbox 会让"已答复"的申请下次登录又弹。
//
// 同一申请者重复申请只保留最新一条（验证信息可能改过）。
func addApplyOnDisk(dir string, uid uint32, ap fs2server.FriendApply) (bool, error) {
	if dir == "" || uid == 0 || ap.FromUID == 0 || uid == ap.FromUID {
		return false, nil
	}
	friendDiskMu.Lock()
	defer friendDiskMu.Unlock()

	st, err := fs2server.LoadPlayer(dir, uid)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	// 已是好友就没必要再申请一次（重复申请、或顺序颠倒的确认）
	if _, ok := st.Friends[ap.FromUID]; ok {
		return false, nil
	}
	if st.FriendRequests == nil {
		st.FriendRequests = map[uint32]string{}
	}
	st.FriendRequests[ap.FromUID] = ap.FromName

	replaced := false
	for i := range st.FriendInbox {
		if st.FriendInbox[i].FromUID == ap.FromUID {
			st.FriendInbox[i] = ap
			replaced = true
			break
		}
	}
	if !replaced {
		st.FriendInbox = append(st.FriendInbox, ap)
	}
	return true, fs2server.SavePlayer(dir, uid, st)
}
