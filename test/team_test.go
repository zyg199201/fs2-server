package test

import (
	"fmt"
	"runtime"
	"sync"
	"testing"
	"time"

	"fs2server"
	"fs2server/handlers"
	"fs2server/internal/protocol"
)

// actorOf 构造一个已注册格式的 actor。
// 显式同时填 PlayerActor.UID 与 State.UID，保证 a.UID == a.State.UID
// （World 的权威键是 State.UID，见 Task 12 I1 修复）。
func actorOf(uid uint32, name string) *fs2server.PlayerActor {
	return &fs2server.PlayerActor{
		UID:   uid,
		State: &fs2server.PlayerState{UID: uid, Name: name},
		In:    make(chan fs2server.Msg, 10),
		Out:   make(chan []byte, 10),
	}
}

func TestTeamCreateAndJoin(t *testing.T) {
	w := fs2server.NewWorld()
	tm := fs2server.NewTeamManager(w, nil)

	a1 := actorOf(1, "a")
	a2 := actorOf(2, "b")
	w.Register(a1)
	w.Register(a2)

	// 队长
	tm.HandleCreate(1)
	team := tm.ByUID(1)
	if team == nil {
		t.Fatal("no team")
	}
	if team.LeaderUID != 1 {
		t.Fatalf("leader=%d", team.LeaderUID)
	}
	if len(team.Members) != 1 {
		t.Fatalf("members=%d", len(team.Members))
	}

	// 加入
	if !tm.HandleJoin(2, 1) {
		t.Fatal("join failed")
	}
	if len(team.Members) != 2 {
		t.Fatalf("members=%d want=2", len(team.Members))
	}

	// 凑满 5 人
	w.Register(actorOf(3, "c"))
	w.Register(actorOf(4, "d"))
	w.Register(actorOf(5, "e"))
	tm.HandleJoin(3, 1)
	tm.HandleJoin(4, 1)
	tm.HandleJoin(5, 1)
	if len(team.Members) != 5 {
		t.Fatalf("members=%d want=5", len(team.Members))
	}

	// 第 6 人应被拒
	w.Register(actorOf(6, "f"))
	if tm.HandleJoin(6, 1) {
		t.Fatal("over-cap join should be refused")
	}
}

func TestTeamLeaveAndRefuse(t *testing.T) {
	w := fs2server.NewWorld()
	tm := fs2server.NewTeamManager(w, nil)
	w.Register(actorOf(1, "a"))
	w.Register(actorOf(2, "b"))

	tm.HandleCreate(1)
	if !tm.HandleJoin(2, 1) {
		t.Fatal("join")
	}
	tm.HandleLeave(2)
	team := tm.ByUID(1)
	if _, exists := team.Members[2]; exists {
		t.Fatal("member 2 still in team")
	}

	// 拒绝一个不存在的邀请：不应 panic，也不应改动队伍
	tm.HandleRefuse(1, 2)
	if len(team.Members) != 1 {
		t.Fatalf("members=%d want=1", len(team.Members))
	}

	// 接受一个无邀请记录的目标：HandleJoin 目标 uid 不在队伍，走正常流程
	if tm.HandleAccept(1, 99) {
		t.Fatal("accept for unknown target should not join")
	}
}

// 并发：多个客户端同时加入，不应丢失或死锁。
// 断言只查上限（哪 4 个成功在并发下不确定），不断言精确成功集合。
func TestTeamConcurrentJoin(t *testing.T) {
	w := fs2server.NewWorld()
	tm := fs2server.NewTeamManager(w, nil)
	w.Register(actorOf(1, "leader"))
	tm.HandleCreate(1)

	var wg sync.WaitGroup
	for i := 2; i <= 10; i++ {
		wg.Add(1)
		go func(uid uint32) {
			defer wg.Done()
			w.Register(actorOf(uid, string(rune('a'+uid))))
			tm.HandleJoin(uid, 1)
		}(uint32(i))
	}
	wg.Wait()

	// 只有前 4 个（加上 leader 共 5 人）应成功
	team := tm.ByUID(1)
	if len(team.Members) > 5 {
		t.Fatalf("members=%d want<=5", len(team.Members))
	}
}

// HandleAccept 与 HandleJoin 之间不能嵌套 team.mu（brief 的原始写法会死锁）。
// 这里显式并发压一遍：leader 反复 accept，申请者并发 join。
func TestTeamAcceptJoinNoDeadlock(t *testing.T) {
	w := fs2server.NewWorld()
	tm := fs2server.NewTeamManager(w, nil)
	w.Register(actorOf(1, "leader"))
	tm.HandleCreate(1)

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			tm.HandleAccept(1, 2)
			tm.HandleRefuse(1, 3)
		}()
	}
	wg.Wait()

	team := tm.ByUID(1)
	if team == nil || team.LeaderUID != 1 {
		t.Fatal("team vanished or leader changed")
	}
	if len(team.Members) != 1 {
		t.Fatalf("members=%d want=1", len(team.Members))
	}
}

// RegisterTeamHandlers 应把全部组队协议登记进 dispatch 表；
// 并且经 handler 入口调一次 join，确认 fid→业务链是通的。
func TestTeamHandlersRegister(t *testing.T) {
	cfg := loadCfg(t)
	w := fs2server.NewWorld()
	tm := fs2server.NewTeamManager(w, cfg)
	w.Register(actorOf(1, "a"))
	w.Register(actorOf(2, "b"))

	dispatch := map[int]handlers.Handler{}
	handlers.RegisterTeamHandlers(dispatch, cfg, tm, handlers.TeamBattleHooks{})
	// 5 条基础（347/351/353/343/355）+ S1 接线新增的 348 带参建队、352 踢人、
	// 362 位置拉取 + S1-15/16/17 的 364 暂离、344 召回、356 归队
	// + 队伍列表/申请流的 360 分页、363 申请、349 拉申请、346 清申请
	// + 第二批的 345/350/354/357/358/359/361
	// + 组队阵法：rpc_server_lineup_info / rpc_server_lineup_set_default → 共 24 条
	if len(dispatch) != 24 {
		t.Fatalf("dispatch=%d want=24", len(dispatch))
	}
	tempLeave := cfg.ByName("rpc_server_temp_leave")
	callBack := cfg.ByName("rpc_server_call_back_member")
	returnTeam := cfg.ByName("rpc_server_return_team")
	if tempLeave == nil || tempLeave.ID != 364 || callBack == nil || callBack.ID != 344 || returnTeam == nil || returnTeam.ID != 356 {
		t.Fatalf("tempLeave=%v callBack=%v returnTeam=%v（S1-15/16/17 的 364/344/356 缺失）", tempLeave, callBack, returnTeam)
	}
	fetchPage := cfg.ByName("rpc_server_team_fetch_page")
	tryJoin := cfg.ByName("rpc_server_team_try_join_team")
	getReqList := cfg.ByName("rpc_server_get_req_list")
	clearReqList := cfg.ByName("rpc_server_clear_req_list")
	if fetchPage == nil || fetchPage.ID != 360 || tryJoin == nil || tryJoin.ID != 363 ||
		getReqList == nil || getReqList.ID != 349 || clearReqList == nil || clearReqList.ID != 346 {
		t.Fatalf("fetchPage=%v tryJoin=%v getReqList=%v clearReqList=%v（360/363/349/346 缺失）",
			fetchPage, tryJoin, getReqList, clearReqList)
	}
	batch2 := map[string]int{
		"rpc_server_change_leader":              345,
		"rpc_server_invite_member":              350,
		"rpc_server_recommand_captain":          354,
		"rpc_server_return_team_item":           357,
		"rpc_server_team_change_pos":            358,
		"rpc_server_team_change_team_task_info": 359,
		"rpc_server_team_member_buff_info":      361,
	}
	for name, want := range batch2 {
		fi := cfg.ByName(name)
		if fi == nil || fi.ID != want {
			t.Fatalf("%s=%v want fid=%d（第二批协议缺失）", name, fi, want)
		}
		if _, ok := dispatch[want]; !ok {
			t.Fatalf("dispatch 缺 fid=%d（%s）", want, name)
		}
	}
	kick := cfg.ByName("rpc_server_kick_member")
	pos := cfg.ByName("rpc_server_team_member_pos")
	createInfo := cfg.ByName("rpc_server_create_team_with_info")
	if kick == nil || kick.ID != 352 || pos == nil || pos.ID != 362 || createInfo == nil || createInfo.ID != 348 {
		t.Fatalf("kick=%v pos=%v createInfo=%v（S1 新登记的 352/362/348 缺失）", kick, pos, createInfo)
	}

	// rpc_server_join_team fid=351
	join := cfg.ByName("rpc_server_join_team")
	if join == nil || join.ID != 351 {
		t.Fatalf("join_team fid=%v", join)
	}
	create := cfg.ByName("rpc_server_create_team")
	if create == nil {
		t.Fatal("create_team missing")
	}
	// create_team 无有效参数
	dispatch[create.ID].Handle(w.ByUID(1), nil)
	if tm.ByUID(1) == nil {
		t.Fatal("create handler did not create team")
	}
	// join_team 带 target_uid
	dispatch[join.ID].Handle(w.ByUID(2), []interface{}{int32(1)})
	team := tm.ByUID(2)
	if team == nil || team.ID != tm.ByUID(1).ID {
		t.Fatal("join handler did not join team")
	}
}

