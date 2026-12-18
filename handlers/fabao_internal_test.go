package handlers

import (
	zhenfacfg "fs2server/internal/zhenfa"
	"os"
	"path/filepath"
	"testing"

	"fs2server"
	proto "fs2server/internal/protocol"
)

// 每条 C2S 走完整链路：PackCall 造 wire → ParseFPacket → UnpackCall → dispatch →
// 手动 Apply actor.Out 里的状态消息（避免起 goroutine）→ 断言 PlayerState 与 Out 帧。
// S2C 帧再用 proto.UnpackCall 解回，逐字段核对，确保 fid 与 struct 布局都对。

func loadFabaoCfg(t *testing.T) *proto.RpcConfig {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "internal", "assets", "embed", "rpc.cfg"))
	if err != nil {
		t.Fatalf("读 embed/rpc.cfg: %v", err)
	}
	cfg, err := proto.LoadRpcCfg(b)
	if err != nil {
		t.Fatalf("LoadRpcCfg: %v", err)
	}
	return cfg
}

type fabaoFixture struct {
	cfg      *proto.RpcConfig
	st       *fs2server.PlayerState
	actor    *fs2server.PlayerActor
	dispatch map[int]Handler
}

func newFabaoFixture(t *testing.T) *fabaoFixture {
	t.Helper()
	cfg := loadFabaoCfg(t)
	st := &fs2server.PlayerState{
		UID:        90001,
		Name:       "fabao-test",
		Cash:       100000,
		BagState:   fs2server.BagState{Items: map[string]uint32{}},
		FabaoState: fs2server.FabaoState{FightFabaoID: 1},
	}
	f1 := fs2server.NewFabaoInstance(101)
	f1.FabaoID, f1.Pos, f1.Name = 1, 0, "初始法阵"
	slot := fs2server.NewFazhenSlot(1)
	slot.Props[propKeyAttack] = 7
	f1.Fazhen = []fs2server.FazhenSlot{slot}
	f2 := fs2server.NewFabaoInstance(102)
	f2.FabaoID, f2.Pos = 2, 1
	st.FabaoList = []fs2server.FabaoInstance{f1, f2}
	// 祭炼前置：家园已建成法宝祭炼阵（B061）。
	st.Home.Buildings = []fs2server.HomeBuilding{{ID: 1, Type: "B061", ZoneID: 1, State: 0}}

	a := &fs2server.PlayerActor{
		UID:   st.UID,
		State: st,
		In:    make(chan fs2server.Msg, 8),
		Out:   make(chan []byte, 32),
	}
	d := map[int]Handler{}
	RegisterFabaoHandlers(d, cfg)
	return &fabaoFixture{cfg: cfg, st: st, actor: a, dispatch: d}
}

// call 从真实 wire 出发解包并投递给 handler，再在测试 goroutine 里执行 Apply。
func (f *fabaoFixture) call(t *testing.T, fid int, values []interface{}) []interface{} {
	t.Helper()
	h := f.dispatch[fid]
	if h == nil {
		t.Fatalf("dispatch 表缺 fid %d", fid)
	}
	pak, err := proto.PackCall(f.cfg, fid, values)
	if err != nil {
		t.Fatalf("PackCall(%d): %v", fid, err)
	}
	p, err := proto.ParseFPacket(pak.Bytes())
	if err != nil {
		t.Fatalf("ParseFPacket(%d): %v", fid, err)
	}
	args, err := proto.UnpackCall(f.cfg, fid, p)
	if err != nil {
		t.Fatalf("UnpackCall(%d): %v", fid, err)
	}
	if p.Pos() != p.Len() {
		t.Fatalf("UnpackCall(%d) 未读完 wire: pos=%d len=%d", fid, p.Pos(), p.Len())
	}

	h.Handle(f.actor, args)
	select {
	case m := <-f.actor.In:
		m.Apply(f.st, f.actor)
	default:
		t.Fatalf("handler(%d) 未向 actor.In 投递状态消息", fid)
	}
	// Apply 末尾的 SaveAfter 会再投一条 SaveMsg；测试不关心落盘，清掉即可。
	select {
	case <-f.actor.In:
	default:
	}
	return args
}

func (f *fabaoFixture) fidOf(name string) int {
	fi := f.cfg.ByName(name)
	if fi == nil {
		return 0
	}
	return fi.ID
}

