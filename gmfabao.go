package fs2server

import (
	"errors"
	"fmt"
	fabaocfg "fs2server/internal/fabao"
	"net/http"
)

// gmfabao.go —— GM 法宝写端点（POST /api/player/fabao）。
//
// op：grant_all（发全部配置法宝，幂等）、grant_one（发指定 typeid，幂等）、
//     set_grade（设指定法宝等级）。
//
// 关键约束：客户端 1098 把 fabao_id 同时当实例 id 与配置 iTypeid，所以实例
// FabaoID 必须 == TypeID，同一 TypeID 只保留一件（按 typeid 去重）。
// grant 幂等：已拥有的 typeid 跳过，不重复发。
// 法宝是纯状态域，离线允许写（§5.5）；在线 Push ["fabao"]。

// errGmFabaoNotFound set_grade 指定的法宝玩家没有 → 400。
var errGmFabaoNotFound = errors.New("玩家没有该法宝，无法设定等级")

// gmFabaoRequest 是 POST /api/player/fabao 的请求体。
type gmFabaoRequest struct {
	UID    uint32 `json:"uid"`
	Op     string `json:"op"` // grant_all | grant_one | set_grade
	TypeID uint32 `json:"typeId"`
	Value  uint64 `json:"value"` // set_grade 的等级
}

// RegisterGmFabaoHTTP 把法宝端点挂到 mux 上（由 RegisterGmHTTP 间接调用）。
func (m *GMService) RegisterGmFabaoHTTP(mux *http.ServeMux) {
	mux.HandleFunc("/api/player/fabao", m.gmAuthWrap(m.gmHandlePlayerFabao))
}

// gmHandlePlayerFabao 处理法宝 grant/set_grade。
func (m *GMService) gmHandlePlayerFabao(w http.ResponseWriter, r *http.Request) {
	var req gmFabaoRequest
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
	val := uint32(req.Value)

	switch req.Op {
	case "grant_one":
		if req.TypeID == 0 {
			gmOpWriteJSON(w, http.StatusBadRequest, false, "grant_one 需要 typeId")
			return
		}
		if _, ok := fabaocfg.FabaoConfigByTypeID(req.TypeID); !ok {
			gmOpWriteJSON(w, http.StatusBadRequest, false,
				fmt.Sprintf("未知法宝 typeId=%d", req.TypeID))
			return
		}
	case "set_grade":
		if req.TypeID == 0 {
			gmOpWriteJSON(w, http.StatusBadRequest, false, "set_grade 需要 typeId")
			return
		}
		if val == 0 {
			gmOpWriteJSON(w, http.StatusBadRequest, false, "set_grade value 必须 > 0")
			return
		}
		if max := FabaoMaxGrade(); max > 0 && val > max {
			gmOpWriteJSON(w, http.StatusBadRequest, false,
				fmt.Sprintf("set_grade 上限 %d", max))
			return
		}
	case "grant_all":
		// 无需 typeId。
	default:
		gmOpWriteJSON(w, http.StatusBadRequest, false,
			"未知操作: "+req.Op+"（支持 grant_all / grant_one / set_grade）")
		return
	}

	res, err := m.GmApply(gmApply{
		UID:          req.UID,
		Op:           "fabao_" + req.Op,
		AllowOffline: true, // §5.5：法宝纯状态域，离线可写
		Push:         []string{"fabao"},
		Fn: func(_ *Server, _ *PlayerActor, st *PlayerState) error {
			return gmFabaoMutate(st, req, val)
		},
	})
	var okDetail string
	switch req.Op {
	case "grant_all":
		okDetail = "已发放全部法宝（已拥有的跳过）"
	case "grant_one":
		okDetail = fmt.Sprintf("已发放法宝 typeId=%d", req.TypeID)
	case "set_grade":
		okDetail = fmt.Sprintf("已把法宝 %d 设为 %d 级", req.TypeID, val)
	}
	m.gmOpRespond(w, res, err, okDetail)
}

// gmFabaoMutate 在状态上执行法宝改动（纯状态，不推帧不落盘）。
func gmFabaoMutate(st *PlayerState, req gmFabaoRequest, val uint32) error {
	switch req.Op {
	case "grant_all":
		gmFabaoGrantAll(st)
		return nil
	case "grant_one":
		gmFabaoGrantOne(st, req.TypeID)
		return nil
	case "set_grade":
		for i := range st.FabaoList {
			if st.FabaoList[i].FabaoID == req.TypeID {
				st.FabaoList[i].Grade = val
				st.FabaoList[i].Exp = 0
				return nil
			}
		}
		return errGmFabaoNotFound
	}
	return nil
}

// gmFabaoGrantOne 发一件法宝（幂等：已拥有同 typeid 跳过）。
func gmFabaoGrantOne(st *PlayerState, typeID uint32) {
	for _, f := range st.FabaoList {
		if f.TypeID == typeID {
			return
		}
	}
	cfg, _ := fabaocfg.FabaoConfigByTypeID(typeID)
	f := NewFabaoInstance(typeID)
	f.FabaoID = typeID
	f.Name = cfg.Name
	f.Jingjie = gmFabaoJingjie(st)
	pos := int32(0)
	for _, x := range st.FabaoList {
		if x.Pos > pos {
			pos = x.Pos
		}
	}
	f.Pos = pos + 1
	f.Fazhen = []FazhenSlot{NewFazhenSlot(1), NewFazhenSlot(2), NewFazhenSlot(3)}
	st.FabaoList = append(st.FabaoList, f)
	if st.FightFabaoID == 0 {
		st.FightFabaoID = f.FabaoID
	}
}

// gmFabaoGrantAll 发全部配置法宝（幂等：已拥有跳过）。与 gift.EnsureFabaoGrant 同口径。
func gmFabaoGrantAll(st *PlayerState) {
	for _, cfg := range fabaocfg.FabaoConfigs() {
		gmFabaoGrantOne(st, cfg.TypeID)
	}
}

// gmFabaoJingjie 取角色境界（法宝境界对齐角色），0 时兜底 1。
func gmFabaoJingjie(st *PlayerState) uint32 {
	if st.JIngjie == 0 {
		return 1
	}
	return st.JIngjie
}
