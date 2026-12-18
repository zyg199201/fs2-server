package fs2server

import (
	dungeoncfg "fs2server/internal/dungeon"
	"testing"
	"time"
)

// TestBuildXuanGuanEnemies 测试从配置生成敌人（职业化规则）。
// 第 1 层（缘生段）：2–4 只全怪物，属性取曲线起点（HP 100 / 攻击 60 / 等级 10）。
func TestBuildXuanGuanEnemies(t *testing.T) {
	lvl := dungeoncfg.GetXuanGuanLevel(1)
	if lvl == nil {
		t.Fatal("第1层配置为空")
	}

	enemies := buildXuanGuanEnemies(lvl)
	if len(enemies) < 2 || len(enemies) > 4 {
		t.Fatalf("第1层敌人数量应在 2-4，实际 %d", len(enemies))
	}

	for _, enemy := range enemies {
		if enemy.HP != 100 || enemy.Attack != 60 || enemy.Grade != 10 {
			t.Errorf("第1层属性应为 HP=100/Attack=60/Grade=10，实际 HP=%d/Attack=%d/Grade=%d",
				enemy.HP, enemy.Attack, enemy.Grade)
		}
		if enemy.Faction != "" {
			t.Errorf("缘生段不应出现人形敌人，实际 %s", enemy.Faction)
		}
		if enemy.Name == "" || enemy.Race == "" {
			t.Errorf("敌人名字/种族不能为空: %+v", enemy)
		}
	}
}

// TestStartXuanGuanFight 测试触发玄关战斗
func TestStartXuanGuanFight(t *testing.T) {
	// 创建测试服务器和会话
	srv := NewServer(nil)
	sess := newTestSession(srv, 1)
	st := &PlayerState{UID: 1}
	sess.actor = &PlayerActor{UID: 1, State: st}

	// 设置初始状态
	st.XuanGuanLevel = 0
	st.XuanGuanDailyCnt = 0

	// 触发战斗
	srv.XuanGuan().startXuanGuanFight(sess)

	// 验证消耗次数
	if st.XuanGuanDailyCnt != 1 {
		t.Errorf("应消耗1次挑战机会，实际: %d", st.XuanGuanDailyCnt)
	}
}

// TestStartXuanGuanFightDailyLimit 每日 3 次限制（2026-12-12 恢复）：
// 次数用完后应被拦截，且不再累计。
func TestStartXuanGuanFightDailyLimit(t *testing.T) {
	srv := NewServer(nil)
	sess := newTestSession(srv, 1)
	st := &PlayerState{UID: 1}
	sess.actor = &PlayerActor{UID: 1, State: st}

	// 模拟今日已用满 3 次
	st.XuanGuanDailyCnt = 3
	st.XuanGuanLastReset = time.Now().Format("2006-01-02")

	// 触发战斗：应被每日限制拦截，次数保持 3 不再增长。
	srv.XuanGuan().startXuanGuanFight(sess)
	if st.XuanGuanDailyCnt != 3 {
		t.Errorf("次数已用满时不应再累计，实际: %d", st.XuanGuanDailyCnt)
	}
}
