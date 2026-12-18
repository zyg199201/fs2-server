package fs2server

import (
	"reflect"
	"testing"

	"github.com/vmihailenco/msgpack/v5"
)

// TestPlayerStateSubstateComposition 验证 PlayerState 已拆出 FriendState/ShajieState/BagState/SummonState/EquipState/QuestState/ActivityState/EscortState/AchieveState/ChengtangState/XuanGuanState
// 以及 FabaoState/FlyState/NeidanState/LongyuState/LineupsState/SceneState 共十七个匿名嵌入子状态，且既有字段访问保持兼容。
func TestPlayerStateSubstateComposition(t *testing.T) {
	rt := reflect.TypeOf(PlayerState{})
	for _, name := range []string{"FriendState", "ShajieState", "BagState", "SummonState", "EquipState", "QuestState", "ActivityState", "EscortState", "AchieveState", "ChengtangState", "XuanGuanState", "FabaoState", "FlyState", "NeidanState", "LongyuState", "LineupsState", "SceneState"} {
		f, ok := rt.FieldByName(name)
		if !ok {
			t.Fatalf("PlayerState 缺少子状态字段 %s", name)
		}
		if !f.Anonymous {
			t.Fatalf("子状态 %s 应为匿名嵌入（保持 st.Field 兼容访问）", name)
		}
	}
	st := &PlayerState{UID: 1, Name: "子状态测试"}
	st.Friends = map[uint32]string{2: "好友"}
	st.FriendInbox = []FriendApply{{FromUID: 2, FromName: "好友", Message: "你好"}}
	st.ShajieCopyName = "东海"
	st.ShajieStep = 2
	st.ShajieCounters = map[string]int32{"bdqs_soldier_frozen": 8}
	st.Items = map[string]uint32{"ZH00004": 2}
	st.BagStacks = []BagStack{{InstID: 10, CType: "ZH00004", Amount: 2, Slot: 1}}
	st.GemItems = map[uint32]string{3: "BS01010"}
	st.Summons = []SummonInstance{{SummonID: 1001, TypeID: 11011}}
	st.FightSummonID = 1001
	st.GourdExp = map[string]uint64{"RW01130": 50}
	st.EquipInstances = map[uint32]EquipInst{3: {ID: 3, Type: "GEA1101"}}
	st.EquipGemAttrs = map[uint32]map[int32]GemAttr{3: {1: {AttrID: "attack", Quality: 100}}}
	st.QuestID = "zhixian_zyM001"
	st.ZhanmoKills = 2
	st.ZhanmoNeed = 5
	st.NewbieStage = 18
	st.NewbieCount = 3
	st.ActiveQuestID = "jq_newM015"
	st.CompletedQuests = map[string]bool{"q_gate_a": true}
	st.QuestStepIndex = 1
	st.QuestProgress = map[string]int32{"jq_newM015": 1}
	st.QuestDoneFlags = map[string]bool{"jq_newM015__0": true}
	st.DailyDate = "2026-12-17"
	st.DailyDone = map[string]int32{"daily_a": 1}
	st.WeeklyKey = "2026-W51"
	st.WeeklyDone = map[string]int32{"weekly_a": 1}
	st.DailyKillDate = "2026-12-17"
	st.DailyKills = 3
	st.DailyTeamKillDate = "2026-12-17"
	st.DailyTeamKills = 4
	st.WanshouQuestID = "cg_wszdM001"
	st.WanshouKills = 1
	st.WanshouFinishCount = 2
	st.ActivityDaily = map[int32]int32{19: 2}
	st.ActivityDailyDate = "2026-12-17"
	st.ActivitySettled = map[int32]bool{19: true}
	st.ActivitySettledDate = "2026-12-17"
	st.ActivityWeekDate = "2026-12-14"
	st.LiliangTotal = 120
	st.LiliangDate = "2026-12-17"
	st.LiliangToday = 80
	st.LiliangClaimed = []int32{1, 2}
	st.EscortDate = "2026-12-17"
	st.EscortDone = 1
	st.EscortIndex = 2
	st.EscortFreeRefresh = 1
	st.EscortExtra = 0
	st.EscortTaskID = "cg_hsziM001"
	st.EscortKind = 1
	st.EscortEndScene = 1002
	st.EscortInDest = true
	st.EscortArrived = true
	st.AchieveStats = map[int32]int32{2007: 3}
	st.AchieveDone = map[int32]int64{3001: 1700000002}
	st.ChengtangDailyCnt = 2
	st.ChengtangLastReset = "2026-12-17"
	st.XuanGuanLevel = 12
	st.XuanGuanBestLevel = 18
	st.XuanGuanDailyCnt = 1
	st.XuanGuanLastReset = "2026-12-17"
	st.XuanGuanBestAt = 1700000003
	st.FabaoList = []FabaoInstance{{FabaoID: 101, TypeID: 1001, Name: "乾坤圈", Jingjie: 3}}
	st.FightFabaoID = 101
	st.FabaoGiftDone = true
	st.FlyTools = []FlyTool{{Type: "FX00002", Time: 1700000010}}
	st.CurFlyTool = "FX00002"
	st.FlyGiftDone = true
	st.NeidanPack = []NeidanSlot{{ID: 201, TypeID: 1001, OwnerID: -1, Pos: 1, Level: 1, SType: "ND01001"}}
	st.NeidanCap = 5
	st.LongyuTimePast = 3600
	st.LongyuTotalTime = 7200
	st.LineupDefault = 1003
	st.Lineups = map[int32]LineupState{1003: {Level: 2, Skill: 40}}
	st.SceneID = 1002
	st.PosX = 483
	st.PosY = 330
	if st.FriendState.Friends[2] != "好友" || st.ShajieState.ShajieCopyName != "东海" ||
		st.BagState.Items["ZH00004"] != 2 || st.BagState.BagStacks[0].InstID != 10 ||
		st.BagState.GemItems[3] != "BS01010" ||
		st.SummonState.Summons[0].SummonID != 1001 || st.SummonState.FightSummonID != 1001 ||
		st.SummonState.GourdExp["RW01130"] != 50 ||
		st.EquipState.EquipInstances[3].ID != 3 || st.EquipState.EquipGemAttrs[3][1].AttrID != "attack" ||
		st.QuestState.QuestID != "zhixian_zyM001" || st.QuestState.ZhanmoKills != 2 || st.QuestState.ZhanmoNeed != 5 ||
		st.QuestState.NewbieStage != 18 || st.QuestState.NewbieCount != 3 ||
		st.QuestState.ActiveQuestID != "jq_newM015" || !st.QuestState.CompletedQuests["q_gate_a"] ||
		st.QuestState.QuestStepIndex != 1 || st.QuestState.QuestProgress["jq_newM015"] != 1 ||
		!st.QuestState.QuestDoneFlags["jq_newM015__0"] ||
		st.QuestState.DailyDate != "2026-12-17" || st.QuestState.DailyDone["daily_a"] != 1 ||
		st.QuestState.WeeklyKey != "2026-W51" || st.QuestState.WeeklyDone["weekly_a"] != 1 ||
		st.QuestState.DailyKillDate != "2026-12-17" || st.QuestState.DailyKills != 3 ||
		st.QuestState.DailyTeamKillDate != "2026-12-17" || st.QuestState.DailyTeamKills != 4 ||
		st.QuestState.WanshouQuestID != "cg_wszdM001" || st.QuestState.WanshouKills != 1 ||
		st.QuestState.WanshouFinishCount != 2 ||
		st.ActivityState.ActivityDaily[19] != 2 || st.ActivityState.ActivityDailyDate != "2026-12-17" ||
		!st.ActivityState.ActivitySettled[19] || st.ActivityState.ActivitySettledDate != "2026-12-17" ||
		st.ActivityState.ActivityWeekDate != "2026-12-14" || st.ActivityState.LiliangTotal != 120 ||
		st.ActivityState.LiliangDate != "2026-12-17" || st.ActivityState.LiliangToday != 80 ||
		len(st.ActivityState.LiliangClaimed) != 2 || st.ActivityState.LiliangClaimed[1] != 2 ||
		st.EscortState.EscortDate != "2026-12-17" || st.EscortState.EscortDone != 1 ||
		st.EscortState.EscortIndex != 2 || st.EscortState.EscortFreeRefresh != 1 ||
		st.EscortState.EscortExtra != 0 || st.EscortState.EscortTaskID != "cg_hsziM001" ||
		st.EscortState.EscortKind != 1 || st.EscortState.EscortEndScene != 1002 ||
		!st.EscortState.EscortInDest || !st.EscortState.EscortArrived ||
		st.AchieveState.AchieveStats[2007] != 3 || st.AchieveState.AchieveDone[3001] != 1700000002 ||
		st.ChengtangState.ChengtangDailyCnt != 2 || st.ChengtangState.ChengtangLastReset != "2026-12-17" ||
		st.XuanGuanState.XuanGuanLevel != 12 || st.XuanGuanState.XuanGuanBestLevel != 18 ||
		st.XuanGuanState.XuanGuanDailyCnt != 1 || st.XuanGuanState.XuanGuanLastReset != "2026-12-17" ||
		st.XuanGuanState.XuanGuanBestAt != 1700000003 ||
		st.FabaoState.FabaoList[0].FabaoID != 101 || st.FabaoState.FabaoList[0].Name != "乾坤圈" ||
		st.FabaoState.FightFabaoID != 101 || !st.FabaoState.FabaoGiftDone ||
		st.FlyState.FlyTools[0].Type != "FX00002" || st.FlyState.CurFlyTool != "FX00002" ||
		!st.FlyState.FlyGiftDone ||
		st.NeidanState.NeidanPack[0].ID != 201 || st.NeidanState.NeidanPack[0].SType != "ND01001" ||
		st.NeidanState.NeidanCap != 5 ||
		st.LongyuState.LongyuTimePast != 3600 || st.LongyuState.LongyuTotalTime != 7200 ||
		st.LineupsState.LineupDefault != 1003 || st.LineupsState.Lineups[1003].Level != 2 ||
		st.LineupsState.Lineups[1003].Skill != 40 ||
		st.SceneState.SceneID != 1002 || st.SceneState.PosX != 483 || st.SceneState.PosY != 330 {
		t.Fatal("匿名嵌入子状态读写不一致")
	}
}

