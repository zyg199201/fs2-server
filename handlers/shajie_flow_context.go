package handlers

// shajie_flow_context.go —— 登录与队伍上下文下发（由 shajie_flow.go 拆分，仅文件组织调整，语义不变）。

import (
	"log"

	"fs2server"
)

// setLoginContext / takeLoginContext 只在 flow.mu 下交换登录两阶段快照。
func (f *ShajieFlow) setLoginContext(uid uint32, ctx shajieLoginCtx) {
	if f == nil {
		return
	}
	f.mu.Lock()
	if f.loginCtx == nil {
		f.loginCtx = map[uint32]shajieLoginCtx{}
	}
	f.loginCtx[uid] = ctx
	f.mu.Unlock()
}

func (f *ShajieFlow) takeLoginContext(uid uint32) (shajieLoginCtx, bool) {
	if f == nil {
		return shajieLoginCtx{}, false
	}
	f.mu.Lock()
	ctx, ok := f.loginCtx[uid]
	delete(f.loginCtx, uid)
	f.mu.Unlock()
	return ctx, ok
}

// RestoreFromLogin 是登录 **Pre** 阶段：恢复内存/任务状态并决定 stub 抑制。
// 648/647/649/650 不在这里发（客户端 300/472 之前会丢），留给 CompleteLoginRestore。
// 不再因为 InitPos 与存档 SceneID 不一致就放弃恢复：进本落盘早于异步 EnterScene
// 的几十毫秒窗口内断线也要能恢复；sceneMatched 只交给 Post 决定是否补临时出口。
func (f *ShajieFlow) RestoreFromLogin(st *fs2server.PlayerState) (bool, bool) {
	if f == nil || st == nil || st.ShajieCopyName == "" {
		return false, false
	}
	cp := f.Data.CopyByName(st.ShajieCopyName)
	if cp == nil {
		log.Printf("shajie_flow: 重登跳过 uid=%d，存档副本名 %q 无权威主表", st.UID, st.ShajieCopyName)
		return false, false
	}
	if st.ShajieDifficulty == "" {
		log.Printf("shajie_flow: 重登跳过 uid=%d，存档 %q 缺 difficulty（旧档/脏档）", st.UID, st.ShajieCopyName)
		return false, false
	}
	if !f.restoreActive(st.UID, st.ShajieCopyName, st.ShajieStep, st.ShajieDifficulty, st.QuestID, false) {
		return false, false
	}
	// QuestAdd 会把 q.ID 写回 PlayerState.QuestID；之后再落盘，避免磁盘短暂旧值。
	f.ResendCurrentQuest(st.UID)
	f.persistState(st.UID)
	hasTeam := f.TM != nil && f.TM.ByUID(st.UID) != nil
	sceneMatched := len(cp.InitPos) >= 3 && cp.InitPos[0] == st.SceneID
	f.setLoginContext(st.UID, shajieLoginCtx{
		restored: true, hasTeam: hasTeam, sceneMatched: sceneMatched,
		copyName: st.ShajieCopyName, step: st.ShajieStep,
	})
	return true, hasTeam
}

// CompleteLoginRestore 是登录 **Post** 阶段：capsule 300/472 之后补发队伍副本
// 上下文；队伍已散、场景不匹配或 Pre 失败时返回 false，调用方补临时离开 NPC。
func (f *ShajieFlow) CompleteLoginRestore(st *fs2server.PlayerState) bool {
	if f == nil || st == nil || st.ShajieCopyName == "" {
		return false
	}
	ctx, ok := f.takeLoginContext(st.UID)
	if ok && ctx.restored && ctx.hasTeam && ctx.sceneMatched {
		return f.resendGroupContext(st.UID, ctx.copyName, ctx.step)
	}
	// Pre 没成功也要让 658/临时入口找得到主表 ExitPos。
	f.SeedActiveForExit(st.UID, st.ShajieCopyName)
	return false
}

// resendGroupContext 给重登者本人补发 648（带 copy_name）与 647/649/650。
// 服务端 TeamManager 内存里队伍仍在时，客户端才能重新显示杀劫团面板的“离开副本”按钮。
func (f *ShajieFlow) resendGroupContext(uid uint32, copyName string, step int32) bool {
	if f == nil || f.Cfg == nil || f.TM == nil || f.TM.World == nil || f.Data == nil {
		return false
	}
	team := f.TM.ByUID(uid)
	if team == nil {
		return false
	}
	a := f.TM.World.ByUID(uid)
	if a == nil || a.State == nil {
		return false
	}
	if err := SendGroupInfoWithCopy(a, f.Cfg, f.TM, team.ID, copyName); err != nil {
		log.Printf("shajie_flow: 重登 648 发送失败 uid=%d: %v", uid, err)
	}
	if err := SendGroupUpdateEnergyWithData(a, f.Cfg, f.Data, copyName); err != nil {
		log.Printf("shajie_flow: 重登 647 发送失败 uid=%d: %v", uid, err)
	}
	cp := f.Data.CopyByName(copyName)
	if step > 0 && cp != nil && cp.HasStep(step) {
		if err := SendGroupUpdateTaskDescWithData(a, f.Cfg, f.Data, copyName, step); err != nil {
			log.Printf("shajie_flow: 重登 649 发送失败 uid=%d: %v", uid, err)
		}
	} else {
		// step=0 是主表全通后的合法状态：仍要给“可点击离开”提示。
		if err := SendGroupUpdateTaskDescWithValues(a, f.Cfg, "副本已完成，可点击离开", 1); err != nil {
			log.Printf("shajie_flow: 重登 649(全通) 发送失败 uid=%d: %v", uid, err)
		}
	}
	if err := SendGroupUpdateTimeWithData(a, f.Cfg, f.Data, copyName); err != nil {
		log.Printf("shajie_flow: 重登 650 发送失败 uid=%d: %v", uid, err)
	}
	return true
}
