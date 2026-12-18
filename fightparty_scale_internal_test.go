package fs2server

// fightparty_scale_internal_test.go —— S4 规模与撞号补强（只新增，不改既有文件）：
//   - TestPartyFivePlayersStart：满编 5 人开战帧/会话/66 隔离/实际槽位分配
//   - TestFabaoSameInstanceIDNoCollision：两人法宝实例 id 同为 1 时 fighter_id 不撞
//   - TestTempLeaveNotPulledIntoBattle：3 人队暂离成员不被 NPC 战斗拉入
//
// 复用既有测试辅助：captureSession / drainFrames / countCmd / fightCmdLine /
// fightCmdLines / fightMsgPayload / joinedPayload（同 package，编译期自动可见）。

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

// scalePartyFixture 构造 N 名在线玩家（各自 PlayerState + session + byUID 登记）。
// 与 newS3PartyFixture 同口径：Normalize 后清掉默认出战灵兽/法宝，避免本组测试
// 被默认宠物/法宝的 62/64 帧干扰。
type scalePartyFixture struct {
	srv  *Server
	uids []uint32
	sess []*session
	chs  []<-chan []byte
	sts  []*PlayerState
}

func newScalePartyFixture(t *testing.T, uids ...uint32) *scalePartyFixture {
	t.Helper()
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	srv.FinishDelay = time.Millisecond
	srv.TickGap = time.Millisecond
	srv.DrawDoneWait = 30 * time.Millisecond

	f := &scalePartyFixture{srv: srv}
	names := []string{"甲", "乙", "丙", "丁", "戊"}
	skillSets := [][]uint32{
		{1110103, 1110203},
		{1110301, 1110401},
		{1110501, 1110601},
		{1110701, 1110801},
		{1110901, 1111001},
	}
	for i, uid := range uids {
		sess, ch := captureSession(t, srv)
		name := names[i%len(names)]
		st := &PlayerState{
			UID: uid, UMS: name, Name: name, Icon: int32(10001 + i),
			Level: 60, JIngjie: 3, School: 1,
			HPMax: 12800, HP: 12800, MPMax: 6400, MP: 6400, SceneState: SceneState{SceneID: 1002, PosX: 1, PosY: 2}, Skills: skillSets[i%len(skillSets)],
			Attrs: map[string]uint64{"iAttack": 300, "iSpeed": 100},
		}
		st.Normalize()
		st.FightSummonID = 0
		st.FightFabaoID = 0
		sess.actor = &PlayerActor{UID: uid, State: st}
		srv.registerSession(uid, sess)
		f.uids = append(f.uids, uid)
		f.sess = append(f.sess, sess)
		f.chs = append(f.chs, ch)
		f.sts = append(f.sts, st)
	}
	t.Cleanup(func() {
		for _, s := range f.sess {
			if s.battle != nil {
				s.battle.killTurnTimer()
			}
		}
	})
	return f
}