// TestPlayerStateSubstateMsgpackCompat 验证拆分不改变存档格式：
// 新结构按原字段名内联编码（无 FriendState/ShajieState/BagState/EquipState 嵌套壳），旧档顶层字段可直接解出。
func TestPlayerStateSubstateMsgpackCompat(t *testing.T) {
	type legacyPlayerState struct {
		UID                  uint32
		Name                 string
		Friends              map[uint32]string
		FriendInbox          []FriendApply
		Profile              string
		ShajieCopyName       string
		ShajieStep           int32
		ShajieCounters       map[string]int32
		ShajiePearlFast      bool
		Items                map[string]uint32
		ItemInst             map[string]uint32
		NextItemID           uint32
		BagSize              int32
		BagStacks            []BagStack
		GemItems             map[uint32]string
		GemAttrs             map[uint32]GemAttr
		Pets                 []map[string]interface{}
		PetIcon              int32
		FightSummonID        uint32
		TrainSummonID        uint32
		TrainType            uint32
		GourdExp             map[string]uint64
		Summons              []SummonInstance
		ShoulongSkills       map[uint32][]string
		ShoulongPets         map[uint32]ShoulongRoll
		EggPets              map[uint32][]ShoulongRoll
		EquipInstances       map[uint32]EquipInst
		EquipGroups          map[int32]map[uint32]bool
		EquipGemAttrs        map[uint32]map[int32]GemAttr
		LegacyEquipInstances map[uint32]LegacyEquipInst
		QuestID              string
		ZhanmoKills          int32
		ZhanmoNeed           int32
		NewbieStage          int32
		NewbieStep           int32
		NewbieCount          int32
		NewbieQuizWrong      int32
		NewbieKillMask       int32
		NewbieFightSummon    uint32
		NewbieAmbushAcc      int32
		NewbieAmbushX        int32
		NewbieAmbushY        int32
		ActiveQuestID        string
		CompletedQuests      map[string]bool
		QuestStepIndex       int32
		QuestProgress        map[string]int32
		QuestDoneFlags       map[string]bool
		Quests               map[string]*QuestRuntime
		QuestLog             map[string]int64
		QuestMigrated        bool
		DailyDate            string
		DailyDone            map[string]int32
		WeeklyKey            string
		WeeklyDone           map[string]int32
		DailyKillDate        string
		DailyKills           int32
		DailyTeamKillDate    string
		DailyTeamKills       int32
		WanshouQuestID       string
		WanshouKills         int32
		WanshouFinishCount   int32
		ActivityDaily        map[int32]int32
		ActivityDailyDate    string
		ActivitySettled      map[int32]bool
		ActivitySettledDate  string
		ActivityWeekDate     string
		LiliangTotal         uint64
		LiliangDate          string
		LiliangToday         uint64
		LiliangClaimed       []int32
		EscortDate           string
		EscortDone           int32
		EscortIndex          int32
		EscortFreeRefresh    int32
		EscortExtra          int32
		EscortTaskID         string
		EscortKind           int32
		EscortEndScene       int32
		EscortInDest         bool
		EscortArrived        bool
		AchieveStats         map[int32]int32
		AchieveDone          map[int32]int64
		ChengtangDailyCnt    int32
		ChengtangLastReset   string
		XuanGuanLevel        int32
		XuanGuanBestLevel    int32
		XuanGuanDailyCnt     int32
		XuanGuanLastReset    string
		XuanGuanBestAt       int64
		FightFabaoID         uint32
		FabaoList            []FabaoInstance
		FabaoGiftDone        bool
		FlyTools             []FlyTool
		CurFlyTool           string
		FlyGiftDone          bool
		NeidanPack           []NeidanSlot
		NeidanCap            int32
		LongyuTimePast       uint32
		LongyuTotalTime      uint32
		LineupDefault        int32
		Lineups              map[int32]LineupState
		SceneID              int32
		PosX                 int32
		PosY                 int32
	}
	legacy := legacyPlayerState{
		UID: 7, Name: "老档", Friends: map[uint32]string{8: "老友"},
		FriendInbox: []FriendApply{{FromUID: 8, FromName: "老友", Message: "申请"}},
		Profile:     "旧签名", ShajieCopyName: "午门法场", ShajieStep: 2,
		ShajieCounters: map[string]int32{"bdqs_soldier_frozen": 8}, ShajiePearlFast: true,
		Items:                map[string]uint32{"ZH00004": 2},
		ItemInst:             map[string]uint32{"ZH00004": 10},
		NextItemID:           10,
		BagSize:              36,
		BagStacks:            []BagStack{{InstID: 10, CType: "ZH00004", Amount: 2, Slot: 1}},
		GemItems:             map[uint32]string{5: "BS01010"},
		GemAttrs:             map[uint32]GemAttr{5: {AttrID: "attack", Quality: 100}},
		Pets:                 []map[string]interface{}{{"typeid": 11011}},
		PetIcon:              2,
		FightSummonID:        1001,
		TrainSummonID:        1001,
		TrainType:            1,
		GourdExp:             map[string]uint64{"RW01130": 50},
		Summons:              []SummonInstance{{SummonID: 1001, TypeID: 11011, Grade: 10}},
		ShoulongSkills:       map[uint32][]string{20: {"skill_a"}},
		ShoulongPets:         map[uint32]ShoulongRoll{21: {}},
		EggPets:              map[uint32][]ShoulongRoll{22: {{}}},
		EquipInstances:       map[uint32]EquipInst{3: {ID: 3, Type: "GEA1101", Holes: []string{"BS17010"}}},
		EquipGroups:          map[int32]map[uint32]bool{1: {3: true}},
		EquipGemAttrs:        map[uint32]map[int32]GemAttr{3: {1: {AttrID: "attack", Quality: 100}}},
		LegacyEquipInstances: map[uint32]LegacyEquipInst{4: {ID: 4, Type: "GE0001"}},
		QuestID:              "zhixian_zyM001", ZhanmoKills: 2, ZhanmoNeed: 5,
		NewbieStage: 18, NewbieStep: 2, NewbieCount: 3, NewbieQuizWrong: 1, NewbieKillMask: 7,
		NewbieFightSummon: 11011, NewbieAmbushAcc: 4, NewbieAmbushX: 10, NewbieAmbushY: 20,
		ActiveQuestID: "jq_newM015", CompletedQuests: map[string]bool{"q_gate_a": true},
		QuestStepIndex: 1, QuestProgress: map[string]int32{"jq_newM015": 1},
		QuestDoneFlags: map[string]bool{"jq_newM015__0": true},
		Quests:         map[string]*QuestRuntime{"jq_newM015": {ID: "jq_newM015", Step: 1, Accepted: 1700000000}},
		QuestLog:       map[string]int64{"q_gate_a": 1700000001}, QuestMigrated: true,
		DailyDate: "2026-12-17", DailyDone: map[string]int32{"daily_a": 2},
		WeeklyKey: "2026-W51", WeeklyDone: map[string]int32{"weekly_a": 1},
		DailyKillDate: "2026-12-17", DailyKills: 3,
		DailyTeamKillDate: "2026-12-17", DailyTeamKills: 4,
		WanshouQuestID: "cg_wszdM001", WanshouKills: 1, WanshouFinishCount: 2,
		ActivityDaily: map[int32]int32{19: 2}, ActivityDailyDate: "2026-12-17",
		ActivitySettled: map[int32]bool{19: true}, ActivitySettledDate: "2026-12-17",
		ActivityWeekDate: "2026-12-14", LiliangTotal: 120, LiliangDate: "2026-12-17",
		LiliangToday: 80, LiliangClaimed: []int32{1, 2},
		EscortDate: "2026-12-17", EscortDone: 1, EscortIndex: 2, EscortFreeRefresh: 1, EscortExtra: 1,
		EscortTaskID: "cg_hsziM001", EscortKind: 1, EscortEndScene: 1002, EscortInDest: true, EscortArrived: true,
		AchieveStats: map[int32]int32{2007: 3}, AchieveDone: map[int32]int64{3001: 1700000002},
		ChengtangDailyCnt: 2, ChengtangLastReset: "2026-12-17",
		XuanGuanLevel: 12, XuanGuanBestLevel: 18, XuanGuanDailyCnt: 1,
		XuanGuanLastReset: "2026-12-17", XuanGuanBestAt: 1700000003,
		FightFabaoID: 101, FabaoList: []FabaoInstance{{FabaoID: 101, TypeID: 1001, Name: "乾坤圈", Jingjie: 3}}, FabaoGiftDone: true,
		FlyTools: []FlyTool{{Type: "FX00002", Time: 1700000010}}, CurFlyTool: "FX00002", FlyGiftDone: true,
		NeidanPack: []NeidanSlot{{ID: 201, TypeID: 1001, OwnerID: -1, Pos: 1, Level: 1, SType: "ND01001"}}, NeidanCap: 5,
		LongyuTimePast: 3600, LongyuTotalTime: 7200,
		LineupDefault: 1003, Lineups: map[int32]LineupState{1003: {Level: 2, Skill: 40}},
		SceneID: 1002, PosX: 483, PosY: 330,
	}
	oldBytes, err := msgpack.Marshal(&legacy)
	if err != nil {
		t.Fatal(err)
	}
	var decoded PlayerState
	if err := msgpack.Unmarshal(oldBytes, &decoded); err != nil {
		t.Fatalf("旧档结构无法解码到新 PlayerState: %v", err)
	}
	if decoded.UID != 7 || decoded.FriendState.Friends[8] != "老友" || decoded.FriendState.Profile != "旧签名" ||
		len(decoded.FriendState.FriendInbox) != 1 || decoded.ShajieState.ShajieCopyName != "午门法场" ||
		decoded.ShajieState.ShajieStep != 2 || decoded.ShajieState.ShajieCounters["bdqs_soldier_frozen"] != 8 ||
		!decoded.ShajieState.ShajiePearlFast ||
		decoded.BagState.Items["ZH00004"] != 2 || decoded.BagState.ItemInst["ZH00004"] != 10 ||
		decoded.BagState.NextItemID != 10 || decoded.BagState.BagSize != 36 ||
		len(decoded.BagState.BagStacks) != 1 || decoded.BagState.BagStacks[0].InstID != 10 ||
		decoded.BagState.GemItems[5] != "BS01010" || decoded.BagState.GemAttrs[5].AttrID != "attack" ||
		len(decoded.SummonState.Pets) != 1 || decoded.SummonState.PetIcon != 2 ||
		decoded.SummonState.FightSummonID != 1001 || decoded.SummonState.TrainSummonID != 1001 ||
		decoded.SummonState.TrainType != 1 || decoded.SummonState.GourdExp["RW01130"] != 50 ||
		len(decoded.SummonState.Summons) != 1 || decoded.SummonState.Summons[0].SummonID != 1001 ||
		decoded.SummonState.Summons[0].Grade != 10 || len(decoded.SummonState.ShoulongSkills[20]) != 1 ||
		decoded.SummonState.ShoulongSkills[20][0] != "skill_a" || len(decoded.SummonState.EggPets[22]) != 1 ||
		decoded.EquipState.EquipInstances[3].ID != 3 || decoded.EquipState.EquipInstances[3].Holes[0] != "BS17010" ||
		!decoded.EquipState.EquipGroups[1][3] || decoded.EquipState.EquipGemAttrs[3][1].AttrID != "attack" ||
		decoded.EquipState.LegacyEquipInstances[4].ID != 4 ||
		decoded.QuestState.QuestID != "zhixian_zyM001" || decoded.QuestState.ZhanmoKills != 2 || decoded.QuestState.ZhanmoNeed != 5 ||
		decoded.QuestState.NewbieStage != 18 || decoded.QuestState.NewbieStep != 2 || decoded.QuestState.NewbieCount != 3 ||
		decoded.QuestState.NewbieQuizWrong != 1 || decoded.QuestState.NewbieKillMask != 7 ||
		decoded.QuestState.NewbieFightSummon != 11011 || decoded.QuestState.NewbieAmbushAcc != 4 ||
		decoded.QuestState.NewbieAmbushX != 10 || decoded.QuestState.NewbieAmbushY != 20 ||
		decoded.QuestState.ActiveQuestID != "jq_newM015" || !decoded.QuestState.CompletedQuests["q_gate_a"] ||
		decoded.QuestState.QuestStepIndex != 1 || decoded.QuestState.QuestProgress["jq_newM015"] != 1 ||
		!decoded.QuestState.QuestDoneFlags["jq_newM015__0"] ||
		decoded.QuestState.Quests["jq_newM015"] == nil || decoded.QuestState.Quests["jq_newM015"].Step != 1 ||
		decoded.QuestState.QuestLog["q_gate_a"] != 1700000001 || !decoded.QuestState.QuestMigrated ||
		decoded.QuestState.DailyDate != "2026-12-17" || decoded.QuestState.DailyDone["daily_a"] != 2 ||
		decoded.QuestState.WeeklyKey != "2026-W51" || decoded.QuestState.WeeklyDone["weekly_a"] != 1 ||
		decoded.QuestState.DailyKillDate != "2026-12-17" || decoded.QuestState.DailyKills != 3 ||
		decoded.QuestState.DailyTeamKillDate != "2026-12-17" || decoded.QuestState.DailyTeamKills != 4 ||
		decoded.QuestState.WanshouQuestID != "cg_wszdM001" || decoded.QuestState.WanshouKills != 1 ||
		decoded.QuestState.WanshouFinishCount != 2 ||
		decoded.ActivityState.ActivityDaily[19] != 2 || decoded.ActivityState.ActivityDailyDate != "2026-12-17" ||
		!decoded.ActivityState.ActivitySettled[19] || decoded.ActivityState.ActivitySettledDate != "2026-12-17" ||
		decoded.ActivityState.ActivityWeekDate != "2026-12-14" || decoded.ActivityState.LiliangTotal != 120 ||
		decoded.ActivityState.LiliangDate != "2026-12-17" || decoded.ActivityState.LiliangToday != 80 ||
		len(decoded.ActivityState.LiliangClaimed) != 2 || decoded.ActivityState.LiliangClaimed[1] != 2 ||
		decoded.EscortState.EscortDate != "2026-12-17" || decoded.EscortState.EscortDone != 1 ||
		decoded.EscortState.EscortIndex != 2 || decoded.EscortState.EscortFreeRefresh != 1 ||
		decoded.EscortState.EscortExtra != 1 || decoded.EscortState.EscortTaskID != "cg_hsziM001" ||
		decoded.EscortState.EscortKind != 1 || decoded.EscortState.EscortEndScene != 1002 ||
		!decoded.EscortState.EscortInDest || !decoded.EscortState.EscortArrived ||
		decoded.AchieveState.AchieveStats[2007] != 3 || decoded.AchieveState.AchieveDone[3001] != 1700000002 ||
		decoded.ChengtangState.ChengtangDailyCnt != 2 || decoded.ChengtangState.ChengtangLastReset != "2026-12-17" ||
		decoded.XuanGuanState.XuanGuanLevel != 12 || decoded.XuanGuanState.XuanGuanBestLevel != 18 ||
		decoded.XuanGuanState.XuanGuanDailyCnt != 1 || decoded.XuanGuanState.XuanGuanLastReset != "2026-12-17" ||
		decoded.XuanGuanState.XuanGuanBestAt != 1700000003 ||
		len(decoded.FabaoState.FabaoList) != 1 || decoded.FabaoState.FabaoList[0].FabaoID != 101 ||
		decoded.FabaoState.FabaoList[0].Name != "乾坤圈" || decoded.FabaoState.FightFabaoID != 101 ||
		!decoded.FabaoState.FabaoGiftDone ||
		len(decoded.FlyState.FlyTools) != 1 || decoded.FlyState.FlyTools[0].Type != "FX00002" ||
		decoded.FlyState.CurFlyTool != "FX00002" || !decoded.FlyState.FlyGiftDone ||
		len(decoded.NeidanState.NeidanPack) != 1 || decoded.NeidanState.NeidanPack[0].ID != 201 ||
		decoded.NeidanState.NeidanPack[0].SType != "ND01001" || decoded.NeidanState.NeidanCap != 5 ||
		decoded.LongyuState.LongyuTimePast != 3600 || decoded.LongyuState.LongyuTotalTime != 7200 ||
		decoded.LineupsState.LineupDefault != 1003 || decoded.LineupsState.Lineups[1003].Level != 2 ||
		decoded.LineupsState.Lineups[1003].Skill != 40 ||
		decoded.SceneState.SceneID != 1002 || decoded.SceneState.PosX != 483 || decoded.SceneState.PosY != 330 {
		t.Fatalf("旧档字段未正确解出: %+v", decoded)
	}

	newBytes, err := msgpack.Marshal(&decoded)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]msgpack.RawMessage
	if err := msgpack.Unmarshal(newBytes, &raw); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"Friends", "Profile", "ShajieCopyName", "ShajieStep", "ShajieCounters",
		"Items", "ItemInst", "BagSize", "BagStacks", "GemItems", "GemAttrs",
		"Pets", "PetIcon", "FightSummonID", "TrainSummonID", "TrainType", "GourdExp", "Summons", "EggPets",
		"EquipInstances", "EquipGroups", "EquipGemAttrs", "LegacyEquipInstances",
		"QuestID", "ZhanmoKills", "ZhanmoNeed", "NewbieStage", "NewbieStep", "NewbieCount",
		"NewbieQuizWrong", "NewbieKillMask", "NewbieFightSummon", "NewbieAmbushAcc", "NewbieAmbushX", "NewbieAmbushY",
		"ActiveQuestID", "CompletedQuests", "QuestStepIndex", "QuestProgress", "QuestDoneFlags",
		"Quests", "QuestLog", "QuestMigrated", "DailyDate", "DailyDone", "WeeklyKey", "WeeklyDone",
		"DailyKillDate", "DailyKills", "DailyTeamKillDate", "DailyTeamKills",
		"WanshouQuestID", "WanshouKills", "WanshouFinishCount",
		"ActivityDaily", "ActivityDailyDate", "ActivitySettled", "ActivitySettledDate", "ActivityWeekDate",
		"LiliangTotal", "LiliangDate", "LiliangToday", "LiliangClaimed",
		"EscortDate", "EscortDone", "EscortIndex", "EscortFreeRefresh", "EscortExtra",
		"EscortTaskID", "EscortKind", "EscortEndScene", "EscortInDest", "EscortArrived",
		"AchieveStats", "AchieveDone", "ChengtangDailyCnt", "ChengtangLastReset",
		"XuanGuanLevel", "XuanGuanBestLevel", "XuanGuanDailyCnt", "XuanGuanLastReset", "XuanGuanBestAt",
		"FightFabaoID", "FabaoList", "FabaoGiftDone",
		"FlyTools", "CurFlyTool", "FlyGiftDone",
		"NeidanPack", "NeidanCap",
		"LongyuTimePast", "LongyuTotalTime",
		"LineupDefault", "Lineups", "SceneID", "PosX", "PosY"} {
		if _, ok := raw[key]; !ok {
			t.Fatalf("新存档缺少顶层字段 %q（子状态未内联编码）", key)
		}
	}
	for _, bad := range []string{"FriendState", "ShajieState", "BagState", "SummonState", "EquipState", "QuestState", "ActivityState", "EscortState", "AchieveState", "ChengtangState", "XuanGuanState", "FabaoState", "FlyState", "NeidanState", "LongyuState", "LineupsState", "SceneState"} {
		if _, ok := raw[bad]; ok {
			t.Fatalf("新存档出现嵌套壳字段 %q，会破坏老档兼容", bad)
		}
	}
}

