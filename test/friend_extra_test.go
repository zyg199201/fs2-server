package test

import (
	"testing"

	"fs2server"
	"fs2server/handlers"
	"fs2server/proto"
)

// 好友模块第二批协议的回归测试：559 签名 / 556 设置 / 553+531 验证 / 557 举报 / 561 状态。
//
// 与 friend_chat_test.go 同一套约定：凡是"投递到对方 In"的链路，测试手动取出并
// Apply，模拟对方 goroutine 里的那一步 —— 生产路径等价，且不跨 goroutine 读 State。

// friendFrameVals 解出多值帧（540/534/527/531/541 都是"若干标量/结构体"，
// 不是 537/528 那种单结构体），返回 UnpackCall 的 values 列表。
// 取第一条 pid 匹配的帧；没有匹配帧时返回 nil。
func friendFrameVals(t *testing.T, cfg *proto.RpcConfig, frames [][]byte, fid int) []interface{} {
	t.Helper()
	for _, f := range frames {
		if int(framePID(t, f)) != fid {
			continue
		}
		pak, err := proto.ParseFPacket(f)
		if err != nil {
			t.Fatalf("ParseFPacket fid=%d: %v", fid, err)
		}
		vals, err := proto.UnpackCall(cfg, fid, pak)
		if err != nil {
			t.Fatalf("UnpackCall fid=%d: %v", fid, err)
		}
		return vals
	}
	return nil
}

// TestFriendProfile559 覆盖改签名：
//  1. 必须回自己一帧 540(uid, profile)，否则客户端面板不刷新（net/friend.lua.dec:333）；
//  2. 在线好友各收一帧，好友信息面板才能看到新签名；
//  3. 超过 30 字按 rune 截断（客户端输入框上限 30）。
func TestFriendProfile559(t *testing.T) {
	cfg := loadFriendCfg(t)
	w := fs2server.NewWorld()
	a := actorOf(100005, "九黎")
	b := actorOf(100007, "河洛")
	w.Register(a)
	w.Register(b)
	a.State.Friends = map[uint32]string{100007: "河洛"}
	b.State.Friends = map[uint32]string{100005: "九黎"}

	fs := newFriendService(cfg, w)
	h := friendHandler(t, cfg, fs, "rpc_server_friend_profile")

	h.Handle(a, []interface{}{"我们一起封神吧"})

	// 自己那一帧
	vals := friendFrameVals(t, cfg, drainTeamOut(a), 540)
	if len(vals) != 2 {
		t.Fatalf("自己应收到 1 帧 540（uid, profile），实得 %d 个值", len(vals))
	}
	if vals[0] != int32(100005) {
		t.Fatalf("540 uid = %v，want 自己 100005", vals[0])
	}
	if vals[1] != "我们一起封神吧" {
		t.Fatalf("540 profile = %v", vals[1])
	}

	// 好友那一帧：先取出投递消息，在好友 goroutine 里 Apply
	select {
	case m := <-b.In:
		m.Apply(b.State, b)
	default:
		t.Fatal("好友 In 未收到签名变更投递")
	}
	vals = friendFrameVals(t, cfg, drainTeamOut(b), 540)
	if len(vals) != 2 {
		t.Fatalf("好友应收到 1 帧 540，实得 %d 个值", len(vals))
	}
	if vals[0] != int32(100005) {
		t.Fatalf("好友侧 540 uid = %v，want 100005", vals[0])
	}

	// 长度截断：31 个汉字只留 30
	long := ""
	for i := 0; i < 31; i++ {
		long += "字"
	}
	h.Handle(a, []interface{}{long})
	if n := len([]rune(a.State.Profile)); n != 30 {
		t.Fatalf("签名长度 = %d，want 30（按 rune 截断）", n)
	}
}

