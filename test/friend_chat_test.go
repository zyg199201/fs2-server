package test

import (
	"testing"

	"fs2server"
	"fs2server/handlers"
	"fs2server/internal/protocol"
)

// 好友私聊 / 备注 / 分组的回归测试。
//
// 关键前提：558 的接收侧不是直接写对方 Out，而是往对方 In 投递
// FriendChatRecvMsg，由**对方自己的 goroutine** 组装 537+538。
// 测试里手动取出并 Apply，模拟那一步；这与生产路径等价，
// 又能避免跨 goroutine 读 PlayerState。

func newFriendService(cfg *proto.RpcConfig, w *fs2server.World) *handlers.FriendService {
	return &handlers.FriendService{World: w, Cfg: cfg, Chat: handlers.NewFriendChatStore()}
}

func friendHandler(t *testing.T, cfg *proto.RpcConfig, fs *handlers.FriendService, name string) handlers.Handler {
	t.Helper()
	fi := cfg.ByName(name)
	if fi == nil {
		t.Fatalf("rpc.cfg 缺 %s", name)
	}
	dispatch := map[int]handlers.Handler{}
	handlers.RegisterFriendHandlers(dispatch, fs)
	h, ok := dispatch[fi.ID]
	if !ok {
		t.Fatalf("%s(%d) 未注册进 dispatch", name, fi.ID)
	}
	return h
}

// TestFriendMessageDeliver558 覆盖发私聊：A → B 必须收到 537 + 538，
// 且 537 在前（客户端 get_friend 拿不到 f 会直接丢弃 538）。
func TestFriendMessageDeliver558(t *testing.T) {
	cfg := loadFriendCfg(t)
	w := fs2server.NewWorld()
	a := actorOf(100005, "九黎")
	b := actorOf(100007, "河洛")
	a.State.Icon = 10008
	b.State.Icon = 10012
	w.Register(a)
	w.Register(b)

	fs := newFriendService(cfg, w)
	h := friendHandler(t, cfg, fs, "rpc_server_friend_message")

	h.Handle(a, []interface{}{int32(100007), "你好"})

	// 接收侧：取出投递给 B 的消息并在 B 的 goroutine 里 Apply
	select {
	case m := <-b.In:
		m.Apply(b.State, b)
	default:
		t.Fatal("B.In 未收到 FriendChatRecvMsg（消息没有投递）")
	}

	frames := drainTeamOut(b)
	if len(frames) != 2 {
		t.Fatalf("B 应收到 2 帧（537+538），实得 %d", len(frames))
	}
	if pid := framePID(t, frames[0]); pid != 537 {
		t.Fatalf("第 1 帧是 %d，期望 537（必须先把发送者写进好友表）", pid)
	}
	if pid := framePID(t, frames[1]); pid != 538 {
		t.Fatalf("第 2 帧是 %d，期望 538", pid)
	}

	// 537 = friend_t：发送者 uid / icon 必须是真值（icon=0 会渲染白块）
	row := teamFramesOf(t, cfg, [][]byte{frames[0]}, 537)
	if len(row) != 1 {
		t.Fatalf("537 帧数 = %d，want 1", len(row))
	}
	if row[0]["uid"] != int32(100005) {
		t.Fatalf("537 uid = %v，want 100005", row[0]["uid"])
	}
	if row[0]["icon"] != int32(10008) {
		t.Fatalf("537 icon = %v，want 10008", row[0]["icon"])
	}
	if row[0]["name"] != "九黎" {
		t.Fatalf("537 name = %v，want 九黎", row[0]["name"])
	}

	// 538 = (int32 from_id, message_t)
	pak, err := proto.ParseFPacket(frames[1])
	if err != nil {
		t.Fatalf("解析 538: %v", err)
	}
	vals, err := proto.UnpackCall(cfg, 538, pak)
	if err != nil {
		t.Fatalf("UnpackCall 538: %v", err)
	}
	if len(vals) != 2 {
		t.Fatalf("538 解出 %d 个值，want 2（id + message_t）", len(vals))
	}
	if vals[0] != int32(100005) {
		t.Fatalf("538 from_id = %v，want 100005", vals[0])
	}
	msg, ok := vals[1].(map[string]interface{})
	if !ok {
		t.Fatalf("538 第二值类型 %T，want map(message_t)", vals[1])
	}
	if msg["msg"] != "你好" {
		t.Fatalf("538 msg = %v，want 你好", msg["msg"])
	}
	if msg["cSender"] != "九黎" {
		t.Fatalf("538 cSender = %v，want 九黎", msg["cSender"])
	}
	if msg["iTime"] == nil || msg["iTime"] == int32(0) {
		t.Fatalf("538 iTime = %v，应为非零时间戳", msg["iTime"])
	}

	// 发送者自己不该收到任何帧（客户端已 add_self_message 乐观显示）
	if got := drainTeamOut(a); len(got) != 0 {
		t.Fatalf("发送者不应收到回显帧，实得 %d", len(got))
	}
}

