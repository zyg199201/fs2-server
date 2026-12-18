package fs2server

import (
	"encoding/json"
	"fmt"
	"fs2server/internal/assets"
	itembag "fs2server/internal/bag"
	"fs2server/internal/config"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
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

// gmSendItem 是一次发放里的一件物品。
type gmSendItem struct {
	CType  string `json:"cType"`
	Amount uint32 `json:"amount"`
}

// gmSendItemResult 是单件物品的投递结果：Delivered 是实际送达人数。
type gmSendItemResult struct {
	CType     string `json:"cType"`
	Name      string `json:"name"`
	Amount    uint32 `json:"amount"`
	Delivered int    `json:"delivered"`
}

// gmSendRequest 是 POST /api/send 的请求体。
//
// 新口径走 Items（多件）；Items 为空时回退旧的单件字段 CType/Amount，
// 旧的命令行/脚本调用不用改。
type gmSendRequest struct {
	UIDs    []uint32     `json:"uids"`
	CType   string       `json:"cType"`
	Amount  uint32       `json:"amount"`
	Items   []gmSendItem `json:"items"`
	From    string       `json:"from"`
	Subject string       `json:"subject"`
	Body    string       `json:"body"`
	// Mode 发放方式："mail"（默认，走邮件附件）或 "bag"（在线角色直发背包，
	// 走 GrantBagItemFn 注入钩子）。空值与未知值一律按 mail 处理，旧调用兼容。
	Mode string `json:"mode"`
}

// gmSendResult 是 POST /api/send 的响应：成功/失败按 uid 分列，Items 给逐件投递数。
type gmSendResult struct {
	Ok        []uint32           `json:"ok"`
	Fail      []gmSendFail       `json:"fail"`
	Items     []gmSendItemResult `json:"items"`
	Mode      string             `json:"mode"`
	ElapsedMs int64              `json:"elapsedMs"`
}

// gmSendFail 一次失败的发放（uid + 原因）。
type gmSendFail struct {
	UID    uint32 `json:"uid"`
	Reason string `json:"reason"`
}

// 批量发放的硬上限：防手滑，也防一次请求把 HTTP 拖太久。
const (
	gmSendMaxItems  = 30
	gmSendMaxUIDs   = 500
	gmSendMaxCombos = 3000 // uids × items
	gmSendMaxAmount = 9999
)

// RegisterGmHTTP 把 GM 控制台的路由挂到 mux 上。
//
// 鉴权口径（gm_auth.go）：页面壳 GET / 不校验口令，否则连输入口令的界面都打不开；
// 其余 /api/* 全部经 gmAuthWrap 校验 X-GM-Token，不符返回 401。
func (m *GMService) RegisterGmHTTP(mux *http.ServeMux) {
	mux.HandleFunc("/", m.gmHandleRoot)
	mux.HandleFunc("/api/status", m.gmAuthWrap(m.gmHandleStatus))
	mux.HandleFunc("/api/categories", m.gmAuthWrap(m.gmHandleCategories))
	mux.HandleFunc("/api/items", m.gmAuthWrap(m.gmHandleItems))
	mux.HandleFunc("/api/players", m.gmAuthWrap(m.gmHandlePlayers))
	mux.HandleFunc("/api/player", m.gmAuthWrap(m.gmHandlePlayer))
	mux.HandleFunc("/api/online", m.gmAuthWrap(m.gmHandleOnline))
	mux.HandleFunc("/api/send", m.gmAuthWrap(m.gmHandleSend))
	mux.HandleFunc("/api/mailbox", m.gmAuthWrap(m.gmHandleMailbox))
	mux.HandleFunc("/api/audit", m.gmAuthWrap(m.gmHandleAudit))
	mux.HandleFunc("/api/accounts", m.gmAuthWrap(m.gmHandleAccounts))
	mux.HandleFunc("/api/account/password", m.gmAuthWrap(m.gmHandleAccountPassword))
	m.RegisterGmOpsHTTP(mux)
	m.RegisterGmBagHTTP(mux)
	m.RegisterGmPositionHTTP(mux)
	m.RegisterGmMailHTTP(mux)
	m.RegisterGmPetHTTP(mux)
	m.RegisterGmSkillHTTP(mux)
	m.RegisterGmFabaoHTTP(mux)
	m.RegisterGmNeidanHTTP(mux)
	m.RegisterGmHomeHTTP(mux)
	m.RegisterGmTaskHTTP(mux)
}

// gmHandleRoot 返回内嵌的单页 GM 控制台（-gmdev 时改读磁盘，便于开发期热改）。
func (m *GMService) gmHandleRoot(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(assets.GmPageHTML())
}

// StartGmHTTP 在 addr（默认 127.0.0.1:19810）起一个 GM HTTP 服务，阻塞调用。
// 生产由 main 在 goroutine 里调；仅本机可访问。
func (m *GMService) StartGmHTTP(addr string) error {
	if addr == "" {
		addr = "127.0.0.1:19810"
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("gmhttp: 监听 %s 失败: %w", addr, err)
	}
	m.logf("gmhttp: GM 控制台监听 http://%s/", addr)
	return m.ServeGmHTTP(l)
}

// ServeGmHTTP 在已绑定的 listener 上服务 GM 控制台（阻塞）。
// 拆出来供烟测注入随机端口的 listener，走与生产同一条 http.Serve 路径。
func (m *GMService) ServeGmHTTP(l net.Listener) error {
	mux := http.NewServeMux()
	m.RegisterGmHTTP(mux)
	return http.Serve(l, mux)
}

// gmHandleItems GET /api/items?q=&cat=&quality=&limit=&offset=
//
// 响应从裸数组改为 {items, total}：前端要显示"共 N 条"并翻页，裸数组给不出总数。
func (m *GMService) gmHandleItems(w http.ResponseWriter, r *http.Request) {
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
		// usable=1 只看服务端右键有落地的物品；不传=全部。
		OnlyUsable: qv.Get("usable") == "1",
	})
	gmWriteJSON(w, http.StatusOK, map[string]interface{}{
		"items": items,
		"total": total,
	})
}

