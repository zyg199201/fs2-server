package fs2server

import (
	"fmt"
	"net/http"
)

// gmposition.go —— GM 传送端点（POST /api/player/position）。
//
// 仅在线：离线角色没有"所在场景"概念，离线请求直接拒绝（AllowOffline=false，
// 由 GmApply 统一返回 errGmNeedOnline）。战斗中 → 409（GmApply 守卫兜住）。
//
// 重建序列复用 applySceneReenter（与召回/退本 reenterSceneMsg.Apply 同一套）：
// 它必须在**该玩家的 actor goroutine 内**执行（改 State + LeaveScene/JoinScene +
// 推 28/284/290 + 落盘坐标）。GmApply 的在线路径正是把 Fn 投进 actor goroutine，
// 所以这里在 Fn 内同步调用 applySceneReenter 即可——绝不能在 actor 内再投一条
// reenterSceneMsg（会向正在处理消息的同一个 actor 自投递，阻塞到 2s 超时死锁）。

// gmPositionRequest 是 POST /api/player/position 的请求体。
type gmPositionRequest struct {
	UID   uint32 `json:"uid"`
	Scene int32  `json:"scene"`
	X     int32  `json:"x"`
	Y     int32  `json:"y"`
}

// gmPositionValidate 校验坐标取值。场景 id 必须 >0；坐标允许 0（边界格）但
// 拒绝明显越界的负值/超大值（客户端按像素 = 格 *16 渲染，越界会渲染到地图外）。
func gmPositionValidate(scene, x, y int32) string {
	if scene <= 0 {
		return "scene 必须 > 0"
	}
	const coordMax = int32(100000)
	if x < 0 || y < 0 || x > coordMax || y > coordMax {
		return "x/y 越界（0..100000）"
	}
	return ""
}

// RegisterGmPositionHTTP 把传送端点挂到 mux 上（由 RegisterGmHTTP 间接调用）。
func (m *GMService) RegisterGmPositionHTTP(mux *http.ServeMux) {
	mux.HandleFunc("/api/player/position", m.gmAuthWrap(m.gmHandlePlayerPosition))
}

// gmHandlePlayerPosition 处理传送，统一走 GmApply（在线守卫 / 战斗守卫 / 审计）。
func (m *GMService) gmHandlePlayerPosition(w http.ResponseWriter, r *http.Request) {
	var req gmPositionRequest
	if !gmOpDecode(w, r, &req) {
		return
	}
	if req.UID == 0 {
		gmOpWriteJSON(w, http.StatusBadRequest, false, "uid 不能为空")
		return
	}
	if msg := gmPositionValidate(req.Scene, req.X, req.Y); msg != "" {
		gmOpWriteJSON(w, http.StatusBadRequest, false, msg)
		return
	}

	res, err := m.GmApply(gmApply{
		UID: req.UID,
		Op:  "teleport",
		// 仅在线：离线没有场景概念（§5.5 装备穿脱/场景类 ❌）。
		AllowOffline: false,
		// 不需要额外刷新域：applySceneReenter 自己重建并推完整场景帧。
		Push: nil,
		Fn: func(s *Server, a *PlayerActor, st *PlayerState) error {
			sess := m.lookupSession(req.UID)
			if sess == nil || sess.actor == nil {
				return fmt.Errorf("会话不存在，无法传送")
			}
			// 在 actor goroutine 内同步重建：权威坐标 + LeaveScene/JoinScene +
			// 推 28/284/290 + 队伍快照同步 + 落盘坐标。clearBattle=false（GM 传送
			// 不清战斗引用；战斗中本就被上面的守卫拦成 409 了）。
			m.Login().applySceneReenter(sess, st, a, req.Scene, req.X, req.Y, false, nil)
			return nil
		},
	})
	m.gmOpRespond(w, res, err, fmt.Sprintf("已传送到场景 %d (%d,%d)", req.Scene, req.X, req.Y))
}
