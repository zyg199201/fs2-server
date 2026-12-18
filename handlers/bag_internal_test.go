package handlers

// bag_internal_test.go —— 背包协议 376/377/378/379/381/382/384/858 的单元测试。

import (
	"testing"

	"fs2server"
	"fs2server/internal/protocol"
)

func newBagProtoFixture(t *testing.T) (*fs2server.PlayerActor, *proto.RpcConfig) {
	t.Helper()
	a, cfg := newBagGrantFixture(t)
	return a, cfg
}

// TestBag376MovePage 跨页移动：成功回 369，栏位落在第 2 页，自动扩页。
func TestBag376MovePage(t *testing.T) {
	a, cfg := newBagProtoFixture(t)
	st := a.State
	st.BagStacks = []fs2server.BagStack{{InstID: 10, CType: "CL01017", Amount: 2, Slot: 1}}
	st.SlotIndex = map[int32]fs2server.BagRef{1: {Kind: fs2server.BagRefStack, CType: "CL01017", InstID: 10}}
	st.Items = map[string]uint32{"CL01017": 2}

	bagHandler{cfg: cfg, action: bagActMovePage}.Handle(a, []interface{}{int32(10), int32(1), int32(2)})
	if got := st.FindStack(10).Slot; got != 37 {
		t.Fatalf("跨页后栏位=%d want=37", got)
	}
	if st.BagSize != 72 {
		t.Fatalf("自动扩页后 BagSize=%d want=72", st.BagSize)
	}
	if n := countBagPID(drainBagPIDs(a), 369); n != 1 {
		t.Fatalf("应回 1 次 369，实得 %d", n)
	}
}

// TestBag376Locked 锁定物品拒绝移动且不回包。
func TestBag376Locked(t *testing.T) {
	a, cfg := newBagProtoFixture(t)
	st := a.State
	st.BagStacks = []fs2server.BagStack{{InstID: 10, CType: "CL01017", Amount: 2, Slot: 1}}
	st.Items = map[string]uint32{"CL01017": 2}
	st.ItemLocks[10] = 1
	st.NormalizeBag()

	bagHandler{cfg: cfg, action: bagActMovePage}.Handle(a, []interface{}{int32(10), int32(1), int32(2)})
	if got := st.FindStack(10).Slot; got != 1 {
		t.Fatalf("锁定物品不应移动，栏位=%d", got)
	}
	if n := countBagPID(drainBagPIDs(a), 369); n != 0 {
		t.Fatalf("锁定拒绝不应回 369，实得 %d", n)
	}
}

// TestBag379Swap 精确交换两件物品的栏位。
func TestBag379Swap(t *testing.T) {
	a, cfg := newBagProtoFixture(t)
	st := a.State
	st.BagStacks = []fs2server.BagStack{
		{InstID: 10, CType: "CL01017", Amount: 2, Slot: 1},
		{InstID: 11, CType: "CL01018", Amount: 3, Slot: 2},
	}
	st.Items = map[string]uint32{"CL01017": 2, "CL01018": 3}
	st.NormalizeBag()

	args := []interface{}{int32(10), map[string]interface{}{
		"iItemId":  int32(10),
		"pos_from": map[string]interface{}{"iBag": int32(1), "iPos": int32(1)},
		"pos_to":   map[string]interface{}{"iBag": int32(1), "iPos": int32(2)},
	}}
	bagHandler{cfg: cfg, action: bagActMove}.Handle(a, args)
	if st.FindStack(10).Slot != 2 || st.FindStack(11).Slot != 1 {
		t.Fatalf("交换失败: %+v", st.BagStacks)
	}
	if n := countBagPID(drainBagPIDs(a), 369); n != 2 {
		t.Fatalf("交换应回 2 次 369（移动物品 + 被交换物品），实得 %d", n)
	}
}