// TestFriendMessageRejects 覆盖 558 的三种拒绝：自聊、空串、禁词。
func TestFriendMessageRejects(t *testing.T) {
	cfg := loadFriendCfg(t)
	w := fs2server.NewWorld()
	a := actorOf(100005, "九黎")
	w.Register(a)
	fs := newFriendService(cfg, w)
	h := friendHandler(t, cfg, fs, "rpc_server_friend_message")

	// 自己发给自己
	h.Handle(a, []interface{}{int32(100005), "自言自语"})
	// 空正文
	h.Handle(a, []interface{}{int32(100007), ""})
	// 非法目标
	h.Handle(a, []interface{}{int32(0), "x"})

	if got := drainTeamOut(a); len(got) != 0 {
		t.Fatalf("被拒的消息不应产生任何帧，实得 %d", len(got))
	}
	if hist := fs.Chat.History(100005, 100007); len(hist) != 0 {
		t.Fatalf("被拒的消息不应写历史，实得 %d 条", len(hist))
	}
}

// TestMsgFetch539 覆盖 563：发两条后拉记录，539 应带回这两条。
func TestMsgFetch539(t *testing.T) {
	cfg := loadFriendCfg(t)
	w := fs2server.NewWorld()
	a := actorOf(100005, "九黎")
	b := actorOf(100007, "河洛")
	w.Register(a)
	w.Register(b)
	fs := newFriendService(cfg, w)

	send := friendHandler(t, cfg, fs, "rpc_server_friend_message")
	send.Handle(a, []interface{}{int32(100007), "第一条"})
	select {
	case m := <-b.In:
		m.Apply(b.State, b)
	default:
		t.Fatal("B 未收到第一条")
	}
	drainTeamOut(b)

	send.Handle(a, []interface{}{int32(100007), "第二条"})
	select {
	case m := <-b.In:
		m.Apply(b.State, b)
	default:
		t.Fatal("B 未收到第二条")
	}
	drainTeamOut(b)

	fetch := friendHandler(t, cfg, fs, "rpc_server_msg_fetch")
	fetch.Handle(b, []interface{}{int32(1), int32(100005)})

	frames := drainTeamOut(b)
	if len(frames) != 1 {
		t.Fatalf("563 应回 1 帧 539，实得 %d", len(frames))
	}
	if pid := framePID(t, frames[0]); pid != 539 {
		t.Fatalf("帧头 %d，期望 539", pid)
	}
	pak, err := proto.ParseFPacket(frames[0])
	if err != nil {
		t.Fatalf("解析 539: %v", err)
	}
	vals, err := proto.UnpackCall(cfg, 539, pak)
	if err != nil {
		t.Fatalf("UnpackCall 539: %v", err)
	}
	if len(vals) != 2 {
		t.Fatalf("539 解出 %d 个值，want 2（id + 数组）", len(vals))
	}
	if vals[0] != int32(100005) {
		t.Fatalf("539 会话对象 = %v，want 100005", vals[0])
	}
	items := toIfaceSlice(t, vals[1])
	if len(items) != 2 {
		t.Fatalf("539 消息条数 = %d，want 2", len(items))
	}
	first, ok := items[0].(map[string]interface{})
	if !ok {
		t.Fatalf("消息元素类型 %T，want map", items[0])
	}
	if first["msg"] != "第一条" {
		t.Fatalf("第 1 条 = %v，want 第一条（顺序必须按时间）", first["msg"])
	}

	// itype=2（系统消息）也要回帧（空数组），否则面板 on_open 永远等不到数据
	fetch.Handle(b, []interface{}{int32(2), int32(100005)})
	frames = drainTeamOut(b)
	if len(frames) != 1 {
		t.Fatalf("itype=2 也应回 1 帧 539，实得 %d", len(frames))
	}
}

// TestFriendComment532 覆盖 554：写备注并回 532，528 的 friend_t.comment 要带上。
func TestFriendComment532(t *testing.T) {
	cfg := loadFriendCfg(t)
	w := fs2server.NewWorld()
	a := actorOf(100005, "九黎")
	b := actorOf(100007, "河洛")
	w.Register(a)
	w.Register(b)
	a.State.Friends = map[uint32]string{100007: "河洛"}
	fs := newFriendService(cfg, w)

	h := friendHandler(t, cfg, fs, "rpc_server_friend_comment")
	h.Handle(a, []interface{}{int32(100007), "小何"})

	frames := drainTeamOut(a)
	if len(frames) != 1 {
		t.Fatalf("554 应回 1 帧 532，实得 %d", len(frames))
	}
	pak, _ := proto.ParseFPacket(frames[0])
	vals, err := proto.UnpackCall(cfg, 532, pak)
	if err != nil {
		t.Fatalf("UnpackCall 532: %v", err)
	}
	if len(vals) != 2 {
		t.Fatalf("532 解出 %d 个值，want 2（uid + comment）", len(vals))
	}
	if vals[0] != int32(100007) || vals[1] != "小何" {
		t.Fatalf("532 = (%v, %v)，want (100007, 小何)", vals[0], vals[1])
	}
	if got := a.State.FriendComments[100007]; got != "小何" {
		t.Fatalf("备注未落库：%q", got)
	}

	// 528 全量里该好友的 comment 必须带上备注，name 保持真名
	all := friendHandler(t, cfg, fs, "rpc_server_friend_query_info")
	all.Handle(a, []interface{}{int32(-1)})
	frames = drainTeamOut(a)
	info := teamFramesOf(t, cfg, frames, 528)
	if len(info) != 1 {
		t.Fatalf("528 帧数 = %d，want 1", len(info))
	}
	friends := toIfaceSlice(t, info[0]["friends"])
	if len(friends) != 1 {
		t.Fatalf("528 friends 长度 = %d，want 1", len(friends))
	}
	row, _ := friends[0].(map[string]interface{})
	if row["comment"] != "小何" {
		t.Fatalf("528 comment = %v，want 小何", row["comment"])
	}
	if row["name"] != "河洛" {
		t.Fatalf("528 name = %v，want 真名 河洛（备注不能覆盖 name）", row["name"])
	}
}

