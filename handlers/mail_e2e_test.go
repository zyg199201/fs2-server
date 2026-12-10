package handlers

import (
	"testing"

	"fs2server"
)

// TestGmMailGrantE2E 端到端：RegisterMailHandlers 注入**真实** GrantShajieItem，
// pid728 领取附件后物品真正进 BagStacks、邮件置 Claimed、下发 727。
// 这条守卫 main.go 里 grant 闭包 → RegisterMailHandlers → 728 handler → GrantShajieItem
// 的整条接线，是 GM 邮件发放"点附件真正入包"的最后一道防线。
func TestGmMailGrantE2E(t *testing.T) {
	a, cfg := newMailFixture(t) // 已带一封 MailID=1 / AttachID=100 / RW01001 x5 的邮件

	// 用**真实**发放原语注入（与 main.go 的 grant 闭包同口径）。
	dispatch := map[int]Handler{}
	RegisterMailHandlers(dispatch, cfg, func(act *fs2server.PlayerActor, cType string, amount uint32) error {
		return GrantShajieItem(act, cfg, cType, amount)
	})
	h := dispatch[728]
	if h == nil {
		t.Fatal("pid728 未注册")
	}

	// 领取附件。
	h.Handle(a, mailFetchArgs(100))

	// 物品真正进背包（RW01001 x5）。
	st := a.State
	if got := st.Items["RW01001"]; got != 5 {
		t.Fatalf("领取后背包应有 RW01001 x5，实得 %d", got)
	}
	if len(st.BagStacks) != 1 || st.BagStacks[0].CType != "RW01001" || st.BagStacks[0].Amount != 5 {
		t.Fatalf("BagStacks 未入包: %+v", st.BagStacks)
	}
	// 邮件置 Claimed。
	if !st.Mailbox[0].Claimed {
		t.Fatal("领取后邮件应置 Claimed")
	}
	// 下发 727（have_pack=0）+ 365（物品入包）。
	pids := drainBagPIDs(a)
	if countBagPID(pids, 727) != 1 {
		t.Fatalf("应发 1 帧 727: %v", pids)
	}
	if countBagPID(pids, 365) != 1 {
		t.Fatalf("应发 1 帧 365(物品入包): %v", pids)
	}
}
