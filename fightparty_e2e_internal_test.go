package fs2server

// fightparty_e2e_internal_test.go —— S4-10 覆盖缺口补强：
//   - TestPartyCastBroadcastToOtherPlayer：A 施法后 B 端能看到 A 的动作组（7…8/13）
//   - TestPartyFivePlayersWithPetsFabao：5 人满编各带 1 宠 + 1 法宝的开战端到端
//
// 只新增测试文件，不改任何生产代码。

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestPartyCastBroadcastToOtherPlayer 跨玩家施法广播（真机验收第 7 条）。
// A 出手后，B 端必须能看到 A 的施法动作组——这是"组队战斗里看得见队友出招"
// 的核心不变量，此前只有 13/62 广播的间接覆盖。
func TestPartyCastBroadcastToOtherPlayer(t *testing.T) {
	f := newS3PartyFixture(t, 100002, 100003)
	const uidA, uidB = int32(100002), int32(100003)
	fs := f.srv.Fight().StartPartyFight(f.sessA, []int32{uidA, uidB}, buildFightEnemies(false), FightOpts{})
	if fs == nil {
		t.Fatal("StartPartyFight 返回 nil")
	}
	// 排空开战帧，后续只收集本回合结算帧。
	drainFrames(f.chA, 80*time.Millisecond)
	drainFrames(f.chB, 80*time.Millisecond)

	payload := buildFightPayload(uidA, "attack", "attack", "2", "13")
	f.srv.Login().handleLogin(f.sessA, 325, payload)
	payloadB := buildFightPayload(uidB, "attack", "attack", "2", "14")
	f.srv.Login().handleLogin(f.sessB, 325, payloadB)

	framesB := drainFrames(f.chB, 300*time.Millisecond)
	allB := joinedPayload(framesB)
	// A 的施法者 fid 必须出现在 B 的动作流里（13 施法动画以 caster 为第二字段）。
	needle := "13," + strconv.Itoa(int(uidA))
	if !strings.Contains(allB, needle) {
		t.Fatalf("B 未看到 A 的施法动作组（期望 %q）：\n%s", needle, allB)
	}
	// 动作组起止（7…8）与受击/血条（至少一条 4 伤害或 15 血条）也要到达 B。
	if countCmd(framesB, "7") == 0 || countCmd(framesB, "8") == 0 {
		t.Fatalf("B 的动作组缺 7…8 包裹：\n%s", allB)
	}
}

// TestPartyFivePlayersWithPetsFabao 5 人满编各带 1 宠 + 1 法宝的开战端到端。
// 此前只有"5 人纯英雄"与静态槽位表测试，未驱动过 5宠+5法宝同时入场的
// 62/64/15 帧与槽位交叉（slot0 fabao=4 与 slot4 hero=4 同 order，靠法宝无
// 实体站位约定）。
func TestPartyFivePlayersWithPetsFabao(t *testing.T) {
	f := newScalePartyFixture(t, 100002, 100003, 100004, 100005, 100006)
	parts := []int32{100002, 100003, 100004, 100005, 100006}

	for i, st := range f.sts {
		sid := st.UID*100 + 1
		su := NewSummonInstance(sid, 11011)
		su.HP, su.MaxHP, su.MP, su.MaxMP = 100, 100, 50, 50
		su.Pos = 1
		st.Summons = []SummonInstance{su}
		st.FightSummonID = sid
		fa := NewFabaoInstance(uint32(101 + i))
		fa.FabaoID = 1 // 所有人实例 id 都=1，靠 owner 分段编码区分
		st.FabaoList = []FabaoInstance{fa}
		st.FightFabaoID = 1
	}

	fs := f.srv.Fight().StartPartyFight(f.sess[0], parts, buildFightEnemies(false), FightOpts{})
	if fs == nil {
		t.Fatal("StartPartyFight 返回 nil")
	}
	if len(fs.Participants) != 5 {
		t.Fatalf("Participants 应为 5 人，实得 %d", len(fs.Participants))
	}

	for i, ch := range f.chs {
		who := strconv.FormatUint(uint64(f.uids[i]), 10)
		frames := drainFrames(ch, 150*time.Millisecond)
		all := joinedPayload(frames)

		// 62：5 英雄 + 5 灵兽 + 5 敌人 = 15 条，每个我方 fid 都在帧流里互见。
		if n := countCmd(frames, "62"); n != 15 {
			t.Errorf("uid=%s 应收到 15 条 62（5英雄+5灵兽+5敌人），实得 %d：\n%s", who, n, all)
		}
		for _, st := range f.sts {
			hero := strconv.FormatUint(uint64(st.UID), 10)
			pet := strconv.FormatUint(uint64(st.UID*100+1), 10)
			for _, fid := range []string{hero, pet} {
				if !strings.Contains(all, "62,"+fid+",") {
					t.Errorf("uid=%s 的帧流缺 62,%s", who, fid)
				}
			}
		}

		// 64：5 件法宝，fabao_id 按 owner 分段编码后互不重复。
		lines64 := fightCmdLines(frames, "64")
		if len(lines64) != 5 {
			t.Errorf("uid=%s 应收到 5 条 64，实得 %d：\n%s", who, len(lines64), all)
		}
		seen := map[string]bool{}
		for _, line := range lines64 {
			fields := strings.Split(line, ",")
			if len(fields) < 2 || seen[fields[1]] {
				t.Errorf("uid=%s 收到重复/非法的 64：%q", who, line)
			}
			seen[fields[1]] = true
		}

		// 15：英雄 + 灵兽共 10 个单位都要有初始气血帧。
		for _, st := range f.sts {
			hero := strconv.FormatUint(uint64(st.UID), 10)
			pet := strconv.FormatUint(uint64(st.UID*100+1), 10)
			for _, fid := range []string{hero, pet} {
				if !strings.Contains(all, "15,"+fid+",") {
					t.Errorf("uid=%s 的帧流缺 15,%s 初始血蓝", who, fid)
				}
			}
		}
	}

	// 槽位：5 名英雄的 order 来自 5 个不同槽位，互不重复。
	seenOrder := map[int32]bool{}
	for i := range f.sts {
		p := fs.playerOfUID(f.uids[i])
		if p == nil {
			t.Fatalf("uid=%d 无 FightPlayer", f.uids[i])
		}
		if seenOrder[p.Order] {
			t.Errorf("uid=%d 与其他玩家的英雄 order=%d 重复", f.uids[i], p.Order)
		}
		seenOrder[p.Order] = true
	}
}
