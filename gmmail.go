package fs2server

import (
	"fmt"
	"net/http"
)

// gmmail.go —— GM 邮件端点（POST /api/mail）。
//
//	op=list：走 GmSnapshot 读 Mailbox（Mailbox 是 actor 独占 slice，禁止裸读）。
//	op=send：沿用 DeliverMail（在线走 actor + 推 mail_receive，离线持锁读-改-写），
//	         在线/离线都能发。
//	op=clear：清空邮箱是危险操作（§16.2）→ Danger=true，在线一律 409 要求先下线，
//	          写前自动备份并回显路径。
//
// 所有写操作写审计。

// gmMailAttachReq 是 send 的单个附件（前端只给 cType + 数量，名字服务端补）。
type gmMailAttachReq struct {
	CType  string `json:"cType"`
	Amount uint32 `json:"amount"`
}

// gmMailRequest 是 POST /api/mail 的请求体。
type gmMailRequest struct {
	UID     uint32           `json:"uid"`
	Op      string           `json:"op"` // list | send | clear
	From    string           `json:"from"`
	Subject string           `json:"subject"`
	Body    string           `json:"body"`
	Attach  []gmMailAttachReq `json:"attach"`
}

// gmMailListResult 是 op=list 的响应。
type gmMailListResult struct {
	OK     bool     `json:"ok"`
	Detail string   `json:"detail"`
	Mode   string   `json:"mode"`
	Mails  []GmMail `json:"mails"`
	Count  int      `json:"count"`
}

// gmMailClearResult 是 op=clear 的响应（带备份路径回显）。
type gmMailClearResult struct {
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
	Mode   string `json:"mode"`
	Backup string `json:"backup"`
}

// gmMailSendResult 是 op=send 的响应。
type gmMailSendResult struct {
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
	Mode   string `json:"mode"`
}

// RegisterGmMailHTTP 把邮件端点挂到 mux 上（由 RegisterGmHTTP 间接调用）。
func (s *Server) RegisterGmMailHTTP(mux *http.ServeMux) {
	mux.HandleFunc("/api/mail", s.gmAuthWrap(s.gmHandleMail))
}

// gmHandleMail 处理邮件 list/send/clear。
func (s *Server) gmHandleMail(w http.ResponseWriter, r *http.Request) {
	var req gmMailRequest
	if !gmOpDecode(w, r, &req) {
		return
	}
	if req.UID == 0 {
		gmOpWriteJSON(w, http.StatusBadRequest, false, "uid 不能为空")
		return
	}
	switch req.Op {
	case "list":
		s.gmMailList(w, req)
	case "send":
		s.gmMailSend(w, req)
	case "clear":
		s.gmMailClear(w, req)
	default:
		gmOpWriteJSON(w, http.StatusBadRequest, false,
			"未知操作: "+req.Op+"（支持 list / send / clear）")
	}
}

// gmMailList 走 GmSnapshot 取深拷贝邮箱，转成前端结构返回。
func (s *Server) gmMailList(w http.ResponseWriter, req gmMailRequest) {
	st, err := s.GmSnapshot(req.UID, gmSnapshotTimeoutDefault)
	if err != nil {
		// 区分角色不存在（404）与在线但繁忙（503）。
		if s.lookupSession(req.UID) != nil {
			gmOpWriteJSON(w, http.StatusServiceUnavailable, false, err.Error())
			return
		}
		gmOpWriteJSON(w, http.StatusNotFound, false, err.Error())
		return
	}
	st.EnsureMailbox()
	res := gmMailListResult{OK: true, Detail: fmt.Sprintf("邮箱共 %d 封", len(st.Mailbox)), Count: len(st.Mailbox)}
	res.Mails = []GmMail{}
	n := len(st.Mailbox)
	if n > gmMailDetailLimit {
		n = gmMailDetailLimit
	}
	for i := 0; i < n; i++ {
		m := st.Mailbox[i]
		gm := GmMail{MailID: m.MailID, Time: m.Time, From: m.From, Subject: m.Subject, Claimed: m.Claimed}
		for _, a := range m.Attach {
			gm.Attach = append(gm.Attach, GmMailAttach{CType: a.CType, Name: a.Name, Amount: a.Amount})
		}
		res.Mails = append(res.Mails, gm)
	}
	gmWriteJSON(w, http.StatusOK, res)
}

// gmMailSend 发邮件：构造附件后沿用 DeliverMail（在线/离线通吃 + 在线推帧）。
func (s *Server) gmMailSend(w http.ResponseWriter, req gmMailRequest) {
	if req.Subject == "" {
		gmOpWriteJSON(w, http.StatusBadRequest, false, "send 需要 subject")
		return
	}
	from := req.From
	if from == "" {
		from = "系统"
	}
	var attach []MailAttach
	for _, a := range req.Attach {
		if a.CType == "" || a.Amount == 0 {
			gmOpWriteJSON(w, http.StatusBadRequest, false, "附件需要 cType 与 amount > 0")
			return
		}
		meta, _ := ItemMetaOf(a.CType)
		attach = append(attach, MailAttach{
			AttachID: s.nextAttachID(),
			Type:     "4",
			CType:    a.CType,
			Amount:   a.Amount,
			Name:     meta.Name,
		})
	}

	if err := s.DeliverMail(req.UID, req.Subject, req.Body, from, attach); err != nil {
		s.GmAuditAppend(GmAuditEntry{Action: "mail(send)", Target: fmt.Sprint(req.UID),
			Detail: req.Subject, OK: false})
		gmOpWriteJSON(w, http.StatusInternalServerError, false, err.Error())
		return
	}
	mode := "offline"
	if s.lookupSession(req.UID) != nil {
		mode = "online"
	}
	s.GmAuditAppend(GmAuditEntry{Action: "mail(send)", Target: fmt.Sprint(req.UID),
		Detail: fmt.Sprintf("%s（附件 %d）", req.Subject, len(attach)), OK: true})
	gmWriteJSON(w, http.StatusOK, gmMailSendResult{
		OK:     true,
		Detail: fmt.Sprintf("已发送邮件「%s」", req.Subject) + "（" + mode + "）",
		Mode:   mode,
	})
}

// gmMailClear 清空邮箱：危险操作（在线 409），写前备份并回显路径。
func (s *Server) gmMailClear(w http.ResponseWriter, req gmMailRequest) {
	res, err := s.GmApply(gmApply{
		UID:          req.UID,
		Op:           "mail_clear",
		AllowOffline: true,
		Danger:       true, // §16.2：清空邮箱必须先下线，在线 409
		Backup:       true, // 防手滑：清空前备份整个存档
		Push:         []string{"mail"},
		Fn: func(_ *Server, _ *PlayerActor, st *PlayerState) error {
			st.EnsureMailbox()
			st.Mailbox = st.Mailbox[:0]
			return nil
		},
	})
	if err != nil {
		// GmApply 的守卫错误经 gmOpRespond 翻译成 409/400/503。
		s.gmOpRespond(w, res, err, "")
		return
	}
	gmWriteJSON(w, http.StatusOK, gmMailClearResult{
		OK:     true,
		Detail: "已清空邮箱" + "（" + res.Mode + "）",
		Mode:   res.Mode,
		Backup: res.Backup,
	})
}
