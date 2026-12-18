package fs2server

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// gmaudit.go —— GM 操作审计：内存环形缓冲 + JSONL 落盘。
//
// 为什么要它：GM 后台无鉴权时代就有人手滑，现在加了口令、能力又扩到"改任意角色"，
// 必须留下"谁在什么时候对谁做了什么、成没成"的记录。内存里保留最近 500 条供页面展示，
// 同时追加写 <LogDir>/gm_audit.log（一行一条 JSON），便于事后追查。
//
// 落盘失败只记日志，不打断主流程——审计不该让一次发放变成 500。

// gmAuditCapacity 是内存保留的最近条数。
const gmAuditCapacity = 500

// gmAuditFileName 是日志文件名。
const gmAuditFileName = "gm_audit.log"

// GmAuditEntry 是一条 GM 操作记录。
type GmAuditEntry struct {
	Time   string `json:"time"`
	Action string `json:"action"` // 操作名，如 send(mail) / add_yuanbao
	Target string `json:"target"` // 目标：uid 列表或账号
	Detail string `json:"detail"` // 参数摘要
	OK     bool   `json:"ok"`
}

// GmAuditAppend 记一条审计：填时间 → 进环形缓冲 → 追加落盘。
func (m *GMService) GmAuditAppend(e GmAuditEntry) {
	if m.Server == nil {
		return
	}
	if e.Time == "" {
		e.Time = time.Now().Format("2006-01-02 15:04:05")
	}
	m.gmAuditMu.Lock()
	m.gmAuditRing = append(m.gmAuditRing, e)
	if len(m.gmAuditRing) > gmAuditCapacity {
		// 每超一条就裁到正好 capacity：单次拷贝 500 个结构体（~50KB），
		// GM 操作频率极低（人工点击），实际开销可忽略；换取"缓冲长度恒 ≤500"
		// 这个简单不变量。若将来审计写入变成高频路径，再改成写游标环形缓冲。
		m.gmAuditRing = append([]GmAuditEntry(nil), m.gmAuditRing[len(m.gmAuditRing)-gmAuditCapacity:]...)
	}
	m.gmAuditMu.Unlock()

	m.gmAuditWriteLine(e)
}

// gmAuditOK / gmAuditFail 是 GmApply 用的便捷审计入口：
// Action=op、Target=uid、OK 按结果，细节放 Detail。
func (m *GMService) gmAuditOK(x gmApply, mode string) {
	m.GmAuditAppend(GmAuditEntry{
		Action: x.Op,
		Target: fmt.Sprint(x.UID),
		Detail: "mode=" + mode,
		OK:     true,
	})
}

func (m *GMService) gmAuditFail(x gmApply, detail string) {
	m.GmAuditAppend(GmAuditEntry{
		Action: x.Op,
		Target: fmt.Sprint(x.UID),
		Detail: detail,
		OK:     false,
	})
}

// GmAuditList 返回最近 limit 条，最新在前。limit<=0 时返回全部（最多 capacity 条）。
func (m *GMService) GmAuditList(limit int) []GmAuditEntry {
	if m.Server == nil {
		return []GmAuditEntry{}
	}
	m.gmAuditMu.Lock()
	defer m.gmAuditMu.Unlock()
	n := len(m.gmAuditRing)
	if n == 0 {
		return []GmAuditEntry{}
	}
	if limit <= 0 || limit > n {
		limit = n
	}
	out := make([]GmAuditEntry, 0, limit)
	for i := n - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, m.gmAuditRing[i])
	}
	return out
}

// GmAuditFilter 是 GET /api/audit 的查询条件（全部可选，零值不过滤）。
type GmAuditFilter struct {
	Action string // 动作前缀/包含匹配，如 send
	UID    string // 目标里包含该 uid
	OK     string // "1" 只看成功，"0" 只看失败，空=全部
	Q      string // 动作/目标/明细的模糊关键字
	Limit  int    // 条数，默认 200，上限 gmAuditCapacity
}

// GmAuditQuery 在内存环（最近 500 条）上过滤，最新在前，返回 (结果, 过滤后总数)。
// 环本身只有 500 条，全量扫描即可；审计是人工操作频率，无所谓性能。
func (m *GMService) GmAuditQuery(f GmAuditFilter) ([]GmAuditEntry, int) {
	if m.Server == nil {
		return []GmAuditEntry{}, 0
	}
	if f.Limit <= 0 {
		f.Limit = 200
	}
	if f.Limit > gmAuditCapacity {
		f.Limit = gmAuditCapacity
	}
	action := strings.ToLower(strings.TrimSpace(f.Action))
	uid := strings.TrimSpace(f.UID)
	q := strings.ToLower(strings.TrimSpace(f.Q))

	m.gmAuditMu.Lock()
	snapshot := append([]GmAuditEntry(nil), m.gmAuditRing...)
	m.gmAuditMu.Unlock()

	matched := make([]GmAuditEntry, 0, len(snapshot))
	for _, e := range snapshot {
		if action != "" && !strings.Contains(strings.ToLower(e.Action), action) {
			continue
		}
		if uid != "" && !strings.Contains(e.Target, uid) {
			continue
		}
		if f.OK == "1" && !e.OK {
			continue
		}
		if f.OK == "0" && e.OK {
			continue
		}
		if q != "" {
			hay := strings.ToLower(e.Action + " " + e.Target + " " + e.Detail)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		matched = append(matched, e)
	}

	total := len(matched)
	// 环里是追加顺序（旧→新），页面要最新在前。
	out := make([]GmAuditEntry, 0, f.Limit)
	for i := len(matched) - 1; i >= 0 && len(out) < f.Limit; i-- {
		out = append(out, matched[i])
	}
	return out, total
}

// gmAuditWriteLine 追加一行 JSON 到 <LogDir>/gm_audit.log；失败只记日志。
func (m *GMService) gmAuditWriteLine(e GmAuditEntry) {
	dir := ""
	if m.Cfg != nil {
		dir = m.Cfg.LogDir
	}
	if dir == "" {
		return // 未配日志目录（部分单测）时跳过落盘，内存缓冲仍然有效
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		log.Printf("gmaudit: 建日志目录 %s 失败: %v", dir, err)
		return
	}
	f, err := os.OpenFile(filepath.Join(dir, gmAuditFileName), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		log.Printf("gmaudit: 打开审计日志失败: %v", err)
		return
	}
	defer f.Close()
	b, err := json.Marshal(e)
	if err != nil {
		log.Printf("gmaudit: 序列化审计条目失败: %v", err)
		return
	}
	b = append(b, '\n')
	if _, err := f.Write(b); err != nil {
		log.Printf("gmaudit: 写审计日志失败: %v", err)
	}
}
