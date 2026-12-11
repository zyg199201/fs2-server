package fs2server

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
)

// gmhttp.go —— GM 一站式后台的内嵌 HTTP 端点。
//
// 鉴权：除 `/`（只回页面壳）外，所有 /api/* 与 /api/player/* 路由都包在
// gmAuthWrap 里，必须带 X-GM-Token（见 gm_auth.go）。默认只绑 127.0.0.1。
// 路由：
//	GET  /api/status             服务状态（在线数/存档数/版本/是否已设口令）
//	GET  /api/categories         分类树 + 各类数量
//	GET  /api/items?q=&cat=&quality=&limit=&offset=   物品查询（{items,total}）
//	GET  /api/players?q=         角色查询（在线取内存 / 离线读盘）
//	GET  /api/player?uid=        角色全字段详情（在线走 actor 快照）
//	GET  /api/online             在线玩家列表（只读标量）
//	POST /api/send               批量发放：mode=mail 每人一封带附件邮件；
//	                             mode=bag 在线角色直发背包（GrantBagItemFn）
//	GET  /api/mailbox?uid=       查看某角色邮箱（走快照）
//	POST /api/player/op          写操作（gmops.go）
//	POST /api/player/reset       重置类危险操作（gmops.go，要求离线）
//	GET  /                       单页网页控制台
//
// 注：审计已经写入（GmAuditAppend，环形缓冲 + JSONL），但查看用的 GET /api/audit
// 与审计页排在下一个计划（M6），本轮未注册。
//
// 复用 DeliverMail（在线/离线分流）与 SearchItemsQuery（物品查询），不另写发放逻辑。

// gmSendRequest 是 POST /api/send 的请求体。
type gmSendRequest struct {
	UIDs    []uint32 `json:"uids"`
	CType   string   `json:"cType"`
	Amount  uint32   `json:"amount"`
	From    string   `json:"from"`
	Subject string   `json:"subject"`
	Body    string   `json:"body"`
	// Mode 发放方式："mail"（默认，走邮件附件）或 "bag"（在线角色直发背包，
	// 走 GrantBagItemFn 注入钩子）。空值与未知值一律按 mail 处理，旧调用兼容。
	Mode string `json:"mode"`
}

// gmSendResult 是 POST /api/send 的响应：成功与失败分列。
type gmSendResult struct {
	Ok   []uint32     `json:"ok"`
	Fail []gmSendFail `json:"fail"`
}

// gmSendFail 一次失败的发放（uid + 原因）。
type gmSendFail struct {
	UID    uint32 `json:"uid"`
	Reason string `json:"reason"`
}

// RegisterGmHTTP 把 GM 控制台的路由挂到 mux 上。
//
// 鉴权口径（gm_auth.go）：页面壳 GET / 不校验口令，否则连输入口令的界面都打不开；
// 其余 /api/* 全部经 gmAuthWrap 校验 X-GM-Token，不符返回 401。
func (s *Server) RegisterGmHTTP(mux *http.ServeMux) {
	mux.HandleFunc("/", s.gmHandleRoot)
	mux.HandleFunc("/api/status", s.gmAuthWrap(s.gmHandleStatus))
	mux.HandleFunc("/api/categories", s.gmAuthWrap(s.gmHandleCategories))
	mux.HandleFunc("/api/items", s.gmAuthWrap(s.gmHandleItems))
	mux.HandleFunc("/api/players", s.gmAuthWrap(s.gmHandlePlayers))
	mux.HandleFunc("/api/player", s.gmAuthWrap(s.gmHandlePlayer))
	mux.HandleFunc("/api/online", s.gmAuthWrap(s.gmHandleOnline))
	mux.HandleFunc("/api/send", s.gmAuthWrap(s.gmHandleSend))
	mux.HandleFunc("/api/mailbox", s.gmAuthWrap(s.gmHandleMailbox))
	s.RegisterGmOpsHTTP(mux)
	s.RegisterGmBagHTTP(mux)
	s.RegisterGmPositionHTTP(mux)
	s.RegisterGmMailHTTP(mux)
	s.RegisterGmPetHTTP(mux)
	s.RegisterGmSkillHTTP(mux)
	s.RegisterGmFabaoHTTP(mux)
	s.RegisterGmNeidanHTTP(mux)
	s.RegisterGmHomeHTTP(mux)
	s.RegisterGmTaskHTTP(mux)
}

// gmHandleRoot 返回内嵌的单页 GM 控制台（-gmdev 时改读磁盘，便于开发期热改）。
func (s *Server) gmHandleRoot(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(gmPageHTML())
}

