package fs2server

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"
)

// gmaccount.go —— 账号管理（M6）：列表 + 改密。
//
// 数据源是 login.go 的 s.Accounts（UMS/Password/UMSType），角色按 st.UMS 分组。
// 只做单人测试服需要的最小集：不改存档 schema、不做权限分级。
// 改密只影响下一次登录；已经在线的会话不会被踢（协议里没有"强制下线"的可靠通路，
// 与设计 §16 一致：不提供假按钮）。
//
// 注意：本文件没有任何地方返回 Password。列表只回 UMS/类型/角色，改密只回 ok。

// gmAccountRole 是账号下的一个角色（只读标量，在线判定看 session）。
type gmAccountRole struct {
	UID    uint32 `json:"uid"`
	Name   string `json:"name"`
	Level  uint32 `json:"level"`
	Online bool   `json:"online"`
}

// gmAccountView 是 GET /api/accounts 的一行。
type gmAccountView struct {
	UMS       string          `json:"ums"`
	Type      int32           `json:"type"`
	Online    bool            `json:"online"`
	RoleCount int             `json:"roleCount"`
	Roles     []gmAccountRole `json:"roles"`
}

// gmHandleAccounts GET /api/accounts?q= —— 账号列表，q 匹配 UMS 或角色名。
func (m *GMService) gmHandleAccounts(w http.ResponseWriter, r *http.Request) {
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))

	// 账号表快照：m.Accounts 会被注册/登录并发读写，必须在 m.mu 下拷一份。
	m.mu.Lock()
	views := make([]gmAccountView, 0, len(m.Accounts))
	index := make(map[string]int, len(m.Accounts))
	for ums, acc := range m.Accounts {
		if acc == nil {
			continue
		}
		index[ums] = len(views)
		views = append(views, gmAccountView{
			UMS:   ums,
			Type:  acc.UMSType,
			Roles: []gmAccountRole{},
		})
	}
	m.mu.Unlock()

	// 角色按 UMS 归组。只读 Name/Level 标量，与 /api/players、/api/online 同一口径。
	m.RangePlayers(func(uid uint32, st *PlayerState) {
		if st == nil || st.UMS == "" {
			return
		}
		i, ok := index[st.UMS]
		if !ok {
			return // 账号表里没有的角色（旧档/手工塞的存档）不列，避免出现"无主角色"
		}
		online := m.lookupSession(uid) != nil
		views[i].Roles = append(views[i].Roles, gmAccountRole{
			UID:    uid,
			Name:   st.Name,
			Level:  st.Level,
			Online: online,
		})
		if online {
			views[i].Online = true
		}
	})

	out := make([]gmAccountView, 0, len(views))
	for i := range views {
		v := &views[i]
		sort.Slice(v.Roles, func(a, b int) bool { return v.Roles[a].UID < v.Roles[b].UID })
		v.RoleCount = len(v.Roles)
		if q != "" && !gmAccountMatches(v, q) {
			continue
		}
		out = append(out, *v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UMS < out[j].UMS })
	gmWriteJSON(w, http.StatusOK, out)
}

// gmAccountMatches 账号搜索：UMS 或任一角色名包含关键字（小写）。
func gmAccountMatches(v *gmAccountView, q string) bool {
	if strings.Contains(strings.ToLower(v.UMS), q) {
		return true
	}
	for _, role := range v.Roles {
		if strings.Contains(strings.ToLower(role.Name), q) {
			return true
		}
	}
	return false
}

// gmAccountPasswordRequest 是 POST /api/account/password 的请求体。
type gmAccountPasswordRequest struct {
	UMS      string `json:"ums"`
	Password string `json:"password"`
}

// gmHandleAccountPassword POST /api/account/password —— 改密（只影响下次登录）。
func (m *GMService) gmHandleAccountPassword(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		gmWriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "仅支持 POST"})
		return
	}
	if ct := r.Header.Get("Content-Type"); !strings.Contains(ct, "application/json") {
		gmWriteJSON(w, http.StatusUnsupportedMediaType, map[string]string{"error": "Content-Type 须为 application/json"})
		return
	}
	var req gmAccountPasswordRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		gmWriteJSON(w, http.StatusBadRequest, map[string]string{"error": "请求体非法: " + err.Error()})
		return
	}
	ums := strings.TrimSpace(req.UMS)
	if ums == "" {
		gmWriteJSON(w, http.StatusBadRequest, map[string]string{"error": "ums 不能为空"})
		return
	}
	if n := len([]rune(req.Password)); n < 4 || n > 32 {
		gmWriteJSON(w, http.StatusBadRequest, map[string]string{"error": "密码长度须为 4–32 位"})
		return
	}

	// 先整表快照并把新密码写入快照；落盘成功后再切内存，避免落盘失败时
	// 内存密码已变而审计/响应却报失败。整个读快照→落盘→提交内存过程持锁，
	// 防止并发改密/注册在快照与提交之间穿插造成磁盘与内存不一致。
	m.mu.Lock()
	acc, ok := m.Accounts[ums]
	if !ok || acc == nil {
		m.mu.Unlock()
		gmWriteJSON(w, http.StatusNotFound, map[string]string{"error": "账号不存在: " + ums})
		return
	}
	snap := make(map[string]*Account, len(m.Accounts))
	for k, v := range m.Accounts {
		if v == nil {
			continue
		}
		cp := *v
		snap[k] = &cp
	}
	if cp := snap[ums]; cp != nil {
		cp.Password = req.Password
	}

	dir := ""
	if m.Cfg != nil {
		dir = m.Cfg.AccountsDir
	}
	if err := SaveAccounts(dir, snap); err != nil {
		m.mu.Unlock()
		m.GmAuditAppend(GmAuditEntry{Action: "account.pwd", Target: ums, Detail: "改密失败: " + err.Error(), OK: false})
		gmWriteJSON(w, http.StatusInternalServerError, map[string]string{"error": "账号表落盘失败: " + err.Error()})
		return
	}
	acc.Password = req.Password
	m.mu.Unlock()

	m.GmAuditAppend(GmAuditEntry{Action: "account.pwd", Target: ums, Detail: "改密", OK: true})
	gmWriteJSON(w, http.StatusOK, map[string]interface{}{"ok": true})
}