// TestFriendConfig556 覆盖好友设置六参保存与回显。
// 534 是**位置敏感**的：顺序错了会把开关错位地打开，所以逐位断言。
func TestFriendConfig556(t *testing.T) {
	cfg := loadFriendCfg(t)
	w := fs2server.NewWorld()
	a := actorOf(100005, "九黎")
	w.Register(a)

	fs := newFriendService(cfg, w)
	h := friendHandler(t, cfg, fs, "rpc_server_friend_config_set")

	h.Handle(a, []interface{}{
		int32(1),      // 需要验证
		int32(1),      // 拒收陌生人消息
		int32(0),      // 不只允许 ID 查找
		"我在闭关",       // 自动回复
		int32(1),      // 拒绝代付
		int32(0),      // 不拒绝组队邀请
	})

	c := a.State.FriendConfig
	if c.Authentication != 1 || c.NoStrangerMsg != 1 || c.OnlyFindByID != 0 ||
		c.AutoReplyMessage != "我在闭关" || c.NoAgentPay != 1 || c.NoGroupInvite != 0 {
		t.Fatalf("存档值不对: %+v", c)
	}

	vals := friendFrameVals(t, cfg, drainTeamOut(a), 534)
	if len(vals) != 6 {
		t.Fatalf("534 应回 6 个值（与入参一一对应），实得 %d：%v", len(vals), vals)
	}
	// 客户端按位置读（net/friend.lua.dec:297），位置错了会把开关错位地打开。
	want := []interface{}{int32(1), int32(1), int32(0), "我在闭关", int32(1), int32(0)}
	for i := range want {
		if vals[i] != want[i] {
			t.Fatalf("534 第 %d 个值 = %v，want %v（全量 %v）", i+1, vals[i], want[i], vals)
		}
	}

	// 非法验证方式归一为 0（允许所有人），不能把 7 原样种进客户端
	h.Handle(a, []interface{}{int32(7), int32(0), int32(0), "", int32(0), int32(0)})
	if a.State.FriendConfig.Authentication != 0 {
		t.Fatalf("非法 auth 归一失败: %d", a.State.FriendConfig.Authentication)
	}
}

// TestFriendAuthConfirm553 覆盖验证信息回填：
// action=1 → 带着 input 重新走一次申请（527 弹窗正文用 input）；
// action=0（点关闭）→ 不投递，对方不会看到一个空弹窗。
func TestFriendAuthConfirm553(t *testing.T) {
	cfg := loadFriendCfg(t)
	w := fs2server.NewWorld()
	a := actorOf(100005, "九黎")
	b := actorOf(100007, "河洛")
	w.Register(a)
	w.Register(b)

	fs := newFriendService(cfg, w)
	h := friendHandler(t, cfg, fs, "rpc_server_friend_auth_confirm")

	// 取消：不应有任何投递
	h.Handle(a, []interface{}{int32(100007), "", int32(0)})
	select {
	case m := <-a.In:
		t.Fatalf("action=0 不应投递，实得 %T", m)
	default:
	}

	// 发送验证信息：A 自己收到 FriendApplyOutMsg
	h.Handle(a, []interface{}{int32(100007), "我是河洛的师兄", int32(1)})
	var out fs2server.Msg
	select {
	case out = <-a.In:
	default:
		t.Fatal("action=1 应投递 FriendApplyOutMsg 到申请者自己的 In")
	}
	out.Apply(a.State, a)

	// 目标 B 收到 FriendApplyMsg，且正文是验证信息
	var apply fs2server.Msg
	select {
	case apply = <-b.In:
	default:
		t.Fatal("目标 In 未收到好友申请")
	}
	apply.Apply(b.State, b)

	vals := friendFrameVals(t, cfg, drainTeamOut(b), 527)
	if len(vals) != 3 {
		t.Fatalf("527 应回 3 个值（from_id, from_name, msg），实得 %d：%v", len(vals), vals)
	}
	if vals[0] != int32(100005) {
		t.Fatalf("527 from_id = %v，want 100005", vals[0])
	}
	if vals[2] != "我是河洛的师兄" {
		t.Fatalf("527 验证信息 = %v，want 我是河洛的师兄", vals[2])
	}
}

