package handlers

import (
	"log"

	"fs2server"
	"fs2server/proto"
)

// handlers/shajie.go —— 乙阶段第一批：660/661 杀劫副本信息流。
//
// 方向（rpc.cfg module:copy/group，两端都按客户端事实核对过）：
//
//	660 rpc_server_shajie_info_req (C2S) → 651 rpc_client_shajie_info (S2C)
//	661 rpc_server_shajie_step_req (C2S) → 653 rpc_client_shajie_step (S2C)
//
// wire 值个数（不是猜的，见 handlers/chat.go:32-47 / fabao.go:13-23）：
// LoadRpcCfg 会在 arg_list 最前面补一个 ctx 占位，PackCall/UnpackCall 都从
// 下标 2 起走，故 **wire 值数 = arg_count-1**：
//
//	651 arg_count=2 → values 只有 1 个：class112 数组。arg[0] 那个 int32
//	    槽位被结构性丢弃，任务书示例里额外带的 int32(0) 会让 PackCall 报
//	    "values=2 want=1"，回包根本发不出去。
//	653 arg_count=3 → values 2 个：class114 结构 + class113 数组。
//	660 arg_count=1 → ctx 一参两端跳过，wire 无实参。
//	661 arg_count=2 → wire 1 个：class114 结构。
//
// struct 的真实 Go 表示（proto/rpc_codec.go:95-100 / 224）：
//   - packStruct 只接受 map[string]interface{}（按字段名取值）；
//   - unpackStruct 产出 map[string]interface{}（按 class 字段顺序填名）。
// 所以回包 struct 一律用 map 构造；入参仍兼容 map 与 slice 两种取法
// （客户端 shajie_query_panel.lua.dec:146-149 调用点写的是
//  rpc_server_shajie_step_req(ctx, {self._cur_diffcult, info.shajie_step})，
//  两参表与 cfg 的三字段结构不一致，不能只认一种形状）。
//
// 业务口径：
//   - open_time 先回 0 表示"常开"：客户端只把 651 的列表项 shajie_name 拿去
//     查本地 const_shajie_table，open_time 不参与筛选逻辑。
//   - 653 的 equip_list 回空数组：掉落明细表无权威数据源，待 E5 结算阶段补。
//   - 非法副本 / 难度 / step：不回包并记日志，绝不造数据、不 panic。

const (
	fnClientShajieInfo = "rpc_client_shajie_info"
	fnClientShajieStep = "rpc_client_shajie_step"
	fnServerShajieInfo = "rpc_server_shajie_info_req"
	fnServerShajieStep = "rpc_server_shajie_step_req"
)

// ShajieInfoReq 处理 660：回 651 的副本列表。
// TM 预留给 E2（进入副本前校验队伍），本批不使用，允许 nil。
type ShajieInfoReq struct {
	TM   *fs2server.TeamManager
	Cfg  *proto.RpcConfig
	Data *fs2server.ShajieDataFile
}

func (h ShajieInfoReq) Name() string { return fnServerShajieInfo }

func (h ShajieInfoReq) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.Cfg == nil || h.Data == nil || a == nil {
		return
	}
	// 660 wire 无实参：args 应为空；误传也不读，按 651 列表回即可。
	fi := h.Cfg.ByName(fnClientShajieInfo)
	if fi == nil {
		log.Printf("shajie: rpc.cfg 缺 %s", fnClientShajieInfo)
		return
	}
	infos := make([]interface{}, 0, len(h.Data.Copies))
	for _, name := range h.Data.Names() {
		infos = append(infos, map[string]interface{}{
			"shajie_name": name,
			"open_time":   int32(0), // 0 = 常开（见文件头口径）
		})
	}
	// 651 values 只有 1 个（class112 数组），int32 槽位不上线。
	if err := Send(a, h.Cfg, fi.ID, []interface{}{infos}); err != nil {
		log.Printf("shajie: pack %s err=%v", fnClientShajieInfo, err)
	}
}

// ShajieStepReq 处理 661：回 653 的关卡信息。
// TM 同上，预留给 E2，本批不使用。
type ShajieStepReq struct {
	TM   *fs2server.TeamManager
	Cfg  *proto.RpcConfig
	Data *fs2server.ShajieDataFile
	// Sel 可选：661 解出权威 name/diff/step 后落库，供 999 起票与 998 进本
	// 快照。nil = 测试环境未接线，只回 653 不记录（不影响 E1 行为）。
	Sel *fs2server.ShajieSelectionManager
}

