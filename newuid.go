package fs2server

import (
	"log"
	"sort"
	"strconv"
	"sync"
)

// newuid.go —— pid=66 真建号（Python stub_login.py:8251-8281 移植）。

// uidAllocMu 串行化 UID 分配（多连接并发建号时避免撞号）。
var uidAllocMu sync.Mutex

// nextUID 取当前 players 表里最大 UID + 1。
func (s *Server) nextUID() uint32 {
	var max uint32 = 100002 // Python 老库已有 100001/100002，新号从 100003 起
	for uid := range s.Players {
		if uid > max {
			max = uid
		}
	}
	return max + 1
}

// NewCharacter 按 icon+name 建一个新角色并落盘，返回新 UID。
// 对齐 Python stub_login.py:8251-8276 的字段：
//
//	level=60 / hp_max=12800 / mp_max=6400 / attack=307 / defence=183
//	jingjie=3 / exp_next=3700 / cash=9999 / scene=1002 / pos=(483,330)
func (s *Server) NewCharacter(ums string, icon int32, name string) (uint32, error) {
	uidAllocMu.Lock()
	defer uidAllocMu.Unlock()

	data, err := LoadSkillData()
	if err != nil {
		return 0, err
	}
	school := SchoolOfIcon(icon)
	skills := SkillsForSchool(data, school, 60)
	sk := make([]uint32, 0, len(skills))
	for _, sid := range skills {
		if n, err := strconv.ParseUint(sid, 10, 32); err == nil {
			sk = append(sk, uint32(n))
		}
	}
	sort.Slice(sk, func(i, j int) bool { return sk[i] < sk[j] })

	uid := s.nextUID()
	st := &PlayerState{
		UID: uid, UMS: ums, Name: name, ServerID: s.serverID(nil),
		Icon: icon, Level: 60, JIngjie: 3, School: school,
		HP: 12800, HPMax: 12800, MP: 6400, MPMax: 6400,
		ExpNext: 3700, Cash: 9999,
		SceneID: 1002, PosX: 483, PosY: 330,
		Skills: sk,
		Attrs: map[string]uint64{
			"iAttack": 307, "iDefence": 183, "iSpeed": 10, "iMingzhong": 10,
			// iQiangfeng（强风）：重明系 8 个技能公式全部引用 #k(iQiangfeng)
			// （skills_data.json 141010-141080）。客户端权威表
			// info_skill_config.lua.dec 里没有该属性的基础值与成长曲线，
			// 基础值按本轮用户拍板口径取 982（与守卫测试 fixture 同源），
			// 风怒 141070 的「强风增加 500/1000/1500/2000×层数」在此之上叠加。
			"iQiangfeng": 982,
		},
	}
	st.Normalize()
	dir := "players"
	if s.Cfg != nil && s.Cfg.PlayersDir != "" {
		dir = s.Cfg.PlayersDir
	}
	if err := SavePlayer(dir, uid, st); err != nil {
		return 0, err
	}
	s.mu.Lock()
	s.Players[uid] = st
	s.mu.Unlock()
	log.Printf("new_uid: 建角色 %q uid=%d icon=%d school=%d 技能%d组", name, uid, icon, school, len(sk))
	return uid, nil
}
