package handlers

import (
	"fmt"
	"log"

	"fs2server"
	"fs2server/internal/protocol"
	"fs2server/internal/validate"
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

// mailPadFID / mailInfoFID 是 C2S pid730/pid729 的兜底函数 id（正常按 rpc.cfg 名字注册）。
const (
	mailPadFID  = 730 // rpc_server_mail_pad（打开邮箱拉全量列表）
	mailInfoFID = 729 // rpc_server_mail_info（点单封看详情）
)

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
	// 打开邮箱拉全量列表：C2S pid730 → S2C pid725 rpc_client_mail_pad。
	if fi := cfg.ByName("rpc_server_mail_pad"); fi != nil {
		dispatch[fi.ID] = &mailPadHandler{cfg: cfg}
	} else {
		dispatch[mailPadFID] = &mailPadHandler{cfg: cfg}
	}
	// 点单封看详情：C2S pid729(mail_id) → S2C pid724 rpc_client_mail_info(含附件串)。
	if fi := cfg.ByName("rpc_server_mail_info"); fi != nil {
		dispatch[fi.ID] = &mailInfoHandler{cfg: cfg}
	} else {
		dispatch[mailInfoFID] = &mailInfoHandler{cfg: cfg}
	}
}

// mailFetchPackHandler 处理 C2S pid728：玩家点邮件附件领取。
// wire 参数 = rpc.cfg arg_count(2) 去掉 ctx 占位后 1 个 u64 attach_id。
type mailFetchPackHandler struct {
	cfg   *proto.RpcConfig
	grant MailGrantFn
}

func (h *mailFetchPackHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if a == nil || a.State == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_mail_fetch_pack", args, 1, 1) {
		return
	}
	attachID, err := validate.Uint64Wire(args, 0, 1, ^uint64(0))
	if err != nil {
		rejectErr(a, "rpc_server_mail_fetch_pack", err)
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

// mailPadHandler 处理 C2S pid730 rpc_server_mail_pad：玩家在马龙处打开邮箱，拉全量列表。
// 无 wire 参数（arg_count=1 仅 ctx 占位）。回 S2C pid725 rpc_client_mail_pad。
// **725 的 wire 是 mail_id 的 int32 数组**（rpc.cfg arg2: art=0 array=-1），不是
// struct 数组——客户端 mail.lua.dec 的 rpc_client_mail_pad 对 mail_list 直接
// `ipairs` 取 mail_id。列表摘要由随后的 727 逐封填充（客户端面板只认 727，
// 与登录补推 ReplayMail 同口径）。
type mailPadHandler struct {
	cfg *proto.RpcConfig
}

func (h *mailPadHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if a == nil || a.State == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_mail_pad", args, 0, 0) {
		return
	}
	st := a.State
	st.EnsureMailbox()

	fi := h.cfg.ByName("rpc_client_mail_pad")
	if fi == nil {
		log.Printf("mail: rpc.cfg 缺 rpc_client_mail_pad")
		return
	}
	// rpc.cfg 725: arg_count=2（ctx 占位 + arg1 跳过 + arg2 int32 数组 array:-1），
	// PackCall 从下标 2 起供 1 值。values 是参数列表：数组参数是 1 个值，外面再包一层。
	ids := make([]interface{}, 0, len(st.Mailbox))
	for _, m := range st.Mailbox {
		ids = append(ids, int32(m.MailID))
	}
	pak, err := proto.PackCall(h.cfg, fi.ID, []interface{}{ids})
	if err != nil {
		log.Printf("mail: 组 mail_pad 失败: %v", err)
		return
	}
	_ = a.SendOut(pak.Bytes())
	// 摘要逐封推 727（与 ReplayMail 同口径）。
	for _, m := range st.Mailbox {
		sendMailSimple(h.cfg, a, m, m.Claimed)
	}
}

// mailInfoHandler 处理 C2S pid729 rpc_server_mail_info(mail_id)：点单封看详情。
// 回 S2C pid724 rpc_client_mail_info(mail_id, time, from, msg, attach 串数组)。
type mailInfoHandler struct {
	cfg *proto.RpcConfig
}

func (h *mailInfoHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if a == nil || a.State == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_mail_info", args, 1, 1) {
		return
	}
	mailID, err := validate.Uint64Wire(args, 0, 1, ^uint64(0))
	if err != nil {
		rejectErr(a, "rpc_server_mail_info", err)
		return
	}
	st := a.State
	st.EnsureMailbox()

	for _, m := range st.Mailbox {
		if m.MailID != mailID {
			continue
		}
		fi := h.cfg.ByName("rpc_client_mail_info")
		if fi == nil {
			log.Printf("mail: rpc.cfg 缺 rpc_client_mail_info")
			return
		}
		// rpc.cfg 724: arg_count=6（ctx 占位 + 5 个有效参），PackCall 从下标 2 起供 5 值：
		// mail_id(int) time(int) from(str) msg(str) attach(str 数组 array:-1)。
		attStrs := make([]interface{}, 0, len(m.Attach))
		for _, at := range m.Attach {
			attStrs = append(attStrs, mailAttachWire(at))
		}
		pak, err := proto.PackCall(h.cfg, fi.ID, []interface{}{
			int32(m.MailID), int32(m.Time), m.From, m.Body, attStrs,
		})
		if err != nil {
			log.Printf("mail: 组 mail_info 失败: %v", err)
			return
		}
		_ = a.SendOut(pak.Bytes())
		return
	}
	// mail_id 不匹配：静默。
}

// mailSimpleMap 把一封邮件拼成 rpc.cfg class126 mail_simple_info_t 的字段 map。
func mailSimpleMap(m fs2server.MailItem) map[string]interface{} {
	havePack := int32(0)
	if !m.Claimed && len(m.Attach) > 0 {
		havePack = 1
	}
	return map[string]interface{}{
		"mail_id":   int32(m.MailID),
		"iLeft":     int32(0), // GM 邮件不设过期
		"cTitle":    m.Subject,
		"if_read":   int32(0),
		"have_pack": havePack,
	}
}

// mailAttachWire 把一个附件序列化成客户端 mail_info 期望的 attach 串。
// 客户端 mail.lua 按 attach_info[2]（类型）分流，type=4 物品读 [3]=cType [4]=数量。
func mailAttachWire(at fs2server.MailAttach) string {
	return fmt.Sprintf("%d,%s,%s,%d", at.AttachID, at.Type, at.CType, at.Amount)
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
