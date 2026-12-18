package fs2server

import (
	"log"
	"os"
	"sort"
	"strconv"
	"sync"
)

// friend_store.go —— 好友关系的离线存档读改写（存储层）。
//
// handlers 只通过这里导出的接口请求离线玩家存档/好友关系落盘，不再直接
// import os 或调用 LoadPlayer/SavePlayer。这样磁盘读写、进程级互斥锁和
// load-modify-save 语义全部收敛在根包存储层。
//
// 背景（真机实测故障）：九黎的好友列表里有河洛，河洛的列表里没有九黎。
// 原因不是协议错，而是双向写入依赖"对方此刻在线"：对方离线时反向关系丢失。
// 现在对方不在线时直接 load-modify-save 它的存档文件；对方在线则走消息
// 投递，由对方 goroutine 修改内存态并在下线时落盘。friendDiskMu 避免两个
// 玩家同时确认时对同一份离线存档并发读改写。

var friendDiskMu sync.Mutex

// LoadOfflinePlayer 读取离线玩家存档快照。exists=false 表示存档不存在
// （或目录为空/uid=0），调用方按“未找到”处理，不视为错误。
func LoadOfflinePlayer(dir string, uid uint32) (*PlayerState, bool, error) {
	if dir == "" || uid == 0 {
		return nil, false, nil
	}
	st, err := LoadPlayer(dir, uid)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return st, true, nil
}

// AddFriendOnDisk 把 peer 写进 uid 的存档（uid 必须不在线）。
// 返回 (是否真的写了, error)。已是好友或存档不存在时返回 (false, nil)。
func AddFriendOnDisk(dir string, uid, peer uint32, peerName string) (bool, error) {
	if dir == "" || uid == 0 || peer == 0 || uid == peer {
		return false, nil
	}
	friendDiskMu.Lock()
	defer friendDiskMu.Unlock()

	st, err := LoadPlayer(dir, uid)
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
	return true, SavePlayer(dir, uid, st)
}

// DelFriendOnDisk 把 peer 从 uid 的存档好友表里去掉（uid 必须不在线）。
func DelFriendOnDisk(dir string, uid, peer uint32) (bool, error) {
	if dir == "" || uid == 0 || peer == 0 || uid == peer {
		return false, nil
	}
	friendDiskMu.Lock()
	defer friendDiskMu.Unlock()

	st, err := LoadPlayer(dir, uid)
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
	return true, SavePlayer(dir, uid, st)
}

// LoadPlayerName 从存档里取某个角色的名字（角色离线时唯一可靠来源）。
// 取不到就回空串，调用方自己决定兜底显示。
func LoadPlayerName(dir string, uid uint32) string {
	if dir == "" || uid == 0 {
		return ""
	}
	friendDiskMu.Lock()
	defer friendDiskMu.Unlock()
	st, err := LoadPlayer(dir, uid)
	if err != nil || st == nil {
		return ""
	}
	return st.Name
}

// SymmetrizeFriends 在服务启动时把所有存档里的好友关系做一次对称化修补。
// 修补是幂等的：没有单向关系时不写盘、不刷日志。
func SymmetrizeFriends(dir string) (int, error) {
	if dir == "" {
		return 0, nil
	}
	all, err := ScanPlayers(dir)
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
				continue
			}
			if pst.Friends == nil {
				pst.Friends = map[uint32]string{}
			}
			if _, ok := pst.Friends[uid]; ok {
				continue
			}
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
			if err := SavePlayer(dir, uid, pst); err != nil {
				return fixed, err
			}
		}
	}
	return fixed, nil
}

// AddFriendApplyOnDisk 把一条好友申请写进 uid 的存档（uid 必须不在线）。
//
// 目标离线时申请不能丢：写进它的 FriendInbox + FriendRequests，登录后拉
// 好友列表(560 -1)时由 QueryInfoHandler 补推 527 弹窗。同一申请者重复申请
// 只保留最新一条（验证信息可能改过）。
func AddFriendApplyOnDisk(dir string, uid uint32, ap FriendApply) (bool, error) {
	if dir == "" || uid == 0 || ap.FromUID == 0 || uid == ap.FromUID {
		return false, nil
	}
	friendDiskMu.Lock()
	defer friendDiskMu.Unlock()

	st, err := LoadPlayer(dir, uid)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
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
	return true, SavePlayer(dir, uid, st)
}
