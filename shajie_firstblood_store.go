package fs2server

import (
	"encoding/json"
	"os"
	"sync"
)

// shajie_firstblood_store.go —— 杀劫副本全服首杀记录的存储层。
// 小文件持久化：服务端运行目录 shajie_firstblood.json；key = 副本名|难度 → uid。
// 并发安全：进程内互斥 + 先读后写；文件缺失视为空表。
// handlers 只调用这里导出的 Claim 接口，不再直接做文件读写。

const defaultShajieFirstBloodFile = "shajie_firstblood.json"

// 可在包内测试中替换为临时文件路径，生产默认保持运行目录 shajie_firstblood.json。
var shajieFirstBloodFile = defaultShajieFirstBloodFile
var shajieFirstBloodMu sync.Mutex

// ShajieFirstBloodClaim 尝试认领首杀；返回 true 表示本次是第一个。
func ShajieFirstBloodClaim(copyName, difficulty string, uid uint32) bool {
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

// ShajieFirstBloodClaimTeam 组队口径的首杀认领：
//   - 全服还没有记录：记下本次触发者，返回 true；
//   - 记录属于触发者本人，或 sameTeam(owner, claimant) 判定同队：返回 true，
//     这样后结算的队友也能拿到「服务器首杀」成就；
//   - 记录属于其他队伍：返回 false。
func ShajieFirstBloodClaimTeam(copyName, difficulty string, uid uint32, sameTeam func(owner, claimant uint32) bool) bool {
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
		if sameTeam != nil && sameTeam(owner, uid) {
			return true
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
