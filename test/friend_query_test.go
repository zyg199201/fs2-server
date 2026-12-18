package test

import (
	"path/filepath"
	"testing"

	"fs2server"
	"fs2server/handlers"
)

// TestFriendQueryDetailOffline 覆盖 565 在目标离线时的取数口径：
// 必须从 players 存档加载头像/名称/门派/等级/境界/签名，否则玩家信息面板
// 只剩 uid，头像画成白块（真机截图现象）。
func TestFriendQueryDetailOffline(t *testing.T) {
	cfg := loadCfg(t)
	dir := filepath.Join(t.TempDir(), "players")
	saved := &fs2server.PlayerState{
		UID: 100003, Name: "缪英纵", Icon: 10005,
		Level: 70, School: 5, JIngjie: 8,
		Title: "道友", Faction: "阐教", FriendState: fs2server.FriendState{Profile: "一起封神吧"},
	}
	if err := fs2server.SavePlayer(dir, saved.UID, saved); err != nil {
		t.Fatal(err)
	}

	w := fs2server.NewWorld()
	asker := actorOf(100005, "九黎")
	w.Register(asker)

	dispatch := map[int]handlers.Handler{}
	handlers.RegisterFriendHandlers(dispatch, &handlers.FriendService{World: w, Cfg: cfg, PlayersDir: dir})
	fi := cfg.ByName("rpc_server_query_friend")
	if fi == nil {
		t.Fatal("rpc.cfg 缺 rpc_server_query_friend")
	}
	h, ok := dispatch[fi.ID]
	if !ok {
		t.Fatal("565 未注册进 dispatch")
	}

	h.Handle(asker, []interface{}{"100003"})
	infos := teamFramesOf(t, cfg, drainTeamOut(asker), 535)
	if len(infos) != 1 {
		t.Fatalf("离线目标应回 1 帧 535，实得 %d", len(infos))
	}
	got := infos[0]
	want := map[string]interface{}{
		"uid":     int32(100003),
		"icon":    int32(10005),
		"name":    "缪英纵",
		"grade":   int32(70),
		"jingjie": int32(8),
		"title":   "道友",
		"mengpai": int32(5),
		"bangpai": "阐教",
		"profile": "一起封神吧",
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("离线 535 字段 %q = %v (%T)，want %v (%T)", k, got[k], got[k], v, v)
		}
	}
}

// TestFriendQueryDetail535 覆盖 565 → 535：
// 队伍面板点成员昵称 = logic.show_info → rpc_server_query_friend(565)，
// 服务端回 rpc_client_friend_detail_info(535, friend_detail_info_t 14 字段) 后
// 客户端才会弹 friend_info_panel。不实现 565 就是"点昵称毫无反应"。
func TestFriendQueryDetail535(t *testing.T) {
	cfg := loadCfg(t)
	w := fs2server.NewWorld()
	asker := actorOf(100005, "九黎")
	target := actorOf(100007, "河洛")
	target.State.Icon = 10012
	target.State.Level = 60
	target.State.School = 2
	target.State.JIngjie = 3
	target.State.Title = "道友"
	w.Register(asker)
	w.Register(target)

	dispatch := map[int]handlers.Handler{}
	handlers.RegisterFriendHandlers(dispatch, &handlers.FriendService{World: w, Cfg: cfg})
	fi := cfg.ByName("rpc_server_query_friend")
	if fi == nil {
		t.Fatal("rpc.cfg 缺 rpc_server_query_friend")
	}
	h, ok := dispatch[fi.ID]
	if !ok {
		t.Fatal("565 未注册进 dispatch")
	}

	// 客户端送的是十进制 uid 字符串（tostring(id)）
	h.Handle(asker, []interface{}{"100007"})

	infos := teamFramesOf(t, cfg, drainTeamOut(asker), 535)
	if len(infos) != 1 {
		t.Fatalf("565 应回恰 1 帧 535，实得 %d", len(infos))
	}
	got := infos[0]
	want := map[string]interface{}{
		"uid":     int32(100007),
		"icon":    int32(10012),
		"name":    "河洛",
		"grade":   int32(60),
		"jingjie": int32(3),
		"title":   "道友",
		"mengpai": int32(2),
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("535 字段 %q = %v (%T)，want %v (%T)", k, got[k], got[k], v, v)
		}
	}
	for _, k := range []string{"bangpai", "profile", "section", "vip_level", "iQinmi", "iRenqi", "arrRelations"} {
		if _, ok := got[k]; !ok {
			t.Fatalf("535 缺字段 %q（14 字段必须齐全，客户端 set_friend_info 逐项读）", k)
		}
	}

	// 目标不在线：仍要回骨架（含 uid），否则点昵称完全没有面板
	h.Handle(asker, []interface{}{"999999"})
	infos = teamFramesOf(t, cfg, drainTeamOut(asker), 535)
	if len(infos) != 1 || infos[0]["uid"] != int32(999999) {
		t.Fatalf("未知 uid 应回骨架 535，实得 %v", infos)
	}
}
