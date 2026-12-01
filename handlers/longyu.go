package handlers

import (
	"log"

	"fs2server"
	"fs2server/proto"
)

// handlers/longyu.go 是龙玉淬炼模块 4 条 C2S（fid 1789-1792）的 handler 与 S2C 回包。
//
// wire 口径与 T3 法宝 / T4 召唤 / T5 内丹一致：rpc.cfg 的 ArgList[0] 是 ctx 占位、
// ArgList[1] 是第一个 arg_type 条目（客户端 C2S 代理和 S2C 分发都只遍历
// ArgList[2:]），所以 proto.PackCall / UnpackCall 要求值个数 == arg_count-1。
// 本模块 4 条 C2S 的 ArgList[1] 都是 arg_type:3（ctx），wire 参数为空 slice。
//
// S2C（逐条对过 embed/rpc.cfg:7075-7082，module:gameplay/longyu_cuilian/rpc）：
//   1787 rpc_client_longyu_cuilian_info    arg_count=5 → 4 个 int32，顺序
//        total_time, time_past, jinghua_need, money_need；
//   1788 rpc_client_open_cuilian_panel    arg_count=1 → 0 值，纯 fid 帧。
//
// 重点：1787 曾经被旧稿误写成 868，但 868 是 cmd/task 的
// rpc_client_item_cd_reset（arg_count=4），绝不能拿它回龙玉面板。
// 这里两个 S2C 都按 rpc.cfg 函数名取 fid，名字错/缺就直接跳过并打日志。
//
// 数值没有服务端配置表，统一取客户端面板默认口径的确定性占位，标注「待真机调」：
// 总时长 3600 秒、每次领取 +60 秒、每次加速 +300 秒、精华 10 / 金钱 100。
// 所有状态写入都在 actor In 里完成，handler 只投递，不跨 goroutine 直改 State。

const (
	fnClientLongyuCuilianInfo = "rpc_client_longyu_cuilian_info"
	fnClientOpenCuilianPanel  = "rpc_client_open_cuilian_panel"

	// 待真机调：一轮淬炼总时长（秒）。
	longyuTotalTimeDefault uint32 = 3600
	// 待真机调：领取淬炼收益推进的时长（秒 / tick）。
	longyuGainStep uint32 = 60
	// 待真机调：加速推进的时长（秒，5 tick）。
	longyuQuickenStep uint32 = 300
	// 待真机调：每 tick 需要的精华与金钱，仅用于面板展示。
	longyuJinghuaNeed int32 = 10
	longyuMoneyNeed   int32 = 100
	// 待真机调：领取收益入账的精华物品 key 与数量。
	longyuJinghuaItemKey        = "longyu_jinghua"
	longyuJinghuaGain    uint32 = 10
)

// longyuMutate 在 actor goroutine 内执行：读 st、改 st、经 hh 发 S2C。
type longyuMutate func(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh longyuHandler)

type longyuApplyMsg struct {
	h  longyuHandler
	fn longyuMutate
}

func (m longyuApplyMsg) Apply(st *fs2server.PlayerState, a *fs2server.PlayerActor) {
	if st == nil || a == nil || m.fn == nil {
		return
	}
	m.fn(st, a, m.h)
	SaveAfter(a)
}

// longyuHandler 是 4 条 handler 共用的投递/回包出口。
type longyuHandler struct{ Cfg *proto.RpcConfig }

func (h longyuHandler) enqueue(a *fs2server.PlayerActor, fn longyuMutate) {
	if a == nil || a.In == nil || a.State == nil || fn == nil {
		return
	}
	select {
	case a.In <- longyuApplyMsg{h: h, fn: fn}:
	default:
		// In 满时丢弃本次操作（与其他养成 handler 一致，不阻塞网络线程）。
	}
}

// reply 按 S2C 函数名取 fid 后走公共 Send（PackCall + Out 非阻塞）。
func (h longyuHandler) reply(a *fs2server.PlayerActor, name string, values []interface{}) {
	if h.Cfg == nil || a == nil {
		return
	}
	fi := h.Cfg.ByName(name)
	if fi == nil {
		log.Printf("longyu: rpc.cfg 缺 %s", name)
		return
	}
	if err := Send(a, h.Cfg, fi.ID, values); err != nil {
		log.Printf("longyu: pack %s err=%v", name, err)
	}
}

