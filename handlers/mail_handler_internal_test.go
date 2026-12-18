package handlers

import (
	"testing"

	"fs2server"
	"fs2server/internal/protocol"
)

// newMailFixture 造一只带一封未领取附件邮件的 actor + rpc.cfg。
func newMailFixture(t *testing.T) (*fs2server.PlayerActor, *proto.RpcConfig) {
	t.Helper()
	cfg := loadSummonCfg(t)
	st := &fs2server.PlayerState{
		UID:  96001,
		Name: "邮件测试",
		BagState: fs2server.BagState{
			Items:    map[string]uint32{},
			ItemInst: map[string]uint32{},
		},
	}
	st.NormalizeBag()
	st.EnsureMailbox()
	st.Mailbox = append(st.Mailbox, fs2server.MailItem{
		MailID:  1,
		Time:    1700000000,
		From:    "系统",
		Subject: "测试补偿",
		Body:    "请查收",
		Attach: []fs2server.MailAttach{{
			AttachID: 100,
			Type:     "4",
			CType:    "RW01001",
			Amount:   5,
			Name:     "某道具",
		}},
	})
	a := &fs2server.PlayerActor{UID: st.UID, State: st, Out: make(chan []byte, 256)}
	return a, cfg
}

// mailFetchArgs 构造 pid728 rpc_server_mail_fetch_pack 的扁平 args（单个 attachID）。
func mailFetchArgs(attachID uint64) []interface{} {
	return []interface{}{attachID}
}

// TestMailFetchPackGrants 领取合法附件 → grant 被调用、Claimed=true、发 727。
func TestMailFetchPackGrants(t *testing.T) {
	a, cfg := newMailFixture(t)
	grants := 0
	dispatch := map[int]Handler{}
	RegisterMailHandlers(dispatch, cfg, func(act *fs2server.PlayerActor, cType string, amount uint32) error {
		grants++
		if cType != "RW01001" || amount != 5 {
			t.Fatalf("grant 参数错误: cType=%s amount=%d", cType, amount)
		}
		return nil
	})

	h := dispatch[728]
	if h == nil {
		t.Fatal("pid728 未注册")
	}
	h.Handle(a, mailFetchArgs(100))

	if grants != 1 {
		t.Fatalf("grant 应被调用 1 次，实得 %d", grants)
	}
	if !a.State.Mailbox[0].Claimed {
		t.Fatal("领取后 Claimed 应为 true")
	}
	pids := drainBagPIDs(a)
	if countBagPID(pids, 727) != 1 {
		t.Fatalf("领取后应发 1 帧 727(have_pack=0): %v", pids)
	}
}

// TestMailFetchPackIdempotent 同一附件重复领取 → 不再 grant。
func TestMailFetchPackIdempotent(t *testing.T) {
	a, cfg := newMailFixture(t)
	grants := 0
	dispatch := map[int]Handler{}
	RegisterMailHandlers(dispatch, cfg, func(act *fs2server.PlayerActor, cType string, amount uint32) error {
		grants++
		return nil
	})
	h := dispatch[728]
	h.Handle(a, mailFetchArgs(100))
	h.Handle(a, mailFetchArgs(100))
	if grants != 1 {
		t.Fatalf("重复领取应只 grant 1 次，实得 %d", grants)
	}
}

// TestMailFetchPackUnknownID 不存在的附件 ID → 不 grant。
func TestMailFetchPackUnknownID(t *testing.T) {
	a, cfg := newMailFixture(t)
	grants := 0
	dispatch := map[int]Handler{}
	RegisterMailHandlers(dispatch, cfg, func(act *fs2server.PlayerActor, cType string, amount uint32) error {
		grants++
		return nil
	})
	h := dispatch[728]
	h.Handle(a, mailFetchArgs(999))
	if grants != 0 {
		t.Fatalf("不存在附件不应 grant，实得 %d", grants)
	}
}

// TestMailFetchPackBagFull 背包满（grant 返回 error）→ 不置 Claimed，邮件保留。
func TestMailFetchPackBagFull(t *testing.T) {
	a, cfg := newMailFixture(t)
	dispatch := map[int]Handler{}
	RegisterMailHandlers(dispatch, cfg, func(act *fs2server.PlayerActor, cType string, amount uint32) error {
		return errBagFullForTest
	})
	h := dispatch[728]
	h.Handle(a, mailFetchArgs(100))
	if a.State.Mailbox[0].Claimed {
		t.Fatal("背包满时不应置 Claimed，邮件应保留")
	}
}

// errBagFullForTest 模拟背包满。
var errBagFullForTest = &mailTestError{"背包已满"}

type mailTestError struct{ msg string }

func (e *mailTestError) Error() string { return e.msg }

// TestMailPadReturnsList 客户端打开邮箱（pid730）→ 回 pid725 mail_id 列表 + pid727 摘要。
func TestMailPadReturnsList(t *testing.T) {
	a, cfg := newMailFixture(t) // 1 封邮件
	dispatch := map[int]Handler{}
	RegisterMailHandlers(dispatch, cfg, nil)
	h := dispatch[730]
	if h == nil {
		t.Fatal("pid730 未注册")
	}
	h.Handle(a, []interface{}{})
	pids := drainBagPIDs(a)
	// 725 的 wire 是 mail_id 的 int32 数组（客户端 rpc_client_mail_pad ipairs mail_id）。
	if countBagPID(pids, 725) != 1 {
		t.Fatalf("打开邮箱应回 1 帧 725(mail_id 列表): %v", pids)
	}
	if countBagPID(pids, 727) != 1 {
		t.Fatalf("725 后应逐封推 727 摘要: %v", pids)
	}
}

// TestMailInfoReturnsDetail 点单封（pid729）→ 回 pid724 详情，含 attach 串。
func TestMailInfoReturnsDetail(t *testing.T) {
	a, cfg := newMailFixture(t) // MailID=1, 附件 AttachID=100 / RW01001 x5
	dispatch := map[int]Handler{}
	RegisterMailHandlers(dispatch, cfg, nil)
	h := dispatch[729]
	if h == nil {
		t.Fatal("pid729 未注册")
	}
	h.Handle(a, []interface{}{uint64(1)}) // mail_id=1
	pids := drainBagPIDs(a)
	if countBagPID(pids, 724) != 1 {
		t.Fatalf("点单封应回 1 帧 724(邮件详情): %v", pids)
	}
}

// TestReplayMail 登录补推：每封邮件各发一帧 727。
func TestReplayMail(t *testing.T) {
	a, cfg := newMailFixture(t)
	// 再加一封纯文本邮件（无附件）。
	a.State.Mailbox = append(a.State.Mailbox, fs2server.MailItem{
		MailID: 2, Time: 1700000100, From: "系统", Subject: "无附件", Body: "hi",
	})
	ReplayMail(a, cfg)
	pids := drainBagPIDs(a)
	if countBagPID(pids, 727) != 2 {
		t.Fatalf("两封邮件应发 2 帧 727，实得 %v", pids)
	}
}
