package handlers

import (
	"encoding/binary"
	proto "fs2server/internal/protocol"
	shajiepkg "fs2server/internal/shajie"
	zhenfacfg "fs2server/internal/zhenfa"
	"strings"
	"testing"
	"time"

	"fs2server"
)

// shajie_flow_internal_test.go —— 乙阶段 E4 进本 / E5 结算 wire 级守卫。
// 验证 998 收票后 992→991→648→647/649/650→切场景→开战的包序与字段来源，
// 以及 652/654 结算面板的权威经验与奖励 item_list。

type flowFixture struct {
	cfg           *proto.RpcConfig
	tm            *fs2server.TeamManager
	w             *fs2server.World
	vm            *fs2server.VoteManager
	teamID        uint32
	flow          *ShajieFlow
	runs          *fs2server.ShajieRunManager
	scenes        []struct{ uid, scene, x, y uint32 }
	opt           fs2server.FightOpts
	parts         []int32
	enemies       []*fs2server.FightEnemy // 最近一次开战的敌方编成
	grant         uint32
	questAdds     []string
	questFinishes []string
	questTargets  [][]fs2server.TrackTarget // 每次入栏的追踪目标（验证 targets 不为空）
	flowData      *fs2server.ShajieFlowDataFile
	pushed        map[uint32][]fs2server.ShajieStageEntity // 阶段引擎推给各 uid 的动态实体
	removed       map[uint32][]int32                       // 阶段引擎撤掉的实体 id
	says          []string                                 // 389 喊话内容
	saved         []fs2server.PlayerState                  // SaveState 落盘快照（验证进本/推进/退本都写盘）
	moved         []stageMove                              // 30 move 帧（巡逻 / 驱赶表现）
	rebuilt       []stageRebuild                           // 乔装外形重建调用
	grantedItems  []grantedItem                            // 383 通路：发道具记录（365）
	shortcutItems [][]string                               // 383 通路：挂快捷栏记录（292）
}

// stageMove 记录一次副本内动态实体的移动帧。
type stageMove struct {
	uid          uint32
	id           int32
	fromX, fromY int32
	toX, toY     int32
}

// stageRebuild 记录一次乔装外形重建调用。
type stageRebuild struct {
	uid  uint32
	icon int32
}

func newFlowFixture(t *testing.T) *flowFixture {
	t.Helper()
	cfg, tm, w, teamID := newGroupFixture(t)
	vm := fs2server.NewVoteManager(w, cfg)
	data, err := fs2server.LoadShajieData()
	if err != nil {
		t.Fatalf("加载副本表: %v", err)
	}
	rewards, err := shajiepkg.LoadShajieRewardData()
	if err != nil {
		t.Fatalf("加载奖励表: %v", err)
	}
	copyIDs, err := shajiepkg.LoadShajieCopyIDData()
	if err != nil {
		t.Fatalf("加载关卡表: %v", err)
	}
	quests, err := shajiepkg.LoadShajieQuestData()
	if err != nil {
		t.Fatalf("加载任务链: %v", err)
	}
	flowData, err := fs2server.LoadShajieFlowData()
	if err != nil {
		t.Fatalf("加载阶段流程: %v", err)
	}
	f := &flowFixture{cfg: cfg, tm: tm, w: w, vm: vm, teamID: teamID, runs: fs2server.NewShajieRunManager(),
		flowData: flowData, pushed: map[uint32][]fs2server.ShajieStageEntity{}, removed: map[uint32][]int32{}}
	f.flow = &ShajieFlow{
		Cfg: cfg, TM: tm, VM: vm, Data: data, CopyIDs: copyIDs, Rewards: rewards, Runs: f.runs,
		Quests: quests, Flow: flowData,
		PushEntities: func(uid uint32, scene int32, ents []fs2server.ShajieStageEntity) {
			f.pushed[uid] = append(f.pushed[uid], ents...)
		},
		RemoveEntities: func(uid uint32, ids []int32) {
			f.removed[uid] = append(f.removed[uid], ids...)
		},
		Say: func(uid uint32, npcID int32, msg string, sec int32) {
			f.says = append(f.says, msg)
		},
		QuestAdd: func(uid uint32, q shajiepkg.ShajieQuest, targets []fs2server.TrackTarget) {
			f.questAdds = append(f.questAdds, q.ID)
			f.questTargets = append(f.questTargets, targets)
			// 与 main 注入的 SendShajieQuestAdd 同口径：QuestID 也进存档。
			if a := f.w.ByUID(uid); a != nil && a.State != nil {
				a.State.QuestID = q.ID
			}
		},
		QuestFinish: func(uid uint32, q shajiepkg.ShajieQuest) {
			f.questFinishes = append(f.questFinishes, q.ID)
			// 与 main 注入的 SendShajieQuestFinish 同口径。
			if a := f.w.ByUID(uid); a != nil && a.State != nil && a.State.QuestID == q.ID {
				a.State.QuestID = ""
			}
		},
		SaveState: func(uid uint32) {
			if a := f.w.ByUID(uid); a != nil && a.State != nil {
				f.saved = append(f.saved, *a.State)
			}
		},
		IsInBattle: func(uid uint32) bool { return false },
		SaveItems:  func(uid uint32) {},
		EnterScene: func(uid uint32, scene, x, y int32) bool {
			f.scenes = append(f.scenes, struct{ uid, scene, x, y uint32 }{uid, uint32(scene), uint32(x), uint32(y)})
			return true
		},
		StartFight: func(leaderUID uint32, participants []int32, enemies []*fs2server.FightEnemy, opts fs2server.FightOpts) {
			f.parts = participants
			f.opt = opts
			f.enemies = enemies
		},
		GrantExp: func(uid uint32, exp uint32) { f.grant = exp },
	}
	return f
}

func (f *flowFixture) startConfirmedVote(t *testing.T) {
	t.Helper()
	team := f.tm.ByUID(1)
	if !f.vm.StartVote(f.teamID, team) {
		t.Fatal("起票失败")
	}
	f.vm.SetCopyName(f.teamID, "冰冻岐山")
	f.vm.SetCopyID(f.teamID, 2)
	f.vm.SetSelection(f.teamID, 1, "困难")
	for _, uid := range []uint32{1, 2, 3} {
		if !f.vm.Confirm(uid, f.teamID) {
			t.Fatalf("uid=%d 确认失败", uid)
		}
	}
}

