package handlers

import "fs2server"

// friend_persist.go 仅保留 handlers 内部调用适配；实际离线存档读改写、
// 进程级互斥锁、好友对称化修补全部收敛在根包 friend_store.go（存储层）。
// handlers 不再直接 import os 或调用 LoadPlayer/SavePlayer/ScanPlayers。

func addFriendOnDisk(dir string, uid, peer uint32, peerName string) (bool, error) {
	return fs2server.AddFriendOnDisk(dir, uid, peer, peerName)
}

func delFriendOnDisk(dir string, uid, peer uint32) (bool, error) {
	return fs2server.DelFriendOnDisk(dir, uid, peer)
}

func loadPlayerName(dir string, uid uint32) string {
	return fs2server.LoadPlayerName(dir, uid)
}

// SymmetrizeFriends 保留原导出入口（cmd/fs2server/main.go 与既有测试调用），
// 具体实现在根包存储层。
func SymmetrizeFriends(dir string) (int, error) {
	return fs2server.SymmetrizeFriends(dir)
}

func addApplyOnDisk(dir string, uid uint32, ap fs2server.FriendApply) (bool, error) {
	return fs2server.AddFriendApplyOnDisk(dir, uid, ap)
}