// StartGmHTTP 在 addr（默认 127.0.0.1:19810）起一个 GM HTTP 服务，阻塞调用。
// 生产由 main 在 goroutine 里调；仅本机可访问。
func (s *Server) StartGmHTTP(addr string) error {
	if addr == "" {
		addr = "127.0.0.1:19810"
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("gmhttp: 监听 %s 失败: %w", addr, err)
	}
	s.logf("gmhttp: GM 控制台监听 http://%s/", addr)
	return s.ServeGmHTTP(l)
}

// ServeGmHTTP 在已绑定的 listener 上服务 GM 控制台（阻塞）。
// 拆出来供烟测注入随机端口的 listener，走与生产同一条 http.Serve 路径。
func (s *Server) ServeGmHTTP(l net.Listener) error {
	mux := http.NewServeMux()
	s.RegisterGmHTTP(mux)
	return http.Serve(l, mux)
}

// gmHandleItems GET /api/items?q=&cat=&quality=&limit=&offset=
//
// 响应从裸数组改为 {items, total}：前端要显示"共 N 条"并翻页，裸数组给不出总数。
func (s *Server) gmHandleItems(w http.ResponseWriter, r *http.Request) {
	qv := r.URL.Query()
	limit := gmSearchDefaultLimit
	if v := qv.Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	offset := 0
	if v := qv.Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			offset = n
		}
	}
	items, total := SearchItemsQuery(GmItemQuery{
		Q:       qv.Get("q"),
		Cat:     qv.Get("cat"),
		Quality: qv.Get("quality"),
		Limit:   limit,
		Offset:  offset,
	})
	gmWriteJSON(w, http.StatusOK, map[string]interface{}{
		"items": items,
		"total": total,
	})
}

// gmHandleCategories GET /api/categories —— 分类树与各类数量。
func (s *Server) gmHandleCategories(w http.ResponseWriter, r *http.Request) {
	gmWriteJSON(w, http.StatusOK, GmCategories())
}

// gmHandlePlayers GET /api/players?q= —— 按名字或 uid 模糊查角色（在线+离线）。
func (s *Server) gmHandlePlayers(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	type gmPlayer struct {
		UID    uint32 `json:"uid"`
		Name   string `json:"name"`
		Level  uint32 `json:"level"`
		Online bool   `json:"online"`
	}
	var out []gmPlayer
	seen := map[uint32]bool{}
	add := func(uid uint32, st *PlayerState, online bool) {
		if st == nil || seen[uid] {
			return
		}
		seen[uid] = true
		if q != "" &&
			!strings.Contains(st.Name, q) &&
			strconv.FormatUint(uint64(uid), 10) != q {
			return
		}
		out = append(out, gmPlayer{UID: uid, Name: st.Name, Level: st.Level, Online: online})
	}
	// 在线优先（内存）。
	s.RangePlayers(func(uid uint32, st *PlayerState) {
		add(uid, st, s.lookupSession(uid) != nil)
	})
	// 离线（读盘），补齐未在线的角色。
	if dir := s.playersDir(); dir != "" {
		if all, err := ScanPlayers(dir); err == nil {
			for uid, st := range all {
				add(uid, st, false)
			}
		}
	}
	if out == nil {
		out = []gmPlayer{}
	}
	gmWriteJSON(w, http.StatusOK, out)
}