// TestFriendApplyNeedAuth 覆盖"目标设置为需要验证"时的分流：
// 548 直发（无验证信息）→ 先给申请者推 531 弹输入框，目标收不到 527；
// 带上验证信息再申请 → 走正常 527。
func TestFriendApplyNeedAuth(t *testing.T) {
	cfg := loadFriendCfg(t)
	w := fs2server.NewWorld()
	a := actorOf(100005, "九黎")
	b := actorOf(100007, "河洛")
	w.Register(a)
	w.Register(b)
	// B 设置"需要验证"
	b.State.FriendConfig = fs2server.FriendConfig{Authentication: 1}

	fs := newFriendService(cfg, w)
	h := friendHandler(t, cfg, fs, "rpc_server_add_friend")

	// 第一次：无验证信息
	h.Handle(a, []interface{}{int32(100007)})
	var out fs2server.Msg
	select {
	case out = <-a.In:
	default:
		t.Fatal("548 应投递 FriendApplyOutMsg")
	}
	out.Apply(a.State, a) // 投给 B

	var toB fs2server.Msg
	select {
	case toB = <-b.In:
	default:
		t.Fatal("B 未收到申请投递")
	}
	toB.Apply(b.State, b) // B 判定需要验证 → 投递 FriendAuthAskMsg 给 A

	select {
	case m := <-a.In:
		m.Apply(a.State, a)
	default:
		t.Fatal("B 要求验证时应给申请者推 531")
	}
	vals := friendFrameVals(t, cfg, drainTeamOut(a), 531)
	if len(vals) != 1 {
		t.Fatalf("A 应收到 1 帧 531（uid），实得 %d 个值", len(vals))
	}
	// 531 的 uid 必须是被申请者（客户端弹框后原样带回 553 的 uid）
	if vals[0] != int32(100007) {
		t.Fatalf("531 uid = %v，want 100007（否则 553 会回到错误的收件人）", vals[0])
	}
	// A 自己 Out 里 531 的 uid 必须是 B（客户端原样带回 553）
	if frames := drainTeamOut(b); len(frames) != 0 {
		t.Fatalf("需要验证时不应直接给 B 弹 527，实得 %d 帧", len(frames))
	}

	// 第二轮：玩家在弹框里填完验证信息，客户端回 553 → 服务端重新发起申请。
	h553 := friendHandler(t, cfg, fs, "rpc_server_friend_auth_confirm")
	h553.Handle(a, []interface{}{int32(100007), "我是九黎", int32(1)})

	var out2 fs2server.Msg
	select {
	case out2 = <-a.In:
	default:
		t.Fatal("553 应投递 FriendApplyOutMsg 到申请者 In")
	}
	out2.Apply(a.State, a) // → B

	var toB2 fs2server.Msg
	select {
	case toB2 = <-b.In:
	default:
		t.Fatal("带验证信息后 B 应收到申请")
	}
	toB2.Apply(b.State, b) // 这次 Message 非空 → 直接弹 527

	vals2 := friendFrameVals(t, cfg, drainTeamOut(b), 527)
	if len(vals2) != 3 {
		t.Fatalf("带验证信息后 B 应收到 1 帧 527，实得 %d 个值", len(vals2))
	}
	if vals2[2] != "我是九黎" {
		t.Fatalf("527 验证信息 = %v，want 我是九黎", vals2[2])
	}
}

// TestFriendForbidMsg557 覆盖举报消息：只记日志，不能给客户端回任何帧
// （客户端上报后自己已经弹过防骗提示，再回帧会多弹一个框）。
func TestFriendForbidMsg557(t *testing.T) {
	cfg := loadFriendCfg(t)
	w := fs2server.NewWorld()
	a := actorOf(100005, "九黎")
	w.Register(a)

	fs := newFriendService(cfg, w)
	h := friendHandler(t, cfg, fs, "rpc_server_friend_forbidmsg")
	h.Handle(a, []interface{}{int32(100007), "加我QQ 123456 看视频"})

	if frames := drainTeamOut(a); len(frames) != 0 {
		t.Fatalf("557 不应回帧，实得 %d 帧", len(frames))
	}
}

