package fs2server

// home_scan.go —— 家园在线定时补偿扫描器。
//
// 惰性结算是权威（登录/交互时补齐），扫描器只负责“发现已完成并主动推送”：
//   - 每 interval 秒取 World.AllOnline() 快照；
//   - 向每个在线 actor 的 In 通道投递 HomeScanMsg（不跨 goroutine 读 State）；
//   - actor 内结算后只推送实际发生的完成项，无变化不发包。

import (
	"log"
	"time"

	"fs2server/internal/protocol"
)

// HomeScanMsg 家园补偿扫描消息。
type HomeScanMsg struct {
	Cfg *proto.RpcConfig
}

// Apply 在 actor goroutine 内结算并推送完成项。
func (m HomeScanMsg) Apply(st *PlayerState, a *PlayerActor) {
	if st == nil || a == nil || m.Cfg == nil {
		return
	}
	now := time.Now().Unix()
	changes := st.SettleHome(now)
	if len(changes) == 0 {
		return
	}
	cfg := m.Cfg
	for _, ch := range changes {
		switch ch.Kind {
		case HomeTaskBuild:
			homeScanSend(a, cfg, "rpc_client_destroy_building", []interface{}{int32(ch.BuildingID)})
			homeScanSend(a, cfg, "rpc_client_lay_building", []interface{}{
				int32(ch.BuildingID), homeScanLayout(st, ch.BuildingID), int32(0), HomeConstructName(ch.BuildingType),
			})
		case HomeTaskResearch:
			homeScanSend(a, cfg, "rpc_client_home_delete_research", []interface{}{int32(ch.BuildingID), ch.Research})
			homeScanSend(a, cfg, "rpc_client_home_science_info", []interface{}{homeScanLearned(st)})
			// 科技可能改变妖仆上限/每日灵气，完成时同步刷新这两项显示。
			homeScanSend(a, cfg, "rpc_client_home_yaopu_info", homeScanCounts(st))
			if rules := HomeRule(); rules != nil {
				homeScanSend(a, cfg, "rpc_client_home_lingqi_info", []interface{}{int32(st.Home.Lingqi), int32(st.Home.LingqiMax), int32(rules.LingqiRecoverDay + st.HomeLingqiPerDay())})
			}
		case HomeTaskBreed:
			homeScanSend(a, cfg, "rpc_client_home_yaopu_info", homeScanCounts(st))
			homeScanSend(a, cfg, "rpc_client_home_researchs", []interface{}{homeScanResearchRows(st, now)})
		case "plant_ripe":
			homeScanSend(a, cfg, "rpc_client_home_button_tips", []interface{}{"灵物成熟"})
		case "fabao_exp", "fabao_stop":
			homeScanFabaoIProp(a, cfg, st, ch.TargetID)
		case "summon_exp":
			homeScanSummonProgress(a, cfg, st, ch.TargetID, ch.LevelUp)
		case "summon_qinmi":
			homeScanSummonQinmi(a, cfg, st, ch.TargetID)
		}
	}
	grade, cur, max := st.HomeGradeExp()
	homeScanSend(a, cfg, "rpc_client_home_info", []interface{}{grade, int32(cur), int32(max), int32(0)})
	if rules := HomeRule(); rules != nil {
		homeScanSend(a, cfg, "rpc_client_home_lingqi_info", []interface{}{int32(st.Home.Lingqi), int32(st.Home.LingqiMax), int32(rules.LingqiRecoverDay + st.HomeLingqiPerDay())})
	}
	// 结算产生了状态变化（升级/完成任务等），异步落盘。
	a.Send(SaveMsg{UID: a.UID})
}

// StartHomeScanner 启动补偿扫描。interval<=0 时不启动（配置可关闭）。
func StartHomeScanner(w *World, cfg *proto.RpcConfig, interval time.Duration) {
	if w == nil || cfg == nil || interval <= 0 {
		return
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for range t.C {
		for _, a := range w.AllOnline() {
			a.Send(HomeScanMsg{Cfg: cfg})
		}
	}
}

func homeScanSend(a *PlayerActor, cfg *proto.RpcConfig, fn string, values []interface{}) {
	fi := cfg.ByName(fn)
	if fi == nil {
		return
	}
	pak, err := proto.PackCall(cfg, fi.ID, values)
	if err != nil {
		log.Printf("home: 扫描推送 %s 打包失败 uid=%d: %v", fn, a.UID, err)
		return
	}
	a.SendOut(pak.Bytes())
}

func homeScanLayout(st *PlayerState, id uint32) map[string]interface{} {
	if b := st.homeBuilding(id); b != nil {
		return map[string]interface{}{
			"type": HomeLayicon(b.Type), "zoneid": b.ZoneID, "pixel_x": b.X, "pixel_y": b.Y, "dir": b.Dir,
		}
	}
	return map[string]interface{}{"type": "", "zoneid": int32(0), "pixel_x": int32(0), "pixel_y": int32(0), "dir": int32(0)}
}

func homeScanLearned(st *PlayerState) []interface{} {
	out := make([]interface{}, 0, len(st.Home.Learned))
	for _, s := range st.Home.Learned {
		if s != "" {
			out = append(out, s)
		}
	}
	return out
}

func homeScanCounts(st *PlayerState) []interface{} {
	b, l, total, cap := st.HomeCounts()
	return []interface{}{b, l, total, cap}
}

// homeScanFabaoIProp 温养结算后刷新法宝属性（等级/经验）。
func homeScanFabaoIProp(a *PlayerActor, cfg *proto.RpcConfig, st *PlayerState, fabaoID uint32) {
	for i := range st.FabaoList {
		if st.FabaoList[i].FabaoID == fabaoID {
			homeScanSend(a, cfg, "rpc_client_fabao_iprop", BuildFabaoIPropValues(&st.FabaoList[i]))
			return
		}
	}
}

// homeScanSummonProgress 训练结算后刷新灵兽经验：升级走 406，否则 403。
func homeScanSummonProgress(a *PlayerActor, cfg *proto.RpcConfig, st *PlayerState, summonID uint32, levelUp bool) {
	for i := range st.Summons {
		s := &st.Summons[i]
		if s.SummonID != summonID {
			continue
		}
		if levelUp {
			homeScanSend(a, cfg, "rpc_client_summon_info", BuildSummonInfoValuesWith(st, s))
		} else {
			homeScanSend(a, cfg, "rpc_client_summon_exp", []interface{}{int32(s.SummonID), int32(s.Exp)})
		}
		return
	}
}

// homeScanSummonQinmi 训练结算后刷新亲密度。
func homeScanSummonQinmi(a *PlayerActor, cfg *proto.RpcConfig, st *PlayerState, summonID uint32) {
	for i := range st.Summons {
		s := &st.Summons[i]
		if s.SummonID == summonID {
			homeScanSend(a, cfg, "rpc_client_summon_qinmi_info", []interface{}{
				int32(s.SummonID), []interface{}{int32(s.Qinmi)},
			})
			return
		}
	}
}

// homeScanResearchRows 走与 1154/1176 首次下发完全相同的 tick 域构造，
// 避免扫描器与进入家园两条路径的 pass_tick/finish_tick 语义分叉。
func homeScanResearchRows(st *PlayerState, now int64) []interface{} {
	return st.HomeResearchRows(now)
}
