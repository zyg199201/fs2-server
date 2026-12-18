package fs2server

import (
	"fmt"
	"net/http"
)

// gmhome.go —— GM 家园写端点（POST /api/player/home）。
//
// op：set_grade（设家园等级）、set_exp（设家园经验）、set_lingqi（设灵气）、
//     set_servants（设妖仆数）、reset（重置家园，危险操作 Danger=true，在线 409）。
//
// 规则（§5.5）：
//   - 家园是纯状态域，离线允许写；在线 Push ["home"]。
//   - 改完 NormalizeHome() 做钳制（等级 ≤ HomeGradeMax、灵气 ≤ LingqiMax、
//     妖仆 ≥ 0 等），调用方不用自己算边界。
//   - reset 是危险操作（§16.2）：清空 HomeData 再 NormalizeHome 回初始态，
//     在线一律 409，写前自动备份并回显路径。

// gmHomeRequest 是 POST /api/player/home 的请求体。
type gmHomeRequest struct {
	UID   uint32 `json:"uid"`
	Op    string `json:"op"`
	Value uint64 `json:"value"` // 等级/经验/灵气/妖仆
}

// RegisterGmHomeHTTP 把家园端点挂到 mux 上（由 RegisterGmHTTP 间接调用）。
func (m *GMService) RegisterGmHomeHTTP(mux *http.ServeMux) {
	mux.HandleFunc("/api/player/home", m.gmAuthWrap(m.gmHandlePlayerHome))
}

// gmHandlePlayerHome 处理家园写。
func (m *GMService) gmHandlePlayerHome(w http.ResponseWriter, r *http.Request) {
	var req gmHomeRequest
	if !gmOpDecode(w, r, &req) {
		return
	}
	if req.UID == 0 {
		gmOpWriteJSON(w, http.StatusBadRequest, false, "uid 不能为空")
		return
	}
	switch req.Op {
	case "set_grade", "set_lingqi", "set_servants":
		if req.Value == 0 {
			gmOpWriteJSON(w, http.StatusBadRequest, false, req.Op+" value 必须 > 0")
			return
		}
	case "set_exp":
		// 经验可为 0（清零），不强制 >0。
	case "reset":
		// 无需 value。
	default:
		gmOpWriteJSON(w, http.StatusBadRequest, false,
			"未知操作: "+req.Op+"（支持 set_grade / set_exp / set_lingqi / set_servants / reset）")
		return
	}

	ga := gmApply{
		UID:          req.UID,
		Op:           "home_" + req.Op,
		AllowOffline: true, // §5.5：家园纯状态域，离线可写
		Push:         []string{"home"},
	}
	switch req.Op {
	case "reset":
		ga.Danger = true // §16.2：重置家园，在线 409
		ga.Backup = true // 防手滑：重置前备份
		ga.Fn = func(_ *Server, _ *PlayerActor, st *PlayerState) error {
			st.Home = HomeData{}
			st.NormalizeHome()
			return nil
		}
	default:
		ga.Fn = func(_ *Server, _ *PlayerActor, st *PlayerState) error {
			// 先 NormalizeHome 初始化（fresh home 的 LingqiDay==""，若先设值
			// 会被全新家园初始化分支覆盖成默认值），再设标量；末尾 GmApply 的
			// Normalize() → NormalizeHome() 负责钳制（等级/灵气上限等）。
			st.NormalizeHome()
			gmHomeMutate(st, req, req.Value)
			st.NormalizeHome()
			return nil
		}
	}

	res, err := m.GmApply(ga)
	if err != nil {
		m.gmOpRespond(w, res, err, "")
		return
	}
	okDetail := gmHomeOkDetail(req)
	// reset 危险操作单独回显备份路径。
	if req.Op == "reset" {
		gmWriteJSON(w, http.StatusOK, gmMailClearResult{
			OK:     true,
			Detail: okDetail + "（" + res.Mode + "）",
			Mode:   res.Mode,
			Backup: res.Backup,
		})
		return
	}
	m.gmOpRespond(w, res, err, okDetail)
}

// gmHomeMutate 在状态上执行家园标量改动（不推帧不落盘）。钳制交给 NormalizeHome。
func gmHomeMutate(st *PlayerState, req gmHomeRequest, val uint64) {
	switch req.Op {
	case "set_grade":
		st.Home.Grade = int32(val)
	case "set_exp":
		st.Home.Exp = int64(val)
	case "set_lingqi":
		st.Home.Lingqi = int64(val)
	case "set_servants":
		st.Home.Servants = int32(val)
	}
}

// gmHomeOkDetail 拼成功摘要。
func gmHomeOkDetail(req gmHomeRequest) string {
	switch req.Op {
	case "set_grade":
		return fmt.Sprintf("已把家园设为 %d 级", req.Value)
	case "set_exp":
		return fmt.Sprintf("已设家园经验 %d", req.Value)
	case "set_lingqi":
		return fmt.Sprintf("已设灵气 %d", req.Value)
	case "set_servants":
		return fmt.Sprintf("已设妖仆 %d", req.Value)
	case "reset":
		return "已重置家园到初始态"
	}
	return "已完成"
}