// TestFriendState561 覆盖在线状态：561 查询回 541(uid, 在线=1/离线=0)；
// 上下线广播只推给仍是好友的在线玩家。
func TestFriendState561(t *testing.T) {
	cfg := loadFriendCfg(t)
	w := fs2server.NewWorld()
	a := actorOf(100005, "九黎")
	online := actorOf(100007, "河洛")
	offlineUID := uint32(200001)
	w.Register(a)
	w.Register(online)
	a.State.Friends = map[uint32]string{100007: "河洛", offlineUID: "旧友"}

	fs := newFriendService(cfg, w)
	h := friendHandler(t, cfg, fs, "rpc_server_friend_state")

	h.Handle(a, []interface{}{int32(100007)})
	vals := friendFrameVals(t, cfg, drainTeamOut(a), 541)
	// 0 = 在线（见 handlers/friend_state.go 顶部依据），1 = 离线。
	if len(vals) != 2 || vals[0] != int32(100007) || vals[1] != int32(0) {
		t.Fatalf("在线好友应回 (100007, 0)，实得 %v", vals)
	}

	h.Handle(a, []interface{}{int32(offlineUID)})
	vals = friendFrameVals(t, cfg, drainTeamOut(a), 541)
	if len(vals) != 2 || vals[0] != int32(offlineUID) || vals[1] != int32(1) {
		t.Fatalf("离线好友应回 (uid, 1)，实得 %v", vals)
	}

	// 无参数：全量刷新（2 个好友 → 2 帧）
	h.Handle(a, []interface{}{})
	if frames := drainTeamOut(a); len(frames) != 2 {
		t.Fatalf("561 无参应推 2 帧（全部好友），实得 %d", len(frames))
	}

	// 广播：a 上线 → 在线好友 online 收到 541
	online.State.Friends = map[uint32]string{100005: "九黎"}
	handlers.BroadcastFriendState(w, cfg, a.State, true)
	var push fs2server.Msg
	select {
	case push = <-online.In:
	default:
		t.Fatal("上线广播未投递给在线好友")
	}
	push.Apply(online.State, online)
	vals = friendFrameVals(t, cfg, drainTeamOut(online), 541)
	if len(vals) != 2 || vals[0] != int32(100005) || vals[1] != int32(0) {
		t.Fatalf("上线广播帧不对（state 应为 0=在线）: %v", vals)
	}

	// 已删好友：投递侧仍会投（投递时不跨 goroutine 读对方好友表），
	// 但 Apply 侧会因"已不是好友"直接丢弃，最终不产生 541 帧。
	online.State.Friends = map[uint32]string{}
	handlers.BroadcastFriendState(w, cfg, a.State, false)
	select {
	case m := <-online.In:
		m.Apply(online.State, online)
	default:
		t.Fatal("下线广播应投递给在线好友（好友判定在 Apply 侧）")
	}
	if frames := drainTeamOut(online); len(frames) != 0 {
		t.Fatalf("已删好友不应收到 541 帧，实得 %d", len(frames))
	}
}

var _ = proto.RpcConfig{}

// friendAllFramesVals 解出全部 pid 匹配的多值帧（按帧在列表中的顺序返回）。
// friendFrameVals 只取第一条，补推离线申请需要校验"多条 527 的顺序"。
func friendAllFramesVals(t *testing.T, cfg *proto.RpcConfig, frames [][]byte, fid int) [][]interface{} {
	t.Helper()
	var out [][]interface{}
	for _, f := range frames {
		if int(framePID(t, f)) != fid {
			continue
		}
		pak, err := proto.ParseFPacket(f)
		if err != nil {
			t.Fatalf("ParseFPacket fid=%d: %v", fid, err)
		}
		vals, err := proto.UnpackCall(cfg, fid, pak)
		if err != nil {
			t.Fatalf("UnpackCall fid=%d: %v", fid, err)
		}
		out = append(out, vals)
	}
	return out
}

// sliceMaps 把解包出的结构体数组统一成 []map，兼容 []interface{} 与 []map[string]interface{}。
func sliceMaps(t *testing.T, v interface{}) []map[string]interface{} {
	t.Helper()
	switch s := v.(type) {
	case []interface{}:
		out := make([]map[string]interface{}, 0, len(s))
		for _, e := range s {
			m, ok := e.(map[string]interface{})
			if !ok {
				t.Fatalf("数组元素类型 %T，want map", e)
			}
			out = append(out, m)
		}
		return out
	case []map[string]interface{}:
		return s
	default:
		t.Fatalf("字段类型 %T 不是结构体数组", v)
		return nil
	}
}

// TestFriendApplyInboxReplay560 覆盖 U01：对方离线时的加好友申请写进存档，
// 玩家登录后首次拉好友列表(560 -1)必须补推 527（带验证信息），且不能重复弹。
func TestFriendApplyInboxReplay560(t *testing.T) {
	cfg := loadFriendCfg(t)
	w := fs2server.NewWorld()
	me := actorOf(100007, "河洛")
	w.Register(me)
	// 存档里逆向恢复出来的离线申请单（按时间乱序，验证按 Time 升序补推）。
	me.State.FriendInbox = []fs2server.FriendApply{
		{FromUID: 200002, FromName: "乙", Message: "后申请", Time: 2},
		{FromUID: 200001, FromName: "甲", Message: "先申请", Time: 1},
	}

	fs := newFriendService(cfg, w)
	h := friendHandler(t, cfg, fs, "rpc_server_friend_query_info")

	h.Handle(me, []interface{}{int32(-1)})
	frames := drainTeamOut(me)

	if n := len(teamFramesOf(t, cfg, frames, 528)); n != 1 {
		t.Fatalf("560(-1) 应回恰 1 帧 528，实得 %d", n)
	}
	applies := friendAllFramesVals(t, cfg, frames, 527)
	if len(applies) != 2 {
		t.Fatalf("离线申请单应补推 2 帧 527，实得 %d", len(applies))
	}
	// 顺序：先申请的先生效。
	if applies[0][0] != int32(200001) || applies[0][2] != "先申请" {
		t.Fatalf("首条 527 应为 (200001, 先申请)，实得 %v", applies[0])
	}
	if applies[1][0] != int32(200002) || applies[1][2] != "后申请" {
		t.Fatalf("次条 527 应为 (200002, 后申请)，实得 %v", applies[1])
	}
	if applies[0][1] != "甲" {
		t.Fatalf("527 from_name = %v，want 甲", applies[0][1])
	}

	// 同一会话再次拉列表：只回 528，不能重复弹申请框。
	if !me.State.FriendApplyDelivered {
		t.Fatal("补推后应置 FriendApplyDelivered=true")
	}
	h.Handle(me, []interface{}{int32(-1)})
	frames = drainTeamOut(me)
	if n := len(friendAllFramesVals(t, cfg, frames, 527)); n != 0 {
		t.Fatalf("同一次登录重复拉列表不应再弹 527，实得 %d", n)
	}
}