func TestShajieFlow_EnterCopy_PacketsAndFight(t *testing.T) {
	f := newFlowFixture(t)
	f.startConfirmedVote(t)
	if !f.flow.EnterCopy(f.teamID, 1) {
		t.Fatal("998 进本编排失败")
	}
	a := f.w.ByUID(1)
	// 992 wire 0 值
	if got := readShajieReply(t, f.cfg, a, f.cfg.ByName("rpc_client_shajie_close_vote_dialog").ID); len(got) != 0 {
		t.Fatalf("992 有效参数=%d want 0", len(got))
	}
	// 991 wire 1 值：副本中文名
	got := readShajieReply(t, f.cfg, a, f.cfg.ByName("rpc_client_enter_copy").ID)
	if len(got) != 1 || got[0] != "冰冻岐山" {
		t.Fatalf("991=%v want [冰冻岐山]", got)
	}
	// 648 wire 1 值：msg_group_info_t，copy_name 为权威副本名
	got = readShajieReply(t, f.cfg, a, f.cfg.ByName("rpc_client_group_update_info").ID)
	gi := got[0].(map[string]interface{})
	if gi["copy_name"] != "冰冻岐山" {
		t.Fatalf("648 copy_name=%v want 冰冻岐山", gi["copy_name"])
	}
	if len(gi["members"].([]interface{})) != 3 {
		t.Fatalf("648 members 长度错误: %v", gi["members"])
	}
	// 647：(remain,total) 取 condition.energy=30
	got = readShajieReply(t, f.cfg, a, f.cfg.ByName("rpc_client_group_update_energy").ID)
	if len(got) != 2 || got[0] != int32(30) || got[1] != int32(30) {
		t.Fatalf("647=%v want [30 30]", got)
	}
	// 649：desc 取本关 boss，state=0
	got = readShajieReply(t, f.cfg, a, f.cfg.ByName("rpc_client_group_update_task_desc").ID)
	if len(got) != 2 || got[0] != "费仲尤浑" || got[1] != int32(0) {
		t.Fatalf("649=%v want [费仲尤浑 0]", got)
	}
	// 650：time=240（权威副本限时）
	got = readShajieReply(t, f.cfg, a, f.cfg.ByName("rpc_client_group_update_time").ID)
	if len(got) != 1 || got[0] != int32(240) {
		t.Fatalf("650=%v want [240]", got)
	}
	// 切场景：全队到 InitPos [2304,78,251]
	if len(f.scenes) != 3 {
		t.Fatalf("切场景调用=%d want 3", len(f.scenes))
	}
	for _, s := range f.scenes {
		if s.scene != 2304 || s.x != 78 || s.y != 251 {
			t.Fatalf("切场景坐标错误: %+v", s)
		}
	}
	// 进本后**不自动开战**：等玩家点副本内 BOSS NPC。
	if len(f.parts) != 0 {
		t.Fatalf("进本后不应自动开战，实得 participants=%v", f.parts)
	}
	if f.flow.StartBossFight(1, "蜘蛛精") {
		t.Fatal("非当前关 BOSS 不应开战")
	}
	f.gotoBossNode(t, "费仲尤浑")
	if !f.flow.StartBossFight(1, "费仲尤浑") {
		t.Fatal("点击当前关 BOSS 应开战")
	}
	// 开战：触发者排第一，其余按队伍顺序，FightOpts 带 CopyID/Step
	if len(f.parts) != 3 || f.parts[0] != 1 || f.parts[1] != 2 || f.parts[2] != 3 {
		t.Fatalf("participants=%v want [1 2 3]", f.parts)
	}
	// 冰冻岐山在 info_shajiecopy 的真实 copy_id=108（不是主表序号 2）。
	if f.opt.CopyID != 108 || f.opt.Step != 1 {
		t.Fatalf("FightOpts=%+v want CopyID=108 Step=1", f.opt)
	}
	if r, ok := f.runs.Get(1); !ok || r.CopyName != "冰冻岐山" || r.Difficulty != "困难" {
		t.Fatalf("ShajieRun 未 Begin: %+v ok=%v", r, ok)
	}
}

// readShajieReplySkipping 跳过指定 pid 的帧后按 fid 取一帧。
//
// 【为什么需要】通关会自动解散队伍（2026-12-14 真机修复：通关后不必手点「离开
// 杀劫」再散队），会补发 334 离队 / 648 空组队面板 / 玩家锁三帧。它们夹在关卡
// 结算链路里，与 647→649 的语义无关，测试不该被这几帧的插入顶掉。
func readShajieReplySkipping(t *testing.T, cfg *proto.RpcConfig, a *fs2server.PlayerActor, fid int, skips ...int) []interface{} {
	t.Helper()
	skip := make(map[int]bool, len(skips))
	for _, s := range skips {
		skip[s] = true
	}
	for i := 0; i < 32; i++ {
		frame := waitOneFrame(t, a, 2*time.Second)
		pid := int(binary.LittleEndian.Uint32(frame[:4]))
		if pid != fid {
			if skip[pid] {
				continue
			}
			t.Fatalf("回包 pid=%d want %d（跳过的帧 %v）", pid, fid, skips)
		}
		pak, err := proto.ParseFPacket(frame)
		if err != nil {
			t.Fatalf("ParseFPacket: %v", err)
		}
		got, err := proto.UnpackCall(cfg, fid, pak)
		if err != nil {
			t.Fatalf("UnpackCall(%d): %v", fid, err)
		}
		return got
	}
	t.Fatalf("等 %d 帧超限", fid)
	return nil
}

// gotoBossNode 把队伍局的当前任务链节点直接指到某关 BOSS 节点。
//
// 【为什么需要】冰冻岐山配了 strict_order=true（9 节点必须按序走），
// StartBossFight 会校验「当前节点必须是该关的 boss 节点」，否则拒绝——这是
// 防止玩家跳过姜子牙/祭坛/冰原直接打 BOSS 的门禁。测试不做场景交互，所以
// 直接把链下标指过去，等价于「前置节点已经点完」的状态。
//
// 只改内存里的 questIndex（与 enterNode 推进用的是同一个字段），不碰任务栏状态。
func (f *flowFixture) gotoBossNode(t *testing.T, bossName string) {
	t.Helper()
	const uid = uint32(1)
	f.flow.mu.Lock()
	name := f.flow.questCopy[uid]
	f.flow.mu.Unlock()
	cp := f.flow.Data.CopyByName(name)
	if cp == nil {
		t.Fatalf("找不到副本 %q", name)
	}
	quest := ""
	for _, p := range cp.Process {
		if p.Boss == bossName {
			quest = p.Quest
			break
		}
	}
	if quest == "" {
		t.Fatalf("副本 %q 没有 BOSS %q", name, bossName)
	}
	for i, n := range f.flow.chainNodes(name) {
		if n.Quest == quest {
			f.flow.mu.Lock()
			f.flow.questIndex[uid] = i
			f.flow.mu.Unlock()
			return
		}
	}
	t.Fatalf("任务链里没有节点 %q", quest)
}

