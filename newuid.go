package fs2server

import (
	skillpkg "fs2server/internal/skill"
	"log"
	"sort"
	"strconv"
)

// newuid.go —— pid=66 真建号（Python stub_login.py:8251-8281 移植）。

// UID 分配已收口到 Server.allocUID（server.go）：取号与登记同在一把 s.mu 内，
// 不再需要 uidAllocMu 这把与 s.mu 并存的第二把锁（审查 P1-1 的锁顺序隐患）。

// newCharacterSummonTypeIDs 是新角色赠送的 5 只灵兽配置 id：
// 仙灵/精怪/异物/魂/魔 5 个种族各一只，均取 60 级所属境界（3 境）的配置。
// 异物选龙筝(53031) 而非木甲神兵(53030)：客户端 photo_new 没有 25014 头像，
// 木甲神兵在宠物栏会显示空白。
var newCharacterSummonTypeIDs = []uint32{11031, 21031, 53031, 34031, 43031}

// NewCharacter 按 icon+name 建一个新角色并落盘，返回新 UID。
// 对齐 Python stub_login.py:8251-8276 的字段：
//
//	level=60 / hp_max=12000 / mp_max=6000 / attack=1200 / defence=300
//	jingjie=3 / exp_next=ExpNextForLevel(60)=360100 / cash=9999 / scene=1002 / pos=(483,330)
func (s *Server) NewCharacter(ums string, icon int32, name string) (uint32, error) {
	// 并发建号的安全性由 Server.allocUID（取号）与 SetPlayer（登记）各自的
	// s.mu 保证，不再需要外层另持一把 uidAllocMu。
	data, err := skillpkg.LoadSkillData()
	if err != nil {
		return 0, err
	}
	school := SchoolOfIcon(icon)
	skills := SkillsForSchool(data, school, 60)
	sk := make([]uint32, 0, len(skills))
	for _, sid := range skills {
		if n, err := strconv.ParseUint(sid, 10, 32); err == nil {
			sk = append(sk, uint32(n))
		}
	}
	sort.Slice(sk, func(i, j int) bool { return sk[i] < sk[j] })

	uid := s.allocUID()
	st := &PlayerState{
		UID: uid, UMS: ums, Name: name, ServerID: s.serverID(nil),
		Icon: icon, Level: 60, JIngjie: 3, School: school,
		HP: LevelHPMax(60), HPMax: LevelHPMax(60),
		MP: LevelMPMax(60), MPMax: LevelMPMax(60),
		ExpNext: ExpNextForLevel(60), Cash: 9999,
		SceneState: SceneState{SceneID: 1002, PosX: 483, PosY: 330},
		Skills:     sk,
		// 用户决策 C：法宝/飞行器只给现有账号一次性补发，新建角色不享受。
		FabaoState: FabaoState{FabaoGiftDone: true},
		FlyState:   FlyState{FlyGiftDone: true},
		// 属性以 0 为基础按等级成长：攻击/强系 20×等级，其余 5×等级。
		Attrs: LevelAttrs(60),
	}
	// 新角色赠送 5 只不同种族的 60 级灵兽，技能全部激活。
	summons := make([]SummonInstance, 0, len(newCharacterSummonTypeIDs))
	for i, typeID := range newCharacterSummonTypeIDs {
		su := NewSummonInstance(uid*100+uint32(i)+1, typeID)
		su.Pos = int32(i + 1)
		su.Grade = 60
		ApplySummonGrowth(&su)
		// 技能全部激活：只取灵兽当前境界（60 级 = 3 境）应得的技能。
		// 不能取 5 境全套——4/5 境的「显圣」「高级威慑」等被动会在战斗中
		// 每回合自动对敌方出手，玩家待机时也会把怪打死（2026-12-07 录像实证）。
		su.Skills, su.SkillLib, su.TalentSkills = SummonSkillSet(typeID, su.Jingjie)
		summons = append(summons, su)
	}
	st.Summons = summons
	st.FightSummonID = summons[0].SummonID
	st.Normalize()
	// 基础暴击属性（配置 baseRatePct=5%）随建号直接落档。
	EnsureCombatBaseCrit(st)
	dir := "players"
	if s.Cfg != nil && s.Cfg.PlayersDir != "" {
		dir = s.Cfg.PlayersDir
	}
	if err := SavePlayer(dir, uid, st); err != nil {
		return 0, err
	}
	s.SetPlayer(uid, st)
	log.Printf("new_uid: 建角色 %q uid=%d icon=%d school=%d 技能%d组", name, uid, icon, school, len(sk))
	return uid, nil
}