// longyuC2S 把 4 条零参数 C2S 统一成 Handler：args 恒为空 slice，无需解析。
type longyuC2S struct {
	longyuHandler
	apply longyuMutate
}

func (h longyuC2S) Handle(a *fs2server.PlayerActor, args []interface{}) {
	_ = args // 4 条 C2S 的 arg_count=1（只有 ctx），wire 参数为空 slice
	h.enqueue(a, h.apply)
}

// ---- 状态辅助（只在 actor goroutine 内调用） ----

// longyuEnsureStarted 保证有一轮淬炼在进行中；老档 total_time=0 时补默认值。
func longyuEnsureStarted(st *fs2server.PlayerState) {
	if st == nil || st.LongyuTotalTime != 0 {
		return
	}
	st.LongyuTotalTime = longyuTotalTimeDefault
}

// longyuAdvance 推进 time_past，封顶在 total_time，避免进度越界回绕。
func longyuAdvance(st *fs2server.PlayerState, step uint32) {
	if st == nil || st.LongyuTimePast >= st.LongyuTotalTime {
		return
	}
	next := st.LongyuTimePast + step
	if next < st.LongyuTimePast || next > st.LongyuTotalTime {
		next = st.LongyuTotalTime // 溢出或超界都夹到终点
	}
	st.LongyuTimePast = next
}

// ---- S2C 组包 ----

// 1787 info = total_time + time_past + jinghua_need + money_need（4 个 int32）。
func longyuInfoValues(st *fs2server.PlayerState) []interface{} {
	var total, past uint32
	if st != nil {
		total, past = st.LongyuTotalTime, st.LongyuTimePast
	}
	return []interface{}{int32(total), int32(past), longyuJinghuaNeed, longyuMoneyNeed}
}

// ---- 4 条 C2S 的 actor 内动作 ----

// 1789 gain：领取淬炼收益，推进进度并把精华记入 Items。
func longyuGain(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh longyuHandler) {
	if st != nil {
		longyuEnsureStarted(st)
		longyuAdvance(st, longyuGainStep)
		if st.Items == nil {
			st.Items = map[string]uint32{}
		}
		st.Items[longyuJinghuaItemKey] += longyuJinghuaGain // 待真机调：物品 id 与数量
	}
	hh.reply(a, fnClientLongyuCuilianInfo, longyuInfoValues(st))
}

// 1790 info：只读查询，不改状态。
func longyuInfo(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh longyuHandler) {
	hh.reply(a, fnClientLongyuCuilianInfo, longyuInfoValues(st))
}

// 1791 quicken：加速推进进度。
func longyuQuicken(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh longyuHandler) {
	if st != nil {
		longyuEnsureStarted(st)
		longyuAdvance(st, longyuQuickenStep)
	}
	hh.reply(a, fnClientLongyuCuilianInfo, longyuInfoValues(st))
}

// 1792 start：开启一轮淬炼（老档补 total_time），发纯 fid 的 1788 开面板 + 1787 信息。
func longyuStart(st *fs2server.PlayerState, a *fs2server.PlayerActor, hh longyuHandler) {
	longyuEnsureStarted(st)
	hh.reply(a, fnClientOpenCuilianPanel, nil) // 1788 arg_count=1 → 0 值，纯 fid 帧
	hh.reply(a, fnClientLongyuCuilianInfo, longyuInfoValues(st))
}

// RegisterLongyuHandlers 把 4 条 C2S 按 rpc.cfg 函数名注册进 dispatch 表。
// 找不到 fid 的名字静默跳过（与 RegisterFabaoHandlers / RegisterNeidanHandlers 同策略）。
func RegisterLongyuHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig) {
	if dispatch == nil || cfg == nil {
		return
	}
	base := longyuHandler{Cfg: cfg}
	reg := map[string]Handler{
		"rpc_server_longyu_cuilian_gain":    longyuC2S{base, longyuGain},
		"rpc_server_longyu_cuilian_info":    longyuC2S{base, longyuInfo},
		"rpc_server_longyu_cuilian_quicken": longyuC2S{base, longyuQuicken},
		"rpc_server_longyu_cuilian_start":   longyuC2S{base, longyuStart},
	}
	for name, h := range reg {
		fi := cfg.ByName(name)
		if fi == nil {
			continue
		}
		dispatch[fi.ID] = h
	}
}