// TestBag377DropStack 普通物品整堆丢弃。
func TestBag377DropStack(t *testing.T) {
	a, cfg := newBagProtoFixture(t)
	st := a.State
	st.BagStacks = []fs2server.BagStack{{InstID: 10, CType: "CL01017", Amount: 2, Slot: 1}}
	st.Items = map[string]uint32{"CL01017": 2}
	st.NormalizeBag()

	bagHandler{cfg: cfg, action: bagActDel}.Handle(a, []interface{}{int32(10)})
	if len(st.BagStacks) != 0 {
		t.Fatalf("丢弃后仍有堆: %+v", st.BagStacks)
	}
	if _, ok := st.SlotIndex[1]; ok {
		t.Fatal("丢弃后栏位未释放")
	}
	if n := countBagPID(drainBagPIDs(a), 367); n != 1 {
		t.Fatalf("应回 1 次 367，实得 %d", n)
	}
}

// TestBag377GemDecompose 宝石丢弃变结晶符文，数量与等级一致。
func TestBag377GemDecompose(t *testing.T) {
	a, cfg := newBagProtoFixture(t)
	st := a.State
	st.GemItems[20] = "BS11010" // 一级红钻石：gem=1、cannotdrop=0、level=1
	st.GemSlots[20] = 5
	st.NormalizeBag()

	bagHandler{cfg: cfg, action: bagActDel}.Handle(a, []interface{}{int32(20)})
	if _, ok := st.GemItems[20]; ok {
		t.Fatal("宝石未删除")
	}
	if st.Items["ZH00118"] != 1 {
		t.Fatalf("结晶符文数量=%d want=1", st.Items["ZH00118"])
	}
	pids := drainBagPIDs(a)
	if countBagPID(pids, 367) != 1 || countBagPID(pids, 365) != 1 {
		t.Fatalf("拆解回包不正确: %v", pids)
	}
}

// TestBag381Split 拆分叠加物；数量非法或锁定拒绝。
func TestBag381Split(t *testing.T) {
	a, cfg := newBagProtoFixture(t)
	st := a.State
	st.BagStacks = []fs2server.BagStack{{InstID: 10, CType: "CL01017", Amount: 5, Slot: 1}}
	st.Items = map[string]uint32{"CL01017": 5}
	st.NormalizeBag()

	bagHandler{cfg: cfg, action: bagActSplit}.Handle(a, []interface{}{int32(10), int32(2)})
	if len(st.BagStacks) != 2 {
		t.Fatalf("拆分后应有 2 堆: %+v", st.BagStacks)
	}
	if st.Items["CL01017"] != 5 {
		t.Fatalf("拆分后总数=%d want=5", st.Items["CL01017"])
	}
	pids := drainBagPIDs(a)
	if countBagPID(pids, 366) != 1 || countBagPID(pids, 365) != 1 {
		t.Fatalf("拆分回包不正确: %v", pids)
	}

	// count 等于当前数量应拒绝。
	orig := len(st.BagStacks)
	bagHandler{cfg: cfg, action: bagActSplit}.Handle(a, []interface{}{int32(10), int32(5)})
	if len(st.BagStacks) != orig {
		t.Fatalf("非法拆分改变了堆数: %d → %d", orig, len(st.BagStacks))
	}
}

// TestBagInfoAndTips 378/382 返回物品信息与提示。
func TestBagInfoAndTips(t *testing.T) {
	a, cfg := newBagProtoFixture(t)
	st := a.State
	st.BagStacks = []fs2server.BagStack{{InstID: 10, CType: "CL01017", Amount: 2, Slot: 1}}
	st.Items = map[string]uint32{"CL01017": 2}
	st.NormalizeBag()

	bagHandler{cfg: cfg, action: bagActInfo}.Handle(a, []interface{}{int32(10)})
	if n := countBagPID(drainBagPIDs(a), 368); n != 1 {
		t.Fatalf("378 应回 1 次 368，实得 %d", n)
	}
	bagHandler{cfg: cfg, action: bagActTips}.Handle(a, []interface{}{int32(10)})
	if n := countBagPID(drainBagPIDs(a), 373); n != 1 {
		t.Fatalf("382 应回 1 次 373，实得 %d", n)
	}
}

// TestBag384LockCompat 384 参数兼容，不修改物品。
func TestBag384LockCompat(t *testing.T) {
	a, cfg := newBagProtoFixture(t)
	st := a.State
	st.BagStacks = []fs2server.BagStack{{InstID: 10, CType: "CL01017", Amount: 2, Slot: 1}}
	st.NormalizeBag()

	bagHandler{cfg: cfg, action: bagActLock}.Handle(a, []interface{}{
		map[string]interface{}{"iLockType": int32(1), "iLockValue": int32(1)},
	})
	if len(st.ItemLocks) != 0 {
		t.Fatalf("384 不应写入锁定: %+v", st.ItemLocks)
	}
	if n := len(drainBagPIDs(a)); n != 0 {
		t.Fatalf("384 当前不应回包，实得 %d", n)
	}
}

