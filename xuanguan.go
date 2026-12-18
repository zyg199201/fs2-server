package fs2server

// xuanguan.go —— 无极玄关功能。
//
// 协议（来自 rpc.cfg）：
//   - rpc_client_show_challenge_panel (ID: 1115, arg_count: 6)
//     参数：level(当前层), best_level(最好成绩), total_level(总层数), exp(经验), rewards(奖励)
//   - rpc_server_start_challenge (ID: 1120) - 开始挑战
//
// 客户端处理（task.lua.dec 第301行）：
//   function rpc_client_show_challenge_panel(ctx, level, best_level, total_level, exp, rewards)
//       ui.challenge_panel:instance(ctx):set_data(level, best_level, total_level, exp, rewards)
//       ui.challenge_panel:instance(ctx):open()
//   end

import (
	"fmt"
	dungeoncfg "fs2server/internal/dungeon"
	"log"
	"math/rand"
	"time"
)

// xuanGuanTopTitle 通关第 100 层的专属称号（设计 §7.2 第 100 层特殊奖励）。
const xuanGuanTopTitle = "玄关至尊"

// XuanGuanReward 无极玄关奖励
type XuanGuanReward struct {
	Exp   int32                           // 经验奖励
	Cash  int32                           // 金钱奖励
	Items []dungeoncfg.XuanGuanItemReward // 物品奖励
}

// calculateXuanGuanRewards 计算指定层的奖励（单一数据源：配置表）。
func calculateXuanGuanRewards(level int32) XuanGuanReward {
	lvl := dungeoncfg.GetXuanGuanLevel(level)
	if lvl == nil {
		return XuanGuanReward{}
	}
	return XuanGuanReward{
		Exp:   lvl.ExpReward,
		Cash:  lvl.CashReward,
		Items: lvl.ItemRewards,
	}
}

// xuanGuanItemPickCount 返回每层必得物品数（配置 6 选 4，缺省 4）。
func xuanGuanItemPickCount() int32 {
	if cfg := dungeoncfg.LoadXuanGuanConfig(); cfg != nil && cfg.ItemPickCount > 0 {
		return cfg.ItemPickCount
	}
	return 4
}

// pickXuanGuanItems 从该层候选中按固定种子抽取 count 个物品。
// 种子只依赖层号：同一层的面板预览与实际发奖结果完全一致，玩家看到什么就得什么。
func pickXuanGuanItems(lvl *dungeoncfg.XuanGuanLevelConfig, count int32) []dungeoncfg.XuanGuanItemReward {
	if lvl == nil || count <= 0 {
		return nil
	}
	cands := make([]dungeoncfg.XuanGuanItemReward, 0, len(lvl.ItemRewards))
	for _, item := range lvl.ItemRewards {
		if item.Type == "" || item.Count <= 0 {
			continue
		}
		cands = append(cands, item)
	}
	rng := rand.New(rand.NewSource(int64(lvl.Level)*7919 + 31))
	rng.Shuffle(len(cands), func(i, j int) { cands[i], cands[j] = cands[j], cands[i] })
	if int32(len(cands)) > count {
		cands = cands[:count]
	}
	return cands
}

// XuanGuanRewardProto 是 1115 的 reward_t 数组元素（客户端按 type/grade 读取）。
type XuanGuanRewardProto struct {
	Type  string // 客户端物品 cType（set_item_image 的资源键）
	Grade int32  // 品级提示，0 = 不显示
}

// xuanGuanMaxPreviewRewards 与客户端 challenge_panel.lua 的 MAX_REWARDS_ITEM 对齐。
const xuanGuanMaxPreviewRewards = 6

// BuildShowChallengePanel 构造 1115 显示无极玄关挑战面板。
// rewards 必须是 reward_t 数组（type:string + grade:int），不能下发裸物品 id，
// 否则客户端按结构解码会错位。
func BuildShowChallengePanel(level, bestLevel, totalLevel, exp int32, rewards []XuanGuanRewardProto) []byte {
	p := u32LE(1115)
	p = append(p, i32LE(level)...)
	p = append(p, i32LE(bestLevel)...)
	p = append(p, i32LE(totalLevel)...)
	p = append(p, i32LE(exp)...)

	// reward_t[]：u32 数量 + 每项 [str type][i32 grade]
	p = append(p, u32LE(uint32(len(rewards)))...)
	for _, reward := range rewards {
		p = append(p, strLE(reward.Type)...)
		p = append(p, i32LE(reward.Grade)...)
	}

	return p
}