func (f *fabaoFixture) nextFrame(t *testing.T, wantFID int) *proto.FPacket {
	t.Helper()
	select {
	case b := <-f.actor.Out:
		p, err := proto.ParseFPacket(b)
		if err != nil {
			t.Fatalf("解析 S2C 帧: %v", err)
		}
		if int(p.PID()) != wantFID {
			t.Fatalf("S2C 帧 fid=%d，期望 %d", p.PID(), wantFID)
		}
		return p
	default:
		t.Fatalf("未收到 S2C 帧（期望 fid=%d）", wantFID)
		return nil
	}
}

// nextAfterItems 跳过本 handler 先下发的物品同步帧（365/366/367），并断言至少有一条，
// 然后返回下一条目标帧（可能已随跳过过程读出）。
func (f *fabaoFixture) nextAfterItems(t *testing.T, wantFID int) *proto.FPacket {
	t.Helper()
	n := 0
	for {
		select {
		case b := <-f.actor.Out:
			p, err := proto.ParseFPacket(b)
			if err != nil {
				t.Fatalf("解析物品同步帧: %v", err)
			}
			switch int(p.PID()) {
			case 365, 366, 367:
				n++
				continue
			default:
				if n == 0 {
					t.Fatalf("未下发物品同步帧（365/366/367）")
				}
				if int(p.PID()) != wantFID {
					t.Fatalf("S2C 帧 fid=%d，期望 %d", p.PID(), wantFID)
				}
				return p
			}
		default:
			if n == 0 {
				t.Fatalf("未下发物品同步帧（365/366/367）")
			}
			return f.nextFrame(t, wantFID)
		}
	}
}

func (f *fabaoFixture) noMoreFrames(t *testing.T) {
	t.Helper()
	if len(f.actor.Out) != 0 {
		t.Fatalf("多发了 %d 帧 S2C", len(f.actor.Out))
	}
}

func (f *fabaoFixture) frameArgs(t *testing.T, fid int, p *proto.FPacket) []interface{} {
	t.Helper()
	args, err := proto.UnpackCall(f.cfg, fid, p)
	if err != nil {
		t.Fatalf("UnpackCall S2C %d: %v", fid, err)
	}
	if p.Pos() != p.Len() {
		t.Fatalf("S2C %d 解包未读完: pos=%d len=%d", fid, p.Pos(), p.Len())
	}
	return args
}

func wantI32(t *testing.T, got interface{}, want int32, where string) {
	t.Helper()
	if got != want {
		t.Fatalf("%s=%v，期望 %d", where, got, want)
	}
}

func wantString(t *testing.T, got interface{}, want string, where string) {
	t.Helper()
	if got != want {
		t.Fatalf("%s=%v，期望 %q", where, got, want)
	}
}

// pairMap 把 struct194/195 解包后的 []interface{} 按 iKey 索引。
func pairMap(t *testing.T, v interface{}) map[int32]map[string]interface{} {
	t.Helper()
	items, ok := v.([]interface{})
	if !ok {
		t.Fatalf("属性数组不是 []interface{}：%T", v)
	}
	out := map[int32]map[string]interface{}{}
	for _, item := range items {
		m, ok := item.(map[string]interface{})
		if !ok {
			t.Fatalf("属性项不是 map：%T", item)
		}
		key, ok := m["iKey"].(int32)
		if !ok {
			t.Fatalf("iKey 不是 int32：%T", m["iKey"])
		}
		out[key] = m
	}
	return out
}

// TestFabaoExchangeMaterial 覆盖 1105 停用：兑换界面已删除（2026-12-08 用户口径），
// 旧客户端若仍发 1105，服务端静默忽略——不扣材料、不发物品、不回任何帧。
func TestFabaoExchangeMaterial(t *testing.T) {
	f := newFabaoFixture(t)
	fid := f.fidOf("rpc_server_fabao_exchange_material")
	if fid != 1105 {
		t.Fatalf("exchange_material fid=%d want=1105", fid)
	}

	f.st.Items["QC02201"] = 60
	f.st.NormalizeBag() // 真实链路登录时已迁移；测试直接写 Items 需先同步背包堆
	// 停用后静默忽略：不投递状态消息，因此不用 f.call（它要求必须入队）。
	f.dispatch[fid].Handle(f.actor, []interface{}{int32(2), int32(1), int32(2)})
	if len(f.actor.In) != 0 {
		t.Fatalf("停用后不应投递状态消息，残留 %d 条", len(f.actor.In))
	}
	if got := f.st.Items["QC02201"]; got != 60 {
		t.Fatalf("停用后不应扣材料：%d", got)
	}
	for _, id := range []string{"ZH00103", "ZH00297", "ZH00296"} {
		if got := f.st.Items[id]; got != 0 {
			t.Fatalf("停用后不应产出 %s：%d", id, got)
		}
	}
	f.noMoreFrames(t)
}

