package test

import (
	"testing"

	"fs2server"
	"fs2server/handlers"
)

// TestPlayerDetailReqReturns290 覆盖 315 → 290：
// 队伍面板成员格的头像/名字/门派/等级/境界全部来自这条应答
// （客户端 player_prop_cache 只在收到 290 后回调 set_resid）。
//
// 真机现象对照：不实现 315 时，339 里的 member 只有 uid/pos，
// 面板格子永远空白——所以这条必须"字段齐全 + id 精确回填"。
func TestPlayerDetailReqReturns290(t *testing.T) {
	cfg := loadCfg(t)
	w := fs2server.NewWorld()

	asker := actorOf(100005, "问的人")
	target := actorOf(100007, "被查的人")
	target.State.Icon = 11023
	target.State.Level = 42
	target.State.School = 3
	target.State.JIngjie = 5
	target.State.Faction = "截教"
	target.State.Title = "道友"
	w.Register(asker)
	w.Register(target)

	dispatch := map[int]handlers.Handler{}
	handlers.RegisterPlayerDetailHandlers(dispatch, cfg, w)
	h, ok := dispatch[cfg.ByName("rpc_server_player_detail_info_req").ID]
	if !ok {
		t.Fatal("315 未注册进 dispatch")
	}

	// 315 只有一个有效实参：目标 uid（arg_count=2，首项是 ctx 占位）
	h.Handle(asker, []interface{}{int32(100007)})

	frames := drainTeamOut(asker)
	props := teamFramesOf(t, cfg, frames, 290)
	if len(props) != 1 {
		t.Fatalf("315 应回恰 1 帧 290，实得 %d 帧", len(props))
	}
	p := props[0]
	want := map[string]interface{}{
		"id":          int32(100007),
		"icon":        int32(11023),
		"name":        "被查的人",
		"grade":       int32(42),
		"school":      int32(3),
		"jingjie":     int32(5),
		"org_name":    "截教",
		"title":       "道友",
		"skill_class": "",
	}
	for k, v := range want {
		if p[k] != v {
			t.Fatalf("290 字段 %q = %v (%T)，want %v (%T)", k, p[k], p[k], v, v)
		}
	}
	// detail_version 必须非 0 且等于包内常量：客户端 get_player_prop 的刷新条件是
	// `prop.detail_version < version`，而进场景的占位 290 版本是 0。
	// 这里若退回 0，客户端会认定缓存"已是最新"，永不发 315 → 队伍面板白块重演。
	dv, ok := p["detail_version"].(int32)
	if !ok {
		t.Fatalf("290 的 detail_version 类型异常：%T", p["detail_version"])
	}
	if dv <= 0 {
		t.Fatalf("290 的 detail_version = %d，必须 > 0（否则客户端永不发 315）", dv)
	}
	if dv != fs2server.PlayerDetailVersion {
		t.Fatalf("290 的 detail_version = %d，与 fs2server.PlayerDetailVersion=%d 不一致",
			dv, fs2server.PlayerDetailVersion)
	}

	// parts_weapon 必须是 1（客户端自己的缺省值），不能是 0。
	// 客户端 scene.lua 的判断是 `if ... and player_prop.parts_weapon then`
	// set_part_type(1, parts_weapon, true)；Lua 里 0 为真 → 发 0 会真的把角色
	// 第 1 层外观换成"0 号"，整块画成白色（真机：队伍/好友头像全白）。
	pw, ok := p["parts_weapon"].(int32)
	if !ok {
		t.Fatalf("290 的 parts_weapon 类型异常：%T", p["parts_weapon"])
	}
	if pw != fs2server.PlayerPartsWeapon || pw == 0 {
		t.Fatalf("290 的 parts_weapon = %d，必须是 %d（0 会让客户端把角色画成白块）",
			pw, fs2server.PlayerPartsWeapon)
	}

	// 目标不在线/不存在：仍要回一帧骨架（id 正确、其余空），
	// 否则客户端 prop_callback 永久悬挂，格子既无头像也无"空"状态。
	h.Handle(asker, []interface{}{int32(999999)})
	props = teamFramesOf(t, cfg, drainTeamOut(asker), 290)
	if len(props) != 1 || props[0]["id"] != int32(999999) || props[0]["name"] != "" {
		t.Fatalf("未知 uid 应回骨架 290，实得 %v", props)
	}
}