func (h ShajieStepReq) Name() string { return fnServerShajieStep }

func (h ShajieStepReq) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.Cfg == nil || h.Data == nil || a == nil {
		return
	}
	name, diff, step, ok := parseShajieStepArgs(args)
	if !ok {
		log.Printf("shajie: 661 参数形状无法解析: %#v", args)
		return
	}
	// 副本名 / step / 难度合法性全部查数据，不在 Go 里枚举难度名。
	copyCfg := h.Data.CopyByName(name)
	if copyCfg == nil || !copyCfg.HasStep(step) || !copyCfg.HasDifficulty(step, diff) {
		log.Printf("shajie: 非法关卡请求 name=%q diff=%q step=%d", name, diff, step)
		return
	}
	// E4：玩家在 shajie_query_panel 的每次合法选择都成为"当前选中项"。
	// 只在数据校验通过后才 Record，非法请求不污染起票快照。
	if h.Sel != nil {
		h.Sel.Record(a.UID, fs2server.ShajieSelection{Name: name, Diff: diff, Step: step})
	}
	fi := h.Cfg.ByName(fnClientShajieStep)
	if fi == nil {
		log.Printf("shajie: rpc.cfg 缺 %s", fnClientShajieStep)
		return
	}
	stepInfo := map[string]interface{}{
		"shajie_name": name,
		"diffcult":    diff,
		"step":        step,
	}
	// 掉落表无权威数据源，先回空数组；E5 结算阶段补明细。
	equipList := []interface{}{}
	// 653 values 2 个：class114 结构 + class113 数组（见文件头）。
	if err := Send(a, h.Cfg, fi.ID, []interface{}{stepInfo, equipList}); err != nil {
		log.Printf("shajie: pack %s err=%v", fnClientShajieStep, err)
	}
}

// parseShajieStepArgs 兼容 UnpackCall 的 map 与客户端两参 slice 两种形状。
// 返回 (副本名, 难度, 1-based 关卡序号, 是否解析成功)。
func parseShajieStepArgs(args []interface{}) (string, string, int32, bool) {
	if len(args) == 0 || args[0] == nil {
		return "", "", 0, false
	}
	switch v := args[0].(type) {
	case map[string]interface{}:
		// proto.unpackStruct 的真实产出：按 class114 字段名填值。
		name, _ := v["shajie_name"].(string)
		diff, _ := v["diffcult"].(string)
		step, ok := shajieInt32(v["step"])
		return name, diff, step, ok && name != "" && diff != "" && step >= 1
	case []interface{}:
		// 客户端调用点写成两参表 {diffcult, step}；cfg 的三字段结构才是
		// wire 事实。兼容 3 参 [name, diff, step]；2 参表缺副本名，
		// 服务端没有"当前选中副本"的权威状态可用，按失败处理不臆造。
		if len(v) == 3 {
			name, _ := v[0].(string)
			diff, _ := v[1].(string)
			step, ok := shajieInt32(v[2])
			return name, diff, step, ok && name != "" && diff != "" && step >= 1
		}
	}
	return "", "", 0, false
}

// shajieInt32 把协议里可能出现的整数表示统一成 int32。
func shajieInt32(v interface{}) (int32, bool) {
	switch n := v.(type) {
	case int32:
		return n, true
	case int:
		return int32(n), true
	case int64:
		return int32(n), true
	case uint32:
		return int32(n), true
	case float64:
		return int32(n), true
	}
	return 0, false
}

// RegisterShajieHandlers 按 rpc.cfg 函数名注册 660/661。
// 名字查不到时只记日志、不猜 fid（与 RegisterVoteHandlers 同风格）。
func RegisterShajieHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig, data *fs2server.ShajieDataFile, sel ...*fs2server.ShajieSelectionManager) {
	if dispatch == nil || cfg == nil || data == nil {
		return
	}
	var selMgr *fs2server.ShajieSelectionManager
	if len(sel) > 0 {
		selMgr = sel[0]
	}
	reg := map[string]Handler{
		fnServerShajieInfo: ShajieInfoReq{Cfg: cfg, Data: data},
		fnServerShajieStep: ShajieStepReq{Cfg: cfg, Data: data, Sel: selMgr},
	}
	for name, h := range reg {
		fi := cfg.ByName(name)
		if fi == nil {
			log.Printf("shajie: rpc.cfg 缺 %s", name)
			continue
		}
		dispatch[fi.ID] = h
	}
}
