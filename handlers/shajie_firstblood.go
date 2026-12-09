package handlers

import (
	"encoding/json"
	"os"
	"sync"
)

// shajie_firstblood.go —— 杀劫副本全服首杀记录（如 90005「服务器首杀：神话东海」）。
// 小文件持久化：服务端根目录 shajie_firstblood.json；key = 副本名|难度 → uid。
// 并发安全：进程内互斥 + 先读后写；文件缺失视为空表。

const shajieFirstBloodFile = "shajie_firstblood.json"

var shajieFirstBloodMu sync.Mutex

// claimShajieFirstBlood 尝试认领首杀；返回 true 表示本次是第一个。
func claimShajieFirstBlood(copyName, difficulty string, uid uint32) bool {
	if copyName == "" || difficulty == "" || uid == 0 {
		return false
	}
	shajieFirstBloodMu.Lock()
	defer shajieFirstBloodMu.Unlock()
	m := loadShajieFirstBlood()
	key := copyName + "|" + difficulty
	if _, ok := m[key]; ok {
		return false
	}
	m[key] = uid
	saveShajieFirstBlood(m)
	return true
}

// claimTeamFirstBlood 是组队口径的首杀认领：
//   - 全服还没有记录：记下本次触发者，返回 true；
//   - 记录属于同一支队伍（含触发者自己）：视为同一次首杀，返回 true，
//     这样后结算的队友也能拿到「服务器首杀」成就；
//   - 记录属于其他队伍：返回 false。
func (f *ShajieFlow) claimTeamFirstBlood(copyName, difficulty string, uid uint32) bool {
	if copyName == "" || difficulty == "" || uid == 0 {
		return false
	}
	shajieFirstBloodMu.Lock()
	defer shajieFirstBloodMu.Unlock()
	m := loadShajieFirstBlood()
	key := copyName + "|" + difficulty
	if owner, ok := m[key]; ok {
		if owner == uid {
			return true
		}
		if f != nil && f.TM != nil {
			t1, t2 := f.TM.ByUID(owner), f.TM.ByUID(uid)
			if t1 != nil && t2 != nil && t1.ID != 0 && t1.ID == t2.ID {
				return true
			}
		}
		return false
	}
	m[key] = uid
	saveShajieFirstBlood(m)
	return true
}

func loadShajieFirstBlood() map[string]uint32 {
	m := map[string]uint32{}
	raw, err := os.ReadFile(shajieFirstBloodFile)
	if err != nil {
		return m
	}
	_ = json.Unmarshal(raw, &m)
	return m
}

func saveShajieFirstBlood(m map[string]uint32) {
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(shajieFirstBloodFile, raw, 0o644)
}