// sendXuanGuanPanel 发送无极玄关挑战面板给客户端。
func (svc *XuanGuanService) sendXuanGuanPanel(sess *session) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}

	st := sess.actor.State
	uid := st.UID

	// 从 PlayerState 读取玩家进度
	currentLevel := st.XuanGuanLevel
	bestLevel := st.XuanGuanBestLevel

	cfg := dungeoncfg.LoadXuanGuanConfig()
	if cfg == nil {
		log.Printf("xuanguan: 配置加载失败")
		svc.sendPacket(sess, BuildNPCTalk(31009, "无极", "挑战宗师", "系统繁忙，请稍后再试。"))
		return
	}
	totalLevel := cfg.TotalLevels

	// 显示下一层的奖励预览。通关后层号钳到 total，避免面板出现 101/100。
	displayLevel := currentLevel + 1
	if displayLevel > totalLevel {
		displayLevel = totalLevel
	}
	expReward := int32(0)
	rewards := make([]XuanGuanRewardProto, 0, xuanGuanMaxPreviewRewards)
	if currentLevel < totalLevel {
		if lvlCfg := dungeoncfg.GetXuanGuanLevel(displayLevel); lvlCfg != nil {
			expReward = lvlCfg.ExpReward
			// 只展示本层实际会发放的 6 选 4 结果，和结算一致。
			for _, itemReward := range pickXuanGuanItems(lvlCfg, cfg.ItemPickCount) {
				if itemReward.Type == "" {
					continue // 奖励资源待补，不渲染空图标
				}
				rewards = append(rewards, XuanGuanRewardProto{
					Type: itemReward.Type, Grade: itemReward.Grade,
				})
				if len(rewards) >= xuanGuanMaxPreviewRewards {
					break
				}
			}
		}
	}

	log.Printf("xuanguan: 发送挑战面板 uid=%d level=%d best=%d preview_exp=%d", uid, displayLevel, bestLevel, expReward)
	svc.sendPacket(sess, BuildShowChallengePanel(displayLevel, bestLevel, totalLevel, expReward, rewards))
}

// buildXuanGuanEnemies 从配置生成敌人列表。
// 优先走职业化规则生成器（xuanguan_enemy_rules.json）；规则缺失/非法时回退
// 旧的 MonsterLevel×配置 逻辑，保证服务可启动、旧存档可继续挑战。
func buildXuanGuanEnemies(lvl *dungeoncfg.XuanGuanLevelConfig) []*FightEnemy {
	if lvl == nil {
		return nil
	}
	if enemies := buildXuanGuanEnemiesProfession(lvl); len(enemies) > 0 {
		return enemies
	}
	cfg := dungeoncfg.LoadXuanGuanConfig()
	if cfg == nil || len(cfg.Enemy.Shapes) == 0 {
		return nil
	}

	aliases := map[string]string{}
	if rules := LoadXuanGuanEnemyRules(); rules != nil {
		aliases = rules.MonsterAliases
	}

	enemies := make([]*FightEnemy, 0, lvl.MonsterCount)
	for i := 0; i < int(lvl.MonsterCount); i++ {
		// 怪物名循环复用配置数组，数量多于名字时不再出现兜底「妖怪」。
		monsterName := lvl.Monsters[i%len(lvl.Monsters)]
		// 外形按客户端名表解析，避免与怪物名错配。
		shape := xuanGuanMonsterShape(monsterName, aliases, cfg.Enemy.Shapes, i)
		skill := ""
		if len(cfg.Enemy.SkillIDs) > 0 {
			skill = cfg.Enemy.SkillIDs[i%len(cfg.Enemy.SkillIDs)]
		}

		hp := lvl.MonsterLevel * cfg.Enemy.HPPerLevel
		mp := lvl.MonsterLevel * cfg.Enemy.MPPerLevel

		enemies = append(enemies, &FightEnemy{
			ID:      fightEnemyBase + int32(i),
			Name:    monsterName,
			Shape:   shape,
			HP:      hp,
			MaxHP:   hp,
			MP:      mp,
			MaxMP:   mp,
			SkillID: skill,
			Order:   int32(13 + i),
		})
	}
	return enemies
}