func TestShajieFlow_FinishRun_652_654(t *testing.T) {
	f := newFlowFixture(t)
	f.startConfirmedVote(t)
	if !f.flow.EnterCopy(f.teamID, 1) {
		t.Fatal("998 进本编排失败")
	}
	a := f.w.ByUID(1)
	drainShajieFrames(a)

	// 前两关：只发经验 + 扣精力 + 649 推进，**不发** 652/654、不发奖励。
	for i, boss := range []string{"费仲尤浑", "蜘蛛精"} {
		f.gotoBossNode(t, boss)
		if !f.flow.StartBossFight(1, boss) {
			t.Fatalf("点击 %s 应开战", boss)
		}
		drainShajieFrames(a)
		f.flow.FinishRun(1, fs2server.FightResult{Win: true})
		if f.grant != 120000 {
			t.Fatalf("第 %d 关 GrantExp=%d want 120000", i+1, f.grant)
		}
		// 647：remain = 30 - 10×(i+1)
		got := readShajieReply(t, f.cfg, a, f.cfg.ByName("rpc_client_group_update_energy").ID)
		if want := int32(30 - 10*(i+1)); len(got) != 2 || got[0] != want || got[1] != int32(30) {
			t.Fatalf("第 %d 关 647=%v want [%d 30]", i+1, got, want)
		}
		// 649 推进到下一关 BOSS
		got = readShajieReply(t, f.cfg, a, f.cfg.ByName("rpc_client_group_update_task_desc").ID)
		if len(got) != 2 || got[1] != int32(0) {
			t.Fatalf("第 %d 关 649=%v", i+1, got)
		}
		// 其余帧里不得有 652/654/365（整链完成才结算发奖）。
		pids := drainPids(a)
		if containsInt(pids, f.cfg.ByName("rpc_client_shajie_result").ID) ||
			containsInt(pids, f.cfg.ByName("rpc_client_show_shajie_result").ID) ||
			containsInt(pids, f.cfg.ByName("rpc_client_item_add").ID) {
			t.Fatalf("第 %d 关不应发 652/654/365（整链完成才结算）: %v", i+1, pids)
		}
		if len(a.State.Items) != 0 {
			t.Fatalf("第 %d 关不应发奖励入包: %v", i+1, a.State.Items)
		}
	}

	// 第三关：主表全清 → 整链完成，发 652/654 并把奖励真实入包。
	f.gotoBossNode(t, "鲁雄")
	if !f.flow.StartBossFight(1, "鲁雄") {
		t.Fatal("点击鲁雄应开战")
	}
	drainShajieFrames(a)
	f.flow.FinishRun(1, fs2server.FightResult{Win: true})
	if f.grant != 180000 {
		t.Fatalf("第三关 GrantExp=%d want 180000", f.grant)
	}
	// 647：30 - 30 = 0
	got := readShajieReply(t, f.cfg, a, f.cfg.ByName("rpc_client_group_update_energy").ID)
	if len(got) != 2 || got[0] != int32(0) || got[1] != int32(30) {
		t.Fatalf("第三关 647=%v want [0 30]", got)
	}
	// 649：副本已完成（通关会自动解散队伍，334/648/玩家锁三帧可插在中间）
	got = readShajieReplySkipping(t, f.cfg, a, f.cfg.ByName("rpc_client_group_update_task_desc").ID,
		f.cfg.ByName(teamLeaveFIDName).ID,
		f.cfg.ByName(fnClientGroupUpdateInfo).ID,
		f.cfg.ByName(teamPlayerLockFIDName).ID,
	)
	if len(got) != 2 || got[0] != "副本已完成，可点击离开" || got[1] != int32(1) {
		t.Fatalf("整链完成 649=%v", got)
	}

	// 365 rpc_client_item_add：奖励真实入包（每个 cType 一帧，新实例带 iItemId）。
	rewardIDs := f.flow.Rewards.ItemIDs("冰冻岐山", "困难", true)
	for range rewardIDs {
		got := readShajieReply(t, f.cfg, a, f.cfg.ByName("rpc_client_item_add").ID)
		if len(got) != 1 {
			t.Fatalf("365 有效参数=%d want 1", len(got))
		}
		pos := got[0].(map[string]interface{})
		info := pos["iteminfo"].(map[string]interface{})
		if info["cType"] == "" || info["iItemId"] == int32(0) || info["iOwner"] != int32(1) {
			t.Fatalf("365 item=%v want cType/iItemId/iOwner 齐全", info)
		}
	}
	// 杀妖活动祭炼材料（按境界 5 追加，排在奖励之后）。
	for range zhenfacfg.FazhenActivityLoot(5) {
		got := readShajieReply(t, f.cfg, a, f.cfg.ByName("rpc_client_item_add").ID)
		if len(got) != 1 {
			t.Fatalf("祭炼材料 365 有效参数=%d want 1", len(got))
		}
	}

	// 652：exp=三关合计 420000，summon_exp=0，time，item_list
	got = readShajieReply(t, f.cfg, a, f.cfg.ByName("rpc_client_shajie_result").ID)
	if len(got) != 4 {
		t.Fatalf("652 有效参数=%d want 4", len(got))
	}
	if got[0] != int32(420000) || got[1] != int32(0) {
		t.Fatalf("652 exp/summon_exp=%v/%v want 420000/0", got[0], got[1])
	}
	items, ok := got[3].([]interface{})
	if !ok || len(items) == 0 {
		t.Fatalf("652 item_list=%v want 非空（奖励预览表）", got[3])
	}
	for _, raw := range items {
		it := raw.(map[string]interface{})
		if it["type"] == "" || it["amount"].(int32) <= 0 {
			t.Fatalf("652 item=%v want type 非空、amount>0", it)
		}
	}

	// 654：msg_shajie_result_t 八字段 + pop=1
	got = readShajieReply(t, f.cfg, a, f.cfg.ByName("rpc_client_show_shajie_result").ID)
	if len(got) != 2 || got[1] != int32(1) {
		t.Fatalf("654=%v want 2 值且 pop=1", got)
	}
	result := got[0].(map[string]interface{})
	if result["name"] != "冰冻岐山" || result["die_times"] != int32(0) || result["kill_amount"] != int32(0) {
		t.Fatalf("654 result=%v", result)
	}
	// 奖励真实入包（此前只填 652 展示字段，真机物品栏拿不到）
	if len(a.State.Items) == 0 {
		t.Fatal("整链完成后 PlayerState.Items 应写入奖励物品")
	}
	// 结算后统计只发一次
	if _, ok := f.runs.Get(1); ok {
		t.Fatal("结算后 ShajieRun 应被移除")
	}
	drainShajieFrames(a)
	f.flow.FinishRun(1, fs2server.FightResult{Win: true})
	select {
	case frame := <-a.Out:
		t.Fatalf("重复结算不应再发包，实得 pid=%d", int(frame[0])|int(frame[1])<<8|int(frame[2])<<16|int(frame[3])<<24)
	case <-time.After(50 * time.Millisecond):
	}
}