// I1 回归：同一 uid 并发加入两个不同的队时，byUID[uid] 必须单值——
// 后到仲裁的那次 HandleJoin 必须把自己写入的 Members 回滚掉，
// 否则留下幽灵成员（永久占名额 + 队伍永远不空、走不到销毁路径）。
//
// 两个前提让这段窗口真的可触发：
//  1. runtime.GOMAXPROCS —— go test -cpu=1 会把并行度压到 1，两个 HandleJoin
//     就会被完全串行化（段 1 里第二个 goroutine 直接看到 uid 已有主），窗口
//     永远撞不上，回归测试会假绿。这里恢复成真实核数。
//  2. 内层 8000 轮 —— 段 1 的"uid 无主"判断与段 3 的写入之间没有锁保护，
//     交错是否发生取决于调度器（本机实测发生率约 0.3%/轮）。多轮重复把
//     "未修复代码必然失败"的概率抬到 1 - 0.997^8000 ≈ 1，不靠单次撞运气。
func TestTeamConcurrentJoinSameUIDTwoTeams(t *testing.T) {
	if n := runtime.NumCPU(); n > 1 {
		runtime.GOMAXPROCS(n)
	}
	const rounds = 8000
	for r := 0; r < rounds; r++ {
		w := fs2server.NewWorld()
		tm := fs2server.NewTeamManager(w, nil)

		// 两队各 4 人，都还差 1 人满员：uid=99 在段 2 的上限校验上两边都能过，
		// 竞争才会落到段 3 的 byUID 复核上。
		for _, uid := range []uint32{1, 2, 3, 4, 5, 6, 7, 8} {
			w.Register(actorOf(uid, fmt.Sprintf("p%d", uid)))
		}
		tm.HandleCreate(1)
		tm.HandleCreate(2)
		tm.HandleJoin(3, 1)
		tm.HandleJoin(4, 1)
		tm.HandleJoin(5, 1)
		tm.HandleJoin(6, 2)
		tm.HandleJoin(7, 2)
		tm.HandleJoin(8, 2)

		w.Register(actorOf(99, "dup"))
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			tm.HandleJoin(99, 1)
		}()
		go func() {
			defer wg.Done()
			tm.HandleJoin(99, 2)
		}()
		wg.Wait()

		team1 := tm.ByUID(1)
		team2 := tm.ByUID(2)
		if team1 == nil || team2 == nil {
			t.Fatalf("round %d: team vanished", r)
		}

		// byUID[99] 只指向其中一个队
		owner := tm.ByUID(99)
		if owner == nil || (owner.ID != team1.ID && owner.ID != team2.ID) {
			t.Fatalf("round %d: byUID(99)=%v, want team1(%d) or team2(%d)",
				r, owner, team1.ID, team2.ID)
		}
		var ghost *fs2server.Team
		if owner.ID == team1.ID {
			ghost = team2
		} else {
			ghost = team1
		}
		// 输掉仲裁的那一队不得残留 99
		if _, ok := ghost.Members[99]; ok {
			t.Fatalf("round %d: ghost member 99 left in team %d", r, ghost.ID)
		}
		// 成员总数守恒：4 + 4 + 1（99 只算一次）
		if got := len(team1.Members) + len(team2.Members); got != 9 {
			t.Fatalf("round %d: total members=%d want=9 (team1=%d team2=%d)",
				r, got, len(team1.Members), len(team2.Members))
		}
		if len(owner.Members) != 5 || len(ghost.Members) != 4 {
			t.Fatalf("round %d: owner=%d ghost=%d want=5/4",
				r, len(owner.Members), len(ghost.Members))
		}
	}
}

// S0-4：TeamMember.SceneID 必须取 State.SceneID（场景 id），不是 State.ServerID
// （分线/服务器号）。取错字段时 341 位置广播与队伍面板拿不到真实场景。
func TestTeamMemberSceneID(t *testing.T) {
	w := fs2server.NewWorld()
	tm := fs2server.NewTeamManager(w, nil)

	a := actorOf(1, "leader")
	a.State.SceneID = 1001
	a.State.ServerID = 7 // 干扰项：取错字段会读到 7
	w.Register(a)

	tm.HandleCreate(1)
	team := tm.ByUID(1)
	if team == nil {
		t.Fatal("no team")
	}
	m := team.Members[1]
	if m == nil {
		t.Fatal("member 1 missing")
	}
	if m.SceneID != 1001 {
		t.Fatalf("member SceneID=%d want=1001（取了 ServerID 会得到 7）", m.SceneID)
	}
}

// S0-5：移动后坐标快照必须回写进队伍成员表（341 广播/面板的数据源）。
func TestTeamMemberPosUpdate(t *testing.T) {
	w := fs2server.NewWorld()
	tm := fs2server.NewTeamManager(w, nil)

	a := actorOf(1, "leader")
	a.State.SceneID = 1001
	w.Register(a)
	b := actorOf(2, "mate")
	b.State.SceneID = 1001
	w.Register(b)

	tm.HandleCreate(1)
	if !tm.HandleJoin(2, 1) {
		t.Fatal("join failed")
	}
	team := tm.ByUID(1)

	tm.UpdateMemberPos(2, 1002, 345, 678)
	m := team.Members[2]
	if m == nil {
		t.Fatal("member 2 missing")
	}
	if m.SceneID != 1002 || m.X != 345 || m.Y != 678 {
		t.Fatalf("member pos=(scene %d, %.0f, %.0f) want=(1002, 345, 678)",
			m.SceneID, m.X, m.Y)
	}
	// 只回写目标 uid，队友不受影响
	if l := team.Members[1]; l.SceneID != 1001 || l.X != 0 || l.Y != 0 {
		t.Fatalf("leader 快照被误改: scene=%d (%.0f,%.0f)", l.SceneID, l.X, l.Y)
	}

	// 不在队伍 / 队伍里已无该 uid：静默返回，不 panic
	tm.UpdateMemberPos(99, 1001, 1, 2)
	tm.HandleLeave(2)
	tm.UpdateMemberPos(2, 1003, 9, 9)
	if _, ok := team.Members[2]; ok {
		t.Fatal("member 2 已退队仍在队列表里")
	}
}

