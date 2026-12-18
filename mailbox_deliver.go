package fs2server

import (
	"log"
	"sync/atomic"
	"time"

	"fs2server/internal/config"
	proto "fs2server/internal/protocol"
)

// mailbox_deliver.go —— 邮件投递（GM 邮件发放控制台）。
//
// DeliverMail 按"目标是否在线"分流：
//   - 在线（byUID 有 session）：把 MailItem 经 actor.Send 投进该玩家 goroutine
//     （deliverMailMsg.Apply 在 actor goroutine 里 append 到 State.Mailbox，无竞态），
//     再推一帧 pid726 rpc_client_mail_receive，客户端弹"前往西岐邮驿马龙处查看"。
//   - 离线：直接 LoadPlayer → append → SavePlayer 落盘，下次登录收到。
//
// MailID 由 NextMailID 进程内原子递增（GM 控制台与将来系统邮件共用一个计数器）。
// 重启归零可接受：邮件随存档持久化带 MailID，进程内不重复即可。

// mailIDSeq / attachIDSeq 分别是邮件 id 与附件 id 的进程内计数器（跨 goroutine，用 atomic）。
// 两者必须独立：领取附件是按 AttachID 在全邮箱里匹配的，若与 MailID 共用序列，
// 某封邮件的 MailID 可能恰好等于另一封的 AttachID，造成误匹配。
var (
	mailIDSeq   atomic.Uint64
	attachIDSeq atomic.Uint64
)

// NextMailID 分配下一个邮件 id（从 1 起）。
func (svc *MailService) NextMailID() uint64 {
	return mailIDSeq.Add(1)
}

// nextAttachID 分配下一个附件 id（与 MailID 各自独立计数，领取时按 AttachID 全局查）。
func (svc *MailService) nextAttachID() uint64 {
	return attachIDSeq.Add(1)
}

// deliverMailMsg 是投进目标 actor goroutine 的邮件写入命令。
// Apply 在 actor 自己的 goroutine 里跑，可安全读写 st.Mailbox（无需加锁）。
type deliverMailMsg struct {
	m      MailItem
	onDone func(err error)
}

func (d deliverMailMsg) Apply(st *PlayerState, a *PlayerActor) {
	st.EnsureMailbox()
	st.Mailbox = append(st.Mailbox, d.m)
	if d.onDone != nil {
		d.onDone(nil)
	}
}

// DeliverMail 给 uid 投一封带附件的邮件。在线实时推，离线落存档。
//
// attach 可为 nil（纯文本邮件）；amount<=0 或 cType=="" 的附件项会被过滤。
// 返回 error 表示投递失败（离线角色不存在 / 在线 actor 已关闭）。
func (svc *MailService) DeliverMail(uid uint32, subject, body, from string, attach []MailAttach) error {
	if svc.Server == nil || uid == 0 {
		return errMailNoTarget
	}
	if svc.Cfg == nil {
		svc.Cfg = config.DefaultConfig()
	}

	mail := MailItem{
		MailID:  svc.NextMailID(),
		Time:    time.Now().Unix(),
		From:    from,
		Subject: subject,
		Body:    body,
		Attach:  attach,
	}

	// 在线：经 actor goroutine 投递 + 推 mail_receive。
	if sess := svc.lookupSession(uid); sess != nil && sess.actor != nil {
		a := sess.actor
		done := make(chan error, 1)
		if !a.Send(deliverMailMsg{m: mail, onDone: func(err error) { done <- err }}) {
			return errMailActorClosed
		}
		if err := <-done; err != nil {
			return err
		}
		svc.pushMailReceive(a, mail)
		return nil
	}

	// 离线：LoadPlayer → append → SavePlayer，**整个读-改-写周期持同一把
	// atomicWriteLock**（与 logout / SaveMsg 走的 SavePlayer 同一把锁），
	// 防止 GM 的旧档 SavePlayer 覆盖并发落档（丢玩家 HP/经验）——见
	// TestDeliverMailOfflineNoLostUpdate。LoadPlayer 本身只读不加锁，但它在锁内
	// 执行，配合 SavePlayerLocked 即可保证「读到→改→写回」期间无人插队落档。
	path := PlayerPath(svc.Cfg.PlayersDir, uid)
	mu := atomicWriteLock(path)
	mu.Lock()
	st, err := LoadPlayer(svc.Cfg.PlayersDir, uid)
	if err != nil {
		mu.Unlock()
		return errMailNoTarget
	}
	st.EnsureMailbox()
	st.Mailbox = append(st.Mailbox, mail)
	if err := SavePlayerLocked(svc.Cfg.PlayersDir, uid, st); err != nil {
		mu.Unlock()
		return err
	}
	mu.Unlock()

	// 关键修复（设计 §15.1）：登录只读内存表（login.go pidLogin → s.PlayerOf），
	// 离线只写盘等于"发了但收不到"，要等重启重新扫盘才可见。
	// 若在落盘期间角色刚好上线，内存态已归 actor 独占，这里不能再覆盖，跳过。
	if svc.lookupSession(uid) == nil {
		svc.SetPlayer(uid, st)
	}
	return nil
}

// pushMailReceive 给在线玩家推一帧 pid726 rpc_client_mail_receive，
// 客户端收到后弹"您有新的邮件，请前往西岐邮驿（590，193）马龙处查看"。
// rpc.cfg 726: arg_count=2（ctx 占位 + 1 个 int），PackCall 从下标 2 起供 1 值。
// 客户端 mail.lua: rpc_client_mail_receive(mail_type)，服务端下发 mail_type=1 表示有新邮件。
func (svc *MailService) pushMailReceive(a *PlayerActor, m MailItem) {
	if svc.RpcCfg == nil || a == nil {
		return
	}
	fi := svc.RpcCfg.ByName("rpc_client_mail_receive")
	if fi == nil {
		log.Printf("mailbox: rpc.cfg 缺 rpc_client_mail_receive，跳过在线提醒")
		return
	}
	_ = m // 当前只用 mail_type 触发提醒图标，不带明细
	pak, err := proto.PackCall(svc.RpcCfg, fi.ID, []interface{}{int32(1)})
	if err != nil {
		log.Printf("mailbox: 组 mail_receive 失败: %v", err)
		return
	}
	a.SendOut(pak.Bytes())
}

// 邮件投递错误。
var (
	errMailNoTarget    = errMail("目标角色不存在")
	errMailActorClosed = errMail("目标玩家连接已关闭")
)

// errMail 简单错误类型，避免与业务错误混淆。
type errMail string

func (e errMail) Error() string { return string(e) }
