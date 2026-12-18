package test

import (
	"bytes"
	"testing"

	"fs2server"
	"fs2server/handlers"
	"fs2server/internal/protocol"
)

// TestPlayerDetail290MatchesLoginBytes 守卫 290 的线格式与客户端口径一致：
// 服务端 315 应答（PackCall 生成）必须与登录路径 fs2server.BuildPlayerDetail
// 手写字节**逐字节相同**。两者一旦分叉，客户端 player_prop_cache 会错位，
// 表现就是队伍面板头像空白/名字错人——而且凭空看代码看不出来。
func TestPlayerDetail290MatchesLoginBytes(t *testing.T) {
	cfg := loadCfg(t)
	w := fs2server.NewWorld()
	asker := actorOf(100005, "问的人")
	target := actorOf(100007, "河洛")
	target.State.Icon = 10012
	target.State.Level = 60
	target.State.School = 2
	target.State.JIngjie = 3
	w.Register(asker)
	w.Register(target)

	dispatch := map[int]handlers.Handler{}
	handlers.RegisterPlayerDetailHandlers(dispatch, cfg, w)
	dispatch[cfg.ByName("rpc_server_player_detail_info_req").ID].
		Handle(asker, []interface{}{int32(100007)})

	frames := drainTeamOut(asker)
	if len(frames) != 1 {
		t.Fatalf("帧数=%d", len(frames))
	}
	// version 必须与 315 应答同源（都是 PlayerDetailVersion）；占位详情走 0，
	// 见 scene.go buildSceneAddPackets 的注释。
	want := fs2server.BuildPlayerDetail(100007, 10012, fs2server.PlayerDetailVersion, 60, "河洛", "", "", 2, 3)
	t.Logf("PackCall  : % x", frames[0])
	t.Logf("BuildLogin: % x", want)
	if !bytes.Equal(frames[0], want) {
		t.Fatalf("290 字节不一致：len %d vs %d", len(frames[0]), len(want))
	}
	pak, _ := proto.ParseFPacket(frames[0])
	if _, err := proto.UnpackCall(cfg, 290, pak); err != nil {
		t.Fatalf("UnpackCall: %v", err)
	}
}
