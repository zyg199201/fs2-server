package fs2server

// FixStaleShajieScene 修复“存档角色停在杀劫副本地图、但没有副本身份”的脏档。
//
// 典型来源：
//   - 旧版本存档（进入副本时还没写 ShajieCopyName/Step/Difficulty）；
//   - 进本落盘与切场景之间的极短崩溃窗口留下半截状态；
//   - 外部工具把角色坐标直接改到副本地图。
//
// 这类档无法走正常恢复（缺 copyName 就拿不到任务链/关卡/ExitPos），
// 重登后玩家会卡在副本地图，既没有杀劫任务，也没有“离开副本”按钮。
// 因此按权威主表的 InitPos 反查副本，直接送回该副本 ExitPos 并落盘。
//
// 只在 ShajieCopyName 为空时生效：正常副本中的玩家由 ShajieLoginRestore
// 走恢复/临时出口流程，不会被本函数误送回城。
//
// save 为落盘回调（nil 时只改内存）。返回 true 表示坐标已修正，
// 调用方必须在 spawnActor/World.JoinScene 之前调用，避免场景登记不一致。
func FixStaleShajieScene(st *PlayerState, data *ShajieDataFile, save func(*PlayerState) error) bool {
	if st == nil || data == nil || st.ShajieCopyName != "" {
		return false
	}
	var cp *ShajieCopy
	for _, c := range data.Copies {
		if len(c.InitPos) == 0 || c.InitPos[0] != st.SceneID {
			continue
		}
		cp = c
		break
	}
	if cp == nil || len(cp.ExitPos) != 3 {
		return false
	}
	st.SceneID = cp.ExitPos[0]
	st.PosX = cp.ExitPos[1]
	st.PosY = cp.ExitPos[2]
	if save != nil {
		_ = save(st) // 落盘失败不回滚内存：至少本次登录不会卡在副本
	}
	return true
}