// S1-5：339 team_info 快照（msg_team_info_t）。
// 客户端 teampanel.lua.dec 用 member_windows[member.pos+1] 落位、online!=1 挂
// 离线遮罩、state=-1 才允许点召唤——这三条都是"错一位就看得见"的硬约束。
func TestTeamSnapshot(t *testing.T) {
	w := fs2server.NewWorld()
	tm := fs2server.NewTeamManager(w, nil)
	for _, uid := range []uint32{1, 2, 3} {
		a := actorOf(uid, fmt.Sprintf("p%d", uid))
		a.State.Level = 10 * uid
		w.Register(a)
	}
	tm.HandleCreate(1)
	if !tm.HandleJoin(2, 1) || !tm.HandleJoin(3, 1) {
		t.Fatal("join failed")
	}
	team := tm.ByUID(1)

	// MemberUIDs：pos 顺序 = 切片下标，队长固定 0 号位，其余 uid 升序
	uids := tm.MemberUIDs(1)
	if len(uids) != 3 {
		t.Fatalf("MemberUIDs=%v want 3 个", uids)
	}
	if uids[0] != 1 {
		t.Fatalf("pos 0 应给队长 uid=1，实得 %v", uids)
	}
	if again := tm.MemberUIDs(1); len(again) != 3 || again[0] != 1 || again[1] != 2 || again[2] != 3 {
		t.Fatalf("顺序不稳定：%v", again)
	}
	if got := tm.MemberUIDs(99); got != nil {
		t.Fatalf("不在队伍的 uid 应返回 nil，实得 %v", got)
	}

	snap := tm.Snapshot(team)
	if snap == nil {
		t.Fatal("Snapshot 返回 nil")
	}
	for _, k := range []string{"teamid", "leader", "average_level", "lineup", "members", "name", "mainType", "subType"} {
		if _, ok := snap[k]; !ok {
			t.Fatalf("msg_team_info_t 缺字段 %q，实得 %v", k, snap)
		}
	}
	if snap["teamid"] != int32(team.ID) || snap["leader"] != int32(1) {
		t.Fatalf("teamid/leader=%v/%v", snap["teamid"], snap["leader"])
	}
	if snap["average_level"] != int32(20) { // (10+20+30)/3
		t.Fatalf("average_level=%v want 20", snap["average_level"])
	}

	members, ok := snap["members"].([]interface{})
	if !ok {
		t.Fatalf("members 类型 %T", snap["members"])
	}
	if len(members) != 3 {
		t.Fatalf("members=%d want 3", len(members))
	}
	wantMemberKeys := []string{"uid", "state", "pos", "online", "detail_version",
		"fight_summon_icon", "zhenyuangu", "auto_mission", "xiaoyaoyou"}
	for i, raw := range members {
		m, ok := raw.(map[string]interface{})
		if !ok {
			t.Fatalf("members[%d] 类型 %T", i, raw)
		}
		for _, k := range wantMemberKeys {
			if _, ok := m[k]; !ok {
				t.Fatalf("member_t 缺字段 %q，实得 %v", k, m)
			}
		}
		if got := m["pos"]; got != int32(i) { // pos 必须连续 0..4
			t.Fatalf("members[%d].pos=%v want %d（客户端按 pos+1 落位）", i, got, i)
		}
		if got := m["online"]; got != int32(1) {
			t.Fatalf("members[%d].online=%v want 1（否则显示离线遮罩）", i, got)
		}
		if got := m["state"]; got != int32(fs2server.TeamMemberNormal) {
			t.Fatalf("members[%d].state=%v want 0", i, got)
		}
		if got := m["uid"]; got != int32(uids[i]) {
			t.Fatalf("members[%d].uid=%v want %d", i, got, uids[i])
		}
	}

	// 暂离态透传 -1（召唤按钮只在 -1 时可点），且 0 号位不受影响
	team.Members[2].State = fs2server.TeamMemberTempLeave
	if got := tm.Snapshot(team)["members"].([]interface{})[1].(map[string]interface{})["state"]; got != int32(-1) {
		t.Fatalf("暂离成员 state=%v want -1", got)
	}
	team.Members[2].State = fs2server.TeamMemberNormal

	if tm.Snapshot(nil) != nil {
		t.Fatal("Snapshot(nil) 应返回 nil")
	}
}

// 槽位固定不漂移（S1-5 规格微调，team-lead 批准）：
// 客户端按 member_windows[pos+1] 渲染头像格，所以退队/补位绝不能重排他人槽位，
// 补位者必须复用被释放的那个槽。
func TestTeamMemberSlotStable(t *testing.T) {
	w := fs2server.NewWorld()
	tm := fs2server.NewTeamManager(w, nil)
	for _, uid := range []uint32{1, 2, 3, 4} {
		w.Register(actorOf(uid, fmt.Sprintf("p%d", uid)))
	}
	tm.HandleCreate(1)
	if !tm.HandleJoin(2, 1) || !tm.HandleJoin(3, 1) {
		t.Fatal("join failed")
	}
	team := tm.ByUID(1)

	posOf := func(uid uint32) int32 {
		m := team.Members[uid]
		if m == nil {
			t.Fatalf("成员 %d 不在队伍表", uid)
		}
		return m.Pos
	}
	// 建队 0 号位给队长，入队按最小空槽依次补位
	if got := posOf(1); got != 0 {
		t.Fatalf("队长 pos=%d want 0", got)
	}
	if got := posOf(2); got != 1 {
		t.Fatalf("成员2 pos=%d want 1", got)
	}
	if got := posOf(3); got != 2 {
		t.Fatalf("成员3 pos=%d want 2", got)
	}

	// 退 pos=1 → 该槽释放，pos0/pos2 不重排
	tm.HandleLeave(2)
	if _, ok := team.Members[2]; ok {
		t.Fatal("成员 2 已退队但仍在成员表")
	}
	if got := posOf(1); got != 0 {
		t.Fatalf("退队后队长 pos 漂移为 %d，want 0", got)
	}
	if got := posOf(3); got != 2 {
		t.Fatalf("退队后成员3 pos 漂移为 %d，want 2（不得重排）", got)
	}

	// 新人入队必须复用被释放的 pos=1，而不是追加到 3
	if !tm.HandleJoin(4, 1) {
		t.Fatal("新成员入队失败")
	}
	if got := posOf(4); got != 1 {
		t.Fatalf("补位成员 pos=%d want 1（应复用空槽，而非重排/追加）", got)
	}
	if got := posOf(3); got != 2 {
		t.Fatalf("补位后成员3 pos=%d want 2（不得重排）", got)
	}

	// 快照的 pos 仍是 0..2 连续，且与成员表一致
	members := tm.Snapshot(team)["members"].([]interface{})
	if len(members) != 3 {
		t.Fatalf("members=%d want 3", len(members))
	}
	seen := map[int32]uint32{}
	for i, raw := range members {
		m := raw.(map[string]interface{})
		pos := m["pos"].(int32)
		if pos != int32(i) {
			t.Fatalf("快照 members[%d].pos=%d，要求按 pos 升序连续 0..2", i, pos)
		}
		if _, dup := seen[pos]; dup {
			t.Fatalf("pos %d 重复出现", pos)
		}
		seen[pos] = uint32(m["uid"].(int32))
	}
	if seen[0] != 1 || seen[1] != 4 || seen[2] != 3 {
		t.Fatalf("槽位归属=%v want {0:1, 1:4, 2:3}", seen)
	}
	// MemberUIDs 与快照同序（339/341 共用序源）
	if uids := tm.MemberUIDs(1); len(uids) != 3 || uids[0] != 1 || uids[1] != 4 || uids[2] != 3 {
		t.Fatalf("MemberUIDs=%v want [1 4 3]", uids)
	}
}

