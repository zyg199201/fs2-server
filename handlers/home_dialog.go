package handlers

// home_dialog.go —— 家园对话与辅助（由 home.go 拆分，仅文件组织调整，语义不变）。

import (
	proto "fs2server/internal/protocol"
	"time"

	"fs2server"
)

// homeSendSummonDlg 发送 1174 灵兽训练面板数据（7 值）。
func homeSendSummonDlg(a *fs2server.PlayerActor, cfg *proto.RpcConfig, st *fs2server.PlayerState, buildingID uint32) {
	research, summonID, hourExp, hourLingqi, awardType, growthRate, ok := st.HomeSummonTrainInfo(buildingID)
	if !ok {
		return
	}
	if summonID == 0 && len(st.Summons) > 0 {
		summonID = st.Summons[0].SummonID
	}
	homeSend(a, cfg, fnClientPopSummonDlg, []interface{}{
		int32(buildingID), research, int32(summonID), int32(hourExp),
		int32(hourLingqi), awardType, growthRate,
	})
}

// homeSendSummonProgress 训练结算后刷新灵兽经验：升级走 406 全量，否则 403。
func homeSendSummonProgress(a *fs2server.PlayerActor, cfg *proto.RpcConfig, st *fs2server.PlayerState, summonID uint32, levelUp bool) {
	for i := range st.Summons {
		s := &st.Summons[i]
		if s.SummonID != summonID {
			continue
		}
		if levelUp {
			homeSend(a, cfg, "rpc_client_summon_info", fs2server.BuildSummonInfoValuesWith(st, s))
		} else {
			homeSend(a, cfg, "rpc_client_summon_exp", []interface{}{int32(s.SummonID), int32(s.Exp)})
		}
		return
	}
}

// homeSendSummonQinmi 训练结算后刷新亲密度（418 = id + int32 数组）。
func homeSendSummonQinmi(a *fs2server.PlayerActor, cfg *proto.RpcConfig, st *fs2server.PlayerState, summonID uint32) {
	for i := range st.Summons {
		s := &st.Summons[i]
		if s.SummonID == summonID {
			homeSend(a, cfg, "rpc_client_summon_qinmi_info", []interface{}{
				int32(s.SummonID), []interface{}{int32(s.Qinmi)},
			})
			return
		}
	}
}

// homeSummonXiulianOpt 处理 1202：开始/切换灵兽训练。
func homeSummonXiulianOpt(a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) {
	const op = fnServerHomeSummonXiulian
	st := a.State
	id, ok := guardInt32(a, op, args, 0, 1, 2147483647)
	if !ok {
		return
	}
	summonID, ok := guardInt32(a, op, args, 1, 1, 2147483647)
	if !ok {
		return
	}
	awardType, ok := guardInt32(a, op, args, 2, 1, 2)
	if !ok {
		return
	}
	now := time.Now().Unix()
	st.SettleHome(now)
	if msg := st.HomeStartSummonTrain(uint32(id), uint32(summonID), awardType, now); msg != "" {
		SendSystemTip(a, cfg, msg)
		return
	}
	homeSend(a, cfg, fnClientHomeResearchs, []interface{}{homeResearchRows(st, now)})
	homeSendSummonProgress(a, cfg, st, uint32(summonID), false)
	homeSendSummonDlg(a, cfg, st, uint32(id))
	SaveAfter(a)
}

// homeStopSummonXiulianOpt 处理 1201：停止灵兽训练。
func homeStopSummonXiulianOpt(a *fs2server.PlayerActor, args []interface{}, cfg *proto.RpcConfig) {
	st := a.State
	id, ok := guardInt32(a, fnServerHomeStopSummonXiulian, args, 0, 1, 2147483647)
	if !ok {
		return
	}
	now := time.Now().Unix()
	st.SettleHome(now)
	st.HomeStopSummonTrain(uint32(id))
	homeSend(a, cfg, fnClientHomeResearchs, []interface{}{homeResearchRows(st, now)})
	homeSendSummonDlg(a, cfg, st, uint32(id))
	SaveAfter(a)
}

// homePushSettleChanges 把一次结算的变化转成客户端刷新包。
func homePushSettleChanges(a *fs2server.PlayerActor, cfg *proto.RpcConfig, st *fs2server.PlayerState, changes []fs2server.HomeChange, now int64) {
	refreshedYaoPu := false
	for _, ch := range changes {
		switch ch.Kind {
		case fs2server.HomeTaskBuild:
			if b := st.HomeBuildingByID(ch.BuildingID); b != nil {
				homeSend(a, cfg, fnClientDestroyBuilding, []interface{}{int32(b.ID)})
				homeSend(a, cfg, fnClientLayBuilding, []interface{}{
					int32(b.ID), homeLayoutMap(b), b.State, fs2server.HomeConstructName(b.Type),
				})
			}
			// 建筑状态从建造中变为已建成，必须整表刷新 home_data：
			// 只在场景里重建 1180 模型时，已打开的建造进度面板不会关闭，
			// 表现为“加速成功但一直显示正在建造”。
			homeSend(a, cfg, fnClientHomeBuildings, []interface{}{homeBuildingRows(st)})
		case fs2server.HomeTaskResearch:
			homeSend(a, cfg, fnClientHomeDeleteResear, []interface{}{int32(ch.BuildingID), ch.Research})
			homeSend(a, cfg, fnClientHomeScienceInfo, []interface{}{homeLearnedList(st)})
			homeSend(a, cfg, fnClientHomeYaopuInfo, []interface{}{homeCountsValues(st)})
			refreshedYaoPu = true
		case fs2server.HomeTaskBreed:
			if !refreshedYaoPu {
				homeSend(a, cfg, fnClientHomeYaopuInfo, []interface{}{homeCountsValues(st)})
				refreshedYaoPu = true
			}
		case "plant_ripe":
			homeSend(a, cfg, fnClientHomeButtonTips, []interface{}{"灵物成熟"})
		case "fabao_exp", "fabao_stop":
			homeSendFabaoIProp(a, cfg, st, ch.TargetID)
		case "summon_exp":
			homeSendSummonProgress(a, cfg, st, ch.TargetID, ch.LevelUp)
		case "summon_qinmi":
			homeSendSummonQinmi(a, cfg, st, ch.TargetID)
		case "summon_stop":
			homeSendSummonProgress(a, cfg, st, ch.TargetID, false)
		}
	}
	homeSend(a, cfg, fnClientHomeResearchs, []interface{}{homeResearchRows(st, now)})
	homePushCore(a, cfg, st)
}

func homeCountsValues(st *fs2server.PlayerState) []interface{} {
	b, l, total, cap := st.HomeCounts()
	return []interface{}{b, l, total, cap}
}

// ---- 小工具 ----

func homeMapInt(m map[string]interface{}, key string) int32 {
	v, ok := m[key]
	if !ok {
		return 0
	}
	switch n := v.(type) {
	case int32:
		return n
	case int64:
		return int32(n)
	case uint32:
		return int32(n)
	case float64:
		return int32(n)
	}
	return 0
}