// TestShajieFlow_BossFightNotSettledOnLoss：BOSS 战失败不结算、不推进、不发 652/654，
// 统计保留（可无限重试）。
func TestShajieFlow_BossFightNotSettledOnLoss(t *testing.T) {
	f := newFlowFixture(t)
	f.startConfirmedVote(t)
	if !f.flow.EnterCopy(f.teamID, 1) {
		t.Fatal("进本失败")
	}
	a := f.w.ByUID(1)
	f.gotoBossNode(t, "费仲尤浑")
	if !f.flow.StartBossFight(1, "费仲尤浑") {
		t.Fatal("点击费仲尤浑应开战")
	}
	drainShajieFrames(a)
	f.flow.FinishRun(1, fs2server.FightResult{Win: false, ProtectedDied: true}) // 保护单位死亡判负
	pids := drainPids(a)
	if len(pids) != 0 {
		t.Fatalf("失败不应发任何结算包，实得 %v", pids)
	}
	if f.grant != 0 {
		t.Fatalf("失败不应发经验，实得 %d", f.grant)
	}
	if _, ok := f.runs.Get(1); !ok {
		t.Fatal("失败后统计应保留（重试/整链结算要用）")
	}
	if a.State.ShajieEnergyUsed != 0 || a.State.ShajieExpGranted != 0 {
		t.Fatalf("失败不应扣精力/记经验: %+v", a.State)
	}
	// 同一关可再次开战（重试）。
	if !f.flow.StartBossFight(1, "费仲尤浑") {
		t.Fatal("失败后应可重试")
	}
}

// TestShajieFlow_WumencBossLineup：午门法场两场 BOSS 战按 shajie_flow_data.json 的
// fights 数据编成（BOSS/小宝/刽子手/殿下），殿下为保护单位；Go 侧不写死任何数值。
func TestShajieFlow_WumencBossLineup(t *testing.T) {
	f := newFlowFixture(t)
	f.startConfirmedVote(t)
	f.vm.SetCopyName(f.teamID, "午门法场")
	f.vm.SetCopyID(f.teamID, 102)
	f.vm.SetSelection(f.teamID, 1, "普通")
	if !f.flow.EnterCopy(f.teamID, 1) {
		t.Fatal("午门法场进本失败")
	}
	if !f.flow.StartBossFight(1, "白眼娘") {
		t.Fatal("点白眼娘应开战")
	}
	if len(f.enemies) != 2 {
		t.Fatalf("白眼娘战单位数=%d want 2: %+v", len(f.enemies), f.enemies)
	}
	if f.enemies[0].Name != "白眼娘" || f.enemies[0].Shape != 32031 || f.enemies[0].HP != 99999 || !f.enemies[0].Surrender {
		t.Fatalf("白眼娘=%+v want 32031 / HP 99999（无敌兜底）/ 服输型", f.enemies[0])
	}
	// 大宝：普通 1 只（困难 / 神话 2 只），固定 HP 12000/9000/12000；死亡爆炸扣全体我方
	// 10% 并分裂出 2 个小宝（官方 2011-05 口径）。
	// 形象 24002 = 客户端「鼓怪」（拿拨浪鼓的灵兽），不是 24003（灵明石猴）。
	db := f.enemies[1]
	if db.Name != "大宝" || db.Shape != 24002 || db.HP != 12000 || db.Protected {
		t.Fatalf("大宝=%+v want 24002 / HP 12000（普通）/ 非保护单位", db)
	}
	if db.SplitBoomRatio != 0.1 || len(db.SplitInto) != 2 {
		t.Fatalf("大宝爆炸/分裂配置错误: boom=%v split=%d", db.SplitBoomRatio, len(db.SplitInto))
	}
	f.flow.FinishRun(1, fs2server.FightResult{Win: true})

	// 第二关：监斩官（服输，延迟 1 回合）+ 刽子手 2 + 屠夫 1 + 刀斧手 4 + 2 位殿下（保护单位）。
	if !f.flow.StartBossFight(1, "监斩官") {
		t.Fatal("点监斩官应开战")
	}
	if len(f.enemies) != 10 {
		t.Fatalf("监斩官战单位数=%d want 10: %+v", len(f.enemies), f.enemies)
	}
	if f.enemies[0].Name != "监斩官" || f.enemies[0].Shape != 32062 || f.enemies[0].HP != 20000 || !f.enemies[0].Surrender || f.enemies[0].Attack != 1400 || f.enemies[0].SurrenderDelay != 1 {
		t.Fatalf("监斩官=%+v want 32062 / HP 20000（普通）/ 攻 1400 / 服输延迟 1 回合", f.enemies[0])
	}
	// 刽子手 2 只：普通档 HP 6000，50% 血变身 24005。
	exe := 0
	for _, e := range f.enemies {
		if e.Name != "刽子手" {
			continue
		}
		exe++
		if e.Shape != 24001 || e.HP != 6000 || e.TransformResID != 24005 {
			t.Fatalf("刽子手=%+v want 24001 / HP 6000（普通）/ 变身 24005", e)
		}
	}
	if exe != 2 {
		t.Fatalf("刽子手数=%d want 2", exe)
	}
	// 殿下 2 只：保护单位、外形 32005、普通档 HP 5000、不带攻击。
	prince := 0
	for _, e := range f.enemies {
		if !e.Protected {
			continue
		}
		prince++
		if e.Name != "殿下" || e.Shape != 32005 || e.HP != 5000 || e.Attack != 0 {
			t.Fatalf("殿下=%+v want 32005 / 保护单位 / HP 5000（普通）/ Attack 0", e)
		}
	}
	if prince != 2 {
		t.Fatalf("殿下数=%d want 2", prince)
	}
	// 屠夫 1（普通档 HP 9000）、刀斧手 4（普通档 HP 2500）。
	butcher, axemen := 0, 0
	for _, e := range f.enemies {
		switch e.Name {
		case "屠夫":
			butcher++
			if e.HP != 9000 {
				t.Fatalf("屠夫 HP=%d want 9000（普通）", e.HP)
			}
		case "刀斧手":
			axemen++
			if e.HP != 2500 {
				t.Fatalf("刀斧手 HP=%d want 2500（普通）", e.HP)
			}
		}
	}
	if butcher != 1 {
		t.Fatalf("屠夫数=%d want 1", butcher)
	}
	if axemen != 4 {
		t.Fatalf("刀斧手数=%d want 4", axemen)
	}
}

