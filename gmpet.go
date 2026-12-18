package fs2server

import (
	"errors"
	"fmt"
	summonpkg "fs2server/internal/summon"
	"net/http"
)

// errGmNoSummon 灵兽不存在（客户端传了无效 summonId）→ 400 客户端错误。
var errGmNoSummon = errors.New("灵兽不存在（summonId 无效）")

// gmpet.go —— GM 灵兽写端点（POST /api/player/pet）。
//
// op：set_level（设等级）、set_jingjie（设境界→跳到该境界起始级）、
//     set_grow（设品质档 1..4）、add_exp（加经验连升）、grant（发一只新灵兽）。
//
// 规则（§5.5）：
//   - 灵兽是纯状态域，离线允许写；在线走 GmApply 进 actor。
//   - 等级/境界/经验改动后必须 ApplySummonGrowth 重算派生字段（属性/形象/境界），
//     否则面板数值与等级不一致。
//   - 境界由等级派生（SummonJingjieByGrade），不能直接写：set_jingjie 实际是
//     把等级跳到该境界的起始级（SummonGradeByJingjie），再 ApplySummonGrowth
//     派生出目标境界。
//   - grant 用 summonpkg.SummonProp(typeID) 校验 typeid 合法（配置里存在的灵兽），分配唯一
//     SummonID（当前最大 +1）。

// gmPetRequest 是 POST /api/player/pet 的请求体。
type gmPetRequest struct {
	UID      uint32 `json:"uid"`
	SummonID uint32 `json:"summonId"` // grant 时可省（发新宠）；其余 op 必填
	Op       string `json:"op"`
	Value    uint64 `json:"value"`  // 等级/境界/品质/经验
	TypeID   uint32 `json:"typeId"` // grant 用
}

// RegisterGmPetHTTP 把灵兽端点挂到 mux 上（由 RegisterGmHTTP 间接调用）。
func (m *GMService) RegisterGmPetHTTP(mux *http.ServeMux) {
	mux.HandleFunc("/api/player/pet", m.gmAuthWrap(m.gmHandlePlayerPet))
}

// gmHandlePlayerPet 处理灵兽写，统一走 GmApply（守卫 / 审计）。
func (m *GMService) gmHandlePlayerPet(w http.ResponseWriter, r *http.Request) {
	var req gmPetRequest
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

	// 各 op 的前置校验（不依赖状态的参数检查）。
	switch req.Op {
	case "set_level":
		if val == 0 || val > summonpkg.SummonGradeMax {
			gmOpWriteJSON(w, http.StatusBadRequest, false,
				fmt.Sprintf("set_level 取值 1..%d", summonpkg.SummonGradeMax))
			return
		}
	case "set_jingjie":
		if val == 0 || val > 5 {
			gmOpWriteJSON(w, http.StatusBadRequest, false, "set_jingjie 取值 1..5")
			return
		}
	case "set_grow":
		if val == 0 || val > 4 {
			gmOpWriteJSON(w, http.StatusBadRequest, false, "set_grow 取值 1..4")
			return
		}
	case "add_exp":
		if val == 0 {
			gmOpWriteJSON(w, http.StatusBadRequest, false, "add_exp value 必须 > 0")
			return
		}
	case "grant":
		if req.TypeID == 0 {
			gmOpWriteJSON(w, http.StatusBadRequest, false, "grant 需要 typeId")
			return
		}
		if summonpkg.SummonProp(req.TypeID).Resid == 0 {
			gmOpWriteJSON(w, http.StatusBadRequest, false,
				fmt.Sprintf("未知灵兽 typeId=%d", req.TypeID))
			return
		}
	default:
		gmOpWriteJSON(w, http.StatusBadRequest, false,
			"未知操作: "+req.Op+"（支持 set_level / set_jingjie / set_grow / add_exp / grant）")
		return
	}

	// grant 不需要 summonId；其余 op 需要。
	if req.Op != "grant" && req.SummonID == 0 {
		gmOpWriteJSON(w, http.StatusBadRequest, false, "summonId 不能为空（grant 除外）")
		return
	}

	res, err := m.GmApply(gmApply{
		UID:          req.UID,
		Op:           "pet_" + req.Op,
		AllowOffline: true, // §5.5：灵兽纯状态域，离线可写
		Push:         []string{"pet"},
		Fn: func(_ *Server, _ *PlayerActor, st *PlayerState) error {
			return gmPetMutate(st, req, val)
		},
	})
	okDetail := gmPetOkDetail(req, val)
	m.gmOpRespond(w, res, err, okDetail)
}

// gmPetMutate 在状态上执行灵兽改动（纯状态，不推帧不落盘）。
func gmPetMutate(st *PlayerState, req gmPetRequest, val uint32) error {
	// grant：发新灵兽。
	if req.Op == "grant" {
		id := gmNextSummonID(st)
		st.Summons = append(st.Summons, NewSummonInstance(id, req.TypeID))
		// 第一只灵兽自动设为出战（与 newuid 口径一致），避免出战位空。
		if st.FightSummonID == 0 {
			st.FightSummonID = id
		}
		return nil
	}

	su := findSummonByID(st, req.SummonID)
	if su == nil {
		return errGmNoSummon
	}
	switch req.Op {
	case "set_level":
		su.Grade = val
		su.Exp = 0
		ApplySummonGrowth(su)
	case "set_jingjie":
		// 境界由等级派生：跳到该境界起始级再重算，境界自然吻合。
		su.Grade = SummonGradeByJingjie(val)
		su.Exp = 0
		ApplySummonGrowth(su)
	case "set_grow":
		su.Grow = val
	case "add_exp":
		SummonGainExp(su, val)
	}
	return nil
}

// gmNextSummonID 分配唯一灵兽实例 id（当前最大 +1）。与 handlers.nextSummonID
// 同口径，但本函数在 fs2server 包内（handlers 不能被反向 import）。
func gmNextSummonID(st *PlayerState) uint32 {
	var max uint32
	for _, s := range st.Summons {
		if s.SummonID > max {
			max = s.SummonID
		}
	}
	return max + 1
}

// gmPetOkDetail 拼成功摘要。
func gmPetOkDetail(req gmPetRequest, val uint32) string {
	switch req.Op {
	case "set_level":
		return fmt.Sprintf("已把灵兽设为 %d 级", val)
	case "set_jingjie":
		return fmt.Sprintf("已把灵兽设为境界 %d", val)
	case "set_grow":
		return fmt.Sprintf("已把灵兽品质档设为 %d", val)
	case "add_exp":
		return fmt.Sprintf("已给灵兽加经验 %d", val)
	case "grant":
		return fmt.Sprintf("已发放灵兽 typeId=%d", req.TypeID)
	}
	return "已完成"
}
