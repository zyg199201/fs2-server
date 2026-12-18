package fs2server

import (
	"errors"
	"fmt"
	"net/http"
)

// gmskill.go —— GM 技能写端点（POST /api/player/skill）。
//
// op：learn（学技能，同 base 旧等级替换）、forget（忘技能，未学报错）、
//     reset（清空全部，危险操作 Danger=true，在线 409 须先下线）。
//
// 规则：
//   - 技能 id 是 7 位整数，末位是等级；同 base（前 6 位）只保留最高档，
//     learn 一个同 base 的新等级会替换旧等级（与 handlers/skill_learn.go 同口径）。
//   - Skills 是纯状态域，离线允许写（§5.5）；在线 Push ["skill","profile"]。
//   - reset 是危险操作（§16.2），在线一律 409，写前自动备份并回显路径。

// errGmSkillNotLearned 忘记未学技能 → 400 客户端错误。
var errGmSkillNotLearned = errors.New("该技能未学习，无法遗忘")

// gmSkillRequest 是 POST /api/player/skill 的请求体。
type gmSkillRequest struct {
	UID     uint32 `json:"uid"`
	Op      string `json:"op"` // learn | forget | reset
	SkillID uint32 `json:"skillId"`
}

// RegisterGmSkillHTTP 把技能端点挂到 mux 上（由 RegisterGmHTTP 间接调用）。
func (m *GMService) RegisterGmSkillHTTP(mux *http.ServeMux) {
	mux.HandleFunc("/api/player/skill", m.gmAuthWrap(m.gmHandlePlayerSkill))
}

// gmHandlePlayerSkill 处理技能 learn/forget/reset。
func (m *GMService) gmHandlePlayerSkill(w http.ResponseWriter, r *http.Request) {
	var req gmSkillRequest
	if !gmOpDecode(w, r, &req) {
		return
	}
	if req.UID == 0 {
		gmOpWriteJSON(w, http.StatusBadRequest, false, "uid 不能为空")
		return
	}
	switch req.Op {
	case "learn", "forget":
		if req.SkillID == 0 {
			gmOpWriteJSON(w, http.StatusBadRequest, false, "skillId 不能为空")
			return
		}
	case "reset":
		// 无需 skillId。
	default:
		gmOpWriteJSON(w, http.StatusBadRequest, false,
			"未知操作: "+req.Op+"（支持 learn / forget / reset）")
		return
	}

	ga := gmApply{
		UID:          req.UID,
		Op:           "skill_" + req.Op,
		AllowOffline: true, // §5.5：技能纯状态域，离线可写
		Push:         []string{"skill", "profile"},
	}
	switch req.Op {
	case "reset":
		ga.Danger = true // §16.2：清空全部技能，在线 409
		ga.Backup = true // 防手滑：清空前备份
		ga.Fn = func(_ *Server, _ *PlayerActor, st *PlayerState) error {
			st.Skills = st.Skills[:0]
			return nil
		}
	case "learn":
		ga.Fn = func(_ *Server, _ *PlayerActor, st *PlayerState) error {
			gmSkillLearn(st, req.SkillID)
			return nil
		}
	case "forget":
		ga.Fn = func(_ *Server, _ *PlayerActor, st *PlayerState) error {
			return gmSkillForget(st, req.SkillID)
		}
	}

	res, err := m.GmApply(ga)
	if err != nil {
		m.gmOpRespond(w, res, err, "")
		return
	}
	var okDetail string
	switch req.Op {
	case "learn":
		okDetail = fmt.Sprintf("已学习技能 %d", req.SkillID)
	case "forget":
		okDetail = fmt.Sprintf("已遗忘技能 %d", req.SkillID)
	case "reset":
		okDetail = "已清空全部技能"
	}
	// reset 是危险操作，单独回显备份路径（gmOpRespond 的 gmOpResult 不含 backup）。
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

// gmSkillBase 取技能 id 的 base（去掉末位等级，前 6 位）。7 位 id 的前 6 位是组。
func gmSkillBase(id uint32) uint32 { return id / 10 }

// gmSkillLearn 学技能：同 base 旧等级替换，去重（与 handlers/skill_learn.go 同口径）。
func gmSkillLearn(st *PlayerState, id uint32) {
	base := gmSkillBase(id)
	skills := make([]uint32, 0, len(st.Skills)+1)
	for _, old := range st.Skills {
		if old == id {
			return // 已学同 id，幂等
		}
		if gmSkillBase(old) == base {
			continue // 同 base 旧等级 → 替换（丢弃）
		}
		skills = append(skills, old)
	}
	skills = append(skills, id)
	st.Skills = skills
}

// gmSkillForget 忘技能：未学返回 errGmSkillNotLearned。
func gmSkillForget(st *PlayerState, id uint32) error {
	for i, s := range st.Skills {
		if s == id {
			st.Skills = append(st.Skills[:i], st.Skills[i+1:]...)
			return nil
		}
	}
	return errGmSkillNotLearned
}