// ===== S1-6/S1-7 接线测试：339/341 广播（短轮询/确定性排空，遵守 S1 测试债约定） =====
//
// 约定：dispatch.Handle 在测试 goroutine 里同步执行，Handle 返回时全部广播帧
// 已进 actor.Out —— 所以正向断言用确定性排空（drainTeamOut），负向断言
// （"不该收到"）用短轮询到超时，绝不做"单次非阻塞读即判负"。

// drainTeamOut 排空 actor.Out 的当前积压，返回原始帧列表。
func drainTeamOut(a *fs2server.PlayerActor) [][]byte {
	var out [][]byte
	for {
		select {
		case f := <-a.Out:
			out = append(out, f)
		default:
			return out
		}
	}
}

// teamFramesOf 取帧列表里指定 fid 的帧并解成 map（339/341 均单 struct 值）。
func teamFramesOf(t *testing.T, cfg *proto.RpcConfig, frames [][]byte, fid int) []map[string]interface{} {
	t.Helper()
	var out []map[string]interface{}
	for _, f := range frames {
		if int(framePID(t, f)) != fid {
			continue
		}
		pak, err := proto.ParseFPacket(f)
		if err != nil {
			t.Fatalf("ParseFPacket: %v", err)
		}
		vals, err := proto.UnpackCall(cfg, fid, pak)
		if err != nil {
			t.Fatalf("UnpackCall fid=%d: %v", fid, err)
		}
		if len(vals) != 1 {
			t.Fatalf("fid=%d 解出 %d 个值，want 1", fid, len(vals))
		}
		m, ok := vals[0].(map[string]interface{})
		if !ok {
			t.Fatalf("fid=%d 首值类型 %T，want map", fid, vals[0])
		}
		out = append(out, m)
	}
	return out
}

