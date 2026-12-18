package handlers

// handlers/home_internal_test.go —— 家园协议入口与回包。

import (
	"encoding/binary"
	"fs2server/internal/config"
	proto "fs2server/internal/protocol"
	"testing"
	"time"

	"fs2server"
)

type homeFixture struct {
	cfg      *proto.RpcConfig
	st       *fs2server.PlayerState
	actor    *fs2server.PlayerActor
	dispatch map[int]Handler
}

func newHomeFixture(t *testing.T) *homeFixture {
	t.Helper()
	cfg := loadNeidanCfg(t)
	st := &fs2server.PlayerState{UID: 96001, Name: "家园协议测试", Level: 60}
	st.NormalizeHome()
	a := &fs2server.PlayerActor{
		UID:   st.UID,
		State: st,
		In:    make(chan fs2server.Msg, 16),
		Out:   make(chan []byte, 256),
	}
	d := map[int]Handler{}
	RegisterHomeHandlers(d, cfg)
	return &homeFixture{cfg: cfg, st: st, actor: a, dispatch: d}
}

func (f *homeFixture) fid(t *testing.T, fn string) int {
	t.Helper()
	fi := f.cfg.ByName(fn)
	if fi == nil {
		t.Fatalf("rpc.cfg 缺 %s", fn)
	}
	return fi.ID
}

func (f *homeFixture) invoke(t *testing.T, fn string, args []interface{}) []uint32 {
	t.Helper()
	id := f.fid(t, fn)
	h := f.dispatch[id]
	if h == nil {
		t.Fatalf("dispatch 缺 %s(%d)", fn, id)
	}
	h.Handle(f.actor, args)
	return drainBagPIDs(f.actor)
}

// TestHomeVisitSwitchesScene 进入家园必须先切到 5025 场景，再下发 1153 布局。
func TestHomeVisitSwitchesScene(t *testing.T) {
	cfg := loadNeidanCfg(t)
	st := &fs2server.PlayerState{UID: 96002, Name: "家园切场景", Level: 60}
	st.NormalizeHome()
	a := &fs2server.PlayerActor{UID: st.UID, State: st, In: make(chan fs2server.Msg, 16), Out: make(chan []byte, 256)}
	d := map[int]Handler{}
	var gotScene, gotX, gotY int32
	var pending func()
	RegisterHomeHandlers(d, cfg, HomeHooks{
		EnterHomeScene: func(_ *fs2server.PlayerActor, sceneID, x, y int32, after func()) {
			gotScene, gotX, gotY, pending = sceneID, x, y, after
		},
	})
	fi := cfg.ByName("rpc_server_visit_home")
	if fi == nil || d[fi.ID] == nil {
		t.Fatal("visit_home 未注册")
	}
	d[fi.ID].Handle(a, []interface{}{int32(st.UID)})
	if gotScene != 5025 || gotX <= 0 || gotY <= 0 {
		t.Fatalf("未切换到家园场景: scene=%d x=%d y=%d", gotScene, gotX, gotY)
	}
	if pids := drainBagPIDs(a); len(pids) != 0 {
		t.Fatalf("场景切换完成前不应下发家园布局，实际=%v", pids)
	}
	if pending == nil {
		t.Fatal("缺少场景重建完成回调")
	}
	pending()
	if pids := drainBagPIDs(a); countBagPID(pids, 1153) != 1 {
		t.Fatalf("场景重建后应下发 1153，实际=%v", pids)
	}
}

// TestHomeAccel495Key 495 里的元宝 key 必须与客户端属性表一致（iYuanBao=51），
// 否则客户端 map_id2name[key] 为 nil，余额不刷新。
func TestHomeAccel495Key(t *testing.T) {
	f := newHomeFixture(t)
	f.st.Yuanbao = 10000
	now := time.Now().Unix()
	id, _, errMsg := f.st.HomePlace("B011", 1, 0, 0, 0, now)
	if errMsg != "" {
		t.Fatalf("放置 B011 失败: %s", errMsg)
	}
	wantID, ok := config.PropNameToID("iYuanBao")
	if !ok || wantID != 51 {
		t.Fatalf("属性表 iYuanBao=%d ok=%v want 51", wantID, ok)
	}

	h := f.dispatch[f.fid(t, "rpc_server_home_dlg_jiasu_opt")]
	h.Handle(f.actor, []interface{}{int32(id), "B011"})

	found := false
	for len(f.actor.Out) > 0 {
		raw := <-f.actor.Out
		if len(raw) < 16 || binary.LittleEndian.Uint32(raw) != 495 {
			continue
		}
		if binary.LittleEndian.Uint32(raw[4:]) < 1 {
			continue
		}
		key := int32(binary.LittleEndian.Uint32(raw[8:]))
		val := int32(binary.LittleEndian.Uint32(raw[12:]))
		if key != wantID {
			t.Fatalf("495 元宝 key=%d want %d", key, wantID)
		}
		if val != int32(f.st.Yuanbao) {
			t.Fatalf("495 元宝值=%d want %d", val, f.st.Yuanbao)
		}
		found = true
	}
	if !found {
		t.Fatal("加速后未下发 495")
	}
}