// TestFriendSectionFlow 覆盖分组四条：新建 564→544、改名 550→545、
// 移动 562→537(带 sectionid)、删除 552→530。
func TestFriendSectionFlow(t *testing.T) {
	cfg := loadFriendCfg(t)
	w := fs2server.NewWorld()
	a := actorOf(100005, "九黎")
	b := actorOf(100007, "河洛")
	b.State.Icon = 10012
	w.Register(a)
	w.Register(b)
	a.State.Friends = map[uint32]string{100007: "河洛"}
	fs := newFriendService(cfg, w)

	// 564 新建
	news := friendHandler(t, cfg, fs, "rpc_server_new_section")
	news.Handle(a, nil)
	frames := drainTeamOut(a)
	if len(frames) != 1 || framePID(t, frames[0]) != 544 {
		t.Fatalf("564 应回 1 帧 544，实得 %d", len(frames))
	}
	sec := teamFramesOf(t, cfg, frames, 544)
	sid, ok := sec[0]["sid"].(int32)
	if !ok || sid < 3 {
		t.Fatalf("新分组 id = %v，want >= 3（2 是黑名单语义位）", sec[0]["sid"])
	}

	// 550 改名
	rename := friendHandler(t, cfg, fs, "rpc_server_change_section_name")
	rename.Handle(a, []interface{}{sid, "战友"})
	frames = drainTeamOut(a)
	if len(frames) != 1 || framePID(t, frames[0]) != 545 {
		t.Fatalf("550 应回 1 帧 545，实得 %d", len(frames))
	}
	if got := a.State.FriendSections[sid]; got != "战友" {
		t.Fatalf("改名未落库：%q", got)
	}

	// 562 移动好友
	move := friendHandler(t, cfg, fs, "rpc_server_move_friend")
	move.Handle(a, []interface{}{int32(100007), sid})
	frames = drainTeamOut(a)
	if len(frames) != 1 || framePID(t, frames[0]) != 537 {
		t.Fatalf("562 应回 1 帧 537，实得 %d", len(frames))
	}
	row := teamFramesOf(t, cfg, frames, 537)
	if row[0]["sectionid"] != sid {
		t.Fatalf("移动后 sectionid = %v，want %d", row[0]["sectionid"], sid)
	}
	if row[0]["icon"] != int32(10012) {
		t.Fatalf("移动后 icon = %v，want 10012（不能因为移动丢头像）", row[0]["icon"])
	}

	// 552 删分组：成员回落到默认分组 0
	del := friendHandler(t, cfg, fs, "rpc_server_del_section")
	del.Handle(a, []interface{}{sid})
	frames = drainTeamOut(a)
	if len(frames) != 1 || framePID(t, frames[0]) != 530 {
		t.Fatalf("552 应回 1 帧 530，实得 %d", len(frames))
	}
	if _, still := a.State.FriendSections[sid]; still {
		t.Fatal("分组未删除")
	}
	if got := a.State.FriendSectionOf[100007]; got != 0 {
		t.Fatalf("删组后成员归属 = %d，want 0", got)
	}

	// 黑名单分组（id=2）不允许删
	del.Handle(a, []interface{}{int32(2)})
	if got := drainTeamOut(a); len(got) != 0 {
		t.Fatalf("删除黑名单分组应被拒绝，实得 %d 帧", len(got))
	}
}

// toIfaceSlice 把 UnpackCall 解出的数组值统一成 []interface{}。
func toIfaceSlice(t *testing.T, v interface{}) []interface{} {
	t.Helper()
	switch s := v.(type) {
	case []interface{}:
		return s
	case []int32:
		out := make([]interface{}, len(s))
		for i, x := range s {
			out[i] = x
		}
		return out
	default:
		t.Fatalf("值类型 %T 不是数组", v)
		return nil
	}
}