// waitTeamSilence 短轮询确认 timeout 内 actor.Out 没有新帧（负向断言专用）。
func waitTeamSilence(t *testing.T, a *fs2server.PlayerActor, timeout time.Duration, what string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		select {
		case f := <-a.Out:
			t.Fatalf("%s：不应收到帧（fid=%d）", what, framePID(t, f))
		default:
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// teamSetup 两人队：1 队长 + 2 成员，dispatch 已注册，各自排空建队帧。
func teamSetup(t *testing.T) (*proto.RpcConfig, map[int]handlers.Handler, *fs2server.World, *fs2server.TeamManager) {
	t.Helper()
	cfg := loadCfg(t)
	w := fs2server.NewWorld()
	tm := fs2server.NewTeamManager(w, cfg)
	for _, uid := range []uint32{1, 2, 3} {
		w.Register(actorOf(uid, string(rune('a'+int(uid)-1))))
	}
	dispatch := map[int]handlers.Handler{}
	handlers.RegisterTeamHandlers(dispatch, cfg, tm, handlers.TeamBattleHooks{})
	create := cfg.ByName("rpc_server_create_team")
	join := cfg.ByName("rpc_server_join_team")
	dispatch[create.ID].Handle(w.ByUID(1), nil)
	dispatch[join.ID].Handle(w.ByUID(2), []interface{}{int32(1)})
	team := tm.ByUID(1)
	if team == nil || len(tm.MemberUIDs(1)) != 2 {
		t.Fatal("teamSetup: 建队/入队失败")
	}
	for _, uid := range []uint32{1, 2} {
		drainTeamOut(w.ByUID(uid))
	}
	return cfg, dispatch, w, tm
}

// teamMemberUIDsOf 从 339 解码结果里按序取 members[].uid。
func teamMemberUIDsOf(t *testing.T, info map[string]interface{}) []int32 {
	t.Helper()
	raw, ok := info["members"].([]interface{})
	if !ok {
		t.Fatalf("339 members 字段缺失或类型错: %T", info["members"])
	}
	uids := make([]int32, 0, len(raw))
	for _, m := range raw {
		mm := m.(map[string]interface{})
		uids = append(uids, mm["uid"].(int32))
	}
	return uids
}

// TestTeamCreateBroadcastsInfo（S1-10）：建队成功后队长收到 339，
// 顶层 8 字段 + member 9 字段齐全，队长固定 0 号槽。
func TestTeamCreateBroadcastsInfo(t *testing.T) {
	cfg, dispatch, w, _ := teamSetup(t)
	// teamSetup 已排空建队帧；这里重开一支独立队伍验证"建队即广播"
	w.Register(actorOf(7, "g"))
	dispatch[cfg.ByName("rpc_server_create_team").ID].Handle(w.ByUID(7), nil)

	frames := drainTeamOut(w.ByUID(7))
	infos := teamFramesOf(t, cfg, frames, 339)
	if len(infos) != 1 {
		t.Fatalf("建队后应恰收到 1 帧 339，实得 %d（帧总数 %d）", len(infos), len(frames))
	}
	info := infos[0]
	for _, k := range []string{"teamid", "leader", "average_level", "lineup", "members", "name", "mainType", "subType"} {
		if _, ok := info[k]; !ok {
			t.Fatalf("339 顶层缺字段 %q", k)
		}
	}
	if int(info["leader"].(int32)) != 7 {
		t.Fatalf("leader=%v want 7", info["leader"])
	}
	members, ok := info["members"].([]interface{})
	if !ok || len(members) != 1 {
		t.Fatalf("建队后 members=%v want 1 人", info["members"])
	}
	m0 := members[0].(map[string]interface{})
	for _, k := range []string{"uid", "state", "pos", "online", "detail_version", "fight_summon_icon", "zhenyuangu", "auto_mission", "xiaoyaoyou"} {
		if _, ok := m0[k]; !ok {
			t.Fatalf("member 缺字段 %q", k)
		}
	}
	if int(m0["uid"].(int32)) != 7 || int(m0["pos"].(int32)) != 0 || int(m0["online"].(int32)) != 1 {
		t.Fatalf("member[0]=%v want uid=7 pos=0 online=1", m0)
	}
	// detail_version 必须 > 0：客户端 player_prop_cache 的刷新条件是
	// `prop.detail_version < version`，进场景占位 290 的版本是 0。
	// 退回 0 会让客户端认定缓存最新、永不发 315 → 队伍面板头像白块重演。
	if dv, ok := m0["detail_version"].(int32); !ok || dv <= 0 {
		t.Fatalf("339 member 的 detail_version = %v (%T)，必须 > 0",
			m0["detail_version"], m0["detail_version"])
	}
}

// TestTeamJoinBroadcastsInfo（S1-11）：入队成功后全队各收到 339（members 同序
// = pos 升序），且队长还收到 341（x/y 两数组等长、顺序与 339 members 一致）。
func TestTeamJoinBroadcastsInfo(t *testing.T) {
	cfg, dispatch, w, tm := teamSetup(t)
	info341FID := cfg.ByName("rpc_client_team_member_pos").ID

	// 给已入队的 1/2 写坐标（341 的数据源是 TeamMember，移动回写 S0-5）
	tm.UpdateMemberPos(1, 1001, 3, 4)
	tm.UpdateMemberPos(2, 1001, 5, 6)

	// 3 号入队 → 全员 339 + 各自场景的 341
	dispatch[cfg.ByName("rpc_server_join_team").ID].Handle(w.ByUID(3), []interface{}{int32(1)})

	frames1 := drainTeamOut(w.ByUID(1))
	infos := teamFramesOf(t, cfg, frames1, 339)
	if len(infos) != 1 {
		t.Fatalf("队长入队事件后应恰 1 帧 339，实得 %d", len(infos))
	}
	uids := teamMemberUIDsOf(t, infos[0])
	if len(uids) != 3 || uids[0] != 1 || uids[1] != 2 || uids[2] != 3 {
		t.Fatalf("members uid 序=%v want [1 2 3]（pos 升序）", uids)
	}
	// 队长的 341：x/y 等长且只含队友（不含自己），uid3 刚入队还没坐标 → 0
	poss := teamFramesOf(t, cfg, frames1, info341FID)
	if len(poss) != 1 {
		t.Fatalf("队长应恰 1 帧 341，实得 %d", len(poss))
	}
	xs, ok := poss[0]["x_array"].([]interface{})
	if !ok || len(xs) != 2 {
		t.Fatalf("341 x_array=%v want 2 项（队友 2、3，不含自己）", poss[0]["x_array"])
	}
	ys := poss[0]["y_array"].([]interface{})
	if len(ys) != len(xs) {
		t.Fatalf("341 两数组不等长: x=%d y=%d", len(xs), len(ys))
	}
	wantX := []int32{5, 0}
	for i := range xs {
		if xs[i].(int32) != wantX[i] {
			t.Fatalf("x_array[%d]=%v want %v（序必须与 339 members 一致且不含自己）", i, xs[i], wantX[i])
		}
	}
	// 新成员自己也收到 339（+341）
	if got := len(teamFramesOf(t, cfg, drainTeamOut(w.ByUID(3)), 339)); got != 1 {
		t.Fatalf("新成员应收到 1 帧 339，实得 %d", got)
	}
}

// TestTeamMemberPosReply（S1-20）：362 按请求方场景过滤，341 只含同场景队友、
// 且不含请求者本人；坐标保持格单位（喂像素会飞出地图，见 tm.MemberPositions 注记）。
func TestTeamMemberPosReply(t *testing.T) {
	cfg, dispatch, w, tm := teamSetup(t)
	tm.UpdateMemberPos(1, 1001, 3, 4)
	tm.UpdateMemberPos(2, 1002, 5, 6) // 2 号在另一个场景

	// 1 号请求自己场景（1001）→ 无同场景队友，且不含自己 → 空
	dispatch[cfg.ByName("rpc_server_team_member_pos").ID].Handle(w.ByUID(1), []interface{}{int32(1001)})
	poss := teamFramesOf(t, cfg, drainTeamOut(w.ByUID(1)), 341)
	if len(poss) != 1 {
		t.Fatalf("362 应回恰 1 帧 341，实得 %d", len(poss))
	}
	xs := poss[0]["x_array"].([]interface{})
	ys := poss[0]["y_array"].([]interface{})
	if len(xs) != 0 || len(ys) != 0 {
		t.Fatalf("1001 无同场景队友时应为空（不含自己）: xs=%v ys=%v", xs, ys)
	}

	// sceneID<=0 = 不过滤（调试/单测口径）：只出现队友 2（仍不含自己）
	dispatch[cfg.ByName("rpc_server_team_member_pos").ID].Handle(w.ByUID(1), []interface{}{int32(0)})
	poss = teamFramesOf(t, cfg, drainTeamOut(w.ByUID(1)), 341)
	xs = poss[0]["x_array"].([]interface{})
	if len(xs) != 1 || xs[0].(int32) != 5 {
		t.Fatalf("不过滤时 xs=%v want [5]（仅队友，pos 升序且不含自己）", xs)
	}
}

// TestTeamLeaveBroadcastsInfo（S1-13 全部）：成员离队后——
// 334 {leaveid} 发给被离队前的全部旧成员（含离队者本人，客户端要关面板）；
// 339 刷新只给剩余成员；离队者本人不再收到 339。
func TestTeamLeaveBroadcastsInfo(t *testing.T) {
	cfg, dispatch, w, _ := teamSetup(t)

	dispatch[cfg.ByName("rpc_server_leave_team").ID].Handle(w.ByUID(2), nil)

	// 334：队长与离队者本人各一帧，leaveid=2（同批还有 339/341，从同一份排空里分别过滤）
	frames1 := drainTeamOut(w.ByUID(1))
	leaves1 := teamFramesOf(t, cfg, frames1, 334)
	if len(leaves1) != 1 || leaves1[0]["leaveid"].(int32) != 2 {
		t.Fatalf("队长应恰 1 帧 334 leaveid=2，实得 %v", leaves1)
	}
	leaves2 := teamFramesOf(t, cfg, drainTeamOut(w.ByUID(2)), 334)
	if len(leaves2) != 1 || leaves2[0]["leaveid"].(int32) != 2 {
		t.Fatalf("离队者应恰 1 帧 334 leaveid=2，实得 %v", leaves2)
	}

	// 339：只发剩余成员
	infos := teamFramesOf(t, cfg, frames1, 339)
	if len(infos) != 1 {
		t.Fatalf("离队后队长应恰 1 帧 339，实得 %d", len(infos))
	}
	uids := teamMemberUIDsOf(t, infos[0])
	if len(uids) != 1 || uids[0] != 1 {
		t.Fatalf("离队后 members=%v want [1]", uids)
	}
	// 离队者不再有 339
	deadline := time.Now().Add(50 * time.Millisecond)
	for time.Now().Before(deadline) {
		select {
		case f := <-w.ByUID(2).Out:
			if int(framePID(t, f)) == 339 {
				t.Fatal("离队者不应收到 339")
			}
		default:
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// TestTeamCreateWithInfo（348 接线）：带参建队后 339 原样回显 name/mainType/subType。
// 关键前提：cfg 里 348 的首个声明参（arg_type:3）位于 ArgList[1]，PackCall/UnpackCall
// 都从下标 2 起步跳过——**codec 无需任何改动**（S0-6 冻结保持完好），
// 本用例同时就是这条前提的回归守卫。
func TestTeamCreateWithInfo(t *testing.T) {
	cfg := loadCfg(t)
	w := fs2server.NewWorld()
	tm := fs2server.NewTeamManager(w, cfg)
	w.Register(actorOf(7, "g"))
	dispatch := map[int]handlers.Handler{}
	handlers.RegisterTeamHandlers(dispatch, cfg, tm, handlers.TeamBattleHooks{})

	fi := cfg.ByName("rpc_server_create_team_with_info")
	if fi == nil || fi.ID != 348 {
		t.Fatalf("348 缺失: %v", fi)
	}

	// 守卫①：真实参数 PackCall/UnpackCall 往返一致（lead 点名的守卫）
	pak, err := proto.PackCall(cfg, 348, []interface{}{"我的队伍", int32(1), int32(2)})
	if err != nil {
		t.Fatalf("PackCall 348: %v", err)
	}
	back, err := proto.UnpackCall(cfg, 348, pak)
	if err != nil {
		t.Fatalf("UnpackCall 348: %v（若在此失败说明两端 ArgList 起点不对称，违反 S0-6 前提）", err)
	}
	if len(back) != 3 || back[0] != "我的队伍" || back[1] != int32(1) || back[2] != int32(2) {
		t.Fatalf("348 往返失真: %v", back)
	}

	// 守卫②：经 handler 入口的完整链路
	dispatch[fi.ID].Handle(w.ByUID(7), []interface{}{"我的队伍", int32(1), int32(2)})
	frames := drainTeamOut(w.ByUID(7))
	infos := teamFramesOf(t, cfg, frames, 339)
	if len(infos) != 1 {
		t.Fatalf("348 建队后应恰 1 帧 339，实得 %d", len(infos))
	}
	info := infos[0]
	if info["name"] != "我的队伍" || info["mainType"].(int32) != 1 || info["subType"].(int32) != 2 {
		t.Fatalf("339 回显失真: name=%v mainType=%v subType=%v", info["name"], info["mainType"], info["subType"])
	}
	if members, ok := info["members"].([]interface{}); !ok || len(members) != 1 {
		t.Fatalf("348 建队 members=%v want 1 人", info["members"])
	}
}

// TestTeamKickBroadcastsInfo（352 接线）：只有队长能踢；334 发给旧成员（含被踢者），
// 339/341 刷新只给剩余成员；非队长踢人被拒且不产生广播。
func TestTeamKickBroadcastsInfo(t *testing.T) {
	cfg, dispatch, w, tm := teamSetup(t)
	kick := cfg.ByName("rpc_server_kick_member").ID

	// 3 号入队（免审批），随后被队长踢
	dispatch[cfg.ByName("rpc_server_join_team").ID].Handle(w.ByUID(3), []interface{}{int32(1)})
	for _, uid := range []uint32{1, 2, 3} {
		drainTeamOut(w.ByUID(uid))
	}

	// 非队长（2 号）踢 3 号：被拒，全队无帧
	dispatch[kick].Handle(w.ByUID(2), []interface{}{int32(3)})
	for _, uid := range []uint32{1, 3} {
		waitTeamSilence(t, w.ByUID(uid), 30*time.Millisecond, "非队长踢人")
	}
	if len(tm.MemberUIDs(1)) != 3 {
		t.Fatal("非队长踢人不应生效")
	}

	// 队长踢 3 号：1/2 号收到 334 leaveid=3 + members=2 的 339；3 号只收到 334
	dispatch[kick].Handle(w.ByUID(1), []interface{}{int32(3)})
	for _, uid := range []uint32{1, 2} {
		frames := drainTeamOut(w.ByUID(uid))
		leaves := teamFramesOf(t, cfg, frames, 334)
		if len(leaves) != 1 || leaves[0]["leaveid"].(int32) != 3 {
			t.Fatalf("uid=%d 应恰 1 帧 334 leaveid=3，实得 %v", uid, leaves)
		}
		infos := teamFramesOf(t, cfg, frames, 339)
		if len(infos) != 1 {
			t.Fatalf("uid=%d 踢人后应恰 1 帧 339，实得 %d", uid, len(infos))
		}
		if uids := teamMemberUIDsOf(t, infos[0]); len(uids) != 2 {
			t.Fatalf("uid=%d 踢人后 members=%v want 2 人", uid, uids)
		}
	}
	// 被踢者：只有 334，无 339
	kicked := drainTeamOut(w.ByUID(3))
	leaves := teamFramesOf(t, cfg, kicked, 334)
	if len(leaves) != 1 || leaves[0]["leaveid"].(int32) != 3 {
		t.Fatalf("被踢者应恰 1 帧 334 leaveid=3，实得 %v", leaves)
	}
	deadline := time.Now().Add(50 * time.Millisecond)
	for time.Now().Before(deadline) {
		select {
		case f := <-w.ByUID(3).Out:
			if int(framePID(t, f)) == 339 {
				t.Fatal("被踢者不应收到 339")
			}
		default:
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// ===== 队伍列表 / 申请入队流（360 → 363 → 349 → 343/355/346） =====
//
// 客户端口径（panel2/team/teampanel.lua.dec 实测）：
//   360 上送 (main_type, sub_type)，0=不过滤 → 338 team_task_info_t[] 渲染列表；
//   363 上送 teamid（`self._team_task_info[select_id+1].teamid`，不是队长 uid）；
//   349 队长打开面板时拉申请 → 336 players[]；346 清空后回空 336；
//   343 accept / 355 refuse 从 Pending 摘除；申请人入队与否靠 339 广播感知。

// TestTeamFetchPageAndTryJoin 全链路：348 建队 → 360 列表可见（字段齐全）→
// 363 申请 → 349 队长看到申请 → 343 接受 → 申请人经 339 广播感知入队。
func TestTeamFetchPageAndTryJoin(t *testing.T) {
	cfg := loadCfg(t)
	w := fs2server.NewWorld()
	tm := fs2server.NewTeamManager(w, cfg)
	for _, uid := range []uint32{1, 2} {
		w.Register(actorOf(uid, string(rune('a'+int(uid)-1))))
	}
	dispatch := map[int]handlers.Handler{}
	handlers.RegisterTeamHandlers(dispatch, cfg, tm, handlers.TeamBattleHooks{})
	// 1 号用 348 带参建队（列表条目要回显 name/mainType/subType）
	dispatch[cfg.ByName("rpc_server_create_team_with_info").ID].
		Handle(w.ByUID(1), []interface{}{"杀劫队", int32(2), int32(7)})
	drainTeamOut(w.ByUID(1))

	// 360：2 号拉列表（不过滤）→ 1 条、7 字段
	dispatch[cfg.ByName("rpc_server_team_fetch_page").ID].
		Handle(w.ByUID(2), []interface{}{int32(0), int32(0)})
	frames := drainTeamOut(w.ByUID(2))
	if len(frames) != 1 || int(framePID(t, frames[0])) != 338 {
		t.Fatalf("360 应回恰 1 帧 338，实得 %d 帧", len(frames))
	}
	pak, err := proto.ParseFPacket(frames[0])
	if err != nil {
		t.Fatalf("ParseFPacket: %v", err)
	}
	vals, err := proto.UnpackCall(cfg, 338, pak)
	if err != nil {
		t.Fatalf("UnpackCall 338: %v", err)
	}
	// class 55 array:-1 → vals[0] = []interface{} of team_task_info map
	list, ok := vals[0].([]interface{})
	if !ok || len(list) != 1 {
		t.Fatalf("338 列表=%T len=%d want 1 条", vals[0], len(list))
	}
	entry := list[0].(map[string]interface{})
	for _, k := range []string{"teamid", "teamName", "leaderId", "leaderName", "teamUserCnt", "mainType", "subType"} {
		if _, ok := entry[k]; !ok {
			t.Fatalf("team_task_info 缺字段 %q", k)
		}
	}
	if entry["teamName"] != "杀劫队" || entry["mainType"].(int32) != 2 || entry["subType"].(int32) != 7 ||
		entry["leaderName"] != "a" || entry["teamUserCnt"].(int32) != 1 {
		t.Fatalf("列表条目失真: %v", entry)
	}

	// 363：2 号按 teamid 申请（注意：送的是队伍 id，不是队长 uid）
	teamID := entry["teamid"].(int32)
	dispatch[cfg.ByName("rpc_server_team_try_join_team").ID].
		Handle(w.ByUID(2), []interface{}{teamID})
	if reqs := tm.PendingList(1); len(reqs) != 1 || reqs[0] != 2 {
		t.Fatalf("363 后队长 Pending=%v want [2]", reqs)
	}
	// 真机修正断言：申请成功后服务端必须**主动**推一帧 336 给队长，
	// 否则队长要手动重开面板才能看到申请（客户端 336 handler 会弹新消息提示）；
	// 同时还要给队长一条 387 弹窗提示（首次未开过申请面板时 336 是静默的）。
	pushed := drainTeamOut(w.ByUID(1))
	pushed336 := teamFramesOf(t, cfg, pushed, 336)
	if len(pushed336) != 1 {
		t.Fatalf("363 成功后应主动推 1 帧 336 给队长，实得 %d 帧（总帧 %d）",
			len(pushed336), len(pushed))
	}
	pending := pushed336[0]["players"].([]interface{})
	if len(pending) != 1 || pending[0].(map[string]interface{})["id"].(int32) != 2 {
		t.Fatalf("主动推的 336 players 失真: %v", pending)
	}
	if tips := teamFramesOf(t, cfg, pushed, 387); len(tips) != 1 {
		t.Fatalf("队长应收 1 帧 387 申请提示，实得 %d", len(tips))
	}
	// 申请人自己也必须收到一条可见提示（387 CHANNEL_MSG + poptype=1），
	// 否则客户端点「申请」后界面毫无反馈。
	tipped := teamFramesOf(t, cfg, drainTeamOut(w.ByUID(2)), 387)
	if len(tipped) != 1 {
		t.Fatalf("申请者应收 1 帧 387 提示，实得 %d", len(tipped))
	}
	if msg, _ := tipped[0]["message"].(string); msg == "" {
		t.Fatal("387 提示正文为空")
	}

	// 349：队长拉申请 → 336 players=[{id:2}]
	dispatch[cfg.ByName("rpc_server_get_req_list").ID].Handle(w.ByUID(1), nil)
	reqFrames := drainTeamOut(w.ByUID(1))
	if len(reqFrames) != 1 || int(framePID(t, reqFrames[0])) != 336 {
		t.Fatalf("349 应回恰 1 帧 336，实得 %d 帧", len(reqFrames))
	}
	pak2, _ := proto.ParseFPacket(reqFrames[0])
	vals2, err := proto.UnpackCall(cfg, 336, pak2)
	if err != nil {
		t.Fatalf("UnpackCall 336: %v", err)
	}
	// class 50 players（class 49 array:-1）→ vals2[0]["players"] = []interface{}
	players := vals2[0].(map[string]interface{})["players"].([]interface{})
	if len(players) != 1 || players[0].(map[string]interface{})["id"].(int32) != 2 {
		t.Fatalf("336 players 失真: %v", players)
	}

	// 343：接受 → 申请人入队，双方都收 339（members=2，申请人靠它感知通过）
	dispatch[cfg.ByName("rpc_server_accept_player").ID].
		Handle(w.ByUID(1), []interface{}{int32(2)})
	for _, uid := range []uint32{1, 2} {
		infos := teamFramesOf(t, cfg, drainTeamOut(w.ByUID(uid)), 339)
		if len(infos) != 1 || len(teamMemberUIDsOf(t, infos[0])) != 2 {
			t.Fatalf("uid=%d accept 后应恰 1 帧 339 且 2 人", uid)
		}
	}
}

// TestTeamTryJoinPendingFlow 申请/审批状态机（不经线帧，直接压 TeamManager）：
// 363 写 Pending、重复申请幂等、349 惰性清过期、343/355 从 Pending 摘除、
// 346 一键清空；351 直入者不进 Pending、343 接不了他。
func TestTeamTryJoinPendingFlow(t *testing.T) {
	w := fs2server.NewWorld()
	tm := fs2server.NewTeamManager(w, nil)
	w.Register(actorOf(1, "leader"))
	w.Register(actorOf(2, "b"))
	tm.HandleCreateWithInfo(1, "试炼队", 3, 0)

	// 363：2 号申请 → Pending 可见；重复申请返回 false（保留首次时间戳），
	// 但 Pending 仍只此一条，不会刷时效
	if !tm.AddPending(1, 2) {
		t.Fatal("try_join should record pending")
	}
	if tm.AddPending(1, 2) {
		t.Fatal("重复申请应返回 false（未新增）")
	}
	reqs := tm.PendingList(1)
	if len(reqs) != 1 || reqs[0] != 2 {
		t.Fatalf("PendingList=%v want [2]", reqs)
	}

	// 343：接受申请 → 2 号入队；Pending 摘除
	if !tm.HandleAccept(1, 2) {
		t.Fatal("accept should succeed after try_join")
	}
	if len(tm.MemberUIDs(1)) != 2 {
		t.Fatalf("members=%d want 2", len(tm.MemberUIDs(1)))
	}
	if reqs := tm.PendingList(1); len(reqs) != 0 {
		t.Fatalf("accept 后 Pending=%v want 空", reqs)
	}

	// 343 接 351 直入者（没申请过）→ 拒绝（S1 语义收口）
	if tm.HandleAccept(1, 2) {
		t.Fatal("343 不能二次接已在队的直入成员")
	}

	// 355：3 号申请 → 拒绝 → Pending 清空
	tm.AddPending(1, 3)
	tm.HandleRefuse(1, 3)
	if reqs := tm.PendingList(1); len(reqs) != 0 {
		t.Fatalf("refuse 后 Pending=%v want 空", reqs)
	}
	if tm.ByUID(3) != nil {
		t.Fatal("被拒绝者不应入队")
	}

	// 346：一键清空（3 号再申请后清）
	tm.AddPending(1, 3)
	tm.ClearPending(1)
	if reqs := tm.PendingList(1); len(reqs) != 0 {
		t.Fatalf("clear 后 Pending=%v want 空", reqs)
	}

	// 满员校验：把队伍塞满 5 人后，申请被拒
	// （此时队内是 1 队长 + 2；3 号被拒过但可直入 351，4/5 号直入）
	for uid := uint32(3); uid <= 5; uid++ {
		w.Register(actorOf(uid, string(rune('a'+int(uid)-1))))
		tm.HandleJoin(uid, 1) // 351 直入（3 号此前被 355 拒过，直入不受影响）
	}
	if len(tm.MemberUIDs(1)) != 5 {
		t.Fatalf("铺满失败 members=%d", len(tm.MemberUIDs(1)))
	}
	w.Register(actorOf(6, "f"))
	if tm.AddPending(1, 6) {
		t.Fatal("满员队伍不应接受申请")
	}

	// 过期惰性清理的用例在 fs2server/team_internal_test.go（要摸 team.mu）
	tm.HandleLeave(2)
	tm.AddPending(1, 2)
	if reqs := tm.PendingList(1); len(reqs) != 1 {
		t.Fatalf("重申请后 Pending=%v want [2]", reqs)
	}
}

// TestMemberPositionsExcludesSelf（根因 F）：341 只表达队友位置，不能把请求者
// 本人也画成蓝点。两人队里对自己请求应只返回队友 1 个点，且坐标是队友入队时
// 的 State 坐标（根因 A：不能是 0）。
func TestMemberPositionsExcludesSelf(t *testing.T) {
	w := fs2server.NewWorld()
	tm := fs2server.NewTeamManager(w, nil)

	a1 := actorOf(1, "leader")
	a1.State.SceneID = 1001
	a1.State.PosX, a1.State.PosY = 10, 20
	w.Register(a1)
	a2 := actorOf(2, "mate")
	a2.State.SceneID = 1001
	a2.State.PosX, a2.State.PosY = 30, 40
	w.Register(a2)

	tm.HandleCreate(1)
	if !tm.HandleJoin(2, 1) {
		t.Fatal("join failed")
	}

	// 队长视角：只应看到队友 2，坐标 (30,40)
	xs, ys := tm.MemberPositions(1, 1001)
	if len(xs) != 1 || len(ys) != 1 {
		t.Fatalf("队长应只看到 1 个队友点，实得 xs=%v ys=%v", xs, ys)
	}
	if xs[0] != 30 || ys[0] != 40 {
		t.Fatalf("队友坐标=(%d,%d) want (30,40)（入队时的 State 坐标，不是 0）", xs[0], ys[0])
	}

	// 队友视角：只应看到队长 1，坐标 (10,20)
	xs, ys = tm.MemberPositions(2, 1001)
	if len(xs) != 1 || xs[0] != 10 || ys[0] != 20 {
		t.Fatalf("队友视角 xs=%v ys=%v want [10]/[20]", xs, ys)
	}

	// 单人队（只有队长）：对自己请求应返回空，不得把本人画上去
	tm.HandleLeave(2)
	if xs, ys := tm.MemberPositions(1, 1001); len(xs) != 0 || len(ys) != 0 {
		t.Fatalf("单人队对自己请求应返回空，实得 xs=%v ys=%v", xs, ys)
	}
}

// TestTeamMemberInitPos（根因 A）：入队时 TeamMember.X/Y 必须取该玩家当下
// 的权威格坐标（State.PosX/PosY），否则未移动的成员在 341 里恒为 (0,0)。
func TestTeamMemberInitPos(t *testing.T) {
	w := fs2server.NewWorld()
	tm := fs2server.NewTeamManager(w, nil)

	a1 := actorOf(1, "leader")
	a1.State.SceneID = 1001
	a1.State.PosX, a1.State.PosY = 11, 22
	w.Register(a1)
	a2 := actorOf(2, "mate")
	a2.State.SceneID = 1001
	a2.State.PosX, a2.State.PosY = 33, 44
	w.Register(a2)

	tm.HandleCreate(1)
	if !tm.HandleJoin(2, 1) {
		t.Fatal("join failed")
	}
	team := tm.ByUID(1)
	if team == nil {
		t.Fatal("no team")
	}
	if m := team.Members[1]; m == nil || m.X != 11 || m.Y != 22 {
		t.Fatalf("队长入队坐标=%v want (11,22)", m)
	}
	if m := team.Members[2]; m == nil || m.X != 33 || m.Y != 44 {
		t.Fatalf("成员入队坐标=%v want (33,44)", m)
	}
}

// TestTeamFetchPageFilters 360 过滤语义：main/sub 匹配才上架、0=不过滤、
// leaderName 取 World 实名、已满队伍仍上架（teamUserCnt 可渲染，申请被拒）。
func TestTeamFetchPageFilters(t *testing.T) {
	w := fs2server.NewWorld()
	tm := fs2server.NewTeamManager(w, nil)
	for _, uid := range []uint32{1, 2, 3, 4, 5, 6} {
		w.Register(actorOf(uid, string(rune('a'+int(uid)-1))))
	}
	tm.HandleCreateWithInfo(1, "狩猎", 1, 0)
	tm.HandleCreateWithInfo(2, "杀劫", 2, 7)
	// 3 号建满员队（1+4 人）
	tm.HandleCreateWithInfo(3, "满员队", 1, 0)
	for _, uid := range []uint32{4, 5, 6} {
		tm.HandleJoin(uid, 3)
	}

	// 不过滤：3 支、teamid 升序
	page := tm.FetchTeamPage(0, 0)
	if len(page) != 3 {
		t.Fatalf("不过滤应 3 支，实得 %d", len(page))
	}
	name := func(i int) string { return page[i].(map[string]interface{})["teamName"].(string) }
	if name(0) != "狩猎" || name(1) != "杀劫" || name(2) != "满员队" {
		t.Fatalf("列表序/内容失真: %s %s %s", name(0), name(1), name(2))
	}
	if page[0].(map[string]interface{})["leaderName"] != "a" {
		t.Fatalf("leaderName=%v want a（取 World 实名）", page[0].(map[string]interface{})["leaderName"])
	}
	// mainType=2 → 只有杀劫队
	page = tm.FetchTeamPage(2, 0)
	if len(page) != 1 || name(0) != "杀劫" {
		t.Fatalf("main=2 过滤失效: %v", page)
	}
	// subType=7 → 只有杀劫队（狩猎 subType=0 不匹配）
	page = tm.FetchTeamPage(0, 7)
	if len(page) != 1 || name(0) != "杀劫" {
		t.Fatalf("sub=7 过滤失效: %v", page)
	}
	// 满员队仍上架，teamUserCnt=5
	for _, e := range page {
		m := e.(map[string]interface{})
		if m["teamName"] == "满员队" && m["teamUserCnt"].(int32) != 5 {
			t.Fatalf("满员队 teamUserCnt=%v want 5", m["teamUserCnt"])
		}
	}
}

// TestFollowersOfExcludesLeaderAndTempLeave：3 人队（队长 + 正常队员 + 暂离队员），
// FollowersOf(leader) 只返回正常队员；暂离者不参与自动跟随。
func TestFollowersOfExcludesLeaderAndTempLeave(t *testing.T) {
	w := fs2server.NewWorld()
	tm := fs2server.NewTeamManager(w, nil)
	w.Register(actorOf(1, "leader"))
	w.Register(actorOf(2, "normal"))
	w.Register(actorOf(3, "temp"))

	tm.HandleCreate(1)
	if !tm.HandleJoin(2, 1) {
		t.Fatal("join 2 failed")
	}
	if !tm.HandleJoin(3, 1) {
		t.Fatal("join 3 failed")
	}
	if !tm.HandleTempLeave(3) {
		t.Fatal("temp leave 3 failed")
	}

	got := tm.FollowersOf(1)
	if len(got) != 1 || got[0] != 2 {
		t.Fatalf("FollowersOf(1)=%v want=[2]（只含正常队员，排除队长与暂离者）", got)
	}

	if !tm.IsLeader(1) {
		t.Fatal("uid 1 应是队长")
	}
	if tm.IsLeader(2) {
		t.Fatal("uid 2 不应是队长")
	}
	if tm.IsLeader(99) {
		t.Fatal("不在队的 uid 不应是队长")
	}

	if st, ok := tm.MemberStateOf(2); !ok || st != fs2server.TeamMemberNormal {
		t.Fatalf("member2 state=%d ok=%v want=0,true", st, ok)
	}
	if st, ok := tm.MemberStateOf(3); !ok || st != fs2server.TeamMemberTempLeave {
		t.Fatalf("member3 state=%d ok=%v want=-1,true", st, ok)
	}
	if _, ok := tm.MemberStateOf(99); ok {
		t.Fatal("不在队的 uid MemberStateOf 应 ok=false")
	}
}

// TestBuildPlayerLock：291 rpc_client_player_lock 组包 = [u32 291 LE][i32 lock LE]，共 8 字节。
func TestBuildPlayerLock(t *testing.T) {
	got := fs2server.BuildPlayerLock(1)
	want := []byte{0x23, 0x01, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00}
	if len(got) != len(want) {
		t.Fatalf("BuildPlayerLock(1) len=%d want=%d (%x)", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("BuildPlayerLock(1)[%d]=0x%02x want=0x%02x (%x)", i, got[i], want[i], got)
		}
	}

	got0 := fs2server.BuildPlayerLock(0)
	if len(got0) != 8 {
		t.Fatalf("BuildPlayerLock(0) len=%d want=8", len(got0))
	}
	for i := 4; i < 8; i++ {
		if got0[i] != 0 {
			t.Fatalf("BuildPlayerLock(0)[%d]=0x%02x want=0（末 4 字节应为 0）", i, got0[i])
		}
	}
}