// TestShajieFlow_BossFightSettlesAllParticipants：BOSS 战按参战者逐人结算
// （onFightEnd 按人调用，队友也必须拿到经验/精力与任务链推进）。
func TestShajieFlow_BossFightSettlesAllParticipants(t *testing.T) {
	f := newFlowFixture(t)
	f.startConfirmedVote(t)
	if !f.flow.EnterCopy(f.teamID, 1) {
		t.Fatal("进本失败")
	}
	f.gotoBossNode(t, "费仲尤浑")
	if !f.flow.StartBossFight(1, "费仲尤浑") {
		t.Fatal("点击费仲尤浑应开战")
	}
	for _, uid := range []uint32{1, 2, 3} {
		f.flow.FinishRun(uid, fs2server.FightResult{Win: true})
		a := f.w.ByUID(uid)
		if a.State.ShajieExpGranted != 120000 || a.State.ShajieEnergyUsed != 10 {
			t.Fatalf("uid=%d 未按参战者结算: exp=%d energy=%d",
				uid, a.State.ShajieExpGranted, a.State.ShajieEnergyUsed)
		}
	}
}

// drainPids 取走 actor.Out 里现有帧并按发包顺序返回 pid 列表。
func drainPids(a *fs2server.PlayerActor) []int {
	var pids []int
	for {
		select {
		case frame := <-a.Out:
			pids = append(pids, int(binary.LittleEndian.Uint32(frame[:4])))
		default:
			return pids
		}
	}
}

func containsInt(xs []int, want int) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}

func TestShajieRewardData_ItemIDs(t *testing.T) {
	d, err := shajiepkg.LoadShajieRewardData()
	if err != nil {
		t.Fatalf("加载奖励表: %v", err)
	}
	ids := d.ItemIDs("冰冻岐山", "普通", false)
	if len(ids) == 0 {
		t.Fatal("冰冻岐山普通难度奖励为空")
	}
	// 未使用新装备系统时取 alpha_* 列；新装备列单独可查。
	if len(d.ItemIDs("冰冻岐山", "普通", true)) == 0 {
		t.Fatal("冰冻岐山新装备奖励列为空")
	}
	if d.ItemIDs("不存在的副本", "普通", false) != nil {
		t.Fatal("非法副本应返回 nil，不臆造奖励")
	}
}

func TestShajieFlow_WumencFight_QuestChainGating(t *testing.T) {
	f := newFlowFixture(t)
	f.startConfirmedVote(t)
	// 切成午门法场；确认状态保留，998 只换副本参数。
	f.vm.SetCopyName(f.teamID, "午门法场")
	f.vm.SetCopyID(f.teamID, 102)
	f.vm.SetSelection(f.teamID, 1, "普通")
	if !f.flow.EnterCopy(f.teamID, 1) {
		t.Fatal("午门法场进本失败")
	}

	// 进本即入栏第一条任务。
	found := false
	for _, id := range f.questAdds {
		if id == "sj_wmfcM001" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("进本未入栏 sj_wmfcM001: %v", f.questAdds)
	}

	// 直接点监斩官：必须被拒，提示带当前任务和应挑战的 BOSS。
	hint := f.flow.BossHint(1, "监斩官")
	if !strings.Contains(hint, "寻找线索") || !strings.Contains(hint, "白眼娘") {
		t.Fatalf("监斩官拒绝提示=%q want 含 寻找线索/白眼娘", hint)
	}
	if f.flow.StartBossFight(1, "监斩官") {
		t.Fatal("白眼娘未完成时不应能挑战监斩官")
	}

	// 点白眼娘：无实体前置节点按权威链补齐，切到 boss quest M005。
	if !f.flow.StartBossFight(1, "白眼娘") {
		t.Fatal("点击当前关白眼娘应开战")
	}
	wantAdds := []string{"sj_wmfcM002", "sj_wmfcM003", "sj_wmfcM004", "sj_wmfcM005"}
	for _, id := range wantAdds {
		if !containsString(f.questAdds, id) {
			t.Fatalf("任务链未推进到 %s: %v", id, f.questAdds)
		}
	}
	for _, id := range []string{"sj_wmfcM001", "sj_wmfcM002", "sj_wmfcM003", "sj_wmfcM004"} {
		if !containsString(f.questFinishes, id) {
			t.Fatalf("前置节点未完成 %s: %v", id, f.questFinishes)
		}
	}

	// 胜利后 M005 结束，自动入栏 M006；下一关才能挑战监斩官。
	f.flow.FinishRun(1, fs2server.FightResult{Win: true})
	if !containsString(f.questFinishes, "sj_wmfcM005") || !containsString(f.questAdds, "sj_wmfcM006") {
		t.Fatalf("M005 完成后应入栏 M006: adds=%v finishes=%v", f.questAdds, f.questFinishes)
	}
	if hint := f.flow.BossHint(1, "监斩官"); hint != "" {
		t.Fatalf("第二关监斩官应可挑战，hint=%q", hint)
	}
	if !f.flow.StartBossFight(1, "监斩官") {
		t.Fatal("点击第二关监斩官应开战")
	}
	for _, id := range []string{"sj_wmfcM007", "sj_wmfcM008"} {
		if !containsString(f.questAdds, id) {
			t.Fatalf("监斩官前置未推进到 %s: %v", id, f.questAdds)
		}
	}
}

func containsString(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}

// drainShajieFrames 清掉 actor.Out 里此前产生的帧，便于只断言重登补发帧。
func drainShajieFrames(a *fs2server.PlayerActor) {
	for {
		select {
		case <-a.Out:
		default:
			return
		}
	}
}