// TestHomeAccel 元宝加速：按公式计价、扣元宝、立即完成、每个项目每日 3 次上限。
func TestHomeAccel(t *testing.T) {
	f := newHomeFixture(t)
	f.st.Yuanbao = 10000
	now := time.Now().Unix()
	id, _, errMsg := f.st.HomePlace("B011", 1, 0, 0, 0, now)
	if errMsg != "" {
		t.Fatalf("放置 B011 失败: %s", errMsg)
	}
	task := f.st.HomeTaskOf(id, fs2server.HomeTaskBuild)
	if task == nil {
		t.Fatal("缺少建造任务")
	}
	if price := f.st.HomeAccelPrice(task, now); price != 720 {
		t.Fatalf("加速价格=%d want 720", price)
	}

	before := f.st.Yuanbao
	pids := f.invoke(t, "rpc_server_home_dlg_jiasu_opt", []interface{}{int32(id), "B011"})
	if countBagPID(pids, 495) == 0 {
		t.Fatalf("加速后应下发 495 元宝属性，实际=%v", pids)
	}
	if f.st.Yuanbao != before-720 {
		t.Fatalf("元宝=%d want %d", f.st.Yuanbao, before-720)
	}
	if b := f.st.HomeBuildingByID(id); b == nil || b.State != 0 {
		t.Fatal("加速后建筑应完成")
	}

	// 加速次数按项目（任务）独立计数：同一项目每日 3 次，用满后拒绝。
	id2, _, _ := f.st.HomePlace("B011", 2, 0, 0, 0, now)
	task2 := f.st.HomeTaskOf(id2, fs2server.HomeTaskBuild)
	if task2 == nil {
		t.Fatal("缺少第二个建造任务")
	}
	for i := int32(3); i > 0; i-- {
		if left := f.st.HomeTaskAccelRemaining(task2); left != i {
			t.Fatalf("剩余加速次数=%d want %d", left, i)
		}
		f.st.HomeAddAccelUse(task2)
	}
	if left := f.st.HomeTaskAccelRemaining(task2); left != 0 {
		t.Fatalf("用满后剩余=%d want 0", left)
	}
	yb := f.st.Yuanbao
	f.invoke(t, "rpc_server_home_dlg_jiasu_opt", []interface{}{int32(id2), "B011"})
	if f.st.Yuanbao != yb {
		t.Fatalf("达到上限后不应扣元宝: %d -> %d", yb, f.st.Yuanbao)
	}
}

// TestHomeVisitReplaysBuildings 重进家园必须逐座补发 1180 重建场景模型。
func TestHomeVisitReplaysBuildings(t *testing.T) {
	f := newHomeFixture(t)
	now := time.Now().Unix()
	id, _, errMsg := f.st.HomePlace("B011", 1, 30, 40, 0, now)
	if errMsg != "" {
		t.Fatalf("放置 B011 失败: %s", errMsg)
	}
	for i := range f.st.Home.Tasks {
		if f.st.Home.Tasks[i].Kind == fs2server.HomeTaskBuild {
			f.st.Home.Tasks[i].FinishAt = now - 1
		}
	}
	f.st.SettleHome(now)
	drainBagPIDs(f.actor) // 丢掉放置阶段的回包

	pids := f.invoke(t, "rpc_server_visit_home", []interface{}{int32(f.st.UID)})
	if countBagPID(pids, 1180) < 1 {
		t.Fatalf("重进家园应补发 1180 重建建筑，实际=%v", pids)
	}
	if id == 0 {
		t.Fatal("建筑 id 异常")
	}
}

