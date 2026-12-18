package fs2server

import (
	"fmt"
	"net/http"
)

// gmtask.go —— GM 任务/序章写端点（POST /api/player/task）。
//
// op：reset_newbie（序章归零回初始场景，危险）、reset_quest（清斩妖任务，危险）、
//     skip_newbie（序章阶段 +1，非危险）、set_zhanmo（设斩妖击杀数，非危险）。
//
// 规则（§16.2）：
//   - reset_* 是危险操作：Danger=true，在线一律 409（内存态会在登出时覆盖存档），
//     写前自动备份并回显路径。
//   - skip_newbie / set_zhanmo 是非危险推进，在线允许（Push ["profile"]）。
//   - 序章阶段语义：0=未激活、1-17=进行中、18=已完成；skip 到 18 后不再前进。

// gmTaskRequest 是 POST /api/player/task 的请求体。
type gmTaskRequest struct {
	UID   uint32 `json:"uid"`
	Op    string `json:"op"`
	Value uint64 `json:"value"` // set_zhanmo 的击杀数
}

// RegisterGmTaskHTTP 把任务/序章端点挂到 mux 上（由 RegisterGmHTTP 间接调用）。
func (m *GMService) RegisterGmTaskHTTP(mux *http.ServeMux) {
	mux.HandleFunc("/api/player/task", m.gmAuthWrap(m.gmHandlePlayerTask))
}

// gmHandlePlayerTask 处理任务/序章写。
func (m *GMService) gmHandlePlayerTask(w http.ResponseWriter, r *http.Request) {
	var req gmTaskRequest
	if !gmOpDecode(w, r, &req) {
		return
	}
	if req.UID == 0 {
		gmOpWriteJSON(w, http.StatusBadRequest, false, "uid 不能为空")
		return
	}
	switch req.Op {
	case "set_zhanmo":
		if req.Value > 0x7fffffff {
			gmOpWriteJSON(w, http.StatusBadRequest, false, "set_zhanmo value 超出上限")
			return
		}
	case "reset_newbie", "reset_quest", "skip_newbie":
		// 无需 value。
	default:
		gmOpWriteJSON(w, http.StatusBadRequest, false,
			"未知操作: "+req.Op+"（支持 reset_newbie / reset_quest / skip_newbie / set_zhanmo）")
		return
	}

	ga := gmApply{
		UID:          req.UID,
		Op:           "task_" + req.Op,
		AllowOffline: true,
		Push:         []string{"profile"},
	}
	switch req.Op {
	case "reset_newbie", "reset_quest":
		ga.Danger = true // §16.2：重置类危险操作，在线 409
		ga.Backup = true // 防手滑：重置前备份
	default:
		ga.Backup = false
	}
	ga.Fn = func(_ *Server, _ *PlayerActor, st *PlayerState) error {
		return gmTaskMutate(st, req, int32(req.Value))
	}

	res, err := m.GmApply(ga)
	if err != nil {
		m.gmOpRespond(w, res, err, "")
		return
	}
	okDetail := gmTaskOkDetail(req)
	// 危险操作（reset_*）单独回显备份路径。
	if ga.Danger {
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

// gmTaskMutate 在状态上执行任务/序章改动（纯状态，不推帧不落盘）。
func gmTaskMutate(st *PlayerState, req gmTaskRequest, val int32) error {
	switch req.Op {
	case "reset_newbie":
		// 与命令行 resetnewbie / 旧 gmops reset_newbie 同口径：序章全字段归零 +
		// 回初始场景。NewbieKillMask 不清会让重刷的蛇全被"已击杀"过滤掉
		//（2026-12-11 事故）。
		st.NewbieStage = 0
		st.NewbieStep = 0
		st.NewbieCount = 0
		st.NewbieKillMask = 0
		st.NewbieQuizWrong = 0
		st.NewbieAmbushAcc = 0
		st.NewbieAmbushX, st.NewbieAmbushY = 0, 0
		st.SceneID = 1001
		st.PosX = 148
		st.PosY = 210
		return nil
	case "reset_quest":
		st.QuestID = ""
		st.ZhanmoKills = 0
		st.ZhanmoNeed = 0
		return nil
	case "skip_newbie":
		// 阶段推进到下一环；到已完成(18)后不再前进。
		next := st.NewbieStage + 1
		if next > 18 {
			next = 18
		}
		if next < 0 {
			next = 0
		}
		st.NewbieStage = next
		st.NewbieStep = 0
		st.NewbieCount = 0
		return nil
	case "set_zhanmo":
		st.ZhanmoKills = val
		return nil
	}
	return nil
}

// gmTaskOkDetail 拼成功摘要。
func gmTaskOkDetail(req gmTaskRequest) string {
	switch req.Op {
	case "reset_newbie":
		return "序章已重置，角色将回到 1001 场景 (148,210)"
	case "reset_quest":
		return "斩妖任务已清空"
	case "skip_newbie":
		return "序章已跳到下一环"
	case "set_zhanmo":
		return fmt.Sprintf("已设斩妖击杀数 %d", req.Value)
	}
	return "已完成"
}