// TestShajieFlow_ReloginRestore 覆盖：进本落盘 → 任务推进落盘 → 模拟重登
// （flow 内存清空、PlayerState 保留）→ 恢复任务链与队伍副本上下文 → 退本清空且幂等。
func TestShajieFlow_ReloginRestore(t *testing.T) {
	f := newFlowFixture(t)
	f.startConfirmedVote(t)
	f.vm.SetCopyName(f.teamID, "午门法场")
	f.vm.SetCopyID(f.teamID, 102)
	f.vm.SetSelection(f.teamID, 1, "普通")
	if !f.flow.EnterCopy(f.teamID, 1) {
		t.Fatal("进本失败")
	}
	a := f.w.ByUID(1)
	if a.State.ShajieCopyName != "午门法场" || a.State.ShajieStep != 1 || a.State.ShajieDifficulty != "普通" {
		t.Fatalf("进本未落盘副本上下文: %+v", a.State)
	}
	if len(f.saved) == 0 {
		t.Fatal("进本应触发 SaveState 落盘")
	}

	// 任务链推进：点白眼娘后应停在权威 boss quest M005。
	if !f.flow.StartBossFight(1, "白眼娘") {
		t.Fatal("点击白眼娘应开战")
	}
	if a.State.QuestID != "sj_wmfcM005" {
		t.Fatalf("任务推进后 QuestID=%q want sj_wmfcM005", a.State.QuestID)
	}
	cp := f.flow.Data.CopyByName("午门法场")
	if cp == nil || len(cp.InitPos) < 3 {
		t.Fatal("午门法场主表缺 InitPos")
	}

	// 模拟重登：flow 内存全清空；PlayerState 的副本字段与 QuestID 从磁盘回来。
	a.State.SceneID = cp.InitPos[0]
	drainShajieFrames(a)
	var adds, finishes []string
	saves := 0
	var lastSaved fs2server.PlayerState
	f2 := &ShajieFlow{
		Cfg: f.cfg, TM: f.tm, VM: f.vm, Data: f.flow.Data, CopyIDs: f.flow.CopyIDs,
		Rewards: f.flow.Rewards, Runs: f.flow.Runs, Quests: f.flow.Quests,
		QuestAdd: func(uid uint32, q shajiepkg.ShajieQuest, targets []fs2server.TrackTarget) {
			adds = append(adds, q.ID)
			a.State.QuestID = q.ID
		},
		QuestFinish: func(uid uint32, q shajiepkg.ShajieQuest) {
			finishes = append(finishes, q.ID)
			if a.State.QuestID == q.ID {
				a.State.QuestID = ""
			}
		},
		SaveState: func(uid uint32) {
			saves++
			lastSaved = *a.State
		},
	}
	restored, hasTeam := f2.RestoreFromLogin(a.State)
	if !restored || !hasTeam {
		t.Fatalf("重登恢复失败 restored=%v hasTeam=%v", restored, hasTeam)
	}
	if f2.CopyNameOf(1) != "午门法场" {
		t.Fatalf("恢复后 active=%q", f2.CopyNameOf(1))
	}
	if q, ok := f2.currentQuest(1); !ok || q.ID != "sj_wmfcM005" {
		t.Fatalf("任务链未恢复到 M005: %+v ok=%v", q, ok)
	}
	if len(adds) == 0 || adds[len(adds)-1] != "sj_wmfcM005" {
		t.Fatalf("未重发当前任务节点: %v", adds)
	}
	if lastSaved.QuestID != "sj_wmfcM005" {
		t.Fatalf("落盘发生在 ResendCurrentQuest 之前，磁盘 QuestID=%q", lastSaved.QuestID)
	}

	// Post 阶段：有队伍且场景一致 → 补发 648/647/649/650；不需要临时出口。
	if !f2.CompleteLoginRestore(a.State) {
		t.Fatal("Post 阶段应补发队伍副本上下文")
	}

	// 有队伍：补发带 copy_name 的 648 + 647/649/650，客户端能重显“离开副本”。
	got := readShajieReply(t, f.cfg, a, f.cfg.ByName("rpc_client_group_update_info").ID)
	if len(got) != 1 {
		t.Fatalf("重登 648 参数=%d want 1", len(got))
	}
	gi := got[0].(map[string]interface{})
	if gi["copy_name"] != "午门法场" || len(gi["members"].([]interface{})) != 3 {
		t.Fatalf("重登 648=%v want 午门法场 + 3 成员", gi)
	}
	got = readShajieReply(t, f.cfg, a, f.cfg.ByName("rpc_client_group_update_energy").ID)
	if len(got) != 2 || got[0] != int32(cp.Condition.Energy) || got[1] != int32(cp.Condition.Energy) {
		t.Fatalf("重登 647=%v want [%d %d]", got, cp.Condition.Energy, cp.Condition.Energy)
	}
	got = readShajieReply(t, f.cfg, a, f.cfg.ByName("rpc_client_group_update_task_desc").ID)
	if len(got) != 2 || got[0] != "白眼娘" || got[1] != int32(0) {
		t.Fatalf("重登 649=%v want [白眼娘 0]", got)
	}
	got = readShajieReply(t, f.cfg, a, f.cfg.ByName("rpc_client_group_update_time").ID)
	if len(got) != 1 || got[0] != cp.Time {
		t.Fatalf("重登 650=%v want [%d]", got, cp.Time)
	}

	// 退本：清内存、清 QuestID、清持久化字段；重复调用幂等。
	f2.ClearActive(1)
	if f2.CopyNameOf(1) != "" {
		t.Fatalf("ClearActive 后 active=%q want 空", f2.CopyNameOf(1))
	}
	if a.State.ShajieCopyName != "" || a.State.ShajieStep != 0 || a.State.ShajieDifficulty != "" || a.State.QuestID != "" {
		t.Fatalf("ClearActive 后 PlayerState 未清空: %+v", a.State)
	}
	if saves == 0 || lastSaved.ShajieCopyName != "" || lastSaved.ShajieStep != 0 {
		t.Fatalf("ClearActive 未落盘清空: saves=%d last=%+v", saves, lastSaved)
	}
	finishesAfter := len(finishes)
	f2.ClearActive(1)
	if len(finishes) != finishesAfter {
		t.Fatalf("重复 ClearActive 不应重复完成任务: %v", finishes)
	}
}