// TestHomeVisitHome 进入家园：下发进入/建筑/研究/科技/基础信息。
func TestHomeVisitHome(t *testing.T) {
	f := newHomeFixture(t)
	pids := f.invoke(t, "rpc_server_visit_home", []interface{}{int32(f.st.UID)})
	for _, want := range []uint32{1153, 1154, 1176, 1177, 1165, 1167, 1166, 1179, 1183} {
		if countBagPID(pids, want) == 0 {
			t.Fatalf("visit_home 缺少 %d，实际=%v", want, pids)
		}
	}

	// 他人家园本轮不开放：只提示，不回进入序列。
	pids = f.invoke(t, "rpc_server_visit_home", []interface{}{int32(99999)})
	if countBagPID(pids, 1153) != 0 {
		t.Fatalf("访问他人家园不应下发 1153，实际=%v", pids)
	}
}

// TestHomeTryLayBuilding 放置建筑成功回 1180。
func TestHomeTryLayBuilding(t *testing.T) {
	f := newHomeFixture(t)
	layout := map[string]interface{}{
		"type": "B011", "zoneid": int32(1), "pixel_x": int32(120), "pixel_y": int32(220), "dir": int32(0),
	}
	pids := f.invoke(t, "rpc_server_try_lay_building", []interface{}{layout})
	if countBagPID(pids, 1180) != 1 {
		t.Fatalf("放置后应回 1180，实际=%v", pids)
	}
	if len(f.st.Home.Buildings) != 1 || f.st.Home.Buildings[0].Type != "B011" {
		t.Fatalf("建筑未写入: %+v", f.st.Home.Buildings)
	}
	if f.st.Home.Lingqi != 90 {
		t.Fatalf("灵气=%d want 90", f.st.Home.Lingqi)
	}
}

// TestHomeResearchFlow 点击研究院回 1173，开始研究回 1176。
func TestHomeResearchFlow(t *testing.T) {
	f := newHomeFixture(t)
	now := time.Now().Unix()
	id, _, errMsg := f.st.HomePlace("B011", 1, 0, 0, 0, now)
	if errMsg != "" {
		t.Fatalf("放置 B011 失败: %s", errMsg)
	}
	// 强制建造完成。
	for i := range f.st.Home.Tasks {
		if f.st.Home.Tasks[i].Kind == fs2server.HomeTaskBuild {
			f.st.Home.Tasks[i].FinishAt = now - 1
		}
	}
	f.st.SettleHome(now)

	pids := f.invoke(t, "rpc_server_click_building", []interface{}{int32(id)})
	if countBagPID(pids, 1173) != 1 {
		t.Fatalf("点击研究院应回 1173，实际=%v", pids)
	}

	pids = f.invoke(t, "rpc_server_home_dlg_reseach_opt", []interface{}{int32(id), "S001"})
	if countBagPID(pids, 1176) != 1 {
		t.Fatalf("开始研究应回 1176，实际=%v", pids)
	}
	if f.st.Home.Lingqi != 80 {
		t.Fatalf("研究后灵气=%d want 80", f.st.Home.Lingqi)
	}
}

// TestHomeGatherOne 采集成熟灵材：发放物品并刷新灵气。
func TestHomeGatherOne(t *testing.T) {
	f := newHomeFixture(t)
	f.st.Home.Learned = append(f.st.Home.Learned, "S301")
	now := time.Now().Unix()
	id, _, errMsg := f.st.HomePlace("L011", 2, 0, 0, 0, now)
	if errMsg != "" {
		t.Fatalf("放置 L011 失败: %s", errMsg)
	}
	for i := range f.st.Home.Tasks {
		if f.st.Home.Tasks[i].Kind == fs2server.HomeTaskPlant {
			f.st.Home.Tasks[i].FinishAt = now - 1
		}
	}
	f.st.SettleHome(now)

	pids := f.invoke(t, "rpc_server_home_dlg_gain_opt", []interface{}{int32(id)})
	if countBagPID(pids, 365) == 0 {
		t.Fatalf("采集应下发 365 物品，实际=%v", pids)
	}
	if countBagPID(pids, 1166) == 0 {
		t.Fatalf("采集后应刷新 1166 灵气，实际=%v", pids)
	}
	if got := f.st.Items["ZH00103"]; got != 84 {
		t.Fatalf("收获物品数量=%d want 84", got)
	}
}