// TestFriendApplyOnlineThenPanelNoDuplicate 覆盖去重：登录后先收到在线申请
// （立即弹 527），随后首次打开好友面板拉 560(-1) 不应把同一条申请再弹一次。
func TestFriendApplyOnlineThenPanelNoDuplicate(t *testing.T) {
	cfg := loadFriendCfg(t)
	w := fs2server.NewWorld()
	me := actorOf(100007, "河洛")
	w.Register(me)

	handlers.FriendApplyMsg{FromUID: 200001, FromName: "甲", Message: "在线申请", World: w, Cfg: cfg}.
		Apply(me.State, me)
	if n := len(friendAllFramesVals(t, cfg, drainTeamOut(me), 527)); n != 1 {
		t.Fatalf("在线申请应立即弹 1 帧 527，实得 %d", n)
	}

	fs := newFriendService(cfg, w)
	h := friendHandler(t, cfg, fs, "rpc_server_friend_query_info")
	h.Handle(me, []interface{}{int32(-1)})
	frames := drainTeamOut(me)
	if n := len(friendAllFramesVals(t, cfg, frames, 527)); n != 0 {
		t.Fatalf("已实时弹过的申请不应在 560(-1) 重复补推，实得 %d", n)
	}
}

// TestFriendRejectAndDelClearInbox 覆盖待答复清单清理：
// 拒绝 / 删除好友都必须同时清 FriendInbox，否则已答复的申请下次登录还会弹 527。
func TestFriendRejectAndDelClearInbox(t *testing.T) {
	cfg := loadFriendCfg(t)
	w := fs2server.NewWorld()
	me := actorOf(100007, "河洛")
	w.Register(me)
	me.State.FriendInbox = []fs2server.FriendApply{
		{FromUID: 200001, FromName: "甲", Message: "申请", Time: 1},
		{FromUID: 200002, FromName: "乙", Message: "申请", Time: 2},
	}
	me.State.FriendRequests = map[uint32]string{200001: "甲", 200002: "乙"}

	handlers.FriendRejectMsg{FromUID: 200001, World: w, Cfg: cfg}.Apply(me.State, me)
	if len(me.State.FriendInbox) != 1 || me.State.FriendInbox[0].FromUID != 200002 {
		t.Fatalf("拒绝后应只清掉 200001，实得 %+v", me.State.FriendInbox)
	}

	handlers.FriendDelMsg{TargetUID: 200002, World: w, Cfg: cfg}.Apply(me.State, me)
	if len(me.State.FriendInbox) != 0 {
		t.Fatalf("删好友后应清空残留申请，实得 %+v", me.State.FriendInbox)
	}

	fs := newFriendService(cfg, w)
	h := friendHandler(t, cfg, fs, "rpc_server_friend_query_info")
	h.Handle(me, []interface{}{int32(-1)})
	if n := len(friendAllFramesVals(t, cfg, drainTeamOut(me), 527)); n != 0 {
		t.Fatalf("已答复的申请不应再弹 527，实得 %d", n)
	}
}

