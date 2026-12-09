package test

import (
	"testing"

	"fs2server"
	"fs2server/handlers"
)

// TestFriendQueryInfoAll528 覆盖 560(-1) → 528：
// 客户端打开好友面板/组队面板时先发 rpc_server_friend_query_info(ctx, -1)
// 拉全量好友表。服务端不回 528，客户端 friend_data.friends 永远是空表，
// 好友列表整页空白。
func TestFriendQueryInfoAll528(t *testing.T) {
	cfg := loadCfg(t)
	w := fs2server.NewWorld()
	me := actorOf(100005, "九黎")
	buddy := actorOf(100007, "河洛")
	buddy.State.Icon = 10012
	w.Register(me)
	w.Register(buddy)
	me.State.Friends = map[uint32]string{100007: "河洛"}
	me.State.FriendRequests = map[uint32]string{}

	dispatch := map[int]handlers.Handler{}
	handlers.RegisterFriendHandlers(dispatch, &handlers.FriendService{World: w, Cfg: cfg})
	fi := cfg.ByName("rpc_server_friend_query_info")
	if fi == nil {
		t.Fatal("rpc.cfg 缺 rpc_server_friend_query_info")
	}
	h, ok := dispatch[fi.ID]
	if !ok {
		t.Fatal("560 未注册进 dispatch")
	}

	h.Handle(me, []interface{}{int32(-1)})

	infos := teamFramesOf(t, cfg, drainTeamOut(me), 528)
	if len(infos) != 1 {
		t.Fatalf("560(-1) 应回恰 1 帧 528，实得 %d", len(infos))
	}
	got := infos[0]

	// sections 必须**至少含 1 号"我的好友"**。客户端 friend_panel.update 是
	// `for id=-100,1000` 遍历 data.sections 生成分组行，再按 friend.section_id
	// 筛组内好友；sections 里没有好友所属的组，好友一行都不会渲染（整页空白）。
	secs, ok := got["sections"]
	if !ok {
		t.Fatal("528 缺 sections 字段")
	}
	if n := sliceLen(t, secs); n < 1 {
		t.Fatalf("sections 长度 = %d，至少要含 1 号（我的好友）", n)
	}
	firstSec := sliceFirstMap(t, secs)
	if firstSec["sid"] != int32(1) {
		t.Fatalf("首个分组 sid = %v，want 1（SECTION_MY_FRIEND）", firstSec["sid"])
	}
	if name, _ := firstSec["sname"].(string); name == "" {
		t.Fatal("1 号分组 sname 为空，客户端会显示一行无名分组")
	}

	friends, ok := got["friends"]
	if !ok {
		t.Fatal("528 缺 friends 字段")
	}
	if n := sliceLen(t, friends); n != 1 {
		t.Fatalf("friends 长度 = %d，want 1", n)
	}
	row := sliceFirstMap(t, friends)

	if row["uid"] != int32(100007) {
		t.Fatalf("friend_t.uid = %v，want 100007", row["uid"])
	}
	if row["name"] != "河洛" {
		t.Fatalf("friend_t.name = %v，want 河洛", row["name"])
	}
	// sectionid 必须是 1 而不是 0：0 在客户端是 SECTION_TEMP_FRIEND（临时好友），
	// 而 0 组不会出现在 sections 里 → 好友整条不显示（真机"好友栏看不到好友"）。
	if row["sectionid"] != int32(1) {
		t.Fatalf("friend_t.sectionid = %v，want 1（0 会让好友落进不存在的临时分组）", row["sectionid"])
	}
	// state 必须是真实在线状态，且**0 = 在线**（客户端 main_panel.lua.dec:107 的
	// 在线计数、friend_window.lua.dec:359 的头像可用判断都写的是 state == 0）。
	// 之前发 1 是反的 —— 真机表现就是"在线的人名字不亮"。
	if row["state"] != int32(0) {
		t.Fatalf("在线好友 state = %v，want 0（0 才是在线）", row["state"])
	}
	// icon=0 会让客户端去取 photo1/64/0.fsi → 白块，必须给真实头像 id。
	if row["icon"] != int32(10012) {
		t.Fatalf("friend_t.icon = %v，want 10012（0 会渲染成白块）", row["icon"])
	}
	for _, k := range []string{"sectionid", "comment", "profile", "relations", "state", "vip_level", "bind_weibo"} {
		if _, ok := row[k]; !ok {
			t.Fatalf("friend_t 缺字段 %q（10 字段必须齐全）", k)
		}
	}

	// 自定义分组：好友归属 100 号组时必须原样透出 sectionid，且 528 要带上该分组。
	// 客户端只对 id >= 100 的分组启用"改名/删除"菜单（SECTION_SYSTEM_MAX）。
	me.State.FriendSections = map[int32]string{100: "战友"}
	me.State.FriendSectionOf = map[uint32]int32{100007: 100}
	h.Handle(me, []interface{}{int32(-1)})
	infos = teamFramesOf(t, cfg, drainTeamOut(me), 528)
	if len(infos) != 1 {
		t.Fatalf("带自定义分组也应回 1 帧 528，实得 %d", len(infos))
	}
	if n := sliceLen(t, infos[0]["sections"]); n != 2 {
		t.Fatalf("sections 长度 = %d，want 2（我的好友 + 战友）", n)
	}
	if got := sliceFirstMap(t, infos[0]["friends"])["sectionid"]; got != int32(100) {
		t.Fatalf("分组好友 sectionid = %v，want 100", got)
	}

	// 空好友表也必须回一帧 528（friends 空数组），否则客户端永久等不到初始化。
	me.State.Friends = map[uint32]string{}
	h.Handle(me, []interface{}{int32(-1)})
	infos = teamFramesOf(t, cfg, drainTeamOut(me), 528)
	if len(infos) != 1 {
		t.Fatalf("空好友表也应回 528，实得 %d 帧", len(infos))
	}
	if n := sliceLen(t, infos[0]["friends"]); n != 0 {
		t.Fatalf("空好友表 friends 长度 = %d，want 0", n)
	}
}