// TestFabaoInit 覆盖 1106：0 参 → 每只法宝 info + iprop + 每个法阵槽 fazhen_info。
func TestFabaoInit(t *testing.T) {
	f := newFabaoFixture(t)
	fid := f.fidOf("rpc_server_fabao_init")
	if fid != 1106 {
		t.Fatalf("init fid=%d want=1106", fid)
	}
	f.call(t, fid, []interface{}{})

	// f1 有 1 个法阵槽；f2 无槽，仍补发一个空槽保证三种回包齐全 → 共 6 帧。
	wantFIDs := []int{1098, 1099, 1097, 1098, 1099, 1097}
	for i, want := range wantFIDs {
		p := f.nextFrame(t, want)
		switch want {
		case 1098:
			args := f.frameArgs(t, 1098, p)
			wantI32(t, args[0], int32(i/3+1), "1098 fabao_id")
		case 1099:
			args := f.frameArgs(t, 1099, p)
			wantI32(t, args[0], int32(i/3+1), "1099 fabao_id")
			// 1099 必带 iPos/iJingjie/iFightPoint：列表靠 iPos 插行，面板靠另外两项显示。
			pairs := pairMap(t, args[1])
			for _, name := range []string{"iPos", "iJingjie", "iFightPoint"} {
				key := fs2server.FabaoPropNameToID(name)
				if key <= 0 {
					t.Fatalf("fabao_prop_rule 缺少 %s", name)
				}
				if _, ok := pairs[key]; !ok {
					t.Fatalf("iprop 应含 %s(key=%d)，实得 %v", name, key, pairs)
				}
			}
			if v := pairs[fs2server.FabaoPropNameToID("iFightPoint")]["iValue"].(int32); v <= 0 {
				t.Fatalf("实力值应大于 0，实得 %d", v)
			}
			if v := pairs[fs2server.FabaoPropNameToID("iPos")]["iValue"].(int32); v < 1 {
				t.Fatalf("iPos=%d 应 >=1", v)
			}
		case 1097:
			args := f.frameArgs(t, 1097, p)
			wantI32(t, args[0], int32(i/3+1), "1097 fabao_id")
			slot, ok := args[1].(map[string]interface{})
			if !ok {
				t.Fatalf("1097 第2参不是 fazhen_info_t map：%T", args[1])
			}
			wantI32(t, slot["iFazhen"], 1, "1097 iFazhen")
			pairs := pairMap(t, slot["KeyValuePair"])
			if i == 2 { // f1 的槽 1 预置了 iAttack=7
				wantI32(t, pairs[propKeyAttack]["iValue"], 7, "1097 iValue")
			} else if len(pairs) != 0 { // f2 无槽：补空的 iFazhen=1
				t.Fatalf("补发的空槽不该有属性：%v", pairs)
			}
		}
	}
	f.noMoreFrames(t)
	if len(f.st.FabaoList) != 2 {
		t.Fatalf("init 不应改实例数：%d", len(f.st.FabaoList))
	}
}

// TestFabaoInitAllPos 覆盖 1107：与 1106 同样的回包，0 参。
func TestFabaoInitAllPos(t *testing.T) {
	f := newFabaoFixture(t)
	fid := f.fidOf("rpc_server_fabao_init_allpos")
	if fid != 1107 {
		t.Fatalf("init_allpos fid=%d want=1107", fid)
	}
	f.call(t, fid, []interface{}{})
	for i := 0; i < 6; i++ {
		want := []int{1098, 1099, 1097}[i%3]
		p := f.nextFrame(t, want)
		args := f.frameArgs(t, want, p)
		wantI32(t, args[0], int32(i/3+1), "S2C fabao_id")
	}
	f.noMoreFrames(t)
}