// TestPartyFivePlayersStart 满编 5 人开战：
//   - 每人收到 60/65/62/66；66 只含自己的英雄 fid（不串台），67 面板按 owner；
//   - 每人都能看到全部 5 名英雄的 62（互见）；
//   - fs.Sessions 恰 5 条、每个 session.battle 指向同一 fs、Participants 顺序正确；
//   - 实际槽位按 slot0..4 分配，5 名英雄 Order 互不重复（槽位表本身由
//     TestFightSlotTableUnique 覆盖，这里只验入口真的用上了不同槽位）。
func TestPartyFivePlayersStart(t *testing.T) {
	f := newScalePartyFixture(t, 100002, 100003, 100004, 100005, 100006)
	parts := []int32{100002, 100003, 100004, 100005, 100006}

	fs := f.srv.Fight().StartPartyFight(f.sess[0], parts, buildFightEnemies(false), FightOpts{Zhanmo: false})
	if fs == nil {
		t.Fatal("StartPartyFight 返回 nil")
	}

	for i, ch := range f.chs {
		who := strconv.FormatUint(uint64(f.uids[i]), 10)
		frames := drainFrames(ch, 100*time.Millisecond)
		for _, cmd := range []string{"60", "65", "62", "66"} {
			if countCmd(frames, cmd) == 0 {
				t.Errorf("uid=%s 未收到 %s 开战帧：\n%s", who, cmd, joinedPayload(frames))
			}
		}
		// 66 可操作列表：每人只有自己的英雄 fid，绝不能出现其他 4 人。
		lines66 := fightCmdLines(frames, "66")
		if len(lines66) == 0 {
			t.Errorf("uid=%s 缺 66 可操作列表：\n%s", who, joinedPayload(frames))
		}
		for _, line := range lines66 {
			fields := strings.Split(line, ",")
			if len(fields) != 2 || fields[0] != "66" || fields[1] != who {
				t.Errorf("uid=%s 的 66 只应含自己的英雄 fid，实得 %q", who, line)
			}
		}
		// 67 面板第二个字段必须是自己的 uid（按 owner 单发）。
		line67 := fightCmdLine(frames, "67")
		if !strings.HasPrefix(line67, "67,"+who+",") {
			t.Errorf("uid=%s 的 67 面板应单发给自己，实得 %q", who, line67)
		}
		// 62 互见：5 名英雄的入场帧对每个人都可见。
		all := joinedPayload(frames)
		for _, fid := range parts {
			token := "62," + strconv.Itoa(int(fid)) + ","
			if !strings.Contains(all, token) {
				t.Errorf("uid=%s 的帧流缺英雄 62（fid=%d）", who, fid)
			}
		}
	}

	if len(fs.Sessions) != len(parts) {
		t.Fatalf("fs.Sessions 应有 %d 条，实得 %d", len(parts), len(fs.Sessions))
	}
	for i, uid := range f.uids {
		if fs.Sessions[uid] != f.sess[i] {
			t.Errorf("fs.Sessions[%d] 未映射到对应会话", uid)
		}
		if f.sess[i].battle != fs {
			t.Errorf("uid=%d 的 session.battle 未指向同一 BattleState", uid)
		}
	}
	if len(fs.Participants) != len(parts) {
		t.Fatalf("fs.Participants 长度应为 %d，实得 %v", len(parts), fs.Participants)
	}
	seenOrder := map[int32]bool{}
	for i, fid := range parts {
		if fs.Participants[i] != fid {
			t.Errorf("fs.Participants[%d]=%d，应为 %d", i, fs.Participants[i], fid)
		}
		p := fs.playerOfUID(uint32(fid))
		if p == nil {
			t.Errorf("uid=%d 未登记 FightPlayer", fid)
			continue
		}
		want := fightSlotHeroOrder(fightSlotForIndex(i))
		if p.Order != want {
			t.Errorf("uid=%d 应取 slot%d hero order=%d，实得 %d", fid, i, want, p.Order)
		}
		if seenOrder[p.Order] {
			t.Errorf("英雄 order=%d 被多人抢占（slot%d）", p.Order, i)
		}
		seenOrder[p.Order] = true
	}
	if fs.LeaderUID != f.uids[0] {
		t.Errorf("fs.LeaderUID=%d，应为 %d", fs.LeaderUID, f.uids[0])
	}
	if len(fs.Players) != len(parts) {
		t.Errorf("fs.Players 应有 %d 人，实得 %d", len(parts), len(fs.Players))
	}
}