// startXuanGuanFight 触发无极玄关战斗。
func (svc *XuanGuanService) startXuanGuanFight(sess *session) {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}

	st := sess.actor.State

	// 战斗互斥：战斗中重复收到 1120 不能再开一场（否则会白扣每日次数）。
	if sess.getBattle() != nil && sess.getBattle().Active {
		svc.sendPacket(sess, BuildNPCTalk(31009, "无极", "挑战宗师", "你正在战斗中，无法挑战无极玄关。"))
		log.Printf("xuanguan: uid=%d 战斗中重复请求挑战，已拒绝", st.UID)
		return
	}

	// 检查每日次数（2026-12-12 恢复每日 3 次限制，跨 0:00 归零）
	can, _ := CheckXuanGuanDailyLimit(st)
	if !can {
		svc.sendPacket(sess, BuildNPCTalk(31009, "无极", "挑战宗师", "今日挑战次数已用完，请明天再来。"))
		log.Printf("xuanguan: uid=%d 每日次数已用完", st.UID)
		return
	}

	// 获取下一层配置
	nextLevel := st.XuanGuanLevel + 1
	lvlCfg := dungeoncfg.GetXuanGuanLevel(nextLevel)
	if lvlCfg == nil {
		svc.sendPacket(sess, BuildNPCTalk(31009, "无极", "挑战宗师", "恭喜你完成全部挑战！"))
		log.Printf("xuanguan: uid=%d 已完成全部100层", st.UID)
		return
	}

	// 生成敌人
	enemies := buildXuanGuanEnemies(lvlCfg)
	if len(enemies) == 0 {
		svc.sendPacket(sess, BuildNPCTalk(31009, "无极", "挑战宗师", "关卡配置异常，暂时无法挑战。"))
		log.Printf("xuanguan: uid=%d 第%d层敌人生成失败", st.UID, nextLevel)
		return
	}

	// 消耗次数后立即落盘：战斗中断服时次数不会白送。
	ConsumeXuanGuanDailyCnt(st)
	svc.persistXuanGuan(st)

	// 触发战斗：Mode 标记来源，结算钩子只对玄关战斗生效。
	log.Printf("xuanguan: uid=%d 开始挑战第%d层", st.UID, nextLevel)
	svc.Fight().StartPartyFight(sess, []int32{int32(st.UID)}, enemies, FightOpts{Mode: FightModeXuanGuan, Step: nextLevel})
}

