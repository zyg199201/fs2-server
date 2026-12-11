package fs2server

import (
	"net/http"
	"sort"
)

// gmonline.go —— 在线玩家列表（GET /api/online）。
//
// 只读标量字段：uid/名字/等级/场景/HP/战斗状态。不投 actor 快照——页面每 3 秒
// 刷一次，若每个角色都投一条消息会把 actor 队列压满。标量字段并发读最坏是读到
// 稍旧的值，不会触发 fatal error（那是 map/slice 才有的事）。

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
func (s *Server) GmOnlinePlayers() []GmOnlinePlayer {
	out := []GmOnlinePlayer{}
	s.RangePlayers(func(uid uint32, st *PlayerState) {
		if s.lookupSession(uid) == nil {
			return
		}
		out = append(out, GmOnlinePlayer{
			UID:      uid,
			Name:     st.Name,
			Level:    st.Level,
			Scene:    st.SceneID,
			HP:       st.HP,
			HPMax:    st.HPMax,
			InBattle: s.IsInBattle(uid),
		})
	})
	sort.Slice(out, func(i, j int) bool { return out[i].UID < out[j].UID })
	return out
}

// gmHandleOnline GET /api/online
func (s *Server) gmHandleOnline(w http.ResponseWriter, r *http.Request) {
	gmWriteJSON(w, http.StatusOK, s.GmOnlinePlayers())
}
