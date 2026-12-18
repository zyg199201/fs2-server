package test

import (
	"testing"

	"fs2server"
	"fs2server/handlers"
)

// 本文件锁定"好友关系必须双向且可持久化"这条不变量。
//
// 真机故障：九黎的好友列表里有河洛，河洛的列表里没有九黎。
// 根因是反向写入只走"投递到对方 In"，对方不在线时直接 return，
// 于是确认方有好友、申请方永远没有，且没有任何补写路径。
//
// 三个用例分别覆盖：
//  1. 申请者离线时确认 → 必须直接补写申请者的存档文件
//  2. 被删者离线时删除 → 必须从它的存档里删掉
//  3. 启动时的对称化修补 → 修复历史遗留的单向关系，且幂等

// writeSave 造一份最小的角色存档（只填好友相关字段）。
func writeSave(t *testing.T, dir string, uid uint32, name string, friends map[uint32]string) {
	t.Helper()
	st := &fs2server.PlayerState{UID: uid, Name: name, FriendState: fs2server.FriendState{Friends: friends}}
	if err := fs2server.SavePlayer(dir, uid, st); err != nil {
		t.Fatalf("写存档 uid=%d: %v", uid, err)
	}
}

// readSave 读回存档，校验好友表。
func readSave(t *testing.T, dir string, uid uint32) *fs2server.PlayerState {
	t.Helper()
	st, err := fs2server.LoadPlayer(dir, uid)
	if err != nil {
		t.Fatalf("读存档 uid=%d: %v", uid, err)
	}
	return st
}

// TestFriendAcceptOfflineWritesReverse 申请者不在线时，确认方接受申请，
// 反向关系必须落到申请者的存档里 —— 否则它下次登录永远看不到这个好友。
func TestFriendAcceptOfflineWritesReverse(t *testing.T) {
	dir := t.TempDir()
	cfg := loadFriendCfg(t)
	w := fs2server.NewWorld()

	// 九黎(100005) 在线；河洛(100007) 离线（只存在存档里）。
	me := actorOf(100005, "九黎")
	w.Register(me)
	writeSave(t, dir, 100007, "河洛", nil)

	fs := newFriendService(cfg, w)
	fs.PlayersDir = dir

	handlers.FriendAcceptMsg{FromUID: 100007, Dir: dir, World: w, Cfg: cfg}.Apply(me.State, me)

	if got := me.State.Friends[100007]; got != "河洛" {
		t.Fatalf("确认方自己这一侧未建立关系：Friends=%v", me.State.Friends)
	}
	other := readSave(t, dir, 100007)
	if got := other.Friends[100005]; got != "九黎" {
		t.Fatalf("申请者存档里没有反向关系：Friends=%v，want {100005:九黎}", other.Friends)
	}
}

// TestFriendAcceptAlreadyFriendRepairsReverse 本侧已经是好友、反向缺失时，
// 重复接受必须补上反向关系（这是历史半残数据唯一能在运行期自愈的时机）。
func TestFriendAcceptAlreadyFriendRepairsReverse(t *testing.T) {
	dir := t.TempDir()
	cfg := loadFriendCfg(t)
	w := fs2server.NewWorld()

	me := actorOf(100005, "九黎")
	w.Register(me)
	me.State.Friends = map[uint32]string{100007: "河洛"}
	writeSave(t, dir, 100007, "河洛", nil) // 反向缺失

	handlers.FriendAcceptMsg{FromUID: 100007, Dir: dir, World: w, Cfg: cfg}.Apply(me.State, me)

	other := readSave(t, dir, 100007)
	if got := other.Friends[100005]; got != "九黎" {
		t.Fatalf("重复接受未修补反向关系：Friends=%v", other.Friends)
	}
}

// TestFriendDelOfflineWritesReverse 被删者离线时，删除必须写进它的存档，
// 否则它下次上线好友表里还留着已经删掉的人。
func TestFriendDelOfflineWritesReverse(t *testing.T) {
	dir := t.TempDir()
	cfg := loadFriendCfg(t)
	w := fs2server.NewWorld()

	me := actorOf(100005, "九黎")
	w.Register(me)
	me.State.Friends = map[uint32]string{100007: "河洛"}
	writeSave(t, dir, 100007, "河洛", map[uint32]string{100005: "九黎"})

	handlers.FriendDelMsg{TargetUID: 100007, Dir: dir, World: w, Cfg: cfg}.Apply(me.State, me)

	if _, ok := me.State.Friends[100007]; ok {
		t.Fatalf("自己这一侧未删除：%v", me.State.Friends)
	}
	other := readSave(t, dir, 100007)
	if _, ok := other.Friends[100005]; ok {
		t.Fatalf("被删者存档里仍有该好友：%v", other.Friends)
	}
}