// TestFabaoJilian 覆盖 1108：按 fazhen_config 扣 stuff3 + cost，随机写入属性，
// lock_list 中的 key 保留旧值，回 1097 + 618。
func TestFabaoJilian(t *testing.T) {
	f := newFabaoFixture(t)
	fid := f.fidOf("rpc_server_fabao_jilian")
	if fid != 1108 {
		t.Fatalf("jilian fid=%d want=1108", fid)
	}
	// 第 1 条配置（境界 2）：stuff3 = ZH00103:50, ZH00297:5, ZH00296:5；cost=10。
	f.st.Items["ZH00103"], f.st.Items["ZH00297"], f.st.Items["ZH00296"] = 50, 5, 5
	f.st.Cash = 20
	f.st.NormalizeBag() // 同步 BagStacks，祭炼走 ConsumeItem
	// 清空预置属性，便于核对随机结果全部来自 fazhen_prop_range。
	f.st.FabaoList[0].Fazhen[0].Props = map[int32]int32{}

	args := f.call(t, fid, []interface{}{int32(1), int32(1), int32(3), []int32{}})
	if len(args) != 4 {
		t.Fatalf("UnpackCall 产出 %d 参，期望 4", len(args))
	}
	if _, ok := args[3].([]interface{}); !ok {
		t.Fatalf("lock_list 解包类型=%T，期望 []interface{}", args[3])
	}
	for _, id := range []string{"ZH00103", "ZH00297", "ZH00296"} {
		if got := f.st.Items[id]; got != 0 {
			t.Fatalf("%s 未扣完：%d", id, got)
		}
	}
	if f.st.Cash != 10 {
		t.Fatalf("Cash=%d want=10（扣 cost）", f.st.Cash)
	}

	slot := f.st.FabaoList[0].Fazhen[0]
	// 3 级随机抽 3..5 项。
	if n := len(slot.Props); n < 3 || n > 5 {
		t.Fatalf("祭炼后属性项数=%d，期望 3..5：%v", n, slot.Props)
	}
	ranges := zhenfacfg.FazhenPropRange(2)
	for key, val := range slot.Props {
		name := fs2server.FabaoPropIDToName(key)
		if want, ok := ranges[name]; !ok || val != want {
			t.Fatalf("属性 key=%d(%s) 值=%d，不在 fazhen_prop_range：%v", key, name, val, ranges)
		}
	}

	p := f.nextAfterItems(t, f.fidOf("rpc_client_fabao_fazhen_info"))
	frame := f.frameArgs(t, 1097, p)
	wantI32(t, frame[0], 1, "1097 fabao_id")
	info := frame[1].(map[string]interface{})
	wantI32(t, info["iFazhen"], 1, "1097 iFazhen")

	// 618：消耗的三种材料余额归零。
	p = f.nextFrame(t, 618)
	list := f.frameArgs(t, 618, p)[0].([]interface{})
	counts := map[string]int32{}
	for _, item := range list {
		row := item.(map[string]interface{})
		counts[row["material"].(string)] = row["count"].(int32)
	}
	if len(counts) != 3 || counts["ZH00103"] != 0 || counts["ZH00297"] != 0 || counts["ZH00296"] != 0 {
		t.Fatalf("618 内容不对：%v", counts)
	}
	f.noMoreFrames(t)
}

// TestFabaoJilianLockedCost 覆盖 3 级锁定祭炼的专属材料与金钱（stuff3_1 + lock_cash1）。
func TestFabaoJilianLockedCost(t *testing.T) {
	f := newFabaoFixture(t)
	fid := f.fidOf("rpc_server_fabao_jilian")
	f.st.Items["ZH00103"], f.st.Items["ZH00297"], f.st.Items["ZH00296"] = 50, 15, 15
	f.st.Cash = 30
	f.st.NormalizeBag()
	// 锁第 1 个属性格（客户端 lock_list 是 0 基位置）：stuff3_1 + lock_cash1。
	f.call(t, fid, []interface{}{int32(1), int32(1), int32(3), []int32{0}})
	if f.st.Cash != 0 {
		t.Fatalf("Cash=%d want=0（lock_cash1=30）", f.st.Cash)
	}
	for _, id := range []string{"ZH00103", "ZH00297", "ZH00296"} {
		if got := f.st.Items[id]; got != 0 {
			t.Fatalf("%s 未扣完：%d", id, got)
		}
	}
	// 锁定项保留旧值：fixture 预置 iAttack=7。
	if got := f.st.FabaoList[0].Fazhen[0].Props[propKeyAttack]; got != 7 {
		t.Fatalf("被锁的 iAttack=%d want=7", got)
	}
	f.nextAfterItems(t, 1097)
	f.nextFrame(t, 618)
	f.noMoreFrames(t)
}

