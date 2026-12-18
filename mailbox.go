package fs2server

// mailbox.go —— 玩家邮箱数据结构（GM 邮件发放控制台）。
//
// 物品发放以"邮件附件"为载体：GM 通过网页控制台给目标角色投一封带附件的邮件，
// 玩家（在线实时收到 / 离线下次登录收到）在邮箱里点附件时才真正入包
// （走 handlers.GrantShajieItem，即 Server.ItemGrant 钩子）。
//
// 存储口径：Mailbox 挂在 PlayerState 上，随 SavePlayer 落到 players/<uid>.msgpack，
// 在线/离线统一，不引入第二套存储。msgpack 按字段名编码，老档缺字段读出来是 nil，
// EnsureMailbox 惰性初始化。

// MailAttach 一封邮件里的一个附件（本轮 GM 控制台聚焦 Type="4" 物品道具）。
//
// 客户端 MAIL_ATTACH 枚举（game/net/mail.lua）：
//
//	1=经验 2=金钱 3=商城货币 4=物品 5=灵兽 6=灵兽经验 7=绑定金 8=体力 9=精力 10=声望
//
// 客户端点附件时上行 pid728 rpc_server_mail_fetch_pack(attachID)，服务端按 AttachID
// 找到本条、校验未领取，再走 ItemGrant 入包。
type MailAttach struct {
	// AttachID 领取时回传的附件 id（进程内唯一，见 Server.Mail().NextMailID 分配）。
	AttachID uint64
	// Type 附件类型，本轮恒为 "4"（物品）。预留其它枚举位以便后续扩展。
	Type string
	// CType 物品类型键（如 "RW01001" / "ZH00594"），与 info_*_item 一致。
	CType string
	// Amount 发放数量。
	Amount uint32
	// Name 物品名冗余（取自 item_meta），便于日志与将来离线展示。
	Name string
}

// MailItem 一封邮件。
type MailItem struct {
	// MailID 全服唯一邮件 id（Server.Mail().NextMailID 分配）。
	MailID uint64
	// Time 发送时刻 unix 秒。
	Time int64
	// From 发件人显示名（GM 用 "系统" 或自定义）。
	From string
	// Subject 标题（客户端 mail_simple_info.cTitle，超 18 字客户端截断）。
	Subject string
	// Body 正文（客户端 mail_info.content）。
	Body string
	// Attach 附件列表；为空表示纯文本邮件。
	Attach []MailAttach
	// Claimed 附件是否已领取。领取后置 true（客户端 have_pack 归零），
	// 不立即删邮件，保留领取记录。
	Claimed bool
}

// EnsureMailbox 惰性初始化 Mailbox（老档 nil → 可直接 append）。
// 必须在 actor goroutine 内或持锁场景调用，禁止跨 goroutine 并发写。
func (st *PlayerState) EnsureMailbox() {
	if st == nil {
		return
	}
	if st.Mailbox == nil {
		st.Mailbox = make([]MailItem, 0)
	}
}