// TestFriendApplyOfflineWritesInbox 覆盖 U01 的完整验收链路：
// A 给离线的 B 发带验证信息的申请 → 写进 B 的存档 → B 上线首次拉好友列表必收 527，
// 且验证信息完整。
func TestFriendApplyOfflineWritesInbox(t *testing.T) {
	dir := t.TempDir()
	cfg := loadFriendCfg(t)
	w := fs2server.NewWorld()

	// A 在线；B 离线（只存在存档里）。
	a := actorOf(100005, "九黎")
	w.Register(a)
	writeSave(t, dir, 100007, "河洛", nil)

	fs := newFriendService(cfg, w)
	fs.PlayersDir = dir
	// 553 = 玩家在"输入验证信息"弹框里点了发送。
	h := friendHandler(t, cfg, fs, "rpc_server_friend_auth_confirm")
	h.Handle(a, []interface{}{int32(100007), "我是九黎", int32(1)})

	var out fs2server.Msg
	select {
	case out = <-a.In:
	default:
		t.Fatal("553 应投递 FriendApplyOutMsg 到申请者自己的 In")
	}
	out.Apply(a.State, a) // 目标离线 → 必须落盘而不是丢弃

	other := readSave(t, dir, 100007)
	if len(other.FriendInbox) != 1 {
		t.Fatalf("离线申请未写进存档：FriendInbox=%+v", other.FriendInbox)
	}
	ap := other.FriendInbox[0]
	if ap.FromUID != 100005 || ap.FromName != "九黎" || ap.Message != "我是九黎" {
		t.Fatalf("离线申请内容不完整：%+v", ap)
	}
	if other.FriendRequests[100005] != "九黎" {
		t.Fatalf("FriendRequests 未同步：%v", other.FriendRequests)
	}

	// B 上线（用重载后的存档构造 actor），首次 560(-1) 必须补推 527。
	b := actorOf(100007, "河洛")
	b.State = other
	query := friendHandler(t, cfg, fs, "rpc_server_friend_query_info")
	query.Handle(b, []interface{}{int32(-1)})

	applies := friendAllFramesVals(t, cfg, drainTeamOut(b), 527)
	if len(applies) != 1 {
		t.Fatalf("B 上线应补推 1 帧 527，实得 %d", len(applies))
	}
	if applies[0][0] != int32(100005) || applies[0][1] != "九黎" || applies[0][2] != "我是九黎" {
		t.Fatalf("527 内容不完整：%v", applies[0])
	}
}

// TestSymmetrizeFriendsRepairsOneWay 启动修补：单向关系补成双向，且幂等。
func TestSymmetrizeFriendsRepairsOneWay(t *testing.T) {
	dir := t.TempDir()
	// 复现真机数据：九黎有河洛，河洛的列表是空的。
	writeSave(t, dir, 100005, "九黎", map[uint32]string{100007: "河洛"})
	writeSave(t, dir, 100007, "河洛", nil)

	n, err := handlers.SymmetrizeFriends(dir)
	if err != nil {
		t.Fatalf("SymmetrizeFriends: %v", err)
	}
	if n != 1 {
		t.Fatalf("修补条数 = %d，want 1", n)
	}
	if got := readSave(t, dir, 100007).Friends[100005]; got != "九黎" {
		t.Fatalf("河洛仍未获得九黎：%v", readSave(t, dir, 100007).Friends)
	}
	// 补的是"我自己的名字"，不能把对方的名字写回去（否则列表里显示错名）。
	if got := readSave(t, dir, 100005).Friends[100007]; got != "河洛" {
		t.Fatalf("九黎侧名字被改坏：%v", got)
	}

	// 幂等：再跑一次不应再改任何东西。
	if n2, err := handlers.SymmetrizeFriends(dir); err != nil || n2 != 0 {
		t.Fatalf("第二次修补应无改动，实得 n=%d err=%v", n2, err)
	}
}