// TestShajieFlow_ReloginNoTeamAndZeroValue：队伍不在内存时返回 hasTeam=false，
// 由根包补临时离开入口；存档零值绝不误判为副本中。
func TestShajieFlow_ReloginNoTeamAndZeroValue(t *testing.T) {
	f := newFlowFixture(t)
	cp := f.flow.Data.CopyByName("午门法场")
	if cp == nil || len(cp.InitPos) < 3 {
		t.Fatal("午门法场主表缺 InitPos")
	}
	a := f.w.ByUID(1)
	a.State.SceneID = cp.InitPos[0]
	if restored, _ := f.flow.RestoreFromLogin(&fs2server.PlayerState{UID: 1, SceneState: fs2server.SceneState{SceneID: cp.InitPos[0]}}); restored {
		t.Fatal("零值存档不应触发副本恢复")
	}
	a.State.ShajieCopyName = "午门法场"
	a.State.ShajieStep = 1
	a.State.ShajieDifficulty = "普通"
	a.State.QuestID = "sj_wmfcM001"
	f.tm.HandleLeave(1)
	if f.tm.ByUID(1) != nil {
		t.Fatal("模拟队伍已散失败")
	}
	restored, hasTeam := f.flow.RestoreFromLogin(a.State)
	if !restored || hasTeam {
		t.Fatalf("无队伍重登应 restored=true hasTeam=false，实得 %v/%v", restored, hasTeam)
	}
	if q, ok := f.flow.currentQuest(1); !ok || q.ID != "sj_wmfcM001" {
		t.Fatalf("无队伍时任务链也应恢复: %+v ok=%v", q, ok)
	}
	if f.flow.CompleteLoginRestore(a.State) {
		t.Fatal("无队伍时 Post 必须返回 false，让 main 补临时离开入口")
	}

	// 全通（step=0）重登：不重发任务，旧 QuestID 必须被清掉。
	qs := f.flow.Quests.Quests("午门法场")
	if len(qs) == 0 {
		t.Fatal("午门法场任务链为空")
	}
	a.State.ShajieStep = 0
	a.State.QuestID = qs[len(qs)-1].ID
	restored, _ = f.flow.RestoreFromLogin(a.State)
	if !restored {
		t.Fatal("全通状态也应恢复以保留离开按钮上下文")
	}
	if _, ok := f.flow.currentQuest(1); ok {
		t.Fatal("全通重登不应再入栏任务节点")
	}
	if a.State.QuestID != "" {
		t.Fatalf("全通重登应清掉任务残留，实得 %q", a.State.QuestID)
	}
}

// TestShajieFlow_ReloginSceneMismatchAndQuestAnchor 覆盖质量门 #1/#4：
// SceneID 与 InitPos 不一致仍恢复内存；Post 必须要求 main 补临时出口；
// QuestID 非法时按 step 对应的权威 Process[].Quest 锚定任务链。
func TestShajieFlow_ReloginSceneMismatchAndQuestAnchor(t *testing.T) {
	f := newFlowFixture(t)
	cp := f.flow.Data.CopyByName("午门法场")
	if cp == nil || len(cp.Process) < 2 {
		t.Fatal("午门法场主表至少应有 2 关")
	}
	a := f.w.ByUID(1)
	a.State.SceneID = 9999 // 模拟进本落盘早于异步 EnterScene
	a.State.ShajieCopyName = "午门法场"
	a.State.ShajieStep = 2
	a.State.ShajieDifficulty = "普通"
	a.State.QuestID = "not_in_chain"
	restored, hasTeam := f.flow.RestoreFromLogin(a.State)
	if !restored || !hasTeam {
		t.Fatalf("场景不一致也应恢复，restored=%v hasTeam=%v", restored, hasTeam)
	}
	if f.flow.CompleteLoginRestore(a.State) {
		t.Fatal("场景不一致时 Post 必须返回 false，让 main 补临时出口")
	}
	want := cp.Process[1].Quest
	if q, ok := f.flow.currentQuest(1); !ok || q.ID != want {
		t.Fatalf("step2 任务锚点=%+v ok=%v want %q", q, ok, want)
	}

	// difficulty 丢失但 copyName 仍在：Pre 失败，Post 仍要把 active 种上，
	// 临时出口点击后才能找到主表 ExitPos。
	a.State.ShajieDifficulty = ""
	if restored, _ := f.flow.RestoreFromLogin(a.State); restored {
		t.Fatal("difficulty 为空不应通过 Pre 恢复")
	}
	if f.flow.CompleteLoginRestore(a.State) {
		t.Fatal("Pre 失败时 Post 必须返回 false 以补临时出口")
	}
	if f.flow.CopyNameOf(1) == "" {
		t.Fatal("Pre 失败也要 SeedActiveForExit，否则 658/临时入口找不到副本")
	}
}

// ---- 副本内 658 暂离后重进，按人恢复进度（SHJ-EXIT-001） ----

// advanceUid2ToThirdQuest 让 uid2 打到第 3 关并落盘，返回该关的任务 id。
//
// 【口径】「第 3 关」= 主表 Process[2]（鲁雄），节点下标必须取流程链里的位置，
// 不能沿用任务表下标：任务表是客户端导出顺序（M0000/M001/M0002/M002/M003/...），
// 第 3 项是「了解情况」，与关卡顺序完全无关。
func advanceUid2ToThirdQuest(t *testing.T, f *flowFixture) string {
	t.Helper()
	cp := f.flow.Data.CopyByName("冰冻岐山")
	if cp == nil || len(cp.Process) < 3 {
		t.Fatalf("冰冻岐山主表process不足3关: %+v", cp)
	}
	questID := cp.Process[2].Quest
	idx := -1
	for i, n := range f.flow.chainNodes("冰冻岐山") {
		if n.Quest == questID {
			idx = i
			break
		}
	}
	if idx < 0 {
		t.Fatalf("流程链里没有第 3 关节点 %q", questID)
	}
	f.flow.startQuest(2, "冰冻岐山", idx)
	f.flow.mu.Lock()
	f.flow.steps[2] = 3
	f.flow.mu.Unlock()
	f.flow.persistState(2)
	return questID
}

func assertUid2ProgressRestored(t *testing.T, f *flowFixture, questID string) {
	t.Helper()
	state, ok := f.tm.MemberStateOf(2)
	if !ok || state != fs2server.TeamMemberNormal {
		t.Fatalf("重进后成员状态=%d ok=%v want 0（正常参战）", state, ok)
	}
	if got := f.flow.CopyNameOf(2); got != "冰冻岐山" {
		t.Fatalf("重进后副本名=%q want 冰冻岐山", got)
	}
	f.flow.mu.Lock()
	step := f.flow.steps[2]
	f.flow.mu.Unlock()
	if step != 3 {
		t.Fatalf("重进后 uid2 step=%d want 3（接着进行副本）", step)
	}
	if q, ok := f.flow.currentQuest(2); !ok || q.ID != questID {
		t.Fatalf("重进后任务=%+v ok=%v want %q", q, ok, questID)
	}
	st := f.w.ByUID(2).State
	if st.ShajieStep != 3 || st.ShajieDifficulty != "困难" || st.QuestID != questID {
		t.Fatalf("重进后存档未恢复: step=%d diff=%q quest=%q", st.ShajieStep, st.ShajieDifficulty, st.QuestID)
	}
	// 其他队员没有被暂离者的进度污染，仍按队伍投票从第 1 关开始。
	f.flow.mu.Lock()
	otherStep := f.flow.steps[1]
	f.flow.mu.Unlock()
	if otherStep != 1 {
		t.Fatalf("队友 step=%d want 1（新局不受暂离者影响）", otherStep)
	}
}