// gmHandleCategories GET /api/categories —— 分类树与各类数量。
func (m *GMService) gmHandleCategories(w http.ResponseWriter, r *http.Request) {
	gmWriteJSON(w, http.StatusOK, GmCategories())
}

// gmHandlePlayers GET /api/players?q=&online=1&levelMin=&levelMax=&limit=
//
// 按名字或 uid 模糊查角色（在线+离线）。online/等级段过滤供发放台的批量选人用；
// 响应保持 [{uid,name,level,online}]，只增参数不改字段。
func (m *GMService) gmHandlePlayers(w http.ResponseWriter, r *http.Request) {
	qv := r.URL.Query()
	q := strings.TrimSpace(qv.Get("q"))
	onlineOnly := qv.Get("online") == "1"
	lvMin, _ := strconv.Atoi(qv.Get("levelMin"))
	lvMax, _ := strconv.Atoi(qv.Get("levelMax"))
	limit := 200
	if v := qv.Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			if n > 1000 {
				n = 1000
			}
			limit = n
		}
	}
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
		if onlineOnly && !online {
			return
		}
		if lvMin > 0 && int(st.Level) < lvMin {
			return
		}
		if lvMax > 0 && int(st.Level) > lvMax {
			return
		}
		out = append(out, gmPlayer{UID: uid, Name: st.Name, Level: st.Level, Online: online})
	}
	// 在线优先（内存）。
	m.RangePlayers(func(uid uint32, st *PlayerState) {
		add(uid, st, m.lookupSession(uid) != nil)
	})
	// 离线（读盘），补齐未在线的角色。
	if dir := m.playersDir(); dir != "" {
		if all, err := ScanPlayers(dir); err == nil {
			for uid, st := range all {
				add(uid, st, false)
			}
		}
	}
	// 在线优先、等级从高到低、uid 升序：下拉候选稳定，不会每次刷新换顺序。
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Online != out[j].Online {
			return out[i].Online
		}
		if out[i].Level != out[j].Level {
			return out[i].Level > out[j].Level
		}
		return out[i].UID < out[j].UID
	})
	if len(out) > limit {
		out = out[:limit]
	}
	if out == nil {
		out = []gmPlayer{}
	}
	gmWriteJSON(w, http.StatusOK, out)
}