// TestHomeJiasuPrice 加速价格占位回 1163。
func TestHomeJiasuPrice(t *testing.T) {
	f := newHomeFixture(t)
	pids := f.invoke(t, "rpc_server_home_dlg_get_jiasu_price", []interface{}{int32(1), "S001"})
	if countBagPID(pids, 1163) != 1 {
		t.Fatalf("应回 1163，实际=%v", pids)
	}
}

// ---- §12 他人家园访问与点化 ----

// newVisitFixture 搭一个带 LoadHomeForVisit/SaveVisitedHome hook 的测试台。
func newVisitFixture(t *testing.T, host *fs2server.PlayerState) (*homeFixture, *int, *fs2server.PlayerState) {
	t.Helper()
	cfg := loadNeidanCfg(t)
	visitor := &fs2server.PlayerState{UID: 97001, Name: "访问者", Level: 60}
	visitor.NormalizeHome()
	a := &fs2server.PlayerActor{
		UID: visitor.UID, State: visitor,
		In: make(chan fs2server.Msg, 16), Out: make(chan []byte, 256),
	}
	d := map[int]Handler{}
	saved := 0
	savedState := host
	RegisterHomeHandlers(d, cfg, HomeHooks{
		LoadHomeForVisit: func(targetUID uint32) *fs2server.PlayerState {
			if targetUID == host.UID {
				return host
			}
			return nil
		},
		SaveVisitedHome: func(targetUID uint32, st *fs2server.PlayerState) {
			saved++
			savedState = st
		},
	})
	return &homeFixture{cfg: cfg, st: visitor, actor: a, dispatch: d}, &saved, savedState
}

func TestHomeVisitOtherSetsVisitingUID(t *testing.T) {
	host := &fs2server.PlayerState{UID: 97002, Name: "房主", Level: 60}
	host.NormalizeHome()
	host.Home.Name = "房主的家园"
	f, _, _ := newVisitFixture(t, host)

	pids := f.invoke(t, "rpc_server_visit_home", []interface{}{int32(host.UID)})
	if f.actor.VisitingUID != host.UID {
		t.Fatalf("VisitingUID=%d want %d", f.actor.VisitingUID, host.UID)
	}
	// 无 EnterHomeScene hook 时直接推布局：应含 1153（家园建筑列表）。
	if countBagPID(pids, 1153) != 1 {
		t.Fatalf("访问他人应下发目标家园布局 1153，实际=%v", pids)
	}
	// §14：访问他人家园应下发 1158 打开留言按钮（参数 home_key=目标 uid）。
	if countBagPID(pids, 1158) != 1 {
		t.Fatalf("访问他人应下发 1158 留言按钮，实际=%v", pids)
	}
	// 回访自家后清零（没有 C2S leave，客户端切场景，服务端靠下次 visit 重置）。
	f.invoke(t, "rpc_server_visit_home", []interface{}{int32(f.st.UID)})
	if f.actor.VisitingUID != 0 {
		t.Fatalf("回访自家后 VisitingUID=%d want 0", f.actor.VisitingUID)
	}
}

func TestHomeVisitOtherNotFound(t *testing.T) {
	f, _, _ := newVisitFixture(t, &fs2server.PlayerState{UID: 97002})
	// 目标 uid 不匹配 hook → 拒绝，VisitingUID 保持 0。
	f.invoke(t, "rpc_server_visit_home", []interface{}{int32(99999)})
	if f.actor.VisitingUID != 0 {
		t.Fatalf("不存在的家园不应进入访问态: %d", f.actor.VisitingUID)
	}
}

func TestHomeDianhuaOptGrantsVisitor(t *testing.T) {
	if err := fs2server.LoadHomeConfig(); err != nil {
		t.Fatal(err)
	}
	host := &fs2server.PlayerState{UID: 97002, Name: "房主", Level: 60}
	host.NormalizeHome()
	host.Home.Buildings = append(host.Home.Buildings, fs2server.HomeBuilding{
		ID: 99001, Type: "L011", State: 0, ZoneID: 1,
	})
	hostBefore := host.Home.Lingqi
	f, saved, _ := newVisitFixture(t, host)
	f.st.Home.Learned = []string{"S104"} // 加成 +1
	visitorBefore := f.st.Home.Lingqi

	// 先进入他人家园。
	f.invoke(t, "rpc_server_visit_home", []interface{}{int32(host.UID)})
	// 点化灵物。
	pids := f.invoke(t, "rpc_server_home_dlg_dianhua_opt", []interface{}{int32(99001)})
	// 访问者灵气 +6（基础 5 + 科技 1）。
	if f.st.Home.Lingqi != visitorBefore+6 {
		t.Fatalf("访问者灵气=%d want %d", f.st.Home.Lingqi, visitorBefore+6)
	}
	if host.Home.Lingqi != hostBefore {
		t.Fatalf("被访者灵气被改: %d want %d", host.Home.Lingqi, hostBefore)
	}
	if host.Home.DianhuaCount[99001] != 1 {
		t.Fatalf("点化次数=%d want 1", host.Home.DianhuaCount[99001])
	}
	if *saved != 1 {
		t.Fatalf("SaveVisitedHome 调用次数=%d want 1", *saved)
	}
	// 1166 灵气刷新 + 1169 点化面板。
	if countBagPID(pids, 1166) != 1 || countBagPID(pids, 1169) != 1 {
		t.Fatalf("点化后应回 1166+1169，实际=%v", pids)
	}
}