// onXuanGuanFightEnd 无极玄关战斗结束回调。
func (svc *XuanGuanService) onXuanGuanFightEnd(uid uint32, r FightResult) {
	sess := svc.lookupSession(uid)
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	if !r.Win {
		// 失败不推进层数，但开战时已扣的次数要在这里补存。
		svc.persistXuanGuan(sess.actor.State)
		log.Printf("xuanguan: uid=%d 挑战失败", uid)
		return
	}

	st := sess.actor.State

	// 更新进度
	st.XuanGuanLevel++
	if st.XuanGuanLevel > st.XuanGuanBestLevel {
		st.XuanGuanBestLevel = st.XuanGuanLevel
		// 排行榜同层数按「先达成者在前」排序，需要记下刷新成绩的时间。
		st.XuanGuanBestAt = time.Now().Unix()
	}
	// 第 100 层特殊奖励：称号「玄关至尊」（经验/金钱/史诗物品由配置发放）。
	if cfg := dungeoncfg.LoadXuanGuanConfig(); cfg != nil && st.XuanGuanLevel >= cfg.TotalLevels {
		svc.grantXuanGuanTitle(sess, st)
	}
	// 活动面板「无极玄关」按通关层数计次（账本负责钳制与满额赏金结算）。
	ActivityProgress(st, ActivityXuanGuanClear, 1)

	// 心法声望产出：无极玄关每通关 1 层 10 点（运营口径，满上限截断）。
	// 与下面的经验/物品同一处结算，随后的 persistXuanGuan 一起落盘。
	if gained := AddXinfaShengWang(st, XinfaShengWangPerXuanguan); gained > 0 && svc.SystemTip != nil {
		svc.SystemTip(sess.actor, fmt.Sprintf("心法声望 +%d", gained))
	}

	// 发放奖励
	lvl := dungeoncfg.GetXuanGuanLevel(st.XuanGuanLevel)
	if lvl == nil {
		svc.persistXuanGuan(st)
		return
	}

	GrantExp(sess, uint32(lvl.ExpReward))
	st.Cash += uint64(lvl.CashReward)

	// 物品奖励：每层 6 选 4 必得（同层固定，与面板预览一致）。
	pickCount := xuanGuanItemPickCount()
	for _, itemReward := range pickXuanGuanItems(lvl, pickCount) {
		if svc.ItemGrant == nil {
			continue // 测试/未注入环境：不入包也不虚报日志
		}
		if err := svc.ItemGrant(sess.actor, itemReward.Type, uint32(itemReward.Count)); err != nil {
			log.Printf("xuanguan: uid=%d 物品入包失败 %s x%d: %v",
				uid, itemReward.Type, itemReward.Count, err)
			continue
		}
		log.Printf("xuanguan: uid=%d 获得物品 %s(%s) x%d",
			uid, itemReward.Name, itemReward.Type, itemReward.Count)
		if svc.SystemTip != nil {
			svc.SystemTip(sess.actor, fmt.Sprintf("玄关奖励：获得 %s x%d", itemReward.Name, itemReward.Count))
		}
	}

	// 层数/奖励/物品都要落盘：本场战斗的 saveCoord 发生在结算之前，
	// 不补存会在掉线/重启时丢进度。
	svc.persistXuanGuan(st)

	log.Printf("xuanguan: uid=%d 挑战成功！当前层=%d 最好成绩=%d 经验+%d 金钱+%d",
		uid, st.XuanGuanLevel, st.XuanGuanBestLevel, lvl.ExpReward, lvl.CashReward)
}

// grantXuanGuanTitle 通关全部关卡时授予称号「玄关至尊」。称号存进
// PlayerState.Title（登录/查看资料时随英雄属性带出），已拥有则不重复发。
func (svc *XuanGuanService) grantXuanGuanTitle(sess *session, st *PlayerState) {
	if st == nil || st.Title == xuanGuanTopTitle {
		return
	}
	st.Title = xuanGuanTopTitle
	log.Printf("xuanguan: uid=%d 通关全部层数，获得称号「%s」", st.UID, xuanGuanTopTitle)
	if svc.Server != nil && svc.SystemTip != nil && sess != nil {
		svc.SystemTip(sess.actor, fmt.Sprintf("获得称号「%s」", xuanGuanTopTitle))
	}
}

// persistXuanGuan 把玄关结算写进存档（Cfg 缺失的测试环境跳过）。
func (svc *XuanGuanService) persistXuanGuan(st *PlayerState) {
	if svc.Server == nil || st == nil || svc.Cfg == nil || svc.Cfg.PlayersDir == "" {
		return
	}
	if err := SavePlayer(svc.Cfg.PlayersDir, st.UID, st); err != nil {
		log.Printf("xuanguan: uid=%d 结算存档失败: %v", st.UID, err)
	}
}

// xuanGuanSkipMaxLevel 跳层能到达的最高层（运营口径 2026-12-14：最多跳到 90 层，
// 最后 10 层必须自己打，避免纯付费直通终点）。
const xuanGuanSkipMaxLevel int32 = 90