// TestFriendMoveToBlack562 覆盖 U04 拉黑入口：
// 客户端"移至黑名单"就是 562(sid=2)，服务端必须接受并回 537 带新分组；
// 528 要带上 2 号分组，否则客户端没有黑名单行可挂好友；
// 再移回 1 号组后黑名单分组不再下发。
func TestFriendMoveToBlack562(t *testing.T) {
	cfg := loadFriendCfg(t)
	w := fs2server.NewWorld()
	me := actorOf(100005, "九黎")
	w.Register(me)
	me.State.Friends = map[uint32]string{100007: "河洛"}

	fs := newFriendService(cfg, w)
	move := friendHandler(t, cfg, fs, "rpc_server_move_friend")
	query := friendHandler(t, cfg, fs, "rpc_server_friend_query_info")

	move.Handle(me, []interface{}{int32(100007), int32(2)})
	rows := teamFramesOf(t, cfg, drainTeamOut(me), 537)
	if len(rows) != 1 {
		t.Fatalf("562 移入黑名单应回 1 帧 537，实得 %d", len(rows))
	}
	if rows[0]["sectionid"] != int32(2) {
		t.Fatalf("移入黑名单后 sectionid = %v，want 2", rows[0]["sectionid"])
	}

	query.Handle(me, []interface{}{int32(-1)})
	frames := drainTeamOut(me)
	infos := teamFramesOf(t, cfg, frames, 528)
	if len(infos) != 1 {
		t.Fatalf("560(-1) 应回 1 帧 528，实得 %d", len(infos))
	}
	hasBlack := false
	for _, m := range sliceMaps(t, infos[0]["sections"]) {
		if m["sid"] == int32(2) {
			hasBlack = true
		}
	}
	if !hasBlack {
		t.Fatal("有好友在黑名单时，528 的 sections 必须包含 2 号分组（否则客户端不渲染黑名单行）")
	}
	if got := sliceFirstMap(t, infos[0]["friends"])["sectionid"]; got != int32(2) {
		t.Fatalf("黑名单好友 sectionid = %v，want 2", got)
	}

	// 移回"我的好友"：537 回 1，528 不再下发黑名单分组。
	move.Handle(me, []interface{}{int32(100007), int32(1)})
	rows = teamFramesOf(t, cfg, drainTeamOut(me), 537)
	if len(rows) != 1 || rows[0]["sectionid"] != int32(1) {
		t.Fatalf("移回我的好友失败：%v", rows)
	}
	query.Handle(me, []interface{}{int32(-1)})
	infos = teamFramesOf(t, cfg, drainTeamOut(me), 528)
	for _, m := range sliceMaps(t, infos[0]["sections"]) {
		if m["sid"] == int32(2) {
			t.Fatal("没有好友在黑名单时不应下发空的 2 号分组")
		}
	}
}

// TestFriendBlacklistBlocksChat 覆盖 U04 拒收：
// 我把某人拉黑后，他发来的私聊不应再投递 537/538；拉取历史(563)也回空，
// 但必须回一帧 539（否则客户端聊天窗 on_open 永久等待）。
func TestFriendBlacklistBlocksChat(t *testing.T) {
	cfg := loadFriendCfg(t)
	w := fs2server.NewWorld()
	me := actorOf(100007, "河洛")
	peer := actorOf(100005, "九黎")
	w.Register(me)
	w.Register(peer)
	me.State.Friends = map[uint32]string{100005: "九黎"}
	peer.State.Friends = map[uint32]string{100007: "河洛"}
	// 我把九黎拉黑。
	me.State.FriendSectionOf = map[uint32]int32{100005: 2}

	fs := newFriendService(cfg, w)
	send := friendHandler(t, cfg, fs, "rpc_server_friend_message")
	fetch := friendHandler(t, cfg, fs, "rpc_server_msg_fetch")

	send.Handle(peer, []interface{}{int32(100007), "在吗"})
	select {
	case m := <-me.In:
		m.Apply(me.State, me)
	default:
		t.Fatal("接收侧应收到 FriendChatRecvMsg（黑名单拦截在 Apply 侧）")
	}
	if frames := drainTeamOut(me); len(frames) != 0 {
		t.Fatalf("已拉黑发送者不应收到 537/538，实得 %d 帧", len(frames))
	}

	fetch.Handle(me, []interface{}{int32(1), int32(100005)})
	vals := friendFrameVals(t, cfg, drainTeamOut(me), 539)
	if len(vals) != 2 {
		t.Fatalf("563 应回 1 帧 539 两值，实得 %v", vals)
	}
	if n := sliceLen(t, vals[1]); n != 0 {
		t.Fatalf("拉黑后历史记录应为空，实得 %d 条", n)
	}
}
