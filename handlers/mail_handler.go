package handlers

import (
	"log"

	"fs2server"
	"fs2server/proto"
)

// mail_handler.go —— 客户端邮件系统的服务端侧（GM 邮件发放控制台）。
//
// 客户端协议（module:cmd/mail，全部 c_imp:0，见 game/net/mail.lua + rpc.cfg 724~731）：
//	S2C 724 rpc_client_mail_info(mail_id, time, from, msg, attach_list)  单封详情
//	S2C 725 rpc_client_mail_pad(unused, mail_list)                       邮箱列表
//	S2C 726 rpc_client_mail_receive(arg0:int)                            新邮件提醒
//	S2C 727 rpc_client_mail_simple_info(arg0:int, mail_simple_info_t)     邮件摘要
//	C2S 728 rpc_server_mail_fetch_pack(ctx, attach_id)                   领取附件
//
// GM 发放走"邮件附件"载体：附件只在玩家点领取（728）时才经 grant（=Server.ItemGrant
// =GrantShajieItem）真正入包，背包满则不领取、邮件保留。

// MailGrantFn 是领取附件时真正入包的原语（main 注入为 GrantShajieItem 的包装）。
type MailGrantFn func(a *fs2server.PlayerActor, cType string, amount uint32) error

// mailFetchPackFID 是 C2S pid728 rpc_server_mail_fetch_pack 的函数 id。
const mailFetchPackFID = 728

// RegisterMailHandlers 把客户端邮件 C2S 注册进 dispatch 表。
// grant 为 nil 时注册仍成功，但领取走"安全空转"（不发包不崩），供测试/未接线环境。
func RegisterMailHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig, grant MailGrantFn) {
	if grant == nil {
		grant = func(a *fs2server.PlayerActor, cType string, amount uint32) error { return nil }
	}
	if fi := cfg.ByName("rpc_server_mail_fetch_pack"); fi != nil {
		dispatch[fi.ID] = &mailFetchPackHandler{cfg: cfg, grant: grant}
	} else {
		// 版本差异兜底：按已知 fid 注册，缺名字时仍可用。
		dispatch[mailFetchPackFID] = &mailFetchPackHandler{cfg: cfg, grant: grant}
	}
}

// mailFetchPackHandler 处理 C2S pid728：玩家点邮件附件领取。
// wire 参数 = rpc.cfg arg_count(2) 去掉 ctx 占位后 1 个 u64 attach_id。
type mailFetchPackHandler struct {
	cfg   *proto.RpcConfig
	grant MailGrantFn
}

func (h *mailFetchPackHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if a == nil || a.State == nil || len(args) < 1 {
		return
	}
	attachID, _ := args[0].(uint64)
	if attachID == 0 {
		return
	}
	st := a.State
	st.EnsureMailbox()

	// 全邮箱按 AttachID 定位附件（附件 id 进程内唯一，跨邮件不重）。
	for mi := range st.Mailbox {
		for ai := range st.Mailbox[mi].Attach {
			at := &st.Mailbox[mi].Attach[ai]
			if at.AttachID != attachID {
				continue
			}
			if st.Mailbox[mi].Claimed {
				// 已领取：幂等拒绝，不重复发放。
				return
			}
			if err := h.grant(a, at.CType, at.Amount); err != nil {
				// 背包满等失败：不领取、邮件保留，给玩家一句提示。
				log.Printf("mail: uid=%d 领取附件 %d 失败: %v", st.UID, attachID, err)
				SendSystemTip(a, h.cfg, "背包已满，请清理后再领取邮件附件。")
				return
			}
			st.Mailbox[mi].Claimed = true
			sendMailSimple(h.cfg, a, st.Mailbox[mi], true)
			return
		}
	}
	// 没找到附件：静默（客户端状态与服务端不一致时兜底，不给错误帧）。
}

// sendMailSimple 推一帧 pid727 rpc_client_mail_simple_info，刷新某封邮件的摘要
// （have_pack=0 表示附件已领）。rpc.cfg 727: arg_count=2（ctx 占位 + mail_simple_info_t），
// PackCall 从下标 2 起供 1 值（即那个 struct map；前面的 int 不在 wire 上）。
func sendMailSimple(cfg *proto.RpcConfig, a *fs2server.PlayerActor, m fs2server.MailItem, claimed bool) {
	fi := cfg.ByName("rpc_client_mail_simple_info")
	if fi == nil {
		log.Printf("mail: rpc.cfg 缺 rpc_client_mail_simple_info")
		return
	}
	havePack := int32(0)
	if !claimed && len(m.Attach) > 0 {
		havePack = 1
	}
	info := map[string]interface{}{
		"mail_id":   int32(m.MailID),
		"iLeft":     int32(0), // 剩余时间：GM 邮件不设过期，客户端显示"剩余 0"
		"cTitle":    m.Subject,
		"if_read":   int32(0),
		"have_pack": havePack,
	}
	pak, err := proto.PackCall(cfg, fi.ID, []interface{}{info})
	if err != nil {
		log.Printf("mail: 组 mail_simple_info 失败: %v", err)
		return
	}
	_ = a.SendOut(pak.Bytes())
}

// ReplayMail 登录补推：把玩家邮箱逐封以 mail_simple_info 推给客户端。
// 客户端邮箱面板不读存档、只认 727，不补推会"登录后邮箱空白"。
func ReplayMail(a *fs2server.PlayerActor, cfg *proto.RpcConfig) {
	if a == nil || a.State == nil || cfg == nil {
		return
	}
	st := a.State
	st.EnsureMailbox()
	for _, m := range st.Mailbox {
		sendMailSimple(cfg, a, m, m.Claimed)
	}
}