// gmNormalizeSendItems 归一化发放物品清单：Items 为空时回退旧的单件字段，
// 按 cType 合并同物、去重 uid，并做上限校验。返回中文错误供 400 直接展示。
func gmNormalizeSendItems(req *gmSendRequest) ([]gmSendItem, []uint32, error) {
	raw := req.Items
	if len(raw) == 0 {
		if strings.TrimSpace(req.CType) == "" {
			return nil, nil, fmt.Errorf("cType 不能为空")
		}
		if req.Amount == 0 {
			return nil, nil, fmt.Errorf("amount 必须 > 0")
		}
		raw = []gmSendItem{{CType: strings.TrimSpace(req.CType), Amount: req.Amount}}
	}
	if len(raw) > gmSendMaxItems {
		return nil, nil, fmt.Errorf("单次最多 %d 件物品，当前 %d 件", gmSendMaxItems, len(raw))
	}
	merged := make([]gmSendItem, 0, len(raw))
	index := map[string]int{}
	for _, it := range raw {
		ct := strings.TrimSpace(it.CType)
		if ct == "" {
			return nil, nil, fmt.Errorf("物品 cType 不能为空")
		}
		if it.Amount == 0 {
			return nil, nil, fmt.Errorf("%s 的数量必须 > 0", ct)
		}
		if it.Amount > gmSendMaxAmount {
			return nil, nil, fmt.Errorf("%s 的数量不能超过 %d", ct, gmSendMaxAmount)
		}
		if i, ok := index[ct]; ok {
			if merged[i].Amount+it.Amount > gmSendMaxAmount {
				return nil, nil, fmt.Errorf("%s 合并后数量超过 %d", ct, gmSendMaxAmount)
			}
			merged[i].Amount += it.Amount
			continue
		}
		index[ct] = len(merged)
		merged = append(merged, gmSendItem{CType: ct, Amount: it.Amount})
	}
	uids := make([]uint32, 0, len(req.UIDs))
	seen := map[uint32]bool{}
	for _, uid := range req.UIDs {
		if uid == 0 {
			return nil, nil, fmt.Errorf("uids 里有非法 uid 0")
		}
		if seen[uid] {
			continue
		}
		seen[uid] = true
		uids = append(uids, uid)
	}
	if len(uids) > gmSendMaxUIDs {
		return nil, nil, fmt.Errorf("单次最多 %d 个发放对象，当前 %d 个", gmSendMaxUIDs, len(uids))
	}
	if len(uids)*len(merged) > gmSendMaxCombos {
		return nil, nil, fmt.Errorf("单次发放总量过大（%d 人 × %d 件 = %d，上限 %d）",
			len(uids), len(merged), len(uids)*len(merged), gmSendMaxCombos)
	}
	return merged, uids, nil
}

// gmHandleSend POST /api/send —— 批量发放（多 uid × 多件物品）。
//
// 语义：
//   - 邮件模式：每个 uid 一封邮件，附件包含全部物品（不是每件一封）。
//   - 背包模式：逐 uid × 物品直发，离线角色记失败（直发只有在线可用）。
//   - 响应 ok = 全部物品都送达的 uid；fail = 失败明细（按 uid 或 uid×物品）。
//   - 审计：每个失败 uid 一条 OK=false，成功汇总一条（Detail 列全部物品）。
func (m *GMService) gmHandleSend(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		gmWriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "仅支持 POST"})
		return
	}
	// 防 CSRF：只接受 application/json。跨站简单请求（text/plain 等免预检的
	// Content-Type）无法伪造该头，会被这里挡下（本机 GM 工具，口令之外靠此收紧）。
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
	items, uids, err := gmNormalizeSendItems(&req)
	if err != nil {
		gmWriteJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	mode := req.Mode
	if mode != "bag" {
		mode = "mail"
	}
	from := req.From
	if from == "" {
		from = "系统"
	}
	subject := req.Subject
	if subject == "" {
		subject = "物品发放"
	}

	start := time.Now()
	res := gmSendResult{Ok: []uint32{}, Fail: []gmSendFail{}, Items: []gmSendItemResult{}, Mode: mode}
	delivered := make([]int, len(items))
	for _, it := range items {
		meta, _ := itembag.ItemMetaOf(it.CType)
		res.Items = append(res.Items, gmSendItemResult{CType: it.CType, Name: meta.Name, Amount: it.Amount})
	}
	auditDetail := gmAuditDetailItems(items)

	if mode == "bag" {
		if m.GrantBagItemFn == nil {
			gmWriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "直发背包钩子未接线（GrantBagItemFn 为 nil）"})
			return
		}
		for _, uid := range uids {
			allOK := true
			for i, it := range items {
				if err := m.GrantBagItemFn(uid, it.CType, it.Amount); err != nil {
					allOK = false
					res.Fail = append(res.Fail, gmSendFail{UID: uid, Reason: it.CType + "：" + err.Error()})
					m.GmAuditAppend(GmAuditEntry{Action: "send(bag)", Target: fmt.Sprint(uid), Detail: auditDetail, OK: false})
					continue
				}
				delivered[i]++
			}
			if allOK {
				res.Ok = append(res.Ok, uid)
			}
		}
	} else {
		attaches := make([]MailAttach, 0, len(items))
		for _, it := range items {
			meta, _ := itembag.ItemMetaOf(it.CType)
			attaches = append(attaches, MailAttach{
				AttachID: m.Mail().nextAttachID(),
				Type:     "4",
				CType:    it.CType,
				Amount:   it.Amount,
				Name:     meta.Name,
			})
		}
		for _, uid := range uids {
			if err := m.Mail().DeliverMail(uid, subject, req.Body, from, attaches); err != nil {
				res.Fail = append(res.Fail, gmSendFail{UID: uid, Reason: err.Error()})
				m.GmAuditAppend(GmAuditEntry{Action: "send(mail)", Target: fmt.Sprint(uid), Detail: auditDetail, OK: false})
				continue
			}
			res.Ok = append(res.Ok, uid)
			for i := range delivered {
				delivered[i]++
			}
		}
	}
	for i := range res.Items {
		res.Items[i].Delivered = delivered[i]
	}
	if len(res.Ok) > 0 {
		parts := make([]string, 0, len(res.Ok))
		for _, uid := range res.Ok {
			parts = append(parts, fmt.Sprint(uid))
		}
		m.GmAuditAppend(GmAuditEntry{
			Action: "send(" + mode + ")",
			Target: strings.Join(parts, ","),
			Detail: auditDetail,
			OK:     true,
		})
	}
	res.ElapsedMs = time.Since(start).Milliseconds()
	gmWriteJSON(w, http.StatusOK, res)
}

