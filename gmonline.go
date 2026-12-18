package fs2server

import (
	"net/http"
	"sort"
)

// gmonline.go —— 在线玩家列表（GET /api/online）。
//
// 只读标量字段：uid/名字/等级/场景/HP/战斗状态。不投 actor 快照——页面每 3 秒
// 刷一次，若每个角色都投一条消息会把 actor 队列压满。
//
// 这是**已知数据竞争**，靠"这些字段登录后基本不再变"规避：Go 内存模型下并发读写
// string 头（指针+长度两个机器字）是未定义行为，不是"最坏读到旧值"。整型在 64 位
// 平台上读写是原子的，Name 只在登录/改名时写。要彻底消除竞争得让 actor 维护一份
// 只读摘要（成本更大，留待需要时做）。新加字段前先确认是否符合"登录后不变"。

// GmOnlinePlayer 是在线列表的一行。
type GmOnlinePlayer struct {
	UID      uint32 `json:"uid"`
	Name     string `json:"name"`
	Level    uint32 `json:"level"`
	Scene    int32  `json:"scene"`
	HP       uint32 `json:"hp"`
	HPMax    uint32 `json:"hpMax"`
	InBattle bool   `json:"inBattle"`
}

// GmOnlinePlayers 返回当前在线角色（按 uid 升序，空时返回空切片而非 nil）。
func (m *GMService) GmOnlinePlayers() []GmOnlinePlayer {
	out := []GmOnlinePlayer{}
	m.RangePlayers(func(uid uint32, st *PlayerState) {
		if m.lookupSession(uid) == nil {
			return
		}
		out = append(out, GmOnlinePlayer{
			UID:      uid,
			Name:     st.Name,
			Level:    st.Level,
			Scene:    st.SceneID,
			HP:       st.HP,
			HPMax:    st.HPMax,
			InBattle: m.IsInBattle(uid),
		})
	})
	sort.Slice(out, func(i, j int) bool { return out[i].UID < out[j].UID })
	return out
}

// gmHandleOnline GET /api/online
func (m *GMService) gmHandleOnline(w http.ResponseWriter, r *http.Request) {
	gmWriteJSON(w, http.StatusOK, m.GmOnlinePlayers())
}