// TestFriendQueryInfoOne537 覆盖 560(uid) → 537：
// 点"发送信息"走 query_chat_with_player，本地没有该 uid 时只发 560(uid)，
// 服务端回 537 后客户端 add_friend 命中 query_chat_player_set 才打开聊天窗。
// 不回帧 = 按钮点了没反应（实测客户端 785 行前抛 friend is nil）。
func TestFriendQueryInfoOne537(t *testing.T) {
	cfg := loadCfg(t)
	w := fs2server.NewWorld()
	me := actorOf(100005, "九黎")
	target := actorOf(100007, "河洛")
	target.State.Icon = 10012
	w.Register(me)
	w.Register(target)
	me.State.Friends = map[uint32]string{}

	dispatch := map[int]handlers.Handler{}
	handlers.RegisterFriendHandlers(dispatch, &handlers.FriendService{World: w, Cfg: cfg})
	h := dispatch[cfg.ByName("rpc_server_friend_query_info").ID]

	h.Handle(me, []interface{}{int32(100007)})

	infos := teamFramesOf(t, cfg, drainTeamOut(me), 537)
	if len(infos) != 1 {
		t.Fatalf("560(uid) 应回恰 1 帧 537，实得 %d", len(infos))
	}
	row := infos[0]
	if row["uid"] != int32(100007) {
		t.Fatalf("537 uid = %v，want 100007", row["uid"])
	}
	if row["name"] != "河洛" {
		t.Fatalf("537 name = %v，want 河洛（聊天窗标题用它）", row["name"])
	}
	if row["icon"] != int32(10012) {
		t.Fatalf("537 icon = %v，want 10012", row["icon"])
	}

	// 目标离线：仍要回一帧（名字取本地好友表存的），否则按钮永远没反馈。
	me.State.Friends = map[uint32]string{200001: "旧友"}
	h.Handle(me, []interface{}{int32(200001)})
	infos = teamFramesOf(t, cfg, drainTeamOut(me), 537)
	if len(infos) != 1 {
		t.Fatalf("离线好友也应回 537，实得 %d 帧", len(infos))
	}
	if infos[0]["name"] != "旧友" {
		t.Fatalf("离线好友 name = %v，want 旧友", infos[0]["name"])
	}
	// 离线好友 icon 兜底 10001（资源里存在），不能是 0。
	if infos[0]["icon"] != int32(10001) {
		t.Fatalf("离线好友 icon = %v，want 10001 兜底", infos[0]["icon"])
	}
}

// sliceLen 取解出的 array 字段长度，兼容 []interface{} 与 []map[string]interface{}。
func sliceLen(t *testing.T, v interface{}) int {
	t.Helper()
	switch s := v.(type) {
	case []interface{}:
		return len(s)
	case []map[string]interface{}:
		return len(s)
	case []int32:
		return len(s)
	default:
		t.Fatalf("字段类型 %T 不是数组", v)
		return -1
	}
}

// sliceFirstMap 取数组首元素并断言为 map。
func sliceFirstMap(t *testing.T, v interface{}) map[string]interface{} {
	t.Helper()
	switch s := v.(type) {
	case []interface{}:
		if len(s) == 0 {
			t.Fatal("数组为空")
		}
		m, ok := s[0].(map[string]interface{})
		if !ok {
			t.Fatalf("数组首元素类型 %T，want map", s[0])
		}
		return m
	case []map[string]interface{}:
		if len(s) == 0 {
			t.Fatal("数组为空")
		}
		return s[0]
	default:
		t.Fatalf("字段类型 %T 不是数组", v)
		return nil
	}
}