// maxSkipLevel 可跳到的最高层。
// 设计口径是「最多跳到历史最好成绩层」，但正常进度只增不减，最好成绩恒等于
// 当前层，那样可获得的范围永远是空的（1117 只能回「暂无可跳的关卡」）。因此
// 保底允许跳过当前这一层：max = max(最好成绩, 当前层+1)，并封顶 90 层。这既保留
// 了「不能跳过未挑战的最高层」的约束，又让跳层这条玩法在不改进度语义的前提下
// 真的能用。
func maxSkipLevel(st *PlayerState) int32 {
	if st == nil {
		return 0
	}
	max := st.XuanGuanBestLevel
	if next := st.XuanGuanLevel + 1; next > max {
		max = next
	}
	if max > xuanGuanSkipMaxLevel {
		max = xuanGuanSkipMaxLevel
	}
	return max
}

// canSkipLevel 验证是否可以跳到目标层。
// 规则：
//   - 目标层必须高于当前层
//   - 目标层不能超过可跳上限（最好成绩，或当前层+1）
//   - 元宝必须足够
func canSkipLevel(st *PlayerState, targetLevel int32) error {
	if st == nil {
		return fmt.Errorf("玩家状态为空")
	}

	// 目标层必须高于当前层
	if targetLevel <= st.XuanGuanLevel {
		return fmt.Errorf("目标层必须高于当前层")
	}

	// 目标层不能超过可跳上限
	if targetLevel > maxSkipLevel(st) {
		if targetLevel > xuanGuanSkipMaxLevel {
			return fmt.Errorf("跳层最多到%d层", xuanGuanSkipMaxLevel)
		}
		return fmt.Errorf("不能跳过未挑战的层")
	}

	// 计算费用
	cfg := dungeoncfg.LoadXuanGuanConfig()
	if cfg == nil {
		return fmt.Errorf("配置加载失败")
	}

	// 与客户端 challenge_jump_panel 的 (max-min+1)*yuanbao_level 口径一致：
	// 按「每层单价」计费，而不是每 5 层一组。
	skipLevels := targetLevel - st.XuanGuanLevel
	cost := uint64(skipLevels) * uint64(cfg.SkipCost.YuanbaoPerLevel)

	// 检查元宝
	if st.Yuanbao < cost {
		return fmt.Errorf("元宝不足，需要%d元宝", cost)
	}

	return nil
}

// doSkipLevel 执行跳层。
func doSkipLevel(sess *session, targetLevel int32) error {
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return fmt.Errorf("会话为空")
	}

	st := sess.actor.State

	// 验证
	if err := canSkipLevel(st, targetLevel); err != nil {
		return err
	}

	// 计算费用并扣除（每层单价，与客户端 UI 一致）
	cfg := dungeoncfg.LoadXuanGuanConfig()
	skipLevels := targetLevel - st.XuanGuanLevel
	cost := uint64(skipLevels) * uint64(cfg.SkipCost.YuanbaoPerLevel)
	st.Yuanbao -= cost

	// 发放跳过层的奖励（50%）
	totalExp := int32(0)
	totalCash := int32(0)
	for lvl := st.XuanGuanLevel + 1; lvl <= targetLevel; lvl++ {
		if lvlCfg := dungeoncfg.GetXuanGuanLevel(lvl); lvlCfg != nil {
			totalExp += lvlCfg.ExpReward / 2
			totalCash += lvlCfg.CashReward / 2
		}
	}

	GrantExp(sess, uint32(totalExp))
	st.Cash += uint64(totalCash)

	// 更新层数
	st.XuanGuanLevel = targetLevel
	// 跳层通关也计入最好成绩（与手动挑战同一口径）。
	if st.XuanGuanLevel > st.XuanGuanBestLevel {
		st.XuanGuanBestLevel = st.XuanGuanLevel
		st.XuanGuanBestAt = time.Now().Unix()
	}

	// 元宝变化实时刷新客户端（495 属性包带 iYuanBao），并补一次落盘。
	if sess.s != nil {
		sess.s.sendPacket(sess, BuildIAttribute([][2]int32{{propIYuanBao, int32(st.Yuanbao)}}))
		sess.s.XuanGuan().persistXuanGuan(st)
	}

	log.Printf("xuanguan: uid=%d 跳层成功！从第%d层跳到第%d层，消耗%d元宝，获得经验%d 金钱%d",
		st.UID, st.XuanGuanLevel-skipLevels, targetLevel, cost, totalExp, totalCash)

	return nil
}
