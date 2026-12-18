// gmcreate 是一次性建号工具（2026-12-10 用户请求）：
//
//	ceshi01..ceshi10，角色名 测试1..测试10
//	等级 1/10/20/30/40/50/60/70/80/90
//	每人 8 只同等级灵兽、1 个飞行器 FX00001
//	密码统一 123456
//
// 必须在服务端停止时运行（直接改 players/accounts 存档，运行中的服务端
// 会用内存态覆盖）。用法：
//
//	cd fs2_server
//	go run ./cmd/gmcreate
package main

import (
	"fmt"
	"fs2server/internal/config"
	skillpkg "fs2server/internal/skill"
	"log"
	"strconv"

	"fs2server"
)

func main() {
	cfg := config.DefaultConfig()
	cfg.PlayersDir = "players"
	cfg.AccountsDir = "accounts"

	srv := fs2server.NewServer(cfg)
	players, err := fs2server.ScanPlayers(cfg.PlayersDir)
	if err != nil {
		log.Fatalf("扫 players: %v", err)
	}
	srv.Players = players
	if err := srv.LoadAccounts(); err != nil {
		log.Fatalf("读 accounts: %v", err)
	}

	levels := []uint32{1, 10, 20, 30, 40, 50, 60, 70, 80, 90}
	for i, lv := range levels {
		ums := fmt.Sprintf("ceshi%02d", i+1)
		name := fmt.Sprintf("测试%d", i+1)
		if srv.Accounts[ums] == nil {
			srv.Accounts[ums] = &fs2server.Account{UMS: ums, Password: "123456", UMSType: 0}
		}
		var uid uint32
		for u, st := range players {
			if st != nil && st.UMS == ums {
				uid = u
				break
			}
		}
		if uid == 0 {
			uid, err = srv.NewCharacter(ums, 10001, name)
			if err != nil {
				log.Fatalf("建号 %s: %v", ums, err)
			}
		}
		st := srv.PlayerOf(uid)
		if st == nil {
			log.Fatalf("读回角色失败 %s uid=%d", ums, uid)
		}
		applyLevel(st, lv)
		if err := fs2server.SavePlayer(cfg.PlayersDir, uid, st); err != nil {
			log.Fatalf("存角色 %s: %v", ums, err)
		}
		log.Printf("%s 角色=%q uid=%d 等级=%d 宠物=%d 飞行器=%q",
			ums, st.Name, uid, st.Level, len(st.Summons), st.CurFlyTool)
	}
	if err := fs2server.SaveAccounts(cfg.AccountsDir, srv.Accounts); err != nil {
		log.Fatalf("存 accounts: %v", err)
	}
	log.Printf("完成：10 个账号已写入 %s / %s", cfg.AccountsDir, cfg.PlayersDir)
}

// applyLevel 把角色改成指定等级：属性/技能/8 只同等级灵兽/1 个飞行器。
func applyLevel(st *fs2server.PlayerState, lv uint32) {
	st.Level = lv
	st.JIngjie = fs2server.JingjieByLevel(lv)
	st.Exp = 0
	st.ExpNext = fs2server.ExpNextForLevel(lv)
	st.HPMax = fs2server.LevelHPMax(lv)
	st.HP = st.HPMax
	st.MPMax = fs2server.LevelMPMax(lv)
	st.MP = st.MPMax
	st.Attrs = fs2server.LevelAttrs(lv)

	if data, err := skillpkg.LoadSkillData(); err == nil {
		ids := make([]uint32, 0, 32)
		for _, sid := range fs2server.SkillsForSchool(data, int32(st.School), lv) {
			if n, e := strconv.ParseUint(sid, 10, 32); e == nil {
				ids = append(ids, uint32(n))
			}
		}
		st.Skills = ids
	}

	// 8 只不同外形/种族的灵兽，等级与人相同。
	typeIDs := []uint32{11031, 21031, 53031, 34031, 43031, 11032, 21032, 53032}
	st.Summons = nil
	for i, tid := range typeIDs {
		su := fs2server.NewSummonInstance(st.UID*100+uint32(i)+1, tid)
		su.Pos = int32(i + 1)
		su.Grade = lv
		su.Jingjie = fs2server.SummonJingjieByGrade(lv)
		fs2server.ApplySummonGrowth(&su)
		// 技能只取当前境界应得的一套，避免高境界被动提前生效。
		su.Skills, su.SkillLib, su.TalentSkills = fs2server.SummonSkillSet(tid, su.Jingjie)
		st.Summons = append(st.Summons, su)
	}
	if len(st.Summons) > 0 {
		st.FightSummonID = st.Summons[0].SummonID
	}

	// 飞行器：发放 FX00001 并设为当前选中。
	st.FlyTools = []fs2server.FlyTool{{Type: "FX00001", Time: 0}}
	st.CurFlyTool = "FX00001"
	st.FlyGiftDone = true
	st.FabaoGiftDone = true

	st.Normalize()
}
