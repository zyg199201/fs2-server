package test

import (
	"reflect"
	"testing"
	"time"

	"fs2server"
	"fs2server/handlers"
)

// P4 第十四批：重复提交/幂等回归测试。
// 同一请求连续重放 5 次，服务端只允许第一次生效；物品、货币、已领标记守恒。
// 新测试放在 test 黑盒包，避免依赖 handlers 包内测试编译链。

func replayToday() string {
	return time.Now().In(time.FixedZone("CST", 8*3600)).Format("2006-01-02")
}

func cloneItems(src map[string]uint32) map[string]uint32 {
	out := make(map[string]uint32, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

// TestReplayMailFetchOnlyOnce：邮件附件领取 728 同请求重放 5 次，只入包一次。
func TestReplayMailFetchOnlyOnce(t *testing.T) {
	cfg := loadFriendCfg(t)
	grantCalls := 0
	grant := func(a *fs2server.PlayerActor, cType string, amount uint32) error {
		grantCalls++
		if a.State.Items == nil {
			a.State.Items = map[string]uint32{}
		}
		a.State.Items[cType] += amount
		return nil
	}
	dispatch := make(map[int]handlers.Handler)
	handlers.RegisterMailHandlers(dispatch, cfg, grant)
	fi := cfg.ByName("rpc_server_mail_fetch_pack")
	if fi == nil {
		t.Fatal("rpc.cfg 缺少 rpc_server_mail_fetch_pack")
	}
	h := dispatch[fi.ID]
	if h == nil {
		t.Fatal("728 邮件领取 handler 未注册")
	}

	st := &fs2server.PlayerState{
		UID:      44001,
		Name:     "邮件重放测试",
		BagState: fs2server.BagState{Items: map[string]uint32{}},
		Mailbox: []fs2server.MailItem{{
			MailID:  1,
			Subject: "附件重放",
			Attach: []fs2server.MailAttach{{
				AttachID: 1,
				Type:     "4",
				CType:    "ZH00004",
				Amount:   1,
			}},
		}},
	}
	a := &fs2server.PlayerActor{
		UID:   st.UID,
		State: st,
		In:    make(chan fs2server.Msg, 16),
		Out:   make(chan []byte, 256),
	}

	for i := 0; i < 5; i++ {
		h.Handle(a, []interface{}{uint64(1)})
	}
	if grantCalls != 1 {
		t.Fatalf("附件领取重放 5 次应只入包 1 次，实际 %d", grantCalls)
	}
	if got := st.Items["ZH00004"]; got != 1 {
		t.Fatalf("重放后背包应守恒为 1，实际 %d", got)
	}
	if !st.Mailbox[0].Claimed {
		t.Fatal("首次领取成功后邮件应标记 Claimed=true")
	}
}

// TestReplayActivityRewardOnlyOnce：赏金档位 899 同请求重放 5 次，只发一次奖励。
func TestReplayActivityRewardOnlyOnce(t *testing.T) {
	cfg := loadFriendCfg(t)
	dispatch := make(map[int]handlers.Handler)
	handlers.RegisterActivityHandlers(dispatch, cfg)
	fi := cfg.ByName("rpc_server_task_panel_get_liliang_reward")
	if fi == nil {
		t.Fatal("rpc.cfg 缺少 rpc_server_task_panel_get_liliang_reward")
	}
	h := dispatch[fi.ID]
	if h == nil {
		t.Fatal("899 赏金领取 handler 未注册")
	}

	st := &fs2server.PlayerState{
		UID:      44002,
		Name:     "赏金重放测试",
		BagState: fs2server.BagState{Items: map[string]uint32{}},
		ActivityState: fs2server.ActivityState{
			LiliangToday: 40,
			LiliangTotal: 40,
			LiliangDate:  replayToday(),
		},
	}
	a := &fs2server.PlayerActor{
		UID:   st.UID,
		State: st,
		In:    make(chan fs2server.Msg, 32),
		Out:   make(chan []byte, 512),
	}

	h.Handle(a, []interface{}{int32(1)})
	if len(st.LiliangClaimed) != 1 || st.LiliangClaimed[0] != 1 {
		t.Fatalf("首次领取后档位应记为 [1]，实际 %v", st.LiliangClaimed)
	}
	itemsAfterFirst := cloneItems(st.Items)
	claimedAfterFirst := append([]int32(nil), st.LiliangClaimed...)

	for i := 0; i < 4; i++ {
		h.Handle(a, []interface{}{int32(1)})
	}
	if !reflect.DeepEqual(st.Items, itemsAfterFirst) {
		t.Fatalf("重复领取不应再发物品：首次 %v，重放后 %v", itemsAfterFirst, st.Items)
	}
	if !reflect.DeepEqual(st.LiliangClaimed, claimedAfterFirst) {
		t.Fatalf("重复领取不应改变已领档位：首次 %v，重放后 %v", claimedAfterFirst, st.LiliangClaimed)
	}
}

// TestReplayActivityBuyDebouncedOnce：赏金兑换 898 连发 5 次只成交一次，扣费与物品守恒。
func TestReplayActivityBuyDebouncedOnce(t *testing.T) {
	cfg := loadFriendCfg(t)
	dispatch := make(map[int]handlers.Handler)
	handlers.RegisterActivityHandlers(dispatch, cfg)
	fi := cfg.ByName("rpc_server_task_panel_buy_item")
	if fi == nil {
		t.Fatal("rpc.cfg 缺少 rpc_server_task_panel_buy_item")
	}
	h := dispatch[fi.ID]
	if h == nil {
		t.Fatal("898 赏金兑换 handler 未注册")
	}

	st := &fs2server.PlayerState{
		UID:      44003,
		Name:     "兑换重放测试",
		BagState: fs2server.BagState{Items: map[string]uint32{}},
		ActivityState: fs2server.ActivityState{
			LiliangToday: 40,
			LiliangTotal: 120,
			LiliangDate:  replayToday(),
		},
	}
	a := &fs2server.PlayerActor{
		UID:   st.UID,
		State: st,
		In:    make(chan fs2server.Msg, 32),
		Out:   make(chan []byte, 512),
	}

	args := []interface{}{"ZH00004", int32(1)}
	for i := 0; i < 5; i++ {
		h.Handle(a, args)
	}
	if got := st.Items["ZH00004"]; got != 1 {
		t.Fatalf("兑换重放 5 次应只获得 1 个物品，实际 %d", got)
	}
	if st.LiliangTotal != 90 {
		t.Fatalf("兑换重放 5 次应只扣一次 30 赏金，余额应为 90，实际 %d", st.LiliangTotal)
	}
}