// gmAuditDetailItems 拼一条发放的审计参数摘要：cType×数量，多件用「, 」分隔。
// 单件时输出与旧口径完全一致（ZH00594×2）。
func gmAuditDetailItems(items []gmSendItem) string {
	parts := make([]string, 0, len(items))
	for _, it := range items {
		parts = append(parts, it.CType+"×"+fmt.Sprint(it.Amount))
	}
	return strings.Join(parts, ", ")
}

// gmHandleAudit GET /api/audit?limit=&action=&uid=&ok=&q= —— 审计查询（内存最近 500 条）。
func (m *GMService) gmHandleAudit(w http.ResponseWriter, r *http.Request) {
	qv := r.URL.Query()
	limit := 200
	if v := qv.Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	entries, total := m.GmAuditQuery(GmAuditFilter{
		Action: qv.Get("action"),
		UID:    qv.Get("uid"),
		OK:     qv.Get("ok"),
		Q:      qv.Get("q"),
		Limit:  limit,
	})
	gmWriteJSON(w, http.StatusOK, map[string]interface{}{
		"entries": entries,
		"total":   total,
	})
}

// gmHandleMailbox GET /api/mailbox?uid= —— 查看某角色邮箱（排障用）。
//
// 走 GmSnapshot 取深拷贝：Mailbox 是 actor 独占的 slice，HTTP goroutine 直接读
// 它的 slice header 与 actor append 并发是数据竞争（race detector 会报）。
func (m *GMService) gmHandleMailbox(w http.ResponseWriter, r *http.Request) {
	uidv := r.URL.Query().Get("uid")
	uid, err := strconv.ParseUint(uidv, 10, 32)
	if err != nil || uid == 0 {
		gmWriteJSON(w, http.StatusBadRequest, map[string]string{"error": "uid 非法"})
		return
	}
	st, err := m.GmSnapshot(uint32(uid), gmSnapshotTimeoutDefault)
	if err != nil {
		if m.lookupSession(uint32(uid)) != nil {
			gmWriteJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
			return
		}
		gmWriteJSON(w, http.StatusNotFound, map[string]string{"error": "角色不存在"})
		return
	}
	gmWriteJSON(w, http.StatusOK, st.Mailbox)
}

// playerStateOf 取角色档案：在线取内存，离线读盘；都没有返回 nil。
func (m *GMService) playerStateOf(uid uint32) *PlayerState {
	if m.Server == nil || uid == 0 {
		return nil
	}
	if st := m.PlayerOf(uid); st != nil {
		return st
	}
	dir := m.playersDir()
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
func (m *GMService) playersDir() string {
	if m.Server == nil || m.Cfg == nil || m.Cfg.PlayersDir == "" {
		return config.DefaultPlayersDir
	}
	return m.Cfg.PlayersDir
}

// gmWriteJSON 统一 JSON 响应出口。
func gmWriteJSON(w http.ResponseWriter, code int, v interface{}) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
