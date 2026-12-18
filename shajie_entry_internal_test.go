package fs2server

import (
	"encoding/binary"
	"fs2server/internal/assets"
	proto "fs2server/internal/protocol"
	"strings"
	"testing"
	"time"
)

// shajie_entry_internal_test.go —— 乙阶段进本入口（副本传送 NPC 菜单 + 回调）的
// 真帧 / 数据驱动回归守卫。

// loadShajieTestCfg 从 embed 读 rpc.cfg（与 entergame_internal_test.go 同款）。
func loadShajieTestCfg(t *testing.T) *proto.RpcConfig {
	t.Helper()
	raw, err := assets.EmbedAll.ReadFile("embed/rpc.cfg")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := proto.LoadRpcCfg(raw)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// yangJianNPC 取权威数据里的杨戬（场景 1002 索引 8，Title「午门法场传送人」）。
func yangJianNPC(t *testing.T) (int32, NPC) {
	t.Helper()
	list := NPCsInScene(1002)
	for i, n := range list {
		if n.Name == "杨戬" && n.SubType == "副本传送" {
			return NPCEntityID(1002, i), n
		}
	}
	t.Fatal("权威数据 1002 场景找不到副本传送杨戬")
	return 0, NPC{}
}

// TestShajieTeleportNPCMenu 副本传送 NPC（杨戬）菜单应含查询杀劫 / 进入副本 / 算了，
// 且副本名来自 shajie_data.json，不在 Go 里硬编码。
func TestShajieTeleportNPCMenu(t *testing.T) {
	id, n := yangJianNPC(t)
	m := NPCMenuFor(id, n)
	wantOpts := []string{"查询杀劫", "进入副本", "算了"}
	if len(m.Options) != len(wantOpts) {
		t.Fatalf("杨戬菜单选项数=%d want %d: %+v", len(m.Options), len(wantOpts), m.Options)
	}
	for i, want := range wantOpts {
		if m.Options[i].Text != want {
			t.Fatalf("杨戬菜单选项[%d]=%q want %q", i, m.Options[i].Text, want)
		}
	}
	wantKinds := []string{"shajie_query", "shajie_enter", "nothing"}
	for i, want := range wantKinds {
		if i >= len(m.Actions) || m.Actions[i].Kind != want {
			t.Fatalf("杨戬菜单动作[%d]=%v want %q", i, m.Actions, want)
		}
	}
	// 副本名 / copyID 从权威表反查，且标题含副本名。
	data, err := LoadShajieData()
	if err != nil {
		t.Fatal(err)
	}
	copyName, copyID := ShajieCopyForNPC(n, data)
	if copyName != "午门法场" {
		t.Fatalf("杨戬关联副本=%q want 午门法场", copyName)
	}
	wantID := int32(0)
	for i, name := range data.Names() {
		if name == "午门法场" {
			wantID = int32(i + 1)
		}
	}
	if copyID != wantID {
		t.Fatalf("杨戬 copyID=%d want %d（权威表 1-based 序号）", copyID, wantID)
	}
	if !strings.Contains(m.Title, copyName) {
		t.Fatalf("杨戬菜单标题 %q 未含副本名 %q", m.Title, copyName)
	}
	enter := m.Actions[1]
	if len(enter.Args) != 2 || enter.Args[0] != copyName || enter.Args[1] != copyID {
		t.Fatalf("进入副本动作参数 %#v want [%q %d]", enter.Args, copyName, copyID)
	}
	// 不得再生成车夫式「去XX地」传送选项。
	for _, o := range m.Options {
		if strings.HasPrefix(o.Text, "去") {
			t.Fatalf("杨戬菜单误命中通用传送分支: %+v", m.Options)
		}
	}
}

// TestShajieNezhaHasEnterMenu 哪吒（东海传送人）必须是杀劫入口，而不是普通车夫。
func TestShajieNezhaHasEnterMenu(t *testing.T) {
	for _, n := range NPCsInScene(1002) {
		if n.Name != "哪吒" {
			continue
		}
		m := NPCMenuFor(999000, n)
		hasQuery, hasEnter := false, false
		for _, a := range m.Actions {
			if a.Kind == "shajie_query" {
				hasQuery = true
			}
			if a.Kind == "shajie_enter" {
				hasEnter = true
			}
			if a.Kind == "teleport" {
				t.Fatalf("哪吒不应再走普通车夫传送: %+v", m.Actions)
			}
		}
		if !hasQuery || !hasEnter {
			t.Fatalf("哪吒菜单缺少查询/进入杀劫: %+v", m.Actions)
		}
		return
	}
	t.Fatal("权威数据 1002 场景找不到哪吒")
}

// TestShajieMenuDoesNotAffectOtherNPCs 普通传送 NPC（Title 含传送但非副本传送）
// 与非传送 NPC 菜单保持原样。
func TestShajieMenuDoesNotAffectOtherNPCs(t *testing.T) {
	// 周公日：Title「缘生游乐场传送人」含"传送"，SubType 非副本传送 → 旧传送分支。
	found := false
	for _, n := range NPCsInScene(1002) {
		if n.Name == "周公日" && strings.Contains(n.Title, "传送") {
			found = true
			m := NPCMenuFor(999001, n)
			if len(m.Actions) == 0 || m.Actions[0].Kind != "teleport" {
				t.Fatalf("普通传送 NPC 应仍走 teleport: %+v", m.Actions)
			}
			for _, a := range m.Actions {
				if a.Kind == "shajie_query" || a.Kind == "shajie_enter" {
					t.Fatalf("普通传送 NPC 不应有杀劫选项: %+v", m.Actions)
				}
			}
			break
		}
	}
	if !found {
		t.Fatal("权威数据里找不到周公日（缘生游乐场传送人）")
	}
	// 铁匠 / 路人：非传送 NPC 原样。
	m := NPCMenuFor(999002, NPC{Name: "铁匠默风", Title: "铁匠"})
	if m.Actions[0].Kind != "quest_accept" {
		t.Fatalf("铁匠菜单未保持原样: %+v", m.Actions)
	}
	m = NPCMenuFor(999003, NPC{Name: "路人", Title: ""})
	if m.Actions[0].Kind != "talk" {
		t.Fatalf("普通 NPC 菜单未保持原样: %+v", m.Actions)
	}
}

// TestShajieCopyForNPCNoMatch 地宫镇守 / 挑战十绝阵（副本传送但标题不含杀劫副本名）
// 返回空副本名，不臆造关联。
func TestShajieCopyForNPCNoMatch(t *testing.T) {
	data, err := LoadShajieData()
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []NPC{
		{Name: "神秘道人", Title: "地宫镇守", SubType: "副本传送"},
		{Name: "剑豪", Title: "挑战十绝阵", SubType: "副本传送"},
	} {
		name, id := ShajieCopyForNPC(n, data)
		if name != "" || id != 0 {
			t.Fatalf("%s 不应匹配杀劫副本，实得 (%q,%d)", n.Name, name, id)
		}
	}
}

// TestShajieMenuQuerySends651 「查询杀劫」回调应回 651，真帧 pid 与权威列表一致。
func TestShajieMenuQuerySends651(t *testing.T) {
	cfg := loadShajieTestCfg(t)
	srv := NewServer(nil)
	srv.RpcCfg = cfg
	sess, ch := captureSession(t, srv)
	sess.actor = &PlayerActor{UID: 100001, State: &PlayerState{UID: 100001, SceneState: SceneState{SceneID: 1002}}}

	id, n := yangJianNPC(t)
	m := NPCMenuFor(id, n)
	menuMu.Lock()
	menuTable[id] = m
	menuMu.Unlock()

	payload := append(le32t(331), le32t(uint32(id))...)
	payload = append(payload, le32t(1)...) // 查询杀劫
	if !srv.Login().handleLogin(sess, 331, payload) {
		t.Fatal("331 应由登录链路处理")
	}
	select {
	case frame := <-ch:
		wantPID := uint32(cfg.ByName(shajieInfoRPC).ID)
		if got := payloadPID(frame); got != wantPID {
			t.Fatalf("查询杀劫回包 pid=%d want %d", got, wantPID)
		}
		// 解包校验列表顺序与权威表一致。
		pak, err := proto.ParseFPacket(frame)
		if err != nil {
			t.Fatalf("ParseFPacket: %v", err)
		}
		got, err := proto.UnpackCall(cfg, int(wantPID), pak)
		if err != nil {
			t.Fatalf("UnpackCall: %v", err)
		}
		if len(got) != 1 {
			t.Fatalf("651 有效参数=%d want 1", len(got))
		}
		list, ok := got[0].([]interface{})
		if !ok {
			t.Fatalf("651 参数类型 %T", got[0])
		}
		data, _ := LoadShajieData()
		names := data.Names()
		if len(list) != len(names) {
			t.Fatalf("651 列表=%d want %d", len(list), len(names))
		}
		for i, raw := range list {
			item := raw.(map[string]interface{})
			if item["shajie_name"] != names[i] {
				t.Fatalf("651[%d]=%v want %q", i, item["shajie_name"], names[i])
			}
		}
	case <-time.After(2 * time.Second):
		t.Fatal("查询杀劫未产生 651 帧")
	}
}

// TestShajieMenuEnterStartsVote 「进入副本」回调应起票并落 copyID（双人队），
// 且回一帧 NPC 话反馈；单人队不起票。
func TestShajieMenuEnterStartsVote(t *testing.T) {
	cfg := loadShajieTestCfg(t)
	srv := NewServer(nil)
	srv.RpcCfg = cfg
	w := NewWorld()
	srv.World = w
	srv.Teams = NewTeamManager(w, cfg)
	srv.Votes = NewVoteManager(w, cfg)
	for _, uid := range []uint32{100001, 100002} {
		w.Register(&PlayerActor{
			UID: uid, State: &PlayerState{UID: uid, Name: "p", School: 1},
			In: make(chan Msg, 4), Out: make(chan []byte, 4),
		})
	}
	team := srv.Teams.HandleCreateWithInfo(100001, "杀劫队", 0, 0)
	if !srv.Teams.HandleJoin(100002, 100001) {
		t.Fatal("第二名队员入队失败")
	}

	sess, ch := captureSession(t, srv)
	sess.actor = &PlayerActor{UID: 100001, State: &PlayerState{UID: 100001, SceneState: SceneState{SceneID: 1002}}}

	// 995 广播钩子：记录调用次数与参数（main.go 生产环境注入 BroadcastPopVoteDialog）。
	type voteDialogCall struct {
		uid               uint32
		difficult, reward string
	}
	var calls []voteDialogCall
	srv.VoteDialogBroadcaster = func(uid uint32, difficult, rewardMethod string) {
		calls = append(calls, voteDialogCall{uid, difficult, rewardMethod})
	}

	id, n := yangJianNPC(t)
	m := NPCMenuFor(id, n)
	menuMu.Lock()
	menuTable[id] = m
	menuMu.Unlock()

	payload := append(le32t(331), le32t(uint32(id))...)
	payload = append(payload, le32t(2)...) // 进入副本
	if !srv.Login().handleLogin(sess, 331, payload) {
		t.Fatal("331 应由登录链路处理")
	}
	select {
	case frame := <-ch:
		if got := payloadPID(frame); got != 327 {
			t.Fatalf("进入副本反馈帧 pid=%d want 327", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("进入副本未产生反馈帧")
	}
	if st := srv.Votes.State(team.ID); st != VoteInProgress {
		t.Fatalf("起票状态=%v want VoteInProgress", st)
	}
	data, _ := LoadShajieData()
	wantName, wantID := ShajieCopyForNPC(n, data)
	if got := srv.Votes.CopyID(team.ID); got != wantID {
		t.Fatalf("copyID=%d want %d", got, wantID)
	}
	// 副本权威名也要落库，供 E3 的 995 vote_info_t.shajie_name 预贴 loading 图。
	if got := srv.Votes.CopyName(team.ID); got != wantName {
		t.Fatalf("copyName=%q want %q", got, wantName)
	}
	// 起票后 995 广播钩子应恰好触发一次，参数本路径传空串。
	if len(calls) != 1 {
		t.Fatalf("VoteDialogBroadcaster 调用 %d 次 want 1: %+v", len(calls), calls)
	}
	if calls[0].uid != 100001 || calls[0].difficult != "" || calls[0].reward != "" {
		t.Fatalf("VoteDialogBroadcaster 参数=%+v want {100001,\"\",\"\"}", calls[0])
	}

	// 单人队：起票失败，不崩，反馈帧仍到。
	solo := NewServer(nil)
	solo.RpcCfg = cfg
	ww := NewWorld()
	solo.World = ww
	solo.Teams = NewTeamManager(ww, cfg)
	solo.Votes = NewVoteManager(ww, cfg)
	ww.Register(&PlayerActor{UID: 200001, State: &PlayerState{UID: 200001, Name: "solo"}, In: make(chan Msg, 4), Out: make(chan []byte, 4)})
	tm := solo.Teams.HandleCreateWithInfo(200001, "单人队", 0, 0)
	ss, sch := captureSession(t, solo)
	ss.actor = &PlayerActor{UID: 200001, State: &PlayerState{UID: 200001, SceneState: SceneState{SceneID: 1002}}}
	menuMu.Lock()
	menuTable[777001] = m
	menuMu.Unlock()
	p2 := append(le32t(331), le32t(777001)...)
	p2 = append(p2, le32t(2)...)
	solo.Login().handleLogin(ss, 331, p2)
	select {
	case <-sch:
	case <-time.After(2 * time.Second):
		t.Fatal("单人队进入副本未产生反馈帧")
	}
	if solo.Votes.State(tm.ID) == VoteInProgress {
		t.Fatal("单人队不应起票")
	}
}

// npcTalkText 解 327 NPC 话的正文（BuildNPCTalk：talkid/pages/icon 各 4 字节，
// 后接 name/title/msg 三个 strLE）。
func npcTalkText(frame []byte) string {
	if len(frame) < 16 || int(binary.LittleEndian.Uint32(frame[:4])) != 327 {
		return ""
	}
	pos := 16
	_, pos = readStrLE(frame, pos) // name
	_, pos = readStrLE(frame, pos) // title
	msg, _ := readStrLE(frame, pos)
	return msg
}

// TestShajieMenuEnterAfterTempLeaveStartsVote：副本内 658 暂离后队伍关系保留，
// 点杨戬「进入副本」必须能正常起票，不能再回“需要先组队”。
func TestShajieMenuEnterAfterTempLeaveStartsVote(t *testing.T) {
	cfg := loadShajieTestCfg(t)
	srv := NewServer(nil)
	srv.RpcCfg = cfg
	w := NewWorld()
	srv.World = w
	srv.Teams = NewTeamManager(w, cfg)
	srv.Votes = NewVoteManager(w, cfg)
	for _, uid := range []uint32{100001, 100002} {
		w.Register(&PlayerActor{
			UID: uid,
			State: &PlayerState{
				UID: uid, Name: "p", School: 1, SceneState: SceneState{SceneID: 1002}, ShajieState: ShajieState{ShajieCopyName: "午门法场", ShajieStep: 2, ShajieDifficulty: "普通"},
			},
			In: make(chan Msg, 4), Out: make(chan []byte, 8),
		})
	}
	team := srv.Teams.HandleCreateWithInfo(100001, "杀劫队", 0, 0)
	if !srv.Teams.HandleJoin(100002, 100001) {
		t.Fatal("第二名队员入队失败")
	}
	// 658 暂离：成员仍在队伍，只是状态 -1（修复前这里会真删成员导致 ByUID 为 nil）。
	if !srv.Teams.SetTempLeave(100002, true) {
		t.Fatal("模拟 658 暂离失败")
	}
	if srv.Teams.ByUID(100002) == nil {
		t.Fatal("暂离后 ByUID 不应为 nil")
	}

	sess, ch := captureSession(t, srv)
	sess.actor = &PlayerActor{UID: 100002, State: &PlayerState{UID: 100002, Name: "p", School: 1, SceneState: SceneState{SceneID: 1002}}}
	id, n := yangJianNPC(t)
	m := NPCMenuFor(id, n)
	menuMu.Lock()
	menuTable[id] = m
	menuMu.Unlock()
	payload := append(le32t(331), le32t(uint32(id))...)
	payload = append(payload, le32t(2)...) // 进入副本
	if !srv.Login().handleLogin(sess, 331, payload) {
		t.Fatal("331 应由登录链路处理")
	}
	select {
	case frame := <-ch:
		if got := payloadPID(frame); got != 327 {
			t.Fatalf("反馈帧 pid=%d want 327", got)
		}
		msg := npcTalkText(frame)
		if strings.Contains(msg, "需要先组队") {
			t.Fatalf("暂离后点杨戬仍提示需要先组队: %q", msg)
		}
		if !strings.Contains(msg, "投票") {
			t.Fatalf("暂离后点杨戬应正常起票: %q", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("暂离后点杨戬未产生反馈帧")
	}
	if srv.Votes.State(team.ID) != VoteInProgress {
		t.Fatal("暂离后点杨戬应起票成功")
	}
}

// TestShajieMenuCallbackInvalid 非法选项 / 空队伍配置不崩、不乱回包。
func TestShajieMenuCallbackInvalid(t *testing.T) {
	cfg := loadShajieTestCfg(t)
	srv := NewServer(nil)
	srv.RpcCfg = cfg
	sess, _ := captureSession(t, srv)
	sess.actor = &PlayerActor{UID: 1, State: &PlayerState{UID: 1, SceneState: SceneState{SceneID: 1002}}}
	id, n := yangJianNPC(t)
	m := NPCMenuFor(id, n)
	menuMu.Lock()
	menuTable[id] = m
	menuMu.Unlock()

	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("非法选项回调 panic: %v", r)
			}
		}()
		for _, idx := range []int32{0, 4, -1, 999} {
			srv.NPC().HandleMenuReturn(sess, id, idx)
		}
		// 未配置 Teams/Votes 时点进入副本：只回 NPC 话，不崩。
		srv.NPC().HandleMenuReturn(sess, id, 2)
	}()
}

// TestShajieMenuEnterTempLeaveReentersWithoutVote：暂离者点杨戬「进入副本」时
// 走 ShajieReenter 钩子**直接重进、不起票**（用户拍板：接着自己的进度打）。
func TestShajieMenuEnterTempLeaveReentersWithoutVote(t *testing.T) {
	cfg := loadShajieTestCfg(t)
	srv := NewServer(nil)
	srv.RpcCfg = cfg
	w := NewWorld()
	srv.World = w
	srv.Teams = NewTeamManager(w, cfg)
	srv.Votes = NewVoteManager(w, cfg)
	w.Register(&PlayerActor{
		UID:   100001,
		State: &PlayerState{UID: 100001, Name: "p", School: 1, SceneState: SceneState{SceneID: 1002}},
		In:    make(chan Msg, 4), Out: make(chan []byte, 8),
	})
	team := srv.Teams.HandleCreateWithInfo(100001, "杀劫队", 0, 0)
	if team == nil {
		t.Fatal("建队失败")
	}

	reenterHits := 0
	srv.ShajieReenter = func(uid uint32) (bool, string) {
		reenterHits++
		if uid != 100001 {
			return false, ""
		}
		return true, "已回到「午门法场」副本，接着进行第 2 关。"
	}

	sess, ch := captureSession(t, srv)
	sess.actor = &PlayerActor{UID: 100001, State: &PlayerState{UID: 100001, Name: "p", School: 1, SceneState: SceneState{SceneID: 1002}}}
	id, n := yangJianNPC(t)
	m := NPCMenuFor(id, n)
	menuMu.Lock()
	menuTable[id] = m
	menuMu.Unlock()
	payload := append(le32t(331), le32t(uint32(id))...)
	payload = append(payload, le32t(2)...) // 进入副本
	if !srv.Login().handleLogin(sess, 331, payload) {
		t.Fatal("331 应由登录链路处理")
	}
	select {
	case frame := <-ch:
		if got := payloadPID(frame); got != 327 {
			t.Fatalf("反馈帧 pid=%d want 327", got)
		}
		if msg := npcTalkText(frame); !strings.Contains(msg, "接着进行") {
			t.Fatalf("暂离者重进反馈=%q want 含“接着进行”", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("暂离者重进未产生反馈帧")
	}
	if reenterHits != 1 {
		t.Fatalf("应命中重进钩子一次，实得 %d", reenterHits)
	}
	if srv.Votes.State(team.ID) == VoteInProgress {
		t.Fatal("暂离者重进不应起票")
	}
}