func TestHomeDianhuaOptRejectInOwnHome(t *testing.T) {
	host := &fs2server.PlayerState{UID: 97002, Name: "房主", Level: 60}
	host.NormalizeHome()
	host.Home.Buildings = append(host.Home.Buildings, fs2server.HomeBuilding{ID: 99001, Type: "L011", State: 0})
	f, saved, _ := newVisitFixture(t, host)
	before := f.st.Home.Lingqi

	// 未进入他人家园（VisitingUID=0）直接点化 → 拒绝。
	f.invoke(t, "rpc_server_home_dlg_dianhua_opt", []interface{}{int32(99001)})
	if f.st.Home.Lingqi != before {
		t.Fatalf("自家点化不应加灵气: %d want %d", f.st.Home.Lingqi, before)
	}
	if host.Home.DianhuaCount[99001] != 0 || *saved != 0 {
		t.Fatal("自家点化不应改动被访者家园")
	}
}

// ---- 法宝灌注 1189（§13）----

func newInfuseFixture(t *testing.T) *homeFixture {
	t.Helper()
	f := newHomeFixture(t)
	f.st.Home.Lingqi = 100
	fabao := fs2server.NewFabaoInstance(101)
	fabao.FabaoID, fabao.TypeID, fabao.Pos = 101, 101, 1
	fabao.Grade, fabao.Exp = 1, 0
	f.st.FabaoList = []fs2server.FabaoInstance{fabao}
	f.st.Home.Buildings = append(f.st.Home.Buildings,
		fs2server.HomeBuilding{ID: 1, Type: "B051", ZoneID: 1, State: 0})
	return f
}

func TestHomeFabaoInfuseOpt(t *testing.T) {
	f := newInfuseFixture(t)
	pids := f.invoke(t, "rpc_server_home_dlg_fabao_exp_opt", []interface{}{int32(1), int32(101)})
	if f.st.Home.Lingqi != 90 {
		t.Fatalf("灌注后灵气=%d want 90", f.st.Home.Lingqi)
	}
	if f.st.FabaoList[0].Grade != 3 || f.st.FabaoList[0].Exp != 200 {
		t.Fatalf("灌注后 grade=%d exp=%d want 3/200", f.st.FabaoList[0].Grade, f.st.FabaoList[0].Exp)
	}
	// 应回法宝属性（iProp）+ 灵气刷新。
	if countBagPID(pids, uint32(f.fid(t, "rpc_client_fabao_iprop"))) == 0 {
		t.Fatalf("灌注后应回法宝属性，实际 pid=%v", pids)
	}
	if countBagPID(pids, uint32(f.fid(t, "rpc_client_home_lingqi_info"))) == 0 {
		t.Fatalf("灌注后应回灵气刷新，实际 pid=%v", pids)
	}
}

func TestHomeFabaoInfuseOptReject(t *testing.T) {
	f := newInfuseFixture(t)
	before := f.st.Home.Lingqi
	// 灵气不足时拒绝，不改状态。
	f.st.Home.Lingqi = 5
	pids := f.invoke(t, "rpc_server_home_dlg_fabao_exp_opt", []interface{}{int32(1), int32(101)})
	if f.st.Home.Lingqi != 5 || f.st.FabaoList[0].Exp != 0 {
		t.Fatalf("拒绝后状态被改: lingqi=%d exp=%d", f.st.Home.Lingqi, f.st.FabaoList[0].Exp)
	}
	if countBagPID(pids, uint32(f.fid(t, "rpc_client_fabao_iprop"))) != 0 {
		t.Fatalf("拒绝不应回法宝属性，实际 pid=%v", pids)
	}
	_ = before
}

