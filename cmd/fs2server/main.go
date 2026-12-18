package main

import (
	"errors"
	"flag"
	"fmt"
	itembag "fs2server/internal/bag"
	dungeoncfg "fs2server/internal/dungeon"
	equipcfg "fs2server/internal/equip"
	fightpkg "fs2server/internal/fight"
	shajiepkg "fs2server/internal/shajie"
	socialpkg "fs2server/internal/social"
	summonpkg "fs2server/internal/summon"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	"fs2server"
	"fs2server/handlers"
	"fs2server/internal/assets"
	"fs2server/internal/config"
	proto "fs2server/internal/protocol"
)

// cmd/fs2server/main.go —— 真接线。
//
// Task 14-19 把组队/投票/战斗/聊天/好友/交易六个模块的 RegisterXxxHandlers 都写好了，
// 但本文件之前只有一行 println，六个模块全是死代码（Task 17 concern M1、Task 18
// concern 3）。这里按顺序把它们全部挂进同一张 dispatch 表，主循环一分派就都活了。
//
// Task 23 在本文件加了两个东西（本任务唯一允许的既有文件改动，见
// .superpowers/sdd/task-23-brief.md §4.3/§4.4）：
//   - `Version` 包级变量：给 build.ps1 的 `-ldflags "-X main.Version=..."` 注入用；
//   - `-addr` flag：压测要走 127.0.0.1:29800，而 `DefaultConfig().Addr` 是
//     0.0.0.0:19800（config.go:26）。19800 被原版 Python 模拟器占着且连有真机
//     fsrunner.exe，压测绝不能碰它，所以需要一个不改 server.ini 的地址覆盖开关。
//     不传 `-addr` 时行为与改动前完全一致。

const iniPath = "server.ini"

// Version 由 build.ps1 的 -ldflags 注入；缺省 "dev" 表示未打包。
var Version = "dev"

