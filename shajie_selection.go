package fs2server

import "sync"

// shajie_selection.go —— 乙阶段 E4 前置：杀劫面板“当前选中项”的权威内存状态。
//
// 数据来源：661 rpc_server_shajie_step_req 的 class114
// msg_shajie_step_info_t{shajie_name, diffcult, step}（embed/rpc.cfg:578-581）。
// 玩家在 shajie_query_panel 选副本/难度/关卡时客户端发 661；服务端解包后
// Record(uid, sel)。999 起票时可快照到 VoteSession，998 收票后取 Name 发 991
// loading，并按 Name 查 shajie_data.json 的 InitPos/Process。
// 接线属 E4 完整实现阶段，本文件只提供并发安全的存储原语。
//
// 并发纪律（参照 vote.go / team.go）：只有一把 mu 保护 selections；Get 返回
// 值拷贝，调用方拿到的 ShajieSelection 不受后续 Record/Clear 影响。锁内绝不
// 调任何会再取 mu 的方法，避免 sync.Mutex 不可重入死锁。
type ShajieSelection struct {
	Name string // 副本权威名（const_shajie_table.Name），如“冰冻岐山”；991 的 name 参数
	Diff string // 难度名（普通/困难/神话），对应 rpc.cfg 的 diffcult 字段（原表拼写）
	Step int32  // 1-based 关卡序号，对应 Process[Step-1]
}

// ShajieSelectionManager 按玩家 uid 存“当前选中项”。
// 零值可直接用（首次 Record 时惰性建表）；NewShajieSelectionManager 只是显式构造入口。
type ShajieSelectionManager struct {
	mu         sync.Mutex
	selections map[uint32]ShajieSelection
}

// NewShajieSelectionManager 构造空的选中项管理器。
func NewShajieSelectionManager() *ShajieSelectionManager {
	return &ShajieSelectionManager{selections: make(map[uint32]ShajieSelection)}
}

// Record 记录（或覆盖）uid 当前选中的副本/难度/关卡。
func (m *ShajieSelectionManager) Record(uid uint32, sel ShajieSelection) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.selections == nil {
		m.selections = make(map[uint32]ShajieSelection)
	}
	m.selections[uid] = sel
}

// Get 取 uid 当前选中项的副本；false 表示尚无选择或已 Clear。
// 返回的是值拷贝，不是内部 map 的引用。
func (m *ShajieSelectionManager) Get(uid uint32) (ShajieSelection, bool) {
	if m == nil {
		return ShajieSelection{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	sel, ok := m.selections[uid]
	return sel, ok
}

// Clear 清除 uid 的选中项（离队/取消/进本完成后由接线层调用）。重复 Clear 幂等。
func (m *ShajieSelectionManager) Clear(uid uint32) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.selections, uid)
}