// gmHandleSend POST /api/send —— 批量发放（多 uid × 一件物品）。
func (s *Server) gmHandleSend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		gmWriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "仅支持 POST"})
		return
	}
	// 防 CSRF：只接受 application/json。跨站简单请求（text/plain 等免预检的
	// Content-Type）无法伪造该头，会被这里挡下（本机 GM 工具，无鉴权，靠此收紧）。
	if ct := r.Header.Get("Content-Type"); !strings.Contains(ct, "application/json") {
		gmWriteJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "Content-Type 须为 application/json"})
		return
	}
	var req gmSendRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		gmWriteJSON(w, http.StatusBadRequest, map[string]string{"error": "请求体非法: " + err.Error()})
		return
	}
	if len(req.UIDs) == 0 {
		gmWriteJSON(w, http.StatusBadRequest, map[string]string{"error": "uids 不能为空"})
		return
	}
	if req.CType == "" {
		gmWriteJSON(w, http.StatusBadRequest, map[string]string{"error": "cType 不能为空"})
		return
	}
	if req.Amount == 0 {
		gmWriteJSON(w, http.StatusBadRequest, map[string]string{"error": "amount 必须 > 0"})
		return
	}
	// 发件人/标题默认值（仅邮件模式使用）。
	from := req.From
	if from == "" {
		from = "系统"
	}
	subject := req.Subject
	if subject == "" {
		subject = "物品发放"
	}

	res := gmSendResult{Ok: []uint32{}, Fail: []gmSendFail{}}
	if req.Mode == "bag" {
		// 直发背包：逐 uid 调注入钩子（在线 GrantItem，离线报错）。邮件字段全部忽略。
		if s.GrantBagItemFn == nil {
			gmWriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "直发背包钩子未接线（GrantBagItemFn 为 nil）"})
			return
		}
		for _, uid := range req.UIDs {
			if err := s.GrantBagItemFn(uid, req.CType, req.Amount); err != nil {
				res.Fail = append(res.Fail, gmSendFail{UID: uid, Reason: err.Error()})
				s.GmAuditAppend(GmAuditEntry{Action: "send(bag)", Target: fmt.Sprint(uid), Detail: gmAuditDetail(req.CType, req.Amount), OK: false})
				continue
			}
			res.Ok = append(res.Ok, uid)
		}
		s.gmAuditSendOK("send(bag)", res.Ok, req.CType, req.Amount)
		gmWriteJSON(w, http.StatusOK, res)
		return
	}

	meta, _ := ItemMetaOf(req.CType)
	attach := []MailAttach{{
		AttachID: s.nextAttachID(),
		Type:     "4",
		CType:    req.CType,
		Amount:   req.Amount,
		Name:     meta.Name,
	}}

	for _, uid := range req.UIDs {
		if err := s.DeliverMail(uid, subject, req.Body, from, attach); err != nil {
			res.Fail = append(res.Fail, gmSendFail{UID: uid, Reason: err.Error()})
			s.GmAuditAppend(GmAuditEntry{Action: "send(mail)", Target: fmt.Sprint(uid), Detail: gmAuditDetail(req.CType, req.Amount), OK: false})
			continue
		}
		res.Ok = append(res.Ok, uid)
	}
	s.gmAuditSendOK("send(mail)", res.Ok, req.CType, req.Amount)
	gmWriteJSON(w, http.StatusOK, res)
}

// gmAuditDetail 拼一条发放的审计参数摘要：cType×数量。
func gmAuditDetail(cType string, amount uint32) string {
	return cType + "×" + fmt.Sprint(amount)
}

// gmAuditSendOK 在成功发放后记一条汇总（目标为成功 uid 列表）；全失败不记。
func (s *Server) gmAuditSendOK(action string, ok []uint32, cType string, amount uint32) {
	if len(ok) == 0 {
		return
	}
	parts := make([]string, 0, len(ok))
	for _, uid := range ok {
		parts = append(parts, fmt.Sprint(uid))
	}
	s.GmAuditAppend(GmAuditEntry{Action: action, Target: strings.Join(parts, ","), Detail: gmAuditDetail(cType, amount), OK: true})
}

// gmHandleMailbox GET /api/mailbox?uid= —— 查看某角色邮箱（排障用）。
//
// 走 GmSnapshot 取深拷贝：Mailbox 是 actor 独占的 slice，HTTP goroutine 直接读
// 它的 slice header 与 actor append 并发是数据竞争（race detector 会报）。
func (s *Server) gmHandleMailbox(w http.ResponseWriter, r *http.Request) {
	uidv := r.URL.Query().Get("uid")
	uid, err := strconv.ParseUint(uidv, 10, 32)
	if err != nil || uid == 0 {
		gmWriteJSON(w, http.StatusBadRequest, map[string]string{"error": "uid 非法"})
		return
	}
	st, err := s.GmSnapshot(uint32(uid), gmSnapshotTimeoutDefault)
	if err != nil {
		if s.lookupSession(uint32(uid)) != nil {
			gmWriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
			return
		}
		gmWriteJSON(w, http.StatusNotFound, map[string]string{"error": "角色不存在"})
		return
	}
	gmWriteJSON(w, http.StatusOK, st.Mailbox)
}

// playerStateOf 取角色档案：在线取内存，离线读盘；都没有返回 nil。
func (s *Server) playerStateOf(uid uint32) *PlayerState {
	if s == nil || uid == 0 {
		return nil
	}
	if st := s.PlayerOf(uid); st != nil {
		return st
	}
	dir := s.playersDir()
	if dir == "" {
		return nil
	}
	st, err := LoadPlayer(dir, uid)
	if err != nil {
		return nil
	}
	return st
}

// playersDir 取角色存档目录（Cfg 为空时回退默认）。
func (s *Server) playersDir() string {
	if s == nil || s.Cfg == nil || s.Cfg.PlayersDir == "" {
		return defaultPlayersDir
	}
	return s.Cfg.PlayersDir
}

// gmWriteJSON 统一 JSON 响应出口。
func gmWriteJSON(w http.ResponseWriter, code int, v interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