// TestShajieFlow_ReentryRestoresTempLeaveProgress：副本内 658 暂离不清 flow 状态，
// 点杨戬重进（同一队伍新一轮 998）时只给暂离者恢复 step/quest，成员状态拨回正常。
func TestShajieFlow_ReentryRestoresTempLeaveProgress(t *testing.T) {
	f := newFlowFixture(t)
	f.startConfirmedVote(t)
	if !f.flow.EnterCopy(f.teamID, 1) {
		t.Fatal("首次进本失败")
	}
	questID := advanceUid2ToThirdQuest(t, f)
	if !f.tm.SetTempLeave(2, true) {
		t.Fatal("模拟 658 暂离失败")
	}
	// 暂离期间进度仍在（658 不能调 ClearActive）。
	if f.flow.CopyNameOf(2) == "" || f.w.ByUID(2).State.ShajieStep != 3 {
		t.Fatal("暂离不应清副本进度")
	}
	// 重新点杨戬起票 → 998 进本，投票选中的仍是第 1 关。
	f.startConfirmedVote(t)
	if !f.flow.EnterCopy(f.teamID, 1) {
		t.Fatal("暂离后重进失败")
	}
	assertUid2ProgressRestored(t, f, questID)
	// 当前任务节点要重新入栏，客户端任务栏不能空着。
	resent := false
	for _, id := range f.questAdds {
		if id == questID {
			resent = true
		}
	}
	if !resent {
		t.Fatalf("未重发恢复的任务节点 %q: %v", questID, f.questAdds)
	}
}

// TestShajieFlow_ReentryRestoresAfterProcessRestart：服务重启后 flow 内存全丢，
// 只凭 PlayerState 的持久化字段也要能把暂离者接回原进度（复用 RestoreActive）。
func TestShajieFlow_ReentryRestoresAfterProcessRestart(t *testing.T) {
	f := newFlowFixture(t)
	f.startConfirmedVote(t)
	if !f.flow.EnterCopy(f.teamID, 1) {
		t.Fatal("首次进本失败")
	}
	questID := advanceUid2ToThirdQuest(t, f)
	if !f.tm.SetTempLeave(2, true) {
		t.Fatal("模拟 658 暂离失败")
	}
	// 全新的 flow 实例 = 进程重启，内存 active/steps/questIndex 全为空。
	fresh := &ShajieFlow{
		Cfg: f.cfg, TM: f.tm, VM: f.vm, Data: f.flow.Data, CopyIDs: f.flow.CopyIDs,
		Rewards: f.flow.Rewards, Runs: fs2server.NewShajieRunManager(), Quests: f.flow.Quests,
		QuestAdd: f.flow.QuestAdd, QuestFinish: f.flow.QuestFinish, SaveState: f.flow.SaveState,
		IsInBattle: f.flow.IsInBattle, EnterScene: f.flow.EnterScene,
	}
	f.startConfirmedVote(t)
	if !fresh.EnterCopy(f.teamID, 1) {
		t.Fatal("重启后重进失败")
	}
	f.flow = fresh // 断言辅助函数读的是新 flow
	assertUid2ProgressRestored(t, f, questID)
}

// ---- 暂离者点杨戬直接重进（不投票，SHJ-EXIT-002） ----

// TestShajieFlow_ReenterCopy_DirectNoVote：暂离者点杨戬「进入副本」不投票，
// 直接按自己的存档接回关卡/任务并切回副本；其他队员进度不受影响。
func TestShajieFlow_ReenterCopy_DirectNoVote(t *testing.T) {
	f := newFlowFixture(t)
	f.startConfirmedVote(t)
	if !f.flow.EnterCopy(f.teamID, 1) {
		t.Fatal("首次进本失败")
	}
	questID := advanceUid2ToThirdQuest(t, f)
	if !f.tm.SetTempLeave(2, true) {
		t.Fatal("模拟暂离失败")
	}
	scenesBefore := len(f.scenes)
	questAddsBefore := len(f.questAdds)
	// 先清掉首次进本遗留的帧，重进后的第一帧必须是 648。
	drainFrames(f.w.ByUID(2), 0)

	handled, msg := f.flow.ReenterCopy(2)
	if !handled {
		t.Fatalf("暂离者重进应被受理，msg=%q", msg)
	}
	if !strings.Contains(msg, "冰冻岐山") {
		t.Fatalf("重进反馈=%q want 含副本名", msg)
	}
	assertUid2ProgressRestored(t, f, questID)

	// 本人被切回副本 InitPos。
	entered := false
	for _, s := range f.scenes[scenesBefore:] {
		if s.uid == 2 {
			entered = true
		}
	}
	if !entered {
		t.Fatalf("重进未给本人切场景: %v", f.scenes[scenesBefore:])
	}
	// 当前任务节点重新入栏，任务栏不能空着。
	resent := false
	for _, id := range f.questAdds[questAddsBefore:] {
		if id == questID {
			resent = true
		}
	}
	if !resent {
		t.Fatalf("重进未重发任务节点 %q: %v", questID, f.questAdds[questAddsBefore:])
	}
	// 648 必须带全队 + 副本名（客户端 iInShajie 靠 members 非空置位）。
	got := readShajieReply(t, f.cfg, f.w.ByUID(2), f.cfg.ByName("rpc_client_group_update_info").ID)
	gi := got[0].(map[string]interface{})
	if gi["copy_name"] != "冰冻岐山" || len(gi["members"].([]interface{})) != 3 {
		t.Fatalf("重进 648=%v want 副本名+3 成员", gi)
	}
}

// TestShajieFlow_ReenterCopy_NotApplicable：非暂离者 / 无有效进度锚点时
// handled=false，调用方继续走正常起票（不能把普通进本吞掉）。
func TestShajieFlow_ReenterCopy_NotApplicable(t *testing.T) {
	f := newFlowFixture(t)
	f.startConfirmedVote(t)
	if !f.flow.EnterCopy(f.teamID, 1) {
		t.Fatal("首次进本失败")
	}
	if handled, msg := f.flow.ReenterCopy(1); handled {
		t.Fatalf("非暂离者不应走重进: handled=%v msg=%q", handled, msg)
	}
	// 暂离但存档锚点被清空（脏档）→ 不适用，按新局起票。
	if !f.tm.SetTempLeave(3, true) {
		t.Fatal("模拟暂离失败")
	}
	st := f.w.ByUID(3).State
	st.ShajieCopyName, st.ShajieStep, st.ShajieDifficulty = "", 0, ""
	if handled, msg := f.flow.ReenterCopy(3); handled {
		t.Fatalf("无进度锚点不应走重进: handled=%v msg=%q", handled, msg)
	}
	if state, ok := f.tm.MemberStateOf(3); !ok || state != fs2server.TeamMemberTempLeave {
		t.Fatalf("不适用时不得改动成员状态: state=%d ok=%v", state, ok)
	}
}