// TestPlayerStateSubstateSaveLoadRoundTrip 走真实 SavePlayer/LoadPlayer 落盘回读。
func TestPlayerStateSubstateSaveLoadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	st := &PlayerState{UID: 77, Name: "回读", UMS: "ums77"}
	st.Friends = map[uint32]string{78: "朋友"}
	st.FriendApplyDelivered = true
	st.ShajieCopyName = "冰冻岐山"
	st.ShajieStep = 3
	st.ShajieDifficulty = "困难"
	st.ShajieIceCrystal = 1
	st.Items = map[string]uint32{"ZH00004": 2}
	st.BagStacks = []BagStack{{InstID: 10, CType: "ZH00004", Amount: 2, Slot: 1}}
	st.NextItemID = 10
	st.BagSize = 36
	st.GemItems = map[uint32]string{4: "BS01010"}
	st.GemSlots = map[uint32]int32{4: 2}
	st.GemAttrs = map[uint32]GemAttr{4: {AttrID: "attack", Quality: 100}}
	st.PetIcon = 2
	st.FightSummonID = 1001
	st.TrainSummonID = 1001
	st.TrainType = 1
	st.GourdExp = map[string]uint64{"RW01130": 50}
	st.Summons = []SummonInstance{{SummonID: 1001, TypeID: 11011, Grade: 10}}
	st.ShoulongSkills = map[uint32][]string{20: {"skill_a"}}
	st.ShoulongPets = map[uint32]ShoulongRoll{21: {}}
	st.EggPets = map[uint32][]ShoulongRoll{22: {{}}}
	st.EquipInstances = map[uint32]EquipInst{5: {ID: 5, Type: "GEA1101", Holes: []string{"BS17010"}}}
	st.EquipGroups = map[int32]map[uint32]bool{1: {5: true}}
	st.EquipGemAttrs = map[uint32]map[int32]GemAttr{5: {1: {AttrID: "attack", Quality: 100}}}
	st.EquipStrengthen = map[string]int32{"GE0001": 3}
	st.LegacyWornByGroup = map[int32]map[uint32]bool{1: {9: true}}
	st.QuestID = "zhixian_zyM001"
	st.ZhanmoKills = 2
	st.ZhanmoNeed = 5
	st.NewbieStage = 18
	st.NewbieStep = 2
	st.NewbieCount = 3
	st.ActiveQuestID = "jq_newM015"
	st.CompletedQuests = map[string]bool{"q_gate_a": true}
	st.QuestStepIndex = 1
	st.QuestProgress = map[string]int32{"jq_newM015": 1}
	st.QuestDoneFlags = map[string]bool{"jq_newM015__0": true}
	st.Quests = map[string]*QuestRuntime{"jq_newM015": {ID: "jq_newM015", Step: 1, Accepted: 1700000000}}
	st.QuestLog = map[string]int64{"q_gate_a": 1700000001}
	st.QuestMigrated = true
	st.DailyDate = "2026-12-17"
	st.DailyDone = map[string]int32{"daily_a": 2}
	st.WeeklyKey = "2026-W51"
	st.WeeklyDone = map[string]int32{"weekly_a": 1}
	st.DailyKillDate = "2026-12-17"
	st.DailyKills = 3
	st.DailyTeamKillDate = "2026-12-17"
	st.DailyTeamKills = 4
	st.WanshouQuestID = "cg_wszdM001"
	st.WanshouKills = 1
	st.WanshouFinishCount = 2
	st.ActivityDaily = map[int32]int32{19: 2}
	st.ActivityDailyDate = "2026-12-17"
	st.ActivitySettled = map[int32]bool{19: true}
	st.ActivitySettledDate = "2026-12-17"
	st.ActivityWeekDate = "2026-12-14"
	st.LiliangTotal = 120
	st.LiliangDate = "2026-12-17"
	st.LiliangToday = 80
	st.LiliangClaimed = []int32{1, 2}
	st.EscortDate = "2026-12-17"
	st.EscortDone = 1
	st.EscortIndex = 2
	st.EscortFreeRefresh = 1
	st.EscortExtra = 1
	st.EscortTaskID = "cg_hsziM001"
	st.EscortKind = 1
	st.EscortEndScene = 1002
	st.EscortInDest = true
	st.EscortArrived = true
	st.AchieveStats = map[int32]int32{2007: 3}
	st.AchieveDone = map[int32]int64{3001: 1700000002}
	st.ChengtangDailyCnt = 2
	st.ChengtangLastReset = "2026-12-17"
	st.XuanGuanLevel = 12
	st.XuanGuanBestLevel = 18
	st.XuanGuanDailyCnt = 1
	st.XuanGuanLastReset = "2026-12-17"
	st.XuanGuanBestAt = 1700000003
	st.FabaoList = []FabaoInstance{{FabaoID: 102, TypeID: 1002, Name: "混天绫", Jingjie: 4}}
	st.FightFabaoID = 102
	st.FabaoGiftDone = true
	st.FlyTools = []FlyTool{{Type: "FX00003", Time: 1700000020}}
	st.CurFlyTool = "FX00003"
	st.FlyGiftDone = true
	st.NeidanPack = []NeidanSlot{{ID: 202, TypeID: 1005, OwnerID: 1001, Pos: 1, Level: 2, SType: "ND01005"}}
	st.NeidanCap = 6
	st.LongyuTimePast = 1800
	st.LongyuTotalTime = 5400
	st.LineupDefault = 1005
	st.Lineups = map[int32]LineupState{1005: {Level: 3, Skill: 60}}
	st.SceneID = 1002
	st.PosX = 483
	st.PosY = 330
	if err := SavePlayer(dir, st.UID, st); err != nil {
		t.Fatal(err)
	}
	got, err := LoadPlayer(dir, st.UID)
	if err != nil {
		t.Fatal(err)
	}
	if got.FriendState.Friends[78] != "朋友" || !got.FriendState.FriendApplyDelivered ||
		got.ShajieState.ShajieCopyName != "冰冻岐山" || got.ShajieState.ShajieStep != 3 ||
		got.ShajieState.ShajieDifficulty != "困难" || got.ShajieState.ShajieIceCrystal != 1 ||
		got.BagState.Items["ZH00004"] != 2 || len(got.BagState.BagStacks) != 1 ||
		got.BagState.BagStacks[0].InstID != 10 || got.BagState.BagSize != 36 ||
		got.BagState.GemItems[4] != "BS01010" || got.BagState.GemSlots[4] != 2 ||
		got.BagState.GemAttrs[4].Quality != 100 ||
		got.SummonState.PetIcon != 2 || got.SummonState.FightSummonID != 1001 ||
		got.SummonState.TrainSummonID != 1001 || got.SummonState.TrainType != 1 ||
		got.SummonState.GourdExp["RW01130"] != 50 ||
		len(got.SummonState.Summons) != 1 || got.SummonState.Summons[0].SummonID != 1001 ||
		got.SummonState.Summons[0].Grade != 10 || len(got.SummonState.ShoulongSkills[20]) != 1 ||
		got.SummonState.ShoulongSkills[20][0] != "skill_a" || len(got.SummonState.EggPets[22]) != 1 ||
		got.EquipState.EquipInstances[5].Holes[0] != "BS17010" || !got.EquipState.EquipGroups[1][5] ||
		got.EquipState.EquipGemAttrs[5][1].Quality != 100 || got.EquipState.EquipStrengthen["GE0001"] != 3 ||
		!got.EquipState.LegacyWornByGroup[1][9] ||
		got.QuestState.QuestID != "zhixian_zyM001" || got.QuestState.ZhanmoKills != 2 || got.QuestState.ZhanmoNeed != 5 ||
		got.QuestState.NewbieStage != 18 || got.QuestState.NewbieStep != 2 || got.QuestState.NewbieCount != 3 ||
		got.QuestState.ActiveQuestID != "jq_newM015" || !got.QuestState.CompletedQuests["q_gate_a"] ||
		got.QuestState.QuestStepIndex != 1 || got.QuestState.QuestProgress["jq_newM015"] != 1 ||
		!got.QuestState.QuestDoneFlags["jq_newM015__0"] ||
		got.QuestState.Quests["jq_newM015"] == nil || got.QuestState.Quests["jq_newM015"].Step != 1 ||
		got.QuestState.QuestLog["q_gate_a"] != 1700000001 || !got.QuestState.QuestMigrated ||
		got.QuestState.DailyDate != "2026-12-17" || got.QuestState.DailyDone["daily_a"] != 2 ||
		got.QuestState.WeeklyKey != "2026-W51" || got.QuestState.WeeklyDone["weekly_a"] != 1 ||
		got.QuestState.DailyKillDate != "2026-12-17" || got.QuestState.DailyKills != 3 ||
		got.QuestState.DailyTeamKillDate != "2026-12-17" || got.QuestState.DailyTeamKills != 4 ||
		got.QuestState.WanshouQuestID != "cg_wszdM001" || got.QuestState.WanshouKills != 1 ||
		got.QuestState.WanshouFinishCount != 2 ||
		got.ActivityState.ActivityDaily[19] != 2 || got.ActivityState.ActivityDailyDate != "2026-12-17" ||
		!got.ActivityState.ActivitySettled[19] || got.ActivityState.ActivitySettledDate != "2026-12-17" ||
		got.ActivityState.ActivityWeekDate != "2026-12-14" || got.ActivityState.LiliangTotal != 120 ||
		got.ActivityState.LiliangDate != "2026-12-17" || got.ActivityState.LiliangToday != 80 ||
		len(got.ActivityState.LiliangClaimed) != 2 || got.ActivityState.LiliangClaimed[1] != 2 ||
		got.EscortState.EscortDate != "2026-12-17" || got.EscortState.EscortDone != 1 ||
		got.EscortState.EscortIndex != 2 || got.EscortState.EscortFreeRefresh != 1 ||
		got.EscortState.EscortExtra != 1 || got.EscortState.EscortTaskID != "cg_hsziM001" ||
		got.EscortState.EscortKind != 1 || got.EscortState.EscortEndScene != 1002 ||
		!got.EscortState.EscortInDest || !got.EscortState.EscortArrived ||
		got.AchieveState.AchieveStats[2007] != 3 || got.AchieveState.AchieveDone[3001] != 1700000002 ||
		got.ChengtangState.ChengtangDailyCnt != 2 || got.ChengtangState.ChengtangLastReset != "2026-12-17" ||
		got.XuanGuanState.XuanGuanLevel != 12 || got.XuanGuanState.XuanGuanBestLevel != 18 ||
		got.XuanGuanState.XuanGuanDailyCnt != 1 || got.XuanGuanState.XuanGuanLastReset != "2026-12-17" ||
		got.XuanGuanState.XuanGuanBestAt != 1700000003 ||
		len(got.FabaoState.FabaoList) != 1 || got.FabaoState.FabaoList[0].FabaoID != 102 ||
		got.FabaoState.FabaoList[0].Name != "混天绫" || got.FabaoState.FightFabaoID != 102 ||
		!got.FabaoState.FabaoGiftDone ||
		len(got.FlyState.FlyTools) != 1 || got.FlyState.FlyTools[0].Type != "FX00003" ||
		got.FlyState.CurFlyTool != "FX00003" || !got.FlyState.FlyGiftDone ||
		len(got.NeidanState.NeidanPack) != 1 || got.NeidanState.NeidanPack[0].ID != 202 ||
		got.NeidanState.NeidanPack[0].SType != "ND01005" || got.NeidanState.NeidanCap != 6 ||
		got.LongyuState.LongyuTimePast != 1800 || got.LongyuState.LongyuTotalTime != 5400 ||
		got.LineupsState.LineupDefault != 1005 || got.LineupsState.Lineups[1005].Level != 3 ||
		got.LineupsState.Lineups[1005].Skill != 60 ||
		got.SceneState.SceneID != 1002 || got.SceneState.PosX != 483 || got.SceneState.PosY != 330 {
		t.Fatalf("落盘回读子状态不一致: %+v", got)
	}
}
