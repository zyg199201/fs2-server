package fs2server

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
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
func (s *Server) GmAuditAppend(e GmAuditEntry) {
	if s == nil {
		return
	}
	if e.Time == "" {
		e.Time = time.Now().Format("2006-01-02 15:04:05")
	}
	s.gmAuditMu.Lock()
	s.gmAuditRing = append(s.gmAuditRing, e)
	if len(s.gmAuditRing) > gmAuditCapacity {
		// 每超一条就裁到正好 capacity：单次拷贝 500 个结构体（~50KB），
		// GM 操作频率极低（人工点击），实际开销可忽略；换取"缓冲长度恒 ≤500"
		// 这个简单不变量。若将来审计写入变成高频路径，再改成写游标环形缓冲。
		s.gmAuditRing = append([]GmAuditEntry(nil), s.gmAuditRing[len(s.gmAuditRing)-gmAuditCapacity:]...)
	}
	s.gmAuditMu.Unlock()

	s.gmAuditWriteLine(e)
}

// gmAuditOK / gmAuditFail 是 GmApply 用的便捷审计入口：
// Action=op、Target=uid、OK 按结果，细节放 Detail。
func (s *Server) gmAuditOK(x gmApply, mode string) {
	s.GmAuditAppend(GmAuditEntry{
		Action: x.Op,
		Target: fmt.Sprint(x.UID),
		Detail: "mode=" + mode,
		OK:     true,
	})
}

func (s *Server) gmAuditFail(x gmApply, detail string) {
	s.GmAuditAppend(GmAuditEntry{
		Action: x.Op,
		Target: fmt.Sprint(x.UID),
		Detail: detail,
		OK:     false,
	})
}

// GmAuditList 返回最近 limit 条，最新在前。limit<=0 时返回全部（最多 capacity 条）。
func (s *Server) GmAuditList(limit int) []GmAuditEntry {
	if s == nil {
		return []GmAuditEntry{}
	}
	s.gmAuditMu.Lock()
	defer s.gmAuditMu.Unlock()
	n := len(s.gmAuditRing)
	if n == 0 {
		return []GmAuditEntry{}
	}
	if limit <= 0 || limit > n {
		limit = n
	}
	out := make([]GmAuditEntry, 0, limit)
	for i := n - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, s.gmAuditRing[i])
	}
	return out
}

// gmAuditWriteLine 追加一行 JSON 到 <LogDir>/gm_audit.log；失败只记日志。
func (s *Server) gmAuditWriteLine(e GmAuditEntry) {
	dir := ""
	if s.Cfg != nil {
		dir = s.Cfg.LogDir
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