// ---- 庭院留言评分 1185/1204（§14）----

type commentFixture struct {
	*homeFixture
	host       *fs2server.PlayerState
	notified   []interface{}
	savedCount int
}

func newCommentFixture(t *testing.T) *commentFixture {
	t.Helper()
	base := newHomeFixture(t)
	host := &fs2server.PlayerState{UID: 88001, Name: "被评家园主", Level: 60}
	host.NormalizeHome()
	host.Home.Name = "甲的家园"

	cf := &commentFixture{homeFixture: base, host: host}
	// 访客处于访问该家园的状态（正常链路：visit_home → 1158 弹留言按钮）。
	base.actor.VisitingUID = host.UID
	// 单独注册带 hook 的 dispatch（留言需要跨玩家读写）。
	d := map[int]Handler{}
	RegisterHomeHandlers(d, base.cfg, HomeHooks{
		LoadHomeForVisit: func(uid uint32) *fs2server.PlayerState {
			if uid == host.UID {
				return host
			}
			return nil
		},
		SaveVisitedHome: func(uid uint32, st *fs2server.PlayerState) {
			cf.savedCount++
		},
		NotifyOwnerComment: func(uid uint32, comment fs2server.HomeComment) {
			cf.notified = fs2server.HomeCommentRows([]fs2server.HomeComment{comment})
		},
	})
	base.dispatch = d
	return cf
}

func TestHomeCommentOpt(t *testing.T) {
	f := newCommentFixture(t)
	// A(访客) 给 B(88001) 的家园留言：home_key 是 B 的 uid 十进制字符串。
	key := fs2server.HomeCommentKey(88001)
	pids := f.invoke(t, "rpc_server_comment_courtyard", []interface{}{key, "风景不错", int32(6)})
	if len(f.host.Home.Comments) != 1 {
		t.Fatalf("被评家园未收到留言: %+v", f.host.Home.Comments)
	}
	c := f.host.Home.Comments[0]
	if c.UID != f.st.UID || c.Name != f.st.Name || c.Count != 6 || c.Comment != "风景不错" {
		t.Fatalf("留言字段错: %+v", c)
	}
	if f.savedCount != 0 {
		t.Fatalf("留言只走 NotifyOwnerComment，不应触发点化写回，实际 %d 次", f.savedCount)
	}
	if len(f.notified) != 1 {
		t.Fatalf("应推送给家园主 1150，实际 %v", f.notified)
	}
	// 写留言回 success tip（系统提示）而非 S2C 刷新。
	_ = pids
}

func TestHomeCommentQuery(t *testing.T) {
	f := newCommentFixture(t)
	// 先塞两条留言到被评家园。
	_ = fs2server.HomeAddComment(f.host, 111, "甲", 5, "留言一", 1700000000)
	_ = fs2server.HomeAddComment(f.host, 222, "乙", 7, "留言二", 1700000100)

	pids := f.invoke(t, "rpc_server_query_courtyard_comment", []interface{}{fs2server.HomeCommentKey(88001)})
	if countBagPID(pids, uint32(f.fid(t, "rpc_client_home_comment_history"))) != 1 {
		t.Fatalf("查询应回 1159 历史，实际 pid=%v", pids)
	}
}

func TestHomeCommentReject(t *testing.T) {
	f := newCommentFixture(t)
	// 非法 home_key 拒绝，不写入。
	f.invoke(t, "rpc_server_comment_courtyard", []interface{}{"bad_key", "留言", int32(5)})
	if len(f.host.Home.Comments) != 0 || f.savedCount != 0 {
		t.Fatal("非法 home_key 不应写入留言")
	}
	// 目标家园不存在，拒绝。
	f.invoke(t, "rpc_server_comment_courtyard", []interface{}{fs2server.HomeCommentKey(99999), "留言", int32(5)})
	if len(f.host.Home.Comments) != 0 {
		t.Fatal("目标家园不存在不应写入留言")
	}
	// §14：必须正在访问该家园才能留言（防知道 uid 就刷留言）。
	f.actor.VisitingUID = 0
	f.invoke(t, "rpc_server_comment_courtyard", []interface{}{fs2server.HomeCommentKey(88001), "留言", int32(5)})
	if len(f.host.Home.Comments) != 0 || len(f.notified) != 0 {
		t.Fatal("未访问目标家园不应能留言")
	}
}