// TestFabaoJilianNoMaterial 覆盖 1108 拒绝路径：材料/金钱不足时不扣资源、
// 不写属性、不建空槽，回当前快照（面板恢复可操作）。
func TestFabaoJilianNoMaterial(t *testing.T) {
	f := newFabaoFixture(t)
	fid := f.fidOf("rpc_server_fabao_jilian")

	// 无材料、无铜钱：回当前 1097，状态不变。
	f.st.Cash = 0
	f.call(t, fid, []interface{}{int32(1), int32(1), int32(3), []int32{}})
	if len(f.st.FabaoList[0].Fazhen[0].Props) != 1 {
		t.Fatalf("拒绝路径不应写属性：%v", f.st.FabaoList[0].Fazhen[0].Props)
	}
	f.nextFrame(t, 1097)
	f.noMoreFrames(t)

	// 配置不存在的 idx：无既有槽 → 回 1098（不建槽）。
	f.call(t, fid, []interface{}{int32(1), int32(99), int32(1), []int32{}})
	for _, s := range f.st.FabaoList[0].Fazhen {
		if s.Index == 99 {
			t.Fatal("拒绝路径建了 idx=99 空槽")
		}
	}
	f.nextFrame(t, 1098)
	f.noMoreFrames(t)

	// 足额后可正常祭炼（idx=2 新建槽，回 1097 + 618）。
	f.st.Items["ZH00103"], f.st.Items["ZH00297"], f.st.Items["ZH00296"] = 50, 5, 5
	f.st.Cash = 10
	f.st.NormalizeBag()
	f.call(t, fid, []interface{}{int32(1), int32(2), int32(3), []int32{}})
	if got := f.st.Items["ZH00103"]; got != 0 {
		t.Fatalf("材料数=%d，期望 0", got)
	}
	found := false
	for _, s := range f.st.FabaoList[0].Fazhen {
		if s.Index == 2 {
			found = true
		}
	}
	if !found {
		t.Fatal("足额祭炼未落 idx=2 槽")
	}
	f.nextAfterItems(t, 1097)
	f.nextFrame(t, 618)
	f.noMoreFrames(t)
}

// TestFabaoJilianConfirm 覆盖 1109：确认落定时创建缺失槽位并回当前快照。
func TestFabaoJilianConfirm(t *testing.T) {
	f := newFabaoFixture(t)
	fid := f.fidOf("rpc_server_fabao_jilian_confirm")
	if fid != 1109 {
		t.Fatalf("jilian_confirm fid=%d want=1109", fid)
	}
	f.call(t, fid, []interface{}{int32(1), int32(2)})

	if len(f.st.FabaoList[0].Fazhen) != 2 || f.st.FabaoList[0].Fazhen[1].Index != 2 {
		t.Fatalf("确认未落槽：%+v", f.st.FabaoList[0].Fazhen)
	}
	p := f.nextFrame(t, 1097)
	frame := f.frameArgs(t, 1097, p)
	info := frame[1].(map[string]interface{})
	wantI32(t, info["iFazhen"], 2, "1097 iFazhen")
	if len(pairMap(t, info["KeyValuePair"])) != 0 {
		t.Fatal("新确认的槽应为初始空属性")
	}
	f.noMoreFrames(t)
}

// TestFabaoSetChant 覆盖 1110：改 Name 并回 1096 cprop（cFazhou key=50）。
func TestFabaoSetChant(t *testing.T) {
	f := newFabaoFixture(t)
	fid := f.fidOf("rpc_server_fabao_set_chant")
	if fid != 1110 {
		t.Fatalf("set_chant fid=%d want=1110", fid)
	}
	name := "定海法阵"
	f.call(t, fid, []interface{}{int32(1), name})
	if f.st.FabaoList[0].Name != name {
		t.Fatalf("Name=%q，期望 %q", f.st.FabaoList[0].Name, name)
	}

	p := f.nextFrame(t, f.fidOf("rpc_client_fabao_cprop"))
	frame := f.frameArgs(t, 1096, p)
	wantI32(t, frame[0], 1, "1096 fabao_id")
	pairs := pairMap(t, frame[1])
	fazhouKey := fs2server.FabaoPropNameToID("cFazhou")
	if fazhouKey <= 0 {
		t.Fatal("fabao_prop_rule 缺少 cFazhou")
	}
	wantString(t, pairs[fazhouKey]["cValue"], name, "1096 cFazhou")
	f.noMoreFrames(t)
}