func main() {
	// 站位槽位表自检（S2-39）：hero/summon order 重复或越界会让 62 入场单位
	// 叠格，属于配置级错误，启动期直接 Fatal。
	if err := fs2server.ValidateFightSlots(); err != nil {
		log.Fatalf("fightSlotTable 非法: %v", err)
	}

	// 新版装备：属性映射与规则表缺项即启动失败，避免带着半套规则运行。
	if err := config.LoadPropRule(); err != nil {
		log.Fatalf("属性映射表非法: %v", err)
	}
	if err := equipcfg.LoadEquipRules(); err != nil {
		log.Fatalf("装备规则表非法: %v", err)
	}
	// 战斗规则：暴击基础率/换算口径/倍率/敌人暴击等级，缺失或非法即启动失败。
	if err := fs2server.LoadCombatRules(); err != nil {
		log.Fatalf("战斗规则表非法: %v", err)
	}

	// -addr 覆盖监听地址（压测用）。默认空串 = 不覆盖，行为与改动前一致。
	addrFlag := flag.String("addr", "", "覆盖监听地址（压测用，默认读 server.ini 的 addr）")
	// -gmdev 让 GM 页面从磁盘读（开发期热改，改一行 CSS 不用重编二进制重启）。
	// 默认空 = 用 //go:embed 的内嵌版本，生产行为不变。
	gmDevFlag := flag.String("gmdev", "", "开发期从磁盘读 GM 页面（默认关闭，发布仍用内嵌版本）")
	flag.Parse()

	// 1) 配置：不存在则自动生成默认值（计划文档 §7 的"首次启动自动生成"）。
	//    注意必须用 errors.Is 解包：LoadConfig 里 fmt.Errorf 的 %w 包着 *fs.PathError，
	//    os.IsNotExist 不解包 %w，以前这里永远判不中，首次启动必 fatal。
	cfg, err := config.LoadConfig(iniPath)
	if errors.Is(err, fs.ErrNotExist) {
		cfg = config.DefaultConfig()
		if *addrFlag != "" {
			cfg.Addr = *addrFlag // 让自动生成的 ini 也反映压测地址
		}
		if saveErr := cfg.SaveDefault(iniPath); saveErr != nil {
			log.Fatalf("写 %s 失败: %v", iniPath, saveErr)
		}
		log.Printf("config: %s 不存在，已生成默认配置", iniPath)
	} else if err != nil {
		log.Fatalf("读 %s: %v", iniPath, err)
	}
	// -addr 覆盖已生成 ini 的 addr（上一分支只在"自动生成"时写 flag 值；
	// ini 已存在走不到那里，所以这里再兜一次，保证 flag 永远生效）。
	if *addrFlag != "" {
		cfg.Addr = *addrFlag
	}

	// 日志同时写 stdout 与 logs/server.log（计划文档 §交付物第 3 项）
	if err := os.MkdirAll(cfg.LogDir, 0o755); err != nil {
		log.Fatalf("建 %s 失败: %v", cfg.LogDir, err)
	}
	lf, err := os.OpenFile(filepath.Join(cfg.LogDir, "server.log"),
		os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		log.Fatalf("开日志失败: %v", err)
	}
	logger := log.New(io.MultiWriter(os.Stdout, lf), "", log.LstdFlags)
	log.SetOutput(io.MultiWriter(os.Stdout, lf))
	logger.Printf("fs2_server version=%s addr=%s server_id=%d",
		Version, cfg.Addr, cfg.ServerID)

	// 2) embed 素材：rpc.cfg + 禁词词表。
	//    embed.FS 的 //go:embed 指令不能写在嵌套目录里（会去找 cmd/fs2server/embed），
	//    所以这里走 assets.EmbeddedFS() 拿同一个 embedAll。
	embedded := assets.EmbeddedFS()
	raw, err := fs.ReadFile(embedded, "embed/rpc.cfg")
	if err != nil {
		log.Fatalf("读 embed/rpc.cfg: %v", err)
	}
	rpcCfg, err := proto.LoadRpcCfg(raw)
	if err != nil {
		log.Fatalf("解析 rpc.cfg: %v", err)
	}
	logger.Printf("rpc.cfg 载入: struct %d, server fn %d, client fn %d",
		len(rpcCfg.Structs), len(rpcCfg.ServerFuncs), len(rpcCfg.ClientFuncs))
	forbids := socialpkg.LoadForbidFilter()
	// 乙阶段 E0：杀劫副本主表（const_shajie_table 导出产物）。
	// 660/661 的副本列表与关卡信息全部读这份数据，Go 里不硬编码副本名/难度。
	shajieData, err := fs2server.LoadShajieData()
	if err != nil {
		log.Fatalf("加载杀劫副本数据: %v", err)
	}
	logger.Printf("shajie: %d 个副本（权威主表，已排除 alpha）", len(shajieData.Copies))
	// 乙阶段 E5：副本奖励预览表（info_sj_reward.lua.dec 导出）。
	// 只用于 652 item_list 面板展示；物品数量/概率无权威源，不做实际发放。
	shajieRewards, err := shajiepkg.LoadShajieRewardData()
	if err != nil {
		log.Fatalf("加载杀劫奖励表: %v", err)
	}
	logger.Printf("shajie: 奖励预览 %d 条（按副本名+难度索引）", len(shajieRewards.Rewards))
	// 客户端 info_shajiecopy 关卡表：真实 copy_id（怪物阵容数据文件本地缺失，
	// 本表只用于进本参数，不推导怪物类型/数量）。
	shajieCopyIDs, err := shajiepkg.LoadShajieCopyIDData()
	if err != nil {
		log.Fatalf("加载杀劫关卡表: %v", err)
	}
	logger.Printf("shajie: 真实 copy_id 表载入 %d 条关卡映射", len(shajieCopyIDs.Entries))
	// 客户端跨场景传送表（info_scene_transport.lua 导出）：498 号协议
	// rpc_server_goto_position 的实参是本表的 1-based 索引或玩家 uid，
	// 服务端据此回 494 带正确坐标（A19 修复，详见 scene_transport.go）。
	sceneTransport, err := fs2server.LoadSceneTransportData()
	if err != nil {
		log.Fatalf("加载跨场景传送表: %v", err)
	}
	logger.Printf("scene: 跨场景传送表载入 %d 条传送点", sceneTransport.Count())
	// 杀劫任务链（info/mission/sj_*.lua.dec 的 const_task_table 导出）：
	// 进本入栏第一条；点 BOSS 前按主表 Process[].quest 把无实体前置节点补齐。
	shajieQuestData, err := shajiepkg.LoadShajieQuestData()
	if err != nil {
		log.Fatalf("加载杀劫任务链: %v", err)
	}
	logger.Printf("shajie: 任务链载入 %d 个副本", len(shajieQuestData.Copies))
	// 任务链阶段流程（shajie_flow_data.json）：节点完成条件、副本内动态实体与追踪目标。
	shajieFlowData, err := fs2server.LoadShajieFlowData()
	if err != nil {
		log.Fatalf("加载杀劫阶段流程: %v", err)
	}
	logger.Printf("shajie: 阶段流程载入 %d 个副本", len(shajieFlowData.Copies))
	// 杀劫成就与 stats（shajie_achievement_data.json）：条目字段取客户端权威表，
	// 判定口径按 trigger 数据驱动。
	shajieAchData, err := shajiepkg.LoadShajieAchievementData()
	if err != nil {
		log.Fatalf("加载杀劫成就: %v", err)
	}
	logger.Printf("shajie: 成就载入 %d 个副本", len(shajieAchData.Copies))

	// 3) 角色存档（首次启动目录为空是正常的）
	players, err := fs2server.ScanPlayers(cfg.PlayersDir)
	if err != nil {
		log.Fatalf("扫 %s: %v", cfg.PlayersDir, err)
	}
	logger.Printf("players: %d 个存档", len(players))

	// 3a) 好友关系对称化修补：历史版本的反向写入依赖对方在线，漏写过就会留下
	// "A 有 B、B 没有 A"的半残关系（真机 九黎/河洛）。启动时无人上线，
	// 磁盘是唯一事实源，是最安全的修补时点。幂等：没有单向关系时不写盘。
	if n, err := handlers.SymmetrizeFriends(cfg.PlayersDir); err != nil {
		logger.Printf("friend: 对称化修补失败: %v", err)
	} else if n > 0 {
		logger.Printf("friend: 对称化修补了 %d 条单向好友关系", n)
		// 修补写的是磁盘，内存表还是修补前的；重新扫一遍保持一致。
		if players, err = fs2server.ScanPlayers(cfg.PlayersDir); err != nil {
			log.Fatalf("重扫 %s: %v", cfg.PlayersDir, err)
		}
	}

	// 3b) 宽松模式账号表在 srv 建好后由 srv.LoadAccounts() 载入（见下）。

	// 4) 运行时容器：World + 四个 manager
	world := fs2server.NewWorld()
	// 排行榜：扫描存档（30 秒缓存）+ 每日名次快照。快照按北京时间跨天重建。
	rankSvc := fs2server.NewRankingService(cfg.PlayersDir)
	rankSvc.SetOnline(func(uid uint32) bool { return world.ByUID(uid) != nil })
	// 排行榜「查看灵兽」：客户端只带灵兽实例 id，从排行榜缓存里反查主人与灵兽。
	// TODO: handlers.LoadOtherSummon / RankingService.PlayerBySummonID 缺失，暂时注释。
	// handlers.LoadOtherSummon = func(summonID uint32) (*fs2server.PlayerState, *fs2server.SummonInstance) {
	// 	return rankSvc.PlayerBySummonID(summonID)
	// }
	rankSvc.EnsureDailySnapshot()
	go func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for range t.C {
			rankSvc.EnsureDailySnapshot()
		}
	}()
	teams := fs2server.NewTeamManager(world, cfg)
	votes := fs2server.NewVoteManager(world, cfg)
	trades := fs2server.NewTradeManager(world, cfg)
	stalls := fs2server.NewStallManager(world)
	// 乙阶段 E4/E5：面板选中项、进本编排与一局统计。
	shajieSelections := shajiepkg.NewShajieSelectionManager()
	shajieRuns := fs2server.NewShajieRunManager()

	// 5) 六个玩法模块挂进同一张 dispatch 表。
	//    RegisterTradeHandlers 内部会连带注册摆摊与交易行（handlers/trade.go:305
	//    调 registerStallHandlers），所以不用单独再挂 Stalls。
	dispatch := map[int]handlers.Handler{}
	// 组队 handler 需要 Server 能力注入（S1-18/19：IsInBattle / ReenterSceneFor），
	// 所以它的注册挪到 srv 构造之后（见下方"组队 handler 注入"）。
	// 乙阶段 E1/E4：660→651 / 661→653 与投票 handler 的注册移到 srv 构造之后
	// （见下方 E4 接线），因为 661 选中项与 998 进本编排依赖 Server 能力闭包。
	chatSvc := &handlers.ChatService{
		World:   world,
		Cfg:     rpcCfg,
		Forbids: forbids,
		Teams:   teams,
	}
	handlers.RegisterChatHandlers(dispatch, rpcCfg, chatSvc)
	// 角色技能学习 645（2026-12-11：此前未注册，点击学习无反应）。
	handlers.RegisterSkillLearnHandler(dispatch, rpcCfg)
	handlers.RegisterFriendHandlers(dispatch, &handlers.FriendService{
		World:      world,
		Cfg:        rpcCfg,
		Chat:       handlers.NewFriendChatStore(),
		Forbids:    forbids,
		PlayersDir: cfg.PlayersDir,
	})
	handlers.RegisterTradeHandlers(dispatch, rpcCfg, &handlers.TradeService{
		World: world,
		Cfg:   rpcCfg,
		TM:    trades,
		SM:    stalls,
	})
	handlers.RegisterFightHandlers(dispatch, rpcCfg, &fightpkg.FightState{
		Participants: map[uint32]*fightpkg.FightMember{},
		Bout:         1,
	})
	// T3 法宝 8 条 C2S（fid 1105-1112）：同上，按 rpc.cfg 函数名挂进同一张表。
	handlers.RegisterFabaoHandlers(dispatch, rpcCfg)
	// T4 召唤/灵兽 38 条 C2S（fid 429-466）：同上，按 rpc.cfg 函数名挂进同一张表。
	handlers.RegisterSummonHandlers(dispatch, rpcCfg)
	// T5 内丹 12 条 C2S（fid 1533-1544）：同上，按 rpc.cfg 函数名挂进同一张表。
	handlers.RegisterNeidanHandlers(dispatch, rpcCfg)
	// T6 龙玉淬炼 4 条 C2S（fid 1789-1792）：同上，按 rpc.cfg 函数名挂进同一张表。
	handlers.RegisterLongyuHandlers(dispatch, rpcCfg)
	// 玩家详细属性查询 315 → 290：队伍面板/申请列表的头像、名字、门派、等级
	// 都靠这条应答填充（客户端 player_prop_cache 只在收到 290 后回调）。
	handlers.RegisterPlayerDetailHandlers(dispatch, rpcCfg, world)
	// 排行榜窗口：个人名次 + 全部列表协议（无数据源的榜回可翻页的空列表）。
	handlers.RegisterRankingHandlers(dispatch, rpcCfg, rankSvc)

	// 客户端 RSA 私钥（握手 chunk2 要用它推出的公钥加密）
	srvKey, err := fs.ReadFile(embedded, "embed/rsa_client_prikey.pem")
	if err != nil {
		log.Fatalf("读 embed/rsa_client_prikey.pem: %v", err)
	}

	// 6) 起服务
	// 无极玄关配置强校验：缺失/层号断档/数值非法时直接退出，避免带病上线。
	dungeoncfg.MustLoadXuanGuanConfig()
	// 灵兽技能库配置（数据驱动，取代旧的正则解析 lua）：缺失/非法直接退出，
	// 不带着空技能库跑起来（玩家会看到孔位全部「未开启」且无任何提示）。
	fs2server.MustLoadSummonSkillConfig()
	// 主线任务链配置：序章完成后 QuestAutoAcceptAfterNewbie 依赖它
	fs2server.MustLoadQuestConfig()
	// 实力值权重配置（人物/灵兽/法宝三套）：缺失/非法直接退出，
	// 不带着零权重跑起来（三处面板的实力会全 0 且无提示）。
	fs2server.MustLoadAbilityConfig()
	// 药店配置强校验：商品非法时启动即报错，避免玩家点药店无反应。
	fs2server.MustLoadNPCShops()
	// 背包规则与物品元数据强校验：页大小/页数/叠加上限/拆解配置非法时直接退出。
	itembag.MustLoadBagRules()
	itembag.MustLoadItemMeta()
	itembag.MustLoadItemPrices()
	// 家园配置（建筑/科技/灵材/规则表）强校验：缺失或非法直接退出。
	fs2server.MustLoadHomeConfig()
	// 灵兽升级经验表强校验：项数/数值/递增非法时启动即报错。
	summonpkg.MustLoadSummonExpTable()
	// 万兽鼎常规任务表强校验：4 阶段/怪物/等级门槛非法时启动即报错。
	fs2server.MustLoadWanshouQuest()
	srv := fs2server.NewServer(cfg)
	srv.Logger().SetOutput(logger.Writer())
	srv.World = world
	srv.RpcCfg = rpcCfg
	srv.Auto = proto.NewAutoResponder(rpcCfg)
	srv.Teams = teams
	srv.Votes = votes
	srv.Trades = trades
	srv.Stalls = stalls
	srv.SceneTransport = sceneTransport
	// 组队 handler 注入（S1-15/16/17）：暂离/召唤/归队需要的 Server 能力经
	// TeamBattleHooks 回调传入，handlers 包不引用 Server 内部类型。
	// **生产必须注入真实回调**（此处接的 srv.IsInBattle / srv.Login().ReenterSceneFor）：
	// nil 回调 = 战斗校验放行 + 召唤不切场景，仅测试允许；生产跑进 nil 分支
	// 意味着"战斗中可被召回/归队"与"召回不切场景"两个语义漏洞。
	handlers.RegisterTeamHandlers(dispatch, rpcCfg, teams, handlers.TeamBattleHooks{
		IsInBattle:      srv.IsInBattle,
		ReenterSceneFor: srv.Login().ReenterSceneFor,
		// 356 归队 / 344 召回的传送由 handler 发起，handler 就运行在目标玩家
		// 自己的 actor goroutine 内：ReenterSceneFor 是带 2s 超时的同步投递，
		// 自己给自己投必然超时 → 传送永远返回 false，归队永远被回 337 面板
		// （真机：「点回归队伍回归不了」）。这里注入非阻塞版，并让调用方把
		// 「归队状态切换 + 339/341 广播」放进 after——客户端已在新场景才收帧。
		ReenterSceneForAfter: srv.Login().ReenterSceneForAsync,
		// 飞行中的成员不能被跟随/召回直接改坐标（真机 bug 2026-12-07：
		// uid=100003 飞行降落后卡在 549,195）。召回时改为先下发 784 让其落地。
		IsFlying:   teams.IsFlying,
		SendFlyEnd: func(a *fs2server.PlayerActor) { handlers.SendFlyEnd(a, rpcCfg) },
	})
	// 乙阶段 E4/E5 编排容器：998 收票 → 992/991/648/647/649/650 → 切场景 →
	// 开战；战斗结束按人结算经验/奖励并弹 652/654。
	shajieFlow := &handlers.ShajieFlow{
		Cfg: rpcCfg, TM: teams, VM: votes, Data: shajieData,
		CopyIDs: shajieCopyIDs, Rewards: shajieRewards, Runs: shajieRuns,
		Quests: shajieQuestData,
		Flow:   shajieFlowData,

		Achievements: shajieAchData,
		QuestAdd: func(uid uint32, q shajiepkg.ShajieQuest, targets []fs2server.TrackTarget) {
			srv.Shajie().SendShajieQuestAdd(uid, q, targets)
		},
		QuestFinish: func(uid uint32, q shajiepkg.ShajieQuest) {
			srv.Shajie().SendShajieQuestFinish(uid, q)
		},
		PushEntities:   srv.Shajie().PushShajieStageEntities,
		RemoveEntities: srv.Shajie().RemoveShajieStageEntities,
		Say:            srv.Shajie().SendShajieStageSay,
		MoveEntity:     srv.Shajie().MoveShajieStageEntity,
		RebuildPlayer:  srv.Shajie().RebuildShajiePlayerIcon,
		// 383 道具通路：进背包（365）→ 挂快捷栏（292）→ 退本用 367 删实例。
		// 顺序不能颠倒：快捷栏点击要求物品已在背包，否则客户端弹「物品数量不足!」
		// 且 383 根本不发（详见 handlers/shajie_item_use.go 注释）。
		GrantItem: func(a *fs2server.PlayerActor, cType string, amount uint32) {
			if a == nil || a.State == nil {
				return
			}
			if err := handlers.GrantShajieItem(a, rpcCfg, cType, amount); err != nil {
				logger.Printf("shajie: 发道具失败 uid=%d type=%s amount=%d: %v", a.UID, cType, amount, err)
			}
		},
		ShortcutItem:        srv.Shajie().SetShajieShortcutItems,
		RemoveShortcutItems: srv.Shajie().RemoveShajieShortcutItems,
		CharAlpha:           srv.Shajie().SetShajieCharAlpha,
		EnterScene:          srv.Login().ReenterSceneFor,
		StartFight: func(leaderUID uint32, participants []int32, enemies []*fs2server.FightEnemy, opts fs2server.FightOpts) {
			srv.Shajie().StartPartyFightByUIDs(leaderUID, participants, enemies, opts)
		},
		GrantExp:       srv.Shajie().GrantExpByUID,
		GrantSummonExp: srv.Shajie().GrantSummonExpByUID,
		IsInBattle:     srv.IsInBattle,
		SaveItems: func(uid uint32) {
			if a := world.ByUID(uid); a != nil && a.State != nil {
				if err := fs2server.SavePlayer(cfg.PlayersDir, uid, a.State); err != nil {
					logger.Printf("shajie: 奖励入包落盘失败 uid=%d: %v", uid, err)
				}
			}
		},
		// 副本上下文每次变动都落盘，重登才能恢复；与奖励入包共用 SavePlayer 口径。
		SaveState: func(uid uint32) {
			if a := world.ByUID(uid); a != nil && a.State != nil {
				if err := fs2server.SavePlayer(cfg.PlayersDir, uid, a.State); err != nil {
					logger.Printf("shajie: 副本状态落盘失败 uid=%d: %v", uid, err)
				}
			}
		},
	}
	// 乙阶段 E1/E4：660→651 / 661→653（661 落选中项）+ 998 进本编排。
	handlers.RegisterShajieHandlers(dispatch, rpcCfg, shajieData, shajieSelections)
	// 383 rpc_server_item_use：副本内道具使用（东海挖珍珠 / 罩护幻化点 / 掐断嫩芽）。
	// 必须注册在 shajieFlow 构造之后 —— handler 需要 flow 才能拿到当前任务节点。
	handlers.RegisterShajieItemUseHandlers(dispatch, rpcCfg, shajieFlow)
	// 新版装备 1634-1667（P1：组/穿戴/卸下/详情/耐久）。
	handlers.RegisterEquip2Handlers(dispatch, rpcCfg)
	// 新版装备成长 P3-P6：强化/镶金/升阶/宝石。
	handlers.RegisterEquipGrowthHandlers(dispatch, rpcCfg)
	// 宝石合成 1140 / 矿石批量合成 1141 / 拆解 1137。
	handlers.RegisterGemMergeHandlers(dispatch, rpcCfg)
	// 宝石结晶、批量结晶、切换属性/高级结晶、焕彩。
	handlers.RegisterGemOpHandlers(dispatch, rpcCfg)
	// 装备收集 634 → 613（P2：套装面板 active_slot）。
	handlers.RegisterEquipsetHandlers(dispatch, rpcCfg)
	// 装备修理 504 → 500、506 快速修理；快捷栏保存 642/643。
	handlers.RegisterRepairHandlers(dispatch, rpcCfg)
	handlers.RegisterShortcutHandlers(dispatch, rpcCfg)
	// 旧装备 P7：631/630 强化、638/639 材料转化，其余协议安全空实现。
	handlers.RegisterLegacyEquipHandlers(dispatch, rpcCfg)
	handlers.RegisterVoteHandlersFull(dispatch, rpcCfg, votes, teams, shajieData, shajieSelections,
		func(teamID, leaderUID uint32) bool {
			return shajieFlow.EnterCopy(teamID, leaderUID)
		})
	// 乙阶段 E2：杀劫团 copy/group 655-659 C2S 桥接（复用 TeamManager 状态，
	// 不覆盖已有的 352/353 组队 handler）；S2C 646-650 在状态变更后主动广播。
	// E5：658 退本时按 ExitPos 回城（权威坐标来自 shajie_data.json）。
	// 同一套切图逻辑也被“无队伍重登”的临时离开 NPC 复用，避免两条链路漂移。
	// keepProgress=false（真退队/临时出口）：清空副本状态；
	// keepProgress=true（副本内 658 暂离）：只回城，副本进度留服务端供重进恢复。
	// leaveMu + leaving 保证重复点击不会再投递一次切图或再发一帧空 648。
	var leaveMu sync.Mutex
	leaving := map[uint32]bool{}
	beginLeave := func(uid uint32) bool {
		leaveMu.Lock()
		defer leaveMu.Unlock()
		if leaving[uid] {
			return false
		}
		leaving[uid] = true
		return true
	}
	endLeave := func(uid uint32) {
		leaveMu.Lock()
		delete(leaving, uid)
		leaveMu.Unlock()
	}
	exitShajieCopy := func(a *fs2server.PlayerActor, keepProgress bool) bool {
		if a == nil || !beginLeave(a.UID) {
			return false
		}
		uid := a.UID
		name := shajieFlow.CopyNameOf(uid)
		if name == "" {
			if run, ok := shajieRuns.Get(uid); ok {
				name = run.CopyName
			}
		}
		cp := shajieData.CopyByName(name)
		if cp == nil || len(cp.ExitPos) < 3 {
			// 无权威 ExitPos：不臆造出口，也**不在 handler 协程写 State/落盘**；
			// 保留副本状态供下次登录重试。
			logger.Printf("shajie: 无权威 ExitPos，放弃切图 uid=%d copy=%q（保留副本状态）", uid, name)
			endLeave(uid)
			return false
		}
		tempNPCID := int32(0)
		if a.State != nil {
			tempNPCID = fs2server.ShajieTempExitNPCID(a.State.SceneID)
		}
		// after 在 actor goroutine 内、saveCoord 之前执行；只有真退本才清状态，
		// 暂离必须原样保留 ClearActive 管的一切（step/quest/道具/局内计数）。
		clear := func() {
			// 不管暂离还是真退本，任务道具都从背包/快捷栏清掉；
			// 暂离保留当前 BOSS 前置道具（M007 冰晶），重进还能继续。
			shajieFlow.ClearQuestItems(uid, keepProgress)
			if !keepProgress {
				shajieFlow.ClearActive(uid)
				if tempNPCID != 0 {
					fs2server.RemoveNPCMenu(tempNPCID)
				}
			} else {
				// 暂离回城后补一帧全量队伍面板（290+339+341+335，与登录补发同口径）：
				// 暂离那一刻的 339 是在 28 之前发的，客户端正在重建场景会丢帧，
				// 队长位/暂离标记就停在旧值——真机表现是「队长端显示自己是队长，
				// 但邀请被服务端判成非队长；队员端显示暂离，归队后面板不变」，
				// 重登走 ReplayTeamInfo 才恢复。切图完成后（这里已在新场景）
				// 再补一次，客户端队伍 UI 已经重建好，帧能落住。
				handlers.ReplayTeamInfo(a, rpcCfg, teams)
			}
			endLeave(uid)
		}
		onTimeout := func() {
			// 只给客户端一个 28，State 与磁盘都留给 actor/下次登录处理。
			if !srv.Login().SendEnterSceneToUID(uid, cp.ExitPos[0], cp.ExitPos[1], cp.ExitPos[2]) {
				logger.Printf("shajie: 退本超时且会话已断 uid=%d", uid)
			}
			logger.Printf("shajie: 退本投递超时 uid=%d，仅下发 28 到 ExitPos；保留副本状态供重登重试", uid)
			endLeave(uid)
		}
		// handler 运行在自己 actor 的 goroutine 内：同步版 ReenterSceneFor 会向
		// 自己的 In 队列投递而死等 2s 超时，超时只下发一个 28、**服务端 State
		// 仍停在副本地图**——真机表现为「打完点离开看着回城了，但队伍暂离/队长
		// 与任务进度全错位，重登才恢复」。改走非阻塞 Send 版；投递失败才 onTimeout。
		if !srv.Login().ReenterSceneForAsync(uid, cp.ExitPos[0], cp.ExitPos[1], cp.ExitPos[2], clear) {
			onTimeout()
			return true // 绝不跨协程 clear()
		}
		return true
	}
	// 真退队（非副本 658）仍清进度；副本内 658 走暂离 hook 只回城。
	leaveShajieCopy := func(a *fs2server.PlayerActor) bool { return exitShajieCopy(a, false) }
	tempLeaveShajieCopy := func(a *fs2server.PlayerActor) bool { return exitShajieCopy(a, true) }
	// handlers.GroupLeaveHook 签名带队伍快照；这里只用到 actor，包一层避免两处漂移。
	realLeaveHook := func(a *fs2server.PlayerActor, _ *fs2server.Team) { leaveShajieCopy(a) }
	tempLeaveHook := func(a *fs2server.PlayerActor, _ *fs2server.Team) { tempLeaveShajieCopy(a) }
	handlers.RegisterShajieGroupHandlers(dispatch, rpcCfg, teams, realLeaveHook, tempLeaveHook)
	// 旧档/脏档：角色停在杀劫副本地图却没有副本身份（无任务、无出口）。
	// 在 spawnActor/World.JoinScene 之前按权威 ExitPos 送回城并落盘；
	// 正常副本中的玩家由下面的 Restore/Post 流程处理，不受影响。
	srv.ShajieStaleSceneFix = func(st *fs2server.PlayerState) bool {
		return fs2server.FixStaleShajieScene(st, shajieData, func(s *fs2server.PlayerState) error {
			return fs2server.SavePlayer(cfg.PlayersDir, s.UID, s)
		})
	}
	// 登录 Pre：恢复内存/任务状态并决定 stub 抑制；648 等 Post 阶段再发。
	srv.ShajieLoginRestore = func(st *fs2server.PlayerState) bool {
		if st == nil {
			return false
		}
		restored, _ := shajieFlow.RestoreFromLogin(st)
		return restored
	}
	// 登录 Post（300/472 之后）：有队伍且场景一致才补 648/647/649/650；
	// 队伍已散、场景不一致或 Pre 失败时，在玩家当前坐标补临时“副本执事”。
	srv.ShajieLoginPost = func(st *fs2server.PlayerState) {
		if st == nil || st.ShajieCopyName == "" {
			return
		}
		cp := shajieData.CopyByName(st.ShajieCopyName)
		if cp == nil {
			logger.Printf("shajie: 重登补发跳过 uid=%d，副本名无权威主表 %q", st.UID, st.ShajieCopyName)
			return
		}
		// 临时“副本执事”只用于**人还卡在副本场景里**的兜底出口。
		// 暂离/退出后玩家已经被切到 ExitPos（主城），当前场景不是副本场景时
		// 不再补这个 NPC；同时清掉上次副本遗留的任务道具（保留当前节点前置道具），
		// 避免背包里一直留着兽牙/小刃/遁袭/冰晶之类。
		if len(cp.InitPos) >= 1 && st.SceneID != cp.InitPos[0] {
			shajieFlow.ClearQuestItems(st.UID, true)
			return
		}
		if st.ShajieDifficulty == "" {
			logger.Printf("shajie: 重登补发提醒 uid=%d，副本 %q 缺 difficulty（仍补临时出口）", st.UID, st.ShajieCopyName)
		}
		if shajieFlow.CompleteLoginRestore(st) {
			return
		}
		if len(cp.ExitPos) < 3 {
			logger.Printf("shajie: 副本 %q 无权威 ExitPos，不生成临时出口 uid=%d", st.ShajieCopyName, st.UID)
			return
		}
		srv.Shajie().PushShajieTempExitNPCAt(st.UID, st.SceneID, st.PosX, st.PosY)
	}
	// 临时离开 NPC（副本执事 / 副本出口）的 331 菜单与 658 **共用同一套决策**：
	//   - 在副本里且未暂离 → 暂离（保留队伍 + 进度），队长暂离时移交 2P；
	//   - 已暂离 → 真退出（清进度 + 退队）；
	//   - 无队伍（临时执事本来就是给脏状态兜底的）→ 清进度回城 + 空 648。
	// 入口统一在 handlers.ShajieLeaveFromMenu，避免两条链路语义漂移。
	srv.ShajieLeave = func(uid uint32) {
		a := world.ByUID(uid)
		if a == nil {
			return
		}
		handlers.ShajieLeaveFromMenu(rpcCfg, teams, a, realLeaveHook, tempLeaveHook)
	}

	// 483 放弃杀劫任务：跳过暂离，直接真退出副本 + 离队。
	// exitShajieCopy(a,false) 负责 ClearActive（含 470/469）与异步回 ExitPos，
	// 投递失败（无权威 ExitPos / 已有退本在途）返回 false，此时不动队伍。
	srv.ShajieAbandon = func(uid uint32) bool {
		a := world.ByUID(uid)
		if a == nil {
			return false
		}
		return handlers.ShajieAbandonLeave(rpcCfg, teams, a, func(a *fs2server.PlayerActor, _ *fs2server.Team) bool {
			return exitShajieCopy(a, false)
		})
	}
	// 暂离者点杨戬「进入副本」直接重进（不投票），按存档接回自己的关卡/任务。
	srv.ShajieReenter = func(uid uint32) (bool, string) {
		return shajieFlow.ReenterCopy(uid)
	}
	// 乙阶段进本入口：NPC 菜单「进入副本」起票后要向全队弹投票窗 995。
	// 根包 Server 不能反向 import handlers，故把导出的广播函数包成闭包注入；
	// nil 时会安全跳过（测试环境未接线）。
	srv.VoteDialogBroadcaster = func(uid uint32, difficult, rewardMethod string) {
		handlers.BroadcastPopVoteDialog(rpcCfg, teams, votes, shajieData, uid, difficult, rewardMethod)
	}
	// E5：收场后按人结算（onFightEnd 在回场包之后调用，面板不抢战斗演绎）。
	// 阶段引擎的实体战斗优先（胜利只推进任务节点，不走副本 BOSS 结算）。
	srv.ShajieFightEnd = func(uid uint32, r fs2server.FightResult) {
		if shajieFlow.FinishStageFight(uid, r.Win) {
			return
		}
		shajieFlow.FinishRun(uid, r)
	}
	// 副本内 BOSS NPC 菜单「挑战」：进本后不自动开战，点 NPC 才打当前关。
	srv.ShajieBossFight = shajieFlow.StartBossFight
	srv.ShajieBossHint = shajieFlow.BossHint
	// 战斗结束扣耐久后重发当前组装备列表，客户端 tips 立刻显示新耐久。
	srv.EquipDurabilityChanged = func(uid uint32) {
		if actor := srv.World.ByUID(uid); actor != nil {
			handlers.PushEquipDurability(actor, rpcCfg)
		}
	}
	// QuestEngine/序章引擎物品奖励钩子（根包不能 import handlers，闭包捕获 rpcCfg）。
	srv.ItemRewardFn = func(actor *fs2server.PlayerActor, cType string, amount uint32) {
		if actor == nil || actor.State == nil || cType == "" || amount == 0 {
			return
		}
		if err := handlers.GrantItem(actor, rpcCfg, cType, amount); err != nil {
			logger.Printf("quest: 发物品失败 uid=%d type=%s amount=%d: %v", actor.UID, cType, amount, err)
		}
	}
	// GM 控制台「直发背包」（POST /api/send mode=bag）：在线取 actor 走 GrantItem，
	// 离线明确报错引导改用邮件。error 原样透给 GM 响应的 fail 列表（背包满等）。
	srv.GrantBagItemFn = func(uid uint32, cType string, amount uint32) error {
		if cType == "" || amount == 0 {
			return fmt.Errorf("cType/amount 非法")
		}
		a := world.ByUID(uid)
		if a == nil || a.State == nil {
			return fmt.Errorf("角色离线，直发背包仅支持在线角色，请改用邮件")
		}
		// 设计 §16.1 已定「战斗中完全只读，包括背包增删」——这条是既有的写路径，
		// 不走 gmApply，守卫必须在这里单独加，否则战斗中被改背包客户端结算会对不上。
		if srv.IsInBattle(uid) {
			return fmt.Errorf("角色在战斗中，请战后操作")
		}
		return handlers.GrantItem(a, rpcCfg, cType, amount)
	}
	// 任务链阶段引擎（P1）：进图生成节点实体、菜单动作、移动区域判定、307 攻击指令。
	srv.ShajieStageSceneEntered = shajieFlow.OnStageSceneEntered
	srv.ShajieStageEntityAction = shajieFlow.OnStageEntityAction
	srv.ShajieStageMove = shajieFlow.OnStageMove
	shajieFlow.PlayerPos = srv.Login().PlayerPos
	handlers.RegisterShajieStageHandlers(dispatch, rpcCfg, shajieFlow)
	// 成就 C2S：523 拉全量 / 525 拉分类进度（客户端成就面板打开时请求）。
	handlers.RegisterShajieAchieveHandlers(dispatch, rpcCfg, shajieFlow)
	// 全量成就（501 条）：524/523/525 覆盖杀劫版本，读同一份 AchieveDone。
	handlers.RegisterAchieveAllHandlers(dispatch, rpcCfg)
	// 活动面板任务次数：897 查询 → 882（每日完成/剩余次数）。
	handlers.RegisterActivityHandlers(dispatch, rpcCfg)
	// 无极玄关 C2S：1120 开始挑战 / 1117 跳层面板 / 1119 执行跳层。
	// 注：fs2server.Handler 与 handlers.Handler 接口相同但类型不同，需逐项搬。
	for fid, h := range fs2server.GetXuanGuanHandlers(srv) {
		dispatch[fid] = h
	}
	// NPC 商店购买：806 rpc_server_buy（药店等）。
	handlers.RegisterShopHandlers(dispatch, rpcCfg)
	// 背包协议：376/377/378/379/381/382/384/858（栏位移动、丢弃、拆分、出售等）。
	handlers.RegisterBagHandlers(dispatch, rpcCfg)
	// 客户端邮件：C2S 728 领取附件（真正入包复用 GrantShajieItem，背包满则不领取）。
	handlers.RegisterMailHandlers(dispatch, rpcCfg, func(a *fs2server.PlayerActor, cType string, amount uint32) error {
		return handlers.GrantShajieItem(a, rpcCfg, cType, amount)
	})
	// 登录补发成就全量（517 + 522）：客户端成就面板不读存档。
	srv.AchievementReplay = func(a *fs2server.PlayerActor) {
		if a == nil {
			return
		}
		shajieFlow.SendShajieAchievements(a.UID, "")
	}
	// 潜行巡逻 ticker（§5.4）：客户端没有怪物 AI，刍狗巡逻与工匠修复由服务端每秒推进。
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for range ticker.C {
			shajieFlow.PatrolTick()
		}
	}()
	// 成汤之乱：启动刷放三图常驻妖仆 + 随机全服播报（默认 30~90 分钟）。
	// 播报/战报/登录提示统一走聊天广播单发原语（CHANNEL_BROADCAST 口径），
	// 钩子 nil 时安全跳过。
	// 频道用 CHANNEL_SYSTEM(=4，客户端显示「系统」)，不是 CHANNEL_BROADCAST(=9，显示「传音」)：
	// 成汤之乱的播报是活动公告，2026-12-08 用户指定走系统播报。
	srv.ChengtangChatTo = func(a *fs2server.PlayerActor, msg string) {
		chatSvc.HandleServerChat(a, []interface{}{handlers.ChannelSystem, msg})
	}
	srv.Chengtang().SpawnChengtangBosses()
	go srv.Chengtang().RunChengtangBroadcastTicker(nil, nil)
	srv.ItemReplay = func(a *fs2server.PlayerActor) {
		// 374 + 普通堆 + 宝石（统一栏位模型），随后装备实例按同一栏位回放。
		handlers.ReplayBag(a, rpcCfg)
		handlers.ReplayEquipInstances(a, rpcCfg)
		// 旧装备实例（与新版装备隔离）按栏位回放，随后回放已穿戴旧装备的 612。
		handlers.ReplayLegacyEquips(a, rpcCfg)
		handlers.ReplayLegacyWorn(a, rpcCfg)
	}
	// 飞行器登录回放（785）：放在背包回放之后，客户端飞行面板打开即有数据。
	srv.FlyReplay = func(a *fs2server.PlayerActor) {
		handlers.ReplayFlyTools(a, rpcCfg)
	}
	// 邮箱登录回放（727）：客户端邮箱面板不读存档，不补推会"登录后邮箱空白"。
	// 放在背包回放之后，与 ItemReplay/FlyReplay 同口径。
	srv.MailReplay = func(a *fs2server.PlayerActor) {
		handlers.ReplayMail(a, rpcCfg)
	}
	// ── GM 一站式后台推帧钩子（M4）：GmApply 在 actor 内改完状态后回调，
	// 让在线角色不重登即看到变化。M4 只接 attr/bag/mail 三个关键域；
	// profile/pet/skill/fabao/home 待 M5 各域端点落地时一并接（nil 时安全跳过）。
	// 这些回调都已在目标 actor goroutine 内执行（GmApply 保证），handlers 原语
	// 只做封包 + SendOut，不再投递消息（避免自死锁）。
	srv.GmPushAttrFn = func(a *fs2server.PlayerActor) {
		handlers.PushAttr(a, rpcCfg)
	}
	srv.GmPushBagFn = func(a *fs2server.PlayerActor, d fs2server.GmBagDelta) {
		handlers.PushBagDelta(a, rpcCfg, d)
	}
	srv.GmPushMailFn = func(a *fs2server.PlayerActor) {
		handlers.PushMail(a, rpcCfg)
	}
	// ── GM 推帧钩子（M5）：接剩余各数据域，在线改完不重登即刷新对应面板。
	// 这些走 fs2server 侧的导出包装（actor→内部 lookupSession→推送），
	// 只封包+发帧，不投递消息（避免自死锁）；角色已下线（无会话）时安全跳过。
	srv.GmPushProfileFn = func(a *fs2server.PlayerActor) {
		srv.GM().GmPushProfile(a)
	}
	srv.GmPushPetFn = func(a *fs2server.PlayerActor) {
		srv.GM().GmPushSummonBar(a)
	}
	srv.GmPushSkillFn = func(a *fs2server.PlayerActor) {
		srv.GM().GmPushSkillList(a)
	}
	srv.GmPushFabaoFn = func(a *fs2server.PlayerActor) {
		srv.GM().GmPushFabaoBar(a)
	}
	srv.GmPushHomeFn = func(a *fs2server.PlayerActor) {
		srv.GM().GmPushHomeBar(a)
	}
	// 飞行系统 6 条 C2S（789–794）。
	// 第 4 参注入 TeamManager.SetFlying：起飞/落地时同步"飞行中"状态，
	// 让跟随逻辑在飞行期间不下发 494/30（真机 bug：降落后卡在 549,195）。
	handlers.RegisterFlyHandlers(dispatch, rpcCfg, srv.IsInBattle, teams.SetFlying, teams.IsFlying)
	// 心法系统 9 条 C2S（1454-1462）。
	handlers.RegisterXinfaHandlers(dispatch, rpcCfg)
	// 家园（洞府）：入口/建筑/研究/妖仆/种植收获。
	// 进入家园需要切到独立场景 5025，Server 能力通过钩子注入（handlers 不能反向 import）。
	handlers.RegisterHomeHandlers(dispatch, rpcCfg, handlers.HomeHooks{
		EnterHomeScene: func(a *fs2server.PlayerActor, sceneID, x, y int32, after func()) {
			if a == nil {
				return
			}
			// handler 当前运行在 actor goroutine 内，直接调用 ReenterSceneFor 会
			// 向自己的 In 队列投递而阻塞；用 goroutine 投递，handler 返回后由
			// actor 正常消费，场景重建完成后再执行 after 推送家园数据。
			go srv.Login().ReenterSceneForWithAfter(a.UID, sceneID, x, y, after)
		},
		// §12 他人家园访问：在线目标取快照（不碰其 actor 的 State），离线从存档加载。
		LoadHomeForVisit: func(targetUID uint32) *fs2server.PlayerState {
			if host := world.ByUID(targetUID); host != nil && host.State != nil {
				return fs2server.HomeVisitSnapshot(host.State)
			}
			st, err := fs2server.LoadPlayer(cfg.PlayersDir, targetUID)
			if err != nil {
				return nil
			}
			st.NormalizeHome()
			return st
		},
		// 点化写回：在线目标投递消息到其 actor 串行覆盖计数+存档；离线直接存快照。
		SaveVisitedHome: func(targetUID uint32, st *fs2server.PlayerState) {
			if host := world.ByUID(targetUID); host != nil {
				host.Send(fs2server.HomeDianhuaApplyMsg{
					DianhuaCount: st.Home.DianhuaCount, DianhuaDay: st.Home.DianhuaDay, Dir: cfg.PlayersDir,
				})
				return
			}
			_ = fs2server.SavePlayer(cfg.PlayersDir, targetUID, st)
		},
		// 留言写回：在线投递消息到其 actor 串行写入 Comments + 发 1150 + 存档；
		// 离线直接读写存档。home_key 编码见 home_comment.go。
		NotifyOwnerComment: func(ownerUID uint32, comment fs2server.HomeComment) {
			if host := world.ByUID(ownerUID); host != nil {
				host.Send(fs2server.HomeCommentApplyMsg{
					Comment: comment, Dir: cfg.PlayersDir,
					Push: func(rows []interface{}) {
						_ = handlers.Send(host, rpcCfg, 1150, rows)
					},
				})
				return
			}
			// 离线：读档 → 写入留言 → 存档（家园主上线后从存档读）。
			if st, err := fs2server.LoadPlayer(cfg.PlayersDir, ownerUID); err == nil {
				st.NormalizeHome()
				_ = fs2server.HomeAddComment(st, comment.UID, comment.Name, comment.Count, comment.Comment, int64(comment.Time))
				_ = fs2server.SavePlayer(cfg.PlayersDir, ownerUID, st)
			}
		},
	})
	// 运行时单物品发放（玄关等玩法奖励入包）：复用杀劫的 365/366 下发口径。
	srv.ItemGrant = func(a *fs2server.PlayerActor, cType string, amount uint32) error {
		return handlers.GrantShajieItem(a, rpcCfg, cType, amount)
	}
	// 护送玩法扣物品：复用统一消耗入口（含 366/367 刷新）。
	srv.ItemConsume = func(a *fs2server.PlayerActor, cType string, amount uint32) error {
		return handlers.ConsumeItem(a, rpcCfg, cType, amount)
	}
	// 系统提示（玄关获得物品等）：弹窗级聊天行，不占聊天频道。
	srv.SystemTip = func(a *fs2server.PlayerActor, msg string) {
		handlers.SendSystemTip(a, rpcCfg, msg)
	}
	// 登录补发队伍面板：重登后客户端 team_data 为空，若仍在队伍里要补发 339（含 290）。
	srv.TeamReplay = func(a *fs2server.PlayerActor) {
		handlers.ReplayTeamInfo(a, rpcCfg, teams)
	}
	// 移动落点推送 341：quest.go 的 37/498 落点只改队伍快照，必须由这里注入的
	// 钩子把最新位置广播给队友（否则小地图蓝点不动）。钩子 nil 时不推，测试安全。
	srv.TeamPosPush = func(uid uint32) {
		uids := teams.MemberUIDs(uid)
		if len(uids) == 0 {
			return
		}
		handlers.BroadcastTeamMemberPos(rpcCfg, teams, uids)
	}
	// 战斗中退出（逃跑/掉线）后推 339/342：队友面板要看到该成员变灰。
	// 根包不能反向 import handlers，与 TeamPosPush 同款注入。
	srv.TeamStatePush = func(uid uint32) {
		handlers.BroadcastTeamState(rpcCfg, teams, uid)
	}
	// 好友上下线广播 541：spawnActor / logout 两个时点各调一次。
	// 钩子放在 Server 侧是为了让 fs2server 包不反向依赖 handlers（循环 import）。
	srv.FriendStatePush = func(st *fs2server.PlayerState, online bool) {
		handlers.BroadcastFriendState(world, rpcCfg, st, online)
	}
	logger.Printf("dispatch: %d 个 handler 已注册（含组队 hooks 注入 IsInBattle/ReenterSceneFor）", len(dispatch))
	// 队伍存在期间主动周期推送 341：客户端只在"队里有暂离成员"时才在开小地图时
	// 请求 362/341，正常组队永不主动拉，所以必须由服务端每秒推一帧。单机调试进程
	// 生命周期与进程一致，不需要 stop 机制；ticker 随进程退出自然结束。
	go func() {
		t := time.NewTicker(time.Second)
		defer t.Stop()
		for range t.C {
			for _, uids := range teams.AllTeamMemberUIDs() {
				handlers.BroadcastTeamMemberPos(rpcCfg, teams, uids)
			}
		}
	}()
	// 跟随驱动周期：队长"停下"之后不会再有移动落点，只有周期检查才能把队员
	// 校正到队长身边（否则队员永远停在最后一次下发的位置，两个界面坐标不一致）。
	// 400ms 一拍；内部按"移动中 900ms / 停下后 400ms"再节流，到位即不再下发。
	go func() {
		t := time.NewTicker(400 * time.Millisecond)
		defer t.Stop()
		for range t.C {
			srv.Quest().TickFollow()
		}
	}()
	// 家园在线补偿扫描：惰性结算为权威，这里每 scan_interval_sec 扫一次在线玩家，
	// 只对已完成的建造/研究/妖仆/成熟灵材做主动推送；无变化不发包。
	go func() {
		rules := fs2server.HomeRule()
		if rules == nil || rules.ScanIntervalSec <= 0 {
			return
		}
		fs2server.StartHomeScanner(world, rpcCfg, time.Duration(rules.ScanIntervalSec)*time.Second)
	}()
	// fs2server.Handler 与 handlers.Handler 方法集相同，但 Go 里两个接口类型
	// 是不同类型（handlers/team.go:25 的那个不能动），map 的元素类型不同就不兼容，
	// 所以逐项搬过去。见 server.go 里 Handler 的注释。
	bound := make(map[int]fs2server.Handler, len(dispatch))
	for fid, h := range dispatch {
		bound[fid] = h
	}
	srv.Dispatch = bound
	srv.Players = players
	srv.KeyPEM = srvKey
	// 宽松模式账号表（verify 自动建号 / fast_register 都落盘，重启不丢号）。
	if err := srv.LoadAccounts(); err != nil {
		log.Fatalf("读账号表: %v", err)
	}
	logger.Printf("accounts: %d 个", len(srv.Accounts))
	// GM 控制台（监听地址见 server.ini 的 gm_addr，口令见 gm_token）。
	// 口令缺省时生成随机值并打印一次——运行期必须非空，否则所有 /api 都会 401。
	// srv.Cfg 与 cfg 是同一指针，这里赋值后 StartGmHTTP 内的校验立即生效。
	if gmAddr := cfg.GmAddr; gmAddr != "" && gmAddr != "off" {
		fs2server.SetGmVersion(Version)
		if cfg.GmToken == "" {
			cfg.GmToken = fs2server.GenerateGmToken()
			logger.Printf("gmhttp: GM 口令未配置，已生成 %s（写入 server.ini 的 gm_token= 可固定）", cfg.GmToken)
			// 写回 ini：否则每次重启都换口令，浏览器里的旧 token 全失效。
			if err := cfg.PersistGmToken(iniPath); err != nil {
				logger.Printf("gmhttp: 口令写回 %s 失败（下次启动会再生成）: %v", iniPath, err)
			}
		}
		if *gmDevFlag != "" {
			assets.SetGmDevHTMLPath(*gmDevFlag)
			logger.Printf("gmhttp: 开发期页面从磁盘读 %s", *gmDevFlag)
		}
		// 独立 goroutine：不阻塞主游戏端口启动；监听失败只记日志，不致命。
		go func() {
			if err := srv.GM().StartGmHTTP(gmAddr); err != nil {
				logger.Printf("gmhttp: %v", err)
			}
		}()
	}
	if err := srv.Start(); err != nil {
		log.Fatalf("server: %v", err)
	}
}
