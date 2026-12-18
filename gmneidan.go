package fs2server

import (
	"errors"
	"fmt"
	neidancfg "fs2server/internal/neidan"
	"net/http"
)

// gmneidan.go —— GM 内丹/心法写端点（POST /api/player/neidan）。
//
// op：neidan_add（加一枚内丹）、neidan_remove（按 ID 移除）、
//     set_xinfa_level（设心法等级，越界钳到上限）、set_xinfa_exp（设熟练度）、
//     set_shengwang（设声望，越界钳上限）。
//
// 规则（§5.5）：
//   - 内丹/心法都是纯状态域，离线允许写；在线 Push ["profile"]。
//   - 内丹改动后 NormalizeNeidan 钳等级 1..neidanMaxLevel、修正归属/槽位。
//   - 心法等级不能直接越界写：set_xinfa_level 超上限时钳到 XinfaMaxLevel
//     （与 normalizeXinfa 同口径），未知心法 id 直接拒绝。
//   - 声望超 XinfaMaxShengWang 钳到上限。

// errGmNeidanNotFound 内丹不存在 → 400。
var errGmNeidanNotFound = errors.New("内丹不存在（neidanId 无效）")

// errGmBadXinfaID 未知心法 id → 400。
var errGmBadXinfaID = errors.New("未知心法 id")

// gmNeidanRequest 是 POST /api/player/neidan 的请求体。
type gmNeidanRequest struct {
	UID      uint32 `json:"uid"`
	Op       string `json:"op"`
	TypeID   uint32 `json:"typeId"`   // neidan_add
	NeidanID uint32 `json:"neidanId"` // neidan_remove
	XinfaID  uint32 `json:"xinfaId"`  // set_xinfa_level
	Value    uint64 `json:"value"`    // 等级/熟练度/声望
}

// RegisterGmNeidanHTTP 把内丹/心法端点挂到 mux 上（由 RegisterGmHTTP 间接调用）。
func (m *GMService) RegisterGmNeidanHTTP(mux *http.ServeMux) {
	mux.HandleFunc("/api/player/neidan", m.gmAuthWrap(m.gmHandlePlayerNeidan))
}

// gmHandlePlayerNeidan 处理内丹/心法写。
func (m *GMService) gmHandlePlayerNeidan(w http.ResponseWriter, r *http.Request) {
	var req gmNeidanRequest
	if !gmOpDecode(w, r, &req) {
		return
	}
	if req.UID == 0 {
		gmOpWriteJSON(w, http.StatusBadRequest, false, "uid 不能为空")
		return
	}
	if req.Value > 0xffffffff {
		gmOpWriteJSON(w, http.StatusBadRequest, false, "value 超出上限 4294967295")
		return
	}

	// 各 op 前置校验（不依赖状态的参数检查）。
	switch req.Op {
	case "neidan_add":
		if req.TypeID == 0 {
			gmOpWriteJSON(w, http.StatusBadRequest, false, "neidan_add 需要 typeId")
			return
		}
		if _, ok := neidancfg.NeidanItem(req.TypeID); !ok {
			gmOpWriteJSON(w, http.StatusBadRequest, false,
				fmt.Sprintf("未知内丹 typeId=%d", req.TypeID))
			return
		}
	case "neidan_remove":
		if req.NeidanID == 0 {
			gmOpWriteJSON(w, http.StatusBadRequest, false, "neidan_remove 需要 neidanId")
			return
		}
	case "set_xinfa_level":
		if req.XinfaID == 0 {
			gmOpWriteJSON(w, http.StatusBadRequest, false, "set_xinfa_level 需要 xinfaId")
			return
		}
		if _, ok := XinfaDefByID(req.XinfaID); !ok {
			gmOpWriteJSON(w, http.StatusBadRequest, false,
				fmt.Sprintf("未知心法 id=%d", req.XinfaID))
			return
		}
		if req.Value == 0 {
			gmOpWriteJSON(w, http.StatusBadRequest, false, "set_xinfa_level value 必须 > 0")
			return
		}
	case "set_xinfa_exp":
		// exp 可为 0（清零），不强制 >0。
	case "set_shengwang":
		// 声望可为 0（清零），不强制 >0。
	default:
		gmOpWriteJSON(w, http.StatusBadRequest, false,
			"未知操作: "+req.Op+"（支持 neidan_add / neidan_remove / set_xinfa_level / set_xinfa_exp / set_shengwang）")
		return
	}

	res, err := m.GmApply(gmApply{
		UID:          req.UID,
		Op:           "neidan_" + req.Op,
		AllowOffline: true, // §5.5：内丹/心法纯状态域，离线可写
		Push:         []string{"profile"},
		Fn: func(_ *Server, _ *PlayerActor, st *PlayerState) error {
			return gmNeidanMutate(st, req, uint32(req.Value))
		},
	})
	m.gmOpRespond(w, res, err, gmNeidanOkDetail(req))
}

// gmNeidanMutate 在状态上执行内丹/心法改动（纯状态，不推帧不落盘）。
func gmNeidanMutate(st *PlayerState, req gmNeidanRequest, val uint32) error {
	switch req.Op {
	case "neidan_add":
		id := gmNextNeidanID(st)
		slot := NeidanSlot{
			ID: id, TypeID: req.TypeID, OwnerID: -1, Pos: 1, Level: 1,
		}
		if cfg, ok := neidancfg.NeidanItem(req.TypeID); ok {
			slot.SType = cfg.SType
		}
		st.NeidanPack = append(st.NeidanPack, slot)
		st.NormalizeNeidan()
		return nil
	case "neidan_remove":
		for i := range st.NeidanPack {
			if st.NeidanPack[i].ID == req.NeidanID {
				st.NeidanPack = append(st.NeidanPack[:i], st.NeidanPack[i+1:]...)
				st.NormalizeNeidan()
				return nil
			}
		}
		return errGmNeidanNotFound
	case "set_xinfa_level":
		if _, ok := XinfaDefByID(req.XinfaID); !ok {
			return errGmBadXinfaID
		}
		if val > uint32(XinfaMaxLevel) {
			val = uint32(XinfaMaxLevel)
		}
		st.normalizeXinfa()
		st.Xinfa.Levels[req.XinfaID] = val
		return nil
	case "set_xinfa_exp":
		st.normalizeXinfa()
		st.Xinfa.Exp = val
		return nil
	case "set_shengwang":
		st.normalizeXinfa()
		if val > XinfaMaxShengWang {
			val = XinfaMaxShengWang
		}
		st.Xinfa.ShengWang = val
		return nil
	}
	return nil
}

// gmNextNeidanID 分配唯一内丹 id（当前最大 +1）。与 handlers.nextNeidanID 同口径。
func gmNextNeidanID(st *PlayerState) uint32 {
	var max uint32
	for _, s := range st.NeidanPack {
		if s.ID > max {
			max = s.ID
		}
	}
	return max + 1
}

// gmNeidanOkDetail 拼成功摘要。
func gmNeidanOkDetail(req gmNeidanRequest) string {
	switch req.Op {
	case "neidan_add":
		return fmt.Sprintf("已加入内丹 typeId=%d", req.TypeID)
	case "neidan_remove":
		return fmt.Sprintf("已移除内丹 id=%d", req.NeidanID)
	case "set_xinfa_level":
		return fmt.Sprintf("已把心法 %d 设级", req.XinfaID)
	case "set_xinfa_exp":
		return fmt.Sprintf("已设心法熟练度 %d", req.Value)
	case "set_shengwang":
		return fmt.Sprintf("已设声望 %d", req.Value)
	}
	return "已完成"
}