// TestFabaoSameInstanceIDNoCollision 真机默认档里两人法宝实例 id 都是 1
// （state.go Normalize 给的默认实例）。旧编码只用实例 id 会让两人法宝
// fighter_id 完全相同、互相覆盖；新编码 1e8 + owner*1000 + instance 必须拆开。
func TestFabaoSameInstanceIDNoCollision(t *testing.T) {
	f := newScalePartyFixture(t, 100002, 100003)
	const uidA, uidB = uint32(100002), uint32(100003)

	// Normalize 后清掉默认再手工设置：两人实例 id 都是 1，仅 TypeID 不同，
	// 便于反查时确认拿到的确实是各自那份实例。
	for i, st := range f.sts {
		fa := NewFabaoInstance(uint32(101 + i))
		fa.FabaoID = 1
		st.FabaoList = []FabaoInstance{fa}
		st.FightFabaoID = 1
	}

	fs := f.srv.Fight().StartPartyFight(f.sess[0], []int32{int32(uidA), int32(uidB)},
		buildFightEnemies(false), FightOpts{})
	if fs == nil {
		t.Fatal("StartPartyFight 返回 nil")
	}

	fidA := fabaoFighterID(uidA, 1)
	fidB := fabaoFighterID(uidB, 1)
	wantA := fabaoFighterIDOffset + int32(uidA)*fabaoFighterIDSlotBase + 1
	wantB := fabaoFighterIDOffset + int32(uidB)*fabaoFighterIDSlotBase + 1
	if fidA != wantA || fidB != wantB {
		t.Fatalf("法宝 fighter_id 编码应为 1e8+owner*1000+1：A=%d(want %d) B=%d(want %d)",
			fidA, wantA, fidB, wantB)
	}
	if fidA == fidB {
		t.Fatalf("两人实例 id 都是 1，但 fighter_id 不应相同：%d", fidA)
	}

	// 64 帧：fabao_id 两个都不同，且两人都能看到对方法宝。
	for i, ch := range f.chs {
		lines := fightCmdLines(drainFrames(ch, 100*time.Millisecond), "64")
		if len(lines) != 2 {
			t.Fatalf("uid=%d 应收到 2 条 64（每人一件法宝），实得 %d：%v",
				f.uids[i], len(lines), lines)
		}
		ids := map[int32]bool{}
		for _, line := range lines {
			fields := strings.Split(line, ",")
			if len(fields) != 5 {
				t.Fatalf("64 格式应为 64,fabao_id,owner,type,jingjie，实得 %q", line)
			}
			id, err := strconv.ParseInt(fields[1], 10, 32)
			if err != nil {
				t.Fatalf("64 的 fabao_id 非法：%q", line)
			}
			ids[int32(id)] = true
		}
		if !ids[fidA] || !ids[fidB] {
			t.Errorf("uid=%d 的 64 帧缺法宝 id：实得 %v，期望含 %d/%d",
				f.uids[i], ids, fidA, fidB)
		}
	}

	// 实例反查：按编码后的 fighter_id 必须各回各的实例。
	fa := fs.fabaoByID(fidA)
	fb := fs.fabaoByID(fidB)
	if fa == nil || fa.FabaoID != 1 || fa.TypeID != 101 {
		t.Errorf("fidA=%d 应反查到 A 的法宝（id=1,type=101），实得 %+v", fidA, fa)
	}
	if fb == nil || fb.FabaoID != 1 || fb.TypeID != 102 {
		t.Errorf("fidB=%d 应反查到 B 的法宝（id=1,type=102），实得 %+v", fidB, fb)
	}
	if fa != nil && fb != nil && fa == fb {
		t.Fatal("两份法宝反查到了同一个实例（撞号）")
	}
	if got := fs.OpOwner[fidA]; got != uidA {
		t.Errorf("OpOwner[fidA]=%d，应为 %d", got, uidA)
	}
	if got := fs.OpOwner[fidB]; got != uidB {
		t.Errorf("OpOwner[fidB]=%d，应为 %d", got, uidB)
	}
}

// TestTempLeaveNotPulledIntoBattle 3 人队（A 队长 + B 正常 + C 暂离）同场景在线，
// A 触发 NPC 战斗：B 自动入战、C 不被拉入（sess.battle 保持 nil、不在
// Participants、收不到开战帧）。构造口径参考 TestNPCFightPullsTeammates。
func TestTempLeaveNotPulledIntoBattle(t *testing.T) {
	f := newScalePartyFixture(t, 100002, 100003, 100004)
	f.srv.World = NewWorld()
	for _, s := range f.sess {
		f.srv.World.Register(s.actor)
	}
	f.srv.Teams = NewTeamManager(f.srv.World, nil)
	if f.srv.Teams.HandleCreate(100002) == nil {
		t.Fatal("HandleCreate 失败")
	}
	if !f.srv.Teams.HandleJoin(100003, 100002) {
		t.Fatal("B HandleJoin 失败")
	}
	if !f.srv.Teams.HandleJoin(100004, 100002) {
		t.Fatal("C HandleJoin 失败")
	}
	if !f.srv.Teams.HandleTempLeave(100004) {
		t.Fatal("C HandleTempLeave 失败")
	}

	f.srv.NPC().startFightFromNPC(f.sess[0], false)
	fs := f.sess[0].battle
	if fs == nil {
		t.Fatal("A 触发 NPC 战斗后未开战")
	}
	if f.sess[1].battle != fs {
		t.Error("正常成员 B 应被自动拉入同一战斗")
	}
	if f.sess[2].battle != nil {
		t.Fatal("暂离成员 C 不应被拉入：sess.battle 应保持 nil")
	}
	if len(fs.Participants) != 2 || fs.Participants[0] != 100002 || fs.Participants[1] != 100003 {
		t.Fatalf("参战列表应只含 A、B 且 A 排第一，实得 %v", fs.Participants)
	}
	for _, fid := range fs.Participants {
		if fid == 100004 {
			t.Fatalf("暂离成员 C 出现在参战列表：%v", fs.Participants)
		}
	}
	if frames := drainFrames(f.chs[0], 50*time.Millisecond); countCmd(frames, "60") == 0 {
		t.Error("A 未收到开战帧")
	}
	if frames := drainFrames(f.chs[1], 50*time.Millisecond); countCmd(frames, "60") == 0 {
		t.Error("B 未收到开战帧")
	}
	if frames := drainFrames(f.chs[2], 50*time.Millisecond); countCmd(frames, "60") != 0 {
		t.Errorf("暂离成员 C 不应收到开战帧：\n%s", joinedPayload(frames))
	}
}