// TestBag858Sell 出售扣物品、加铜钱、回 495。
func TestBag858Sell(t *testing.T) {
	a, cfg := newBagProtoFixture(t)
	st := a.State
	st.BagStacks = []fs2server.BagStack{{InstID: 10, CType: "CL01017", Amount: 3, Slot: 1}}
	st.Items = map[string]uint32{"CL01017": 3}
	st.Cash = 100
	st.NormalizeBag()

	bagHandler{cfg: cfg, action: bagActSell}.Handle(a, []interface{}{
		int32(10), int32(2), int32(0), int32(5019),
	})
	if st.FindStack(10).Amount != 1 {
		t.Fatalf("出售后剩余=%d want=1", st.FindStack(10).Amount)
	}
	if st.Cash != 132 {
		t.Fatalf("铜钱=%d want=132", st.Cash)
	}
	pids := drainBagPIDs(a)
	if countBagPID(pids, 366) != 1 || countBagPID(pids, 495) != 1 {
		t.Fatalf("出售回包不正确: %v", pids)
	}
}

// TestBag858SellRejects 锁定/未配置价格/分店不存在时拒绝出售。
func TestBag858SellRejects(t *testing.T) {
	a, cfg := newBagProtoFixture(t)
	st := a.State
	st.BagStacks = []fs2server.BagStack{{InstID: 10, CType: "CL01017", Amount: 3, Slot: 1}}
	st.Items = map[string]uint32{"CL01017": 3}
	st.NormalizeBag()

	// 分店不存在。
	bagHandler{cfg: cfg, action: bagActSell}.Handle(a, []interface{}{int32(10), int32(1), int32(0), int32(999999)})
	if st.FindStack(10).Amount != 3 {
		t.Fatal("非法分店不应扣物品")
	}
	// 锁定。
	st.ItemLocks[10] = 1
	bagHandler{cfg: cfg, action: bagActSell}.Handle(a, []interface{}{int32(10), int32(1), int32(0), int32(5019)})
	if st.FindStack(10).Amount != 3 {
		t.Fatal("锁定物品不应出售")
	}
}

// TestBag379OneArgWire 真实客户端 379 的线上形态只有 item_move_t 一个值
// （rpc.cfg arg_count=2，ctx 不序列化）。整理背包连发的就是这种包。
func TestBag379OneArgWire(t *testing.T) {
	a, cfg := newBagProtoFixture(t)
	st := a.State
	st.BagStacks = []fs2server.BagStack{
		{InstID: 10, CType: "CL01017", Amount: 2, Slot: 1},
		{InstID: 11, CType: "CL01018", Amount: 3, Slot: 2},
	}
	st.Items = map[string]uint32{"CL01017": 2, "CL01018": 3}
	st.NormalizeBag()

	bagHandler{cfg: cfg, action: bagActMove}.Handle(a, []interface{}{map[string]interface{}{
		"iItemId":  int32(10),
		"pos_from": map[string]interface{}{"iBag": int32(1), "iPos": int32(1)},
		"pos_to":   map[string]interface{}{"iBag": int32(1), "iPos": int32(2)},
	}})
	if st.FindStack(10).Slot != 2 || st.FindStack(11).Slot != 1 {
		t.Fatalf("单参数 379 交换失败: %+v", st.BagStacks)
	}
	if n := countBagPID(drainBagPIDs(a), 369); n != 2 {
		t.Fatalf("交换应回 2 次 369（移动物品 + 被交换物品），实得 %d", n)
	}
}

// TestBagTruncatedArgsNoPanic 379/384 截断包不能 panic 拖垮进程。
func TestBagTruncatedArgsNoPanic(t *testing.T) {
	a, cfg := newBagProtoFixture(t)
	bagHandler{cfg: cfg, action: bagActMove}.Handle(a, []interface{}{int32(10)})
	bagHandler{cfg: cfg, action: bagActLock}.Handle(a, nil)
}
