package handlers

import "fs2server"

// shajie_firstblood.go 仅保留 handler 侧调用适配；首杀记录的 JSON 文件读写与
// 进程级互斥已迁到根包 shajie_firstblood_store.go（存储层）。

// claimShajieFirstBlood 尝试认领首杀；返回 true 表示本次是第一个。
func claimShajieFirstBlood(copyName, difficulty string, uid uint32) bool {
	return fs2server.ShajieFirstBloodClaim(copyName, difficulty, uid)
}

// claimTeamFirstBlood 是组队口径的首杀认领，队伍关系由 handler 侧注入，
// 存储层只负责判定记录归属与落盘。
func (f *ShajieFlow) claimTeamFirstBlood(copyName, difficulty string, uid uint32) bool {
	var sameTeam func(owner, claimant uint32) bool
	if f != nil && f.TM != nil {
		sameTeam = func(owner, claimant uint32) bool {
			t1, t2 := f.TM.ByUID(owner), f.TM.ByUID(claimant)
			return t1 != nil && t2 != nil && t1.ID != 0 && t1.ID == t2.ID
		}
	}
	return fs2server.ShajieFirstBloodClaimTeam(copyName, difficulty, uid, sameTeam)
}