// TestFabaoSetFight 覆盖 1111：设置出战 id 与 0=取消出战，各回一帧 1102。
func TestFabaoSetFight(t *testing.T) {
	f := newFabaoFixture(t)
	fid := f.fidOf("rpc_server_fabao_setfight")
	if fid != 1111 {
		t.Fatalf("setfight fid=%d want=1111", fid)
	}
	f.call(t, fid, []interface{}{int32(2)})
	if f.st.FightFabaoID != 2 {
		t.Fatalf("FightFabaoID=%d，期望 2", f.st.FightFabaoID)
	}
	p := f.nextFrame(t, f.fidOf("rpc_client_fabao_setfight"))
	frame := f.frameArgs(t, 1102, p)
	if len(frame) != 1 {
		t.Fatalf("1102 参数数=%d，期望 1（ctx 不上线）", len(frame))
	}
	wantI32(t, frame[0], 2, "1102 fabao_id")

	f.call(t, fid, []interface{}{int32(0)})
	if f.st.FightFabaoID != 0 {
		t.Fatalf("取消出战失败：FightFabaoID=%d", f.st.FightFabaoID)
	}
	p = f.nextFrame(t, 1102)
	frame = f.frameArgs(t, 1102, p)
	wantI32(t, frame[0], 0, "1102 取消出战")
	f.noMoreFrames(t)
}

// TestFabaoSwap 覆盖 1112：交换两个实例的 Pos，回两帧 1098。
func TestFabaoSwap(t *testing.T) {
	f := newFabaoFixture(t)
	fid := f.fidOf("rpc_server_fabao_swap")
	if fid != 1112 {
		t.Fatalf("swap fid=%d want=1112", fid)
	}
	f.call(t, fid, []interface{}{int32(1), int32(2)})
	if got := f.st.FabaoList[0].Pos; got != 1 {
		t.Fatalf("FabaoList[0].Pos=%d，期望 1", got)
	}
	if got := f.st.FabaoList[1].Pos; got != 0 {
		t.Fatalf("FabaoList[1].Pos=%d，期望 0", got)
	}
	for _, wantID := range []int32{1, 2} {
		p := f.nextFrame(t, 1098)
		frame := f.frameArgs(t, 1098, p)
		wantI32(t, frame[0], wantID, "1098 fabao_id")
	}
	f.noMoreFrames(t)
}

// TestRegisterFabaoHandlers 检查 8 条 C2S 全挂上，S2C 出口不进 dispatch。
func TestRegisterFabaoHandlers(t *testing.T) {
	cfg := loadFabaoCfg(t)
	d := map[int]Handler{}
	RegisterFabaoHandlers(d, cfg)

	c2s := map[string]int{
		"rpc_server_fabao_exchange_material": 1105,
		"rpc_server_fabao_init":              1106,
		"rpc_server_fabao_init_allpos":       1107,
		"rpc_server_fabao_jilian":            1108,
		"rpc_server_fabao_jilian_confirm":    1109,
		"rpc_server_fabao_set_chant":         1110,
		"rpc_server_fabao_setfight":          1111,
		"rpc_server_fabao_swap":              1112,
	}
	for name, fid := range c2s {
		fi := cfg.ByName(name)
		if fi == nil || fi.ID != fid {
			t.Fatalf("%s fid=%v，期望 %d", name, fi, fid)
		}
		if d[fid] == nil {
			t.Fatalf("dispatch 缺 %s(%d)", name, fid)
		}
	}
	if len(d) != len(c2s) {
		t.Fatalf("dispatch 有 %d 条，期望 %d：%v", len(d), len(c2s), d)
	}
	for _, name := range []string{
		"rpc_client_fabao_info", "rpc_client_fabao_iprop", "rpc_client_fabao_cprop",
		"rpc_client_fabao_fazhen_info", "rpc_client_fabao_setfight",
	} {
		if fi := cfg.ByName(name); fi != nil && d[fi.ID] != nil {
			t.Fatalf("S2C %s(%d) 不应进 dispatch", name, fi.ID)
		}
	}
}
