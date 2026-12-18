package fs2server

// EquipCollectNotice 装备集部位首次点亮通知（S2C 621 rpc_client_slot_equip_active）。
type EquipCollectNotice struct {
	SetID int32
	Slot  int32
	Dept  string // 新版装备的门派；为空时按真实 setid 下发
}

// FriendState 是 PlayerState 的好友子状态（好友、申请、分组、设置、备注）。
// 以匿名嵌入组合进 PlayerState，msgpack 按字段内联编解码，老档字段名不变。
type FriendState struct {
	// 好友系统（Task 18 使用）
	// FriendRequests: 收到但未答复的好友申请（uid → 申请者姓名）
	FriendRequests map[uint32]string
	// Friends: 已建立好友关系（uid → 对方角色名）
	Friends map[uint32]string
	// FriendComments: 好友备注（uid → 备注名）。与 Friends 分离存放：
	// Friends 的 value 是角色真名（friend_t.name），备注只走 friend_t.comment，
	// 客户端列表行优先显示 comment，为空才回落到 name（net/friend.lua.dec:317）。
	// msgpack 无 tag，老档缺字段读出来是 nil，读写前都要判空。
	FriendComments map[uint32]string
	// FriendSections: 好友分组（分组 id → 分组名）。
	// 语义与客户端常量对齐：0=临时好友(不入表) / 1=我的好友(默认,不入表) /
	// 2=黑名单 / >=100 才是玩家自建分组。见 handlers/friend_section.go 常量块。
	FriendSections map[int32]string
	// FriendSectionOf: 好友归属分组（好友 uid → 分组 id），缺省/缺失一律视为 1。
	FriendSectionOf map[uint32]int32
	// FriendNextSection: 下一个可用分组 id，从 100 起单调递增（客户端只允许
	// id >= SECTION_SYSTEM_MAX(100) 的分组改名/删除）。
	FriendNextSection int32
	// Profile 是个性签名（rpc_server_friend_profile 559 写入，S2C 540 广播）。
	Profile string
	// FriendConfig 是好友设置（rpc_server_friend_config_set 556 写入，534 回显）。
	FriendConfig FriendConfig
	// FriendInbox 是**待答复的好友申请**，带验证信息与时间，持久化。
	//
	// 为什么不能只用 FriendRequests：那个 map 只有 uid→姓名，装不下验证信息，
	// 而 527 弹窗要把验证信息原样显示（"验证信息为:#r%s"）。更要紧的是它只在
	// 对方**在线**时才会被写入 —— 目标离线时申请被直接丢弃，对方上线永远收不到。
	// FriendInbox 同时承担"离线申请单"的职责：离线写入存档，上线补推 527。
	FriendInbox []FriendApply
	// FriendApplyDelivered 表示**本次登录**是否已经补推过 FriendInbox。
	// spawnActor 里重置为 false，QueryInfoHandler 补推后置 true —— 否则玩家每开
	// 一次好友面板都会重新弹一遍申请框。
	FriendApplyDelivered bool
}

// ShajieState 是 PlayerState 的杀劫副本子状态（进本上下文、局内计数与按人进度）。
// 以匿名嵌入组合进 PlayerState，字段访问与持久化字段名保持不变。
type ShajieState struct {
	// 杀劫副本上下文（重登恢复用）。零值等价于“不在副本中”：
	//   - ShajieCopyName 为空 或 ShajieDifficulty 为空 ⇒ 不触发登录恢复；
	//   - ShajieStep=0 表示权威主表所有关卡已清，仍保留 copyName/difficulty
	//     让客户端重登后看到“副本已完成，可点击离开”。
	// 这些字段由 handlers.ShajieFlow 在进本/推进/退本时同步维护并落盘；
	// msgpack 按字段名编码，老存档缺字段读出来是零值，天然兼容。
	ShajieCopyName   string
	ShajieStep       int32
	ShajieDifficulty string
	// 杀劫副本的局内累计（重登恢复用，零值 = 新一局）：
	//   - ShajieEnergyUsed：已扣精力累计（每关胜利按 Process[].Energy 累加），
	//     647 的 remain = condition.energy - 本值；
	//   - ShajieExpGranted：本局已发经验合计，整链完成时填 652 的 exp 字段；
	//   - ShajieStartUnix：进本时刻（unix 秒），整链完成时算 652 的用时。
	// 进本与退本由 handlers.ShajieFlow 清零；msgpack 按字段名编码，老档缺字段
	// 读出来是零值，天然兼容。
	ShajieEnergyUsed int32
	ShajieExpGranted int32
	ShajieStartUnix  int64
	// 杀劫副本 P3 局内状态与统计（重登恢复用，零值 = 新一局 / 未发生）：
	//   - ShajieDisguise：当前乔装外形 icon（0 = 未乔装）。逻辑层乔装的权威标记，
	//     驱赶官兵（drive）要求它非 0；M009「取消变身」与退本时清零；
	//   - ShajieDogSpotted：本局是否被刍狗撞见（潜行失败，31026「避开所有刍狗」用）；
	//   - ShajieCraftKills：本局用 307 攻击指令秒杀的修狗工匠数（31027 用，队伍局全队共享）；
	//   - ShajieDriveTimes：本局每名官兵被赶走的 unix 秒（按赶走顺序追加，
	//     31028「同一秒 3 个」与 31029「20 秒内全部」用）。
	// 进本与退本由 handlers.ShajieFlow 清零；msgpack 按字段名编码，老档缺字段
	// 读出来是零值，天然兼容。
	ShajieDisguise   int32
	ShajieDogSpotted bool
	ShajieCraftKills int32
	ShajieDriveTimes []int64
	// ShajieCounters：本局「可选实体」的玩法计数（冰冻岐山冰原用）：
	//   - bdqs_soldier_frozen：已用水符冻住的商兵数（完美通关要求 8）
	//   - bdqs_civil_saved：已用火符救出的百姓数（完美通关要求 4）
	// 按人累加（成就按人发），key 由节点实体的 count_key 给定，Go 侧不写死键名。
	// msgpack 按字段名编码，老档缺字段读出来是 nil，天然兼容。
	ShajieCounters map[string]int32
	// 杀劫 item_use 节点的按人进度（东海挖珍珠 / 罩护幻化点 / 掐断嫩芽）：
	//   - ShajieItemDone：当前节点已完成的作用点 key 列表（**按人**，不走队伍局共享区）。
	//     理由：主文档「珍珠按人存 + 阶段引擎按队伍局共享」并用，会让 31036 永不达成；
	//   - ShajieItemCount：当前节点已达成次数（按人）；
	//   - ShajieItemBig：挖到过「大珍珠」（按人）。评级用：挖满 3 点 → 2046 称赞，
	//     没挖满 → 2047 嘲讽，两个分支互斥且穷尽（对应 statslimit="1,1"）；
	//   - ShajieItemQuest：这些计数所属的任务 id（换节点时清零）。
	// msgpack 按字段名编码，老档缺字段读出来是零值，天然兼容。
	ShajieItemDone  []string
	ShajieItemCount int32
	ShajieItemBig   bool
	ShajieItemQuest string
	// ShajieUnderground：当前是否在土里（连根拔起：点巨型海螺入土，掘土龟视野拉出）。
	ShajieUnderground bool
	// ShajieBudCut：已掐断的嫩芽数（连根拔起，按人）。
	ShajieBudCut int32
	// ShajieBudRepaired：是否有嫩芽被蚌精修复过（31038 判定用：全程没被修复过才算达成）。
	ShajieBudRepaired bool
	// ShajieHiddenCount：已罩护的幻化点数（M004，按人）。
	ShajieHiddenCount int32
	// —— 东海 M004 / 31036 / 31037 的按人状态 ——
	// ShajiePearlCount：本局挖到的珍珠数（每颗一节点，最多 3）。
	ShajiePearlCount int32
	// ShajiePearlStartUnix：本局首次挖到珍珠的时刻（31037 的 45 秒起点）。
	ShajiePearlStartUnix int64
	// ShajiePearlFast：本局是否在窗口内完成「东海拾贝」收尾（31037 判定）。
	ShajiePearlFast bool
	// ShajieIceCrystal：冰晶持有数（M007 开战前置，按人）。
	ShajieIceCrystal int32
	// ShajieCountdownStart：M004 幻化倒计时起点（unix 秒；0 = 未启动）。
	ShajieCountdownStart int64
	// ShajieCountdownFired：本轮幻化倒计时是否已触发（避免重复刷敌对侍卫）。
	ShajieCountdownFired bool
	// ShajieRepairUnix：上次蚌精修复嫩芽的时刻（unix 秒）。
	ShajieRepairUnix int64
	// ShajieRepairKilled：本局被 ALT+A 秒杀的有形修复者，格式 "任务id|修复者key"。
	// 玲珑塔裂隙萤火用：杀掉之后本局它不再恢复符能槽（退出副本清零）。
	ShajieRepairKilled []string
	// ShajieHazardHit：本轮入土是否已被掘土龟拉出（防止同一次入土反复提示）。
	ShajieHazardHit bool
	// ShajieRewardQuest：已领取奖励实体的任务 id（防重复领冰晶）。
	ShajieRewardQuest string
}

// QuestState 是 PlayerState 的任务子状态（斩妖、序章任务链、QuestEngine 任务槽与每日/周常计数、万兽鼎任务）。
// 以匿名嵌入组合进 PlayerState，字段访问与 msgpack 顶层字段名保持不变。
type QuestState struct {
	// 任务状态（斩妖闭环）：当前任务 id + 击杀计数 + 目标数量。
	QuestID     string
	ZhanmoKills int32
	ZhanmoNeed  int32
	// —— 序章任务链（newbie_quest.go）1-10 级 ——
	// NewbieStage 当前环号（0=未激活，1-17=进行中，18=已完成）。
	// NewbieStep 当前环内子步骤下标；NewbieCount 步骤计数（杀 N 个/抓 N 条）。
	// NewbieQuizWrong 答题环节已错次数；msgpack 按字段名编码，老档零值兼容。
	NewbieStage     int32
	NewbieStep      int32
	NewbieCount     int32
	NewbieQuizWrong int32
	// NewbieKillMask count 步骤击杀位图：bit(Slot-1) = 序章动态 NPC（slot 编号）
	// 已被该玩家打死——重生场景/换线时被击杀的蛇不再刷出。msgpack 按字段名
	// 编码，老档零值兼容。2026-12-10 抓蛇改版（3 条蛇逐条打死）。
	NewbieKillMask int32
	// NewbieFightSummon 序章 M005 收服灵宠：本次随机选定的灵兽 typeid
	// （11011 刺灵 / 22011 小狐狸精）。NPC 形象、战斗形象、胜利发放三处
	// 共用同一值——玩家看到什么就收什么。msgpack 按字段名编码，老档零值兼容。
	NewbieFightSummon uint32
	// NewbieAmbushAcc 暗雷步骤（M010 忍怒捡石）在暗雷区内已累计的走动格数：
	// 走够配置阈值触发一场暗雷战斗，开战/跨步骤/跨环即清零。
	// NewbieAmbushX/Y 是上一次判定的坐标，用来算位移（两者同时为 0 表示
	// 尚未初始化，首次进入暗雷判定时直接对齐当前位置、不累计）。
	// msgpack 按字段名编码，老档零值兼容。
	NewbieAmbushAcc int32
	NewbieAmbushX   int32
	NewbieAmbushY   int32
	// —— 主线 QuestEngine 10-20 级 ——
	// ActiveQuestID 当前激活任务；CompletedQuests 已完成任务 id 集合。
	// QuestStepIndex 当前任务步骤下标；QuestProgress 条件进度
	//   （key = questID 或 questID+"__"+itemID，fight 用 questID，collect 用 questID+"__"+itemID）。
	// QuestDoneFlags 任务内已完成 step 标记
	//   （key = questID+"__"+stepIndex，value=true 表示该 step 已 done）。
	// msgpack 按字段名编码，老档缺字段读出来为 nil，Normalize 惰性建表。
	ActiveQuestID   string
	CompletedQuests map[string]bool
	QuestStepIndex  int32
	QuestProgress   map[string]int32
	QuestDoneFlags  map[string]bool
	// —— 任务槽（P0，2026-12-13，见 quest_runtime.go）——
	// Quests 是任务状态的唯一权威（支持主线/支线/日常并行）；上面五个旧字段
	// 保留读兼容，迁移后只有 ActiveQuestID 继续写（作主线镜像）。
	// QuestLog 记录任务完成时刻（unix 秒），供次数/周常判定。
	// QuestMigrated 标记已从旧字段迁移过（幂等）。
	Quests        map[string]*QuestRuntime
	QuestLog      map[string]int64
	QuestMigrated bool
	// —— 日常任务次数（P2，2026-12-13，见 quest_daily.go）——
	// DailyDate/DailyDone：按日统计每个日常任务已完成次数，跨天清零；
	// WeeklyKey/WeeklyDone：按 ISO 周（2026-W51）统计周常次数，跨周清零。
	// 与 QuestLog 的区别：QuestLog 只记最后一次完成时刻，够判「今天做没做」，
	// 不够判「今天做了几次」（日常可重复，上限来自配置 daily_limit）。
	DailyDate  string
	DailyDone  map[string]int32
	WeeklyKey  string
	WeeklyDone map[string]int32
	// DailyKillDate/DailyKills：按日统计普通战斗胜利场次（P3，2026-12-13），
	// 只给【升级推荐】的「每日历练」类清单用，跨天清零。
	DailyKillDate string
	DailyKills    int32
	// DailyTeamKillDate/DailyTeamKills：按日统计「队伍≥2 人的普通战斗胜利」，
	// 阵法修炼日常用它（原版是多人站阵，私服折算成组队作战）。
	DailyTeamKillDate string
	DailyTeamKills    int32
	// 万兽鼎常规任务（灵兽仙子 cg_wszdM001–M004）：
	// 当前阶段任务 id、本阶段击杀数、累计交付次数（供「完成 20 次」成长任务）。
	// 不复用 QuestID，斩妖与万兽鼎任务可并存；msgpack 按字段名编码，老档零值兼容。
	WanshouQuestID     string
	WanshouKills       uint32
	WanshouFinishCount uint32
}

// SummonState 是 PlayerState 的灵兽子状态（宠物兼容层、出战/修炼、炼妖草稿、灵葫、兽笼与蛋道具）。
// 以匿名嵌入组合进 PlayerState，字段访问与 msgpack 顶层字段名保持不变。
type SummonState struct {
	// 宠物列表（每项 {"typeid": 11011}），旧档只读兼容层，新逻辑以 Summons 为准
	Pets          []map[string]interface{}
	PetIcon       int32
	FightSummonID uint32
	// 万兽鼎：正在修炼的灵兽实例 id（0 = 未启用）与经验归属类型。
	// 1 获得经验 / 2 获得亲密 / 3 存储经验。由 895 写入，GrantExp 消费。
	TrainSummonID uint32
	TrainType     uint32
	// SummonTalentDraft 炼妖预览草稿（443/459 写入，463/460 确认后清空）。
	// 不落盘：玩家直接关面板时草稿随内存丢弃，与客户端「关闭不保存」的提示一致。
	SummonTalentDraft *SummonTalentDraft `msgpack:"-"`
	// GourdExp 灵葫存量：cType → 已存经验/亲密，上限 1e9。
	// 灵兽经验灵葫 RW01130 / 灵兽亲密灵葫 RW01169，Normalize 惰性初始化。
	GourdExp map[string]uint64
	// 灵兽实例（T1 起为权威数据；msgpack 无 tag，老档自动零值兼容）
	Summons []SummonInstance
	// ShoulongSkills 兽笼道具实例 id → 技能列表（base id，与 SkillLib 同形态）。
	// 兽笼融合 454 / 兽笼技能查询 456 使用；老档缺字段读出 nil，首次访问惰性生成。
	ShoulongSkills map[uint32][]string
	// ShoulongPets 兽笼道具实例 id → 绑定的“将开出的灵兽”（预览 455 与开笼 466 共用）。
	// 首次预览/开笼时随机生成并落库，保证预览即所得；开笼后清理。
	ShoulongPets map[uint32]ShoulongRoll
	// EggPets 蛋道具实例 id → 候选灵兽（单蛋 1 只 / 批量 6 只）。
	// 439/437 生成并下发 401，438 取出第 idx 只后清理。
	EggPets map[uint32][]ShoulongRoll
}

// BagState 是 PlayerState 的背包子状态（物品堆、栏位、宝石实例与锁定）。
// 以匿名嵌入组合进 PlayerState，字段访问与 msgpack 顶层字段名保持不变。
type BagState struct {
	// 物品 cType → 数量。自背包栏位模型上线后为 BagStacks 的派生值，
	// 仅保留给现有只读消费方；写入口径一律走 BagStacks。
	Items map[string]uint32
	// 客户端 item_mgr 需要的数值实例 id：cType → iItemId。
	// 365 rpc_client_item_add 必须给 iItemId/iOwner/iBag/iPos，客户端只认这一路；
	// 老档没有这两个字段，normalizeState 惰性初始化。
	// 背包栏位模型上线后指向该 cType 的第一堆（Slot 最小），不再作为分配依据。
	ItemInst   map[string]uint32
	NextItemID uint32
	// ---- 背包栏位模型（2026-12-06 第一批） ----
	// BagSize 当前格数（36/72/108/144），由 NormalizeBag 按占用格数推导并持久化。
	BagSize int32
	// BagStacks 普通可叠加物品的权威堆数据；同一 cType 允许多堆（拆分产生）。
	BagStacks []BagStack
	// ItemLocks 实例 id → 锁定类型（0 未锁 / 1 锁定），持久化，覆盖普通物品、
	// 宝石与装备实例。
	ItemLocks map[uint32]int32
	// SlotIndex 栏位（1..BagSize）→ 物品引用，登录时重建，不持久化。
	SlotIndex map[int32]BagRef `msgpack:"-"`
	// GemSlots 宝石实例 id → 栏位，持久化。
	GemSlots map[uint32]int32
	// GemItems 宝石独立实例：itemId → cType（仅 info_gem_item.gem == 1 的宝石）。
	// 宝石 iMaxAmount=1，每颗一个 item id，客户端合成面板才能在同一列表中
	// 选中三个不同 item id；矿石（gem == 0）仍走 Items 堆叠。
	// msgpack 按字段名编码，老档缺字段读出来是 nil，Normalize 惰性建表并拆分。
	GemItems map[uint32]string
	// GemAttrs 背包宝石实例 → 实例属性（属性池 key + 极品度）。与 GemItems 并行，
	// 老档缺字段读出 nil，Normalize 按哈希确定性补齐。
	GemAttrs map[uint32]GemAttr
	// GemSessions 宝石操作待确认会话（结晶/切换属性/批量结晶），只存内存。
	GemSessions map[uint32]GemSession `msgpack:"-"`
	// GemSessionSeq 会话 id 自增游标，只存内存。
	GemSessionSeq uint32 `msgpack:"-"`
	// 客户端包裹位号分配游标：登录回放后重置为已回放数量，之后只增不减。
	// 不能用 len(ItemInst) 当位号 —— 扣物会让长度回退，导致新物品覆盖旧栏位。
	ItemPosSeq uint32
}

// EquipState 是 PlayerState 的装备子状态（新版装备实例/分组/收集点亮/旧装备实例与强化数据）。
// 以匿名嵌入组合进 PlayerState，字段访问与 msgpack 顶层字段名保持不变。
type EquipState struct {
	// 新版装备（equip_version=2）：实例、装备组、当前组、收集点亮。
	// msgpack 按字段名编码，老档缺字段读出来是 nil，Normalize 惰性建表。
	EquipInstances    map[uint32]EquipInst
	NextEquipID       uint32
	EquipGroups       map[int32]map[uint32]bool
	EquipGroupNames   map[int32]string
	EquipCurrentGroup int32
	EquipCollected    map[int32]map[int32]bool
	// DurabilityInited 耐久字段是否已完成一次性初始化（新旧装备共用）。
	// 老存档没有耐久记录，实例 Last 一律是 0；首次 Normalize 按配置补满并置 true。
	// 之后 Last == 0 就代表"耐久真的耗尽"：属性失效、需要修理，不再登录补满。
	DurabilityInited bool
	// EquipCollectedByDept 按门派记录的收集点亮：setid → 门派 → 部位。
	// 新版套装同一 setid 的 12 个部位各有 3 个门派版本，装备包裹面板按门派
	// 分别统计；EquipCollected 仍是"所有门派并集"，供收集奖励与旧界面使用。
	EquipCollectedByDept map[int32]map[string]map[int32]bool
	// EquipCollectedByLevel 再叠一层「等级档」：key = setid*100 + 等级档下标
	// （equipcfg.CollectLevels 1 起），值仍是 门派 → 部位。新版套装 100002/100003
	// 覆盖 30~110 全部等级，不分档会让 70 级收一件点亮 30 级同部位。
	EquipCollectedByLevel map[int32]map[string]map[int32]bool
	// PendingEquipCollect 是本次会话待下发的 621（装备集部位点亮）通知，不持久化。
	PendingEquipCollect []EquipCollectNotice `msgpack:"-"`
	// EquipStrengthen 旧装备（GE/BE/...）的强化次数：装备 key → 次数。
	// 旧装备仍存放在 Items 聚合表中，强化次数单独保存，避免与新版实例混用。
	EquipStrengthen map[string]int32
	// EquipBoxOpened 旧宝盒（DH00xxx）已开启记录：物品实例 id → 已开启装备 key 集合。
	// 一个宝盒实例可以对同一列表中的每件装备各开启一次，拆解后删除整条记录。
	EquipBoxOpened map[uint32]map[string]bool
	// EquipProps 旧装备熔炼后的永久属性：装备 key → 属性集合。
	EquipProps map[string]EquipPropSet
	// EquipTempProps 旧装备熔炼后尚未替换的临时属性：装备 key → 属性集合。
	EquipTempProps map[string]EquipPropSet
	// LegacyEquipInstances 旧装备（GE/BE/PE/OE/BT/PT）独立实例表：实例 id → 实例。
	// 背包与穿戴共用同一实例：单形态不变量——Bag/Pos>0 ⇔ 不在任何
	// LegacyWornByGroup 组内，二者互斥。msgpack 按字段名编码，老档读出 nil，
	// Normalize 惰性建表；详见 equip_legacy_state.go。
	LegacyEquipInstances map[uint32]LegacyEquipInst
	// LegacyWornByGroup 旧装备穿戴状态：装备组 id → 该组内已穿戴的旧装备实例 id 集合。
	// 与 EquipGroups（新版装备）完全隔离，不参与 1634/1635 新版面板。
	LegacyWornByGroup map[int32]map[uint32]bool
	// EquipGemAttrs 装备实例 → 孔位（1 基）→ 已镶嵌宝石属性。
	// Holes 仍存 cType；属性单独旁挂，避免修改旧字段类型破坏 msgpack 兼容。
	EquipGemAttrs map[uint32]map[int32]GemAttr
}

// ActivityState 是 PlayerState 的活动面板与赏金足迹子状态。
// 以匿名嵌入组合进 PlayerState，字段访问与 msgpack 顶层字段名保持不变。
type ActivityState struct {
	// 活动面板每日完成次数：info_fs2_view_activity 的下标 → 当日已用次数，
	// 由各玩法完成路径（无极玄关/斩妖/装备强化/灵兽炼妖）累加，897 读取。
	// ActivityDailyDate 是上次重置日期（北京时间 YYYY-MM-DD），跨天清零。
	// msgpack 按字段名编码，老档缺字段读出来是 nil，Normalize 惰性建表。
	ActivityDaily     map[int32]int32
	ActivityDailyDate string
	// ActivitySettled 是「当日满额赏金已结算」的活动下标集合：同一活动一天只发一次，
	// 与 ActivityDaily 同一把日期键（ActivityDailyDate）跨天清空。
	// ActivitySettledDate 独立于 ActivityDailyDate，用于老档或单独改动时兜底判日。
	ActivitySettled     map[int32]bool
	ActivitySettledDate string
	// ActivityWeekDate 是周常活动（act_type_text=="周常"，如 61/62/88）的周重置键：
	// 存本周一（北京时间 YYYY-MM-DD）。周常的 ActivityDaily/ActivitySettled 跨周才清，
	// 日常仍按 ActivityDailyDate 跨天清。老档缺字段按空串处理（首登即重置）。
	ActivityWeekDate string
	// LiliangTotal/LiliangDate/LiliangToday：赏金累计与今日赏金（887 用）。
	LiliangTotal uint64
	LiliangDate  string
	LiliangToday uint64
	// LiliangClaimed 是当日已领取的赏金足迹档位（899 的 j=1..4），
	// 随 LiliangDate 跨天清空（见 NormalizeLiliang）。
	LiliangClaimed []int32
}

// EscortState 是 PlayerState 的灵隐护送/星灵任务子状态。
// 以匿名嵌入组合进 PlayerState，字段访问与 msgpack 顶层字段名保持不变。
type EscortState struct {
	// 灵隐护送（2026-12-09）：每日 2 次、四档对象、刷新/召唤、进行中任务。
	// 与 QuestID 分开存，斩妖/杀劫任务可并存；msgpack 按字段名编码，老档零值兼容。
	//   - EscortDate/EscortDone/EscortFreeRefresh：每日计数与免费刷新，跨天重置；
	//   - EscortIndex：当前选中档位（0 橙 / 1 紫 / 2 蓝 / 3 绿）；
	//   - EscortExtra：付费加开次数（本批恒 0，预留）；
	//   - EscortTaskID/EscortKind/EscortEndScene：进行中的任务与目的地场景
	//     （Kind 1=灵隐每日护送，2=星灵任务线）。
	EscortDate        string
	EscortDone        int32
	EscortIndex       int32
	EscortFreeRefresh int32
	EscortExtra       int32
	EscortTaskID      string
	EscortKind        int32
	EscortEndScene    int32
	// EscortInDest 表示已进入目的地场景、追踪已切到目的地坐标（走路阶段）。
	// EscortArrived 表示已走到目的地坐标附近、等待玩家在 474 面板点「完成」提交。
	// 到点不直接发奖励：先弹交任务对话框，玩家确认后 489 才结算。
	EscortInDest  bool
	EscortArrived bool
}

// AchieveState 是 PlayerState 的成就与统计子状态。
// 以匿名嵌入组合进 PlayerState，字段访问与 msgpack 顶层字段名保持不变。
type AchieveState struct {
	// 成就与统计（杀劫副本，权威源 info_achievement / info_statics）：
	//   - AchieveStats：stats id → 当前值。完成类（2007/2008/2009）按通关次数累加，
	//     特殊类达成时写 1（客户端按 min(值, statslimit) 显示进度）；
	//   - AchieveDone：成就 id → 达成时刻（unix 秒），516/517 的 finishtime 取这里。
	// msgpack 按字段名编码，老档缺字段读出来是 nil，Normalize 惰性建表。
	AchieveStats map[int32]int32
	AchieveDone  map[int32]int64
}

// ChengtangState 是 PlayerState 的成汤之乱每日挑战计数子状态。
// 以匿名嵌入组合进 PlayerState，字段访问与 msgpack 顶层字段名保持不变。
type ChengtangState struct {
	// 成汤之乱（妲己的妖仆）每日挑战次数：
	//   - ChengtangDailyCnt 当日已消耗次数（开战时扣，失败也算）；
	//   - ChengtangLastReset 上次重置日期（YYYY-MM-DD，补丁南时间）。
	// msgpack 按字段名编码，老档缺字段读出零值，天然兼容。
	ChengtangDailyCnt  int32
	ChengtangLastReset string
}

// XuanGuanState 是 PlayerState 的无极玄关进度子状态。
// 以匿名嵌入组合进 PlayerState，字段访问与 msgpack 顶层字段名保持不变。
type XuanGuanState struct {
	// 无极玄关进度（单人挑战玩法）：
	//   - XuanGuanLevel：当前挑战层（0=未开始，1-100）；
	//   - XuanGuanBestLevel：历史最好成绩（用于排行榜和跳层限制）；
	//   - XuanGuanDailyCnt：今日已挑战次数（每日重置）；
	//   - XuanGuanLastReset：上次重置日期（YYYY-MM-DD，用于判断是否跨天）。
	// msgpack 按字段名编码，老档缺字段读出来是零值，天然兼容。
	XuanGuanLevel     int32
	XuanGuanBestLevel int32
	XuanGuanDailyCnt  int32
	XuanGuanLastReset string
	// XuanGuanBestAt：刷新最好成绩的 Unix 秒（排行榜同层数先达成者在前；
	// 老档为 0，排序时按「最晚」处理）。
	XuanGuanBestAt int64
}

// FabaoState 是 PlayerState 的法宝子状态。
// 以匿名嵌入组合进 PlayerState，字段访问与 msgpack 顶层字段名保持不变。
type FabaoState struct {
	// 法宝实例（T1 起为权威数据；msgpack 无 tag，老档自动零值兼容）
	FightFabaoID uint32
	FabaoList    []FabaoInstance
	// FabaoGiftDone 是法宝一次性补发标记（2026-12-06）：现有账号首次登录时
	// 补发 info_fabao_config 的全部法宝后置 true；新建角色建号时直接置 true。
	// msgpack 按字段名编码，老档缺字段读出来是 false，天然兼容。
	FabaoGiftDone bool
}

// FlyState 是 PlayerState 的飞行器（坐骑）子状态。
// 以匿名嵌入组合进 PlayerState，字段访问与 msgpack 顶层字段名保持不变。
type FlyState struct {
	// 飞行器（坐骑）拥有数据：直接落档，不进背包（用户决策 B，避免 32 格挤占）。
	//   - FlyTools：已拥有的飞行器，Type 为 info_fly_item 的 cType（FX00001…）；
	//   - CurFlyTool：当前选中的飞行器 cType，空串表示未选择；
	//   - FlyGiftDone：一次性补发标记，口径同 FabaoGiftDone。
	// msgpack 按字段名编码，老档缺字段读出来是 nil/零值，Normalize 惰性初始化。
	FlyTools   []FlyTool
	CurFlyTool string
	// FlySpeed 是本次飞行在 786 里下发给客户端的移速（格/秒，13/14）。
	//
	// 飞行中客户端仍会发 37 方向序列，但位移由 fchar.get_fly_speed() 决定；服务端
	// 若按走路速度（6 格/秒）积分就会稳定落后一半以上（最快一次落后 70 格）。
	// 落地时 784 会把这份落后坐标发给客户端，客户端 do_landing 用
	// char.force_to(x,y) 硬拉角色过去，落在不可走格上就会「卡在一个坐标不能动」。
	// 0 表示未飞行。不落盘：重登/换图后一律视为未飞行。
	FlySpeed    int32 `msgpack:"-"`
	FlyGiftDone bool
}

// NeidanState 是 PlayerState 的内丹收纳子状态。
// 以匿名嵌入组合进 PlayerState，字段访问与 msgpack 顶层字段名保持不变。
type NeidanState struct {
	NeidanPack []NeidanSlot
	// NeidanCap 是内丹收纳格已开数（0 = 一格都没开启；上限 20）。
	NeidanCap int32
}

// LongyuState 是 PlayerState 的龙玉累计时间子状态。
// 以匿名嵌入组合进 PlayerState，字段访问与 msgpack 顶层字段名保持不变。
type LongyuState struct {
	LongyuTimePast  uint32
	LongyuTotalTime uint32
}

// LineupsState 是 PlayerState 的组队阵法子状态（默认阵法与各阵养成）。
// 以匿名嵌入组合进 PlayerState，字段访问与 msgpack 顶层字段名保持不变。
type LineupsState struct {
	// LineupDefault 玩家默认阵法 id（0 = 无阵法，1001..1006）；建队时作为队伍阵法，
	// 1072 改默认、339 回显队伍阵法。
	LineupDefault int32
	// Lineups 阵法 id → 等级/熟练；msgpack 按字段名编码，老档缺字段读出 nil，
	// Normalize 里的 normalizeLineup 惰性建全阵 1 级。
	Lineups map[int32]LineupState
}

// SceneState 是 PlayerState 的进图坐标子状态（对齐 characters 表 scene_id/pos_x/pos_y）。
// 以匿名嵌入组合进 PlayerState，字段访问与 msgpack 顶层字段名保持不变。
type SceneState struct {
	// 旧档缺字段零值兜底：scene=1001 / pos=(100,100)，见 normalizeState。
	SceneID int32
	PosX    int32
	PosY    int32
}

// PlayerState 对齐 fs2_emu/accounts.py 中 characters 表字段。
// 字段命名保留原 Python 命名以便 msgpack 迁移无歧义。
type PlayerState struct {
	UID      uint32
	UMS      string
	Name     string
	ServerID int32
	Icon     int32
	Level    uint32
	JIngjie  uint32
	School   int32
	HP       uint32
	HPMax    uint32
	MP       uint32
	MPMax    uint32
	Exp      uint32
	ExpNext  uint32
	Cash     uint64
	Yuanbao  uint64
	Faction  string
	Title    string
	// Attrs 存全部战斗属性：iAttack / iDefence / iSpeed / iQianghuo / iKangshui ...
	// 与 data/prop_rule 字段一一对应。
	Attrs map[string]uint64
	// 技能 id 列表（info_skill_config）
	Skills []uint32
	// 快捷栏（F1..F8）
	Shortcuts string
	// 心法（module/xinfa）：20 条心法等级 + 熟练度 + 声望 + 开关。
	// msgpack 按字段名编码，老档缺字段读出来为零值，Normalize 惰性建表。
	Xinfa XinfaState
	// 家园（洞府）：等级/经验、灵气、妖仆、建筑与计时任务。
	// msgpack 按字段名编码，老档缺字段读出来为零值，NormalizeHome 惰性初始化。
	Home HomeData
	ShajieState
	// 阵营
	Depart int32
	// 时间戳
	CreatedAt string
	LastLogin string
	FriendState
	BagState
	QuestState
	SummonState
	EquipState
	ActivityState
	EscortState
	AchieveState
	ChengtangState
	XuanGuanState
	FabaoState
	FlyState
	NeidanState
	LongyuState
	LineupsState
	SceneState
	// Mailbox 玩家邮箱（GM 邮件发放控制台）：含未领取附件的邮件列表。
	// msgpack 按字段名编码，老档缺字段读出来是 nil，EnsureMailbox 惰性初始化。
	// 随 SavePlayer 落盘，在线/离线统一；详见 mailbox.go。
	Mailbox []MailItem
}

// BagStack 普通可叠加物品的一堆；同一 cType 允许存在多堆（拆分产生）。
type BagStack struct {
	InstID uint32 // 客户端 iItemId，全局唯一
	CType  string
	Amount uint32
	Slot   int32 // 1..BagSize，0 表示尚未分配
}

// BagRef 统一栏位引用，覆盖普通物品、宝石、装备实例与旧装备实例。
type BagRef struct {
	Kind   uint8 // 0=普通堆叠 1=宝石 2=新版装备 3=旧装备
	CType  string
	InstID uint32
}

// 栏位引用类型（BagRef.Kind）。
const (
	BagRefStack       uint8 = 0
	BagRefGem         uint8 = 1
	BagRefEquip       uint8 = 2
	BagRefLegacyEquip uint8 = 3
)

// EquipPropValue 一条熔炼属性（对齐 rpc.cfg equip_attr_info_t{key,value,grow}）。
type EquipPropValue struct {
	Key   int32 // 客户端 prop_index_to_name 下标（1 基）
	Value int32 // 属性值
	Grow  int32 // 品质档（客户端用于染色）
}

// EquipPropSet 一件旧装备的熔炼属性集合。
type EquipPropSet struct {
	Fix []EquipPropValue // 固定属性（可被锁定）
	Add []string         // 附加效果文案
}

// LegacyEquipInst 一件旧装备的独立实例。
// 实例 id 与普通堆/宝石/新版装备共享同一 id 空间（客户端 iItemId 全局唯一）；
// 背包与穿戴共用同一实例：Bag/Pos>0 表示在背包，否则（均为 0）表示已穿戴。
type LegacyEquipInst struct {
	ID   uint32 // 实例 id
	Type string // 旧装备 key，如 GE11101（必命中 LegacyEquipConfigByKey）
	Bag  int32  // 背包页；穿戴中为 0
	Pos  int32  // 背包格；穿戴中为 0
	// Last 当前耐久。旧装备统一上限 legacyEquipDurabilityMax(120)，
	// 与新版 EquipInst.Last 同口径，修理/损耗共用一套算法。
	Last int32
	// Holes 宝石孔：下标 i 对应第 i+1 孔，空串表示空孔，否则存宝石 cType。
	// 孔数由 EquipGemSlotCount(该装备 key 首字母品质档 + 是否套装) 决定，
	// 与新版 EquipInst.Holes 完全同构，宝石镶嵌/摘除/属性共用同一套算法。
	Holes []string
	// Orange 镶金已用碎片数（0..LegacyOrangeCap）。旧版原版没有镶金，
	// 这里是按新版同一套规则补的能力：碎片总量按等级段+品质推算，
	// 属性取 prop_ex 第一条 × 0.3 × 碎片/总量。
	Orange int32
}

// FriendApply 是一条待答复的好友申请（对应客户端 527 的三个参数）。
// 字段全部导出，msgpack 直接按名编码；老档没有该字段读出来是 nil，安全。
type FriendApply struct {
	FromUID  uint32 // 申请者 uid（527 arg0 from_id）
	FromName string // 申请者角色名（527 arg1 from_name）
	Message  string // 验证信息（527 arg2 msg），可能为空串
	Time     int32  // 申请时间 unix 秒，用于按时间排序
}

// FriendConfig 对齐客户端 friend_data.default_config（friend_data.lua.dec:37-46）
// 与好友设置面板的保存顺序（friend_setting_panel.lua.dec:70-102）。
// 全部用 int32/string 以保持 msgpack 编码稳定，老档缺字段读出来是零值：
// Authentication=0 恰好等于客户端默认值"允许所有人加好友"。
type FriendConfig struct {
	Authentication   int32  // 0=允许所有人 1=需要验证 2=不允许被加
	NoStrangerMsg    int32  // 1=拒收陌生人消息
	OnlyFindByID     int32  // 1=只能通过 ID 查找
	AutoReplyMessage string // 非空 = 开启自动回复，内容即回复语
	NoAgentPay       int32  // 1=拒绝陌生人代付
	NoGroupInvite    int32  // 1=拒绝组队邀请
}

// SummonInstance 灵兽实例，必须用 NewSummonInstance 创建（保证扩展字段非 nil）。
// 前 34 个字段严格按 rpc.cfg class_name=summon_t（struct63）的顺序排列，
// 便于 S2C 406 打包时逐字段对齐；其后为服务端扩展字段。
type SummonInstance struct {
	// struct63 summon_t 34 字段
	SummonID   uint32 // summid 实例 id
	TypeID     uint32 // typeid 配置 id
	Pos        int32  // 栏位下标，从 1 起（基线 "pos": _k+1；客户端 insert_item(pos-1)）
	LockInfo   uint32 // lockinfo
	Name       string
	Grade      uint32 // 等级 1..120（客户端 iGrade）
	Life       uint32
	Grow       uint32 // 品质档 1..4（客户端 GROW_TO_COLOR 下标）
	Exp        uint32
	HP         uint32
	MaxHP      uint32
	MP         uint32
	MaxMP      uint32
	Att        uint32
	Spe        uint32
	Def        uint32
	QiangDi    uint32
	QiangShui  uint32
	QiangHuo   uint32
	QiangFeng  uint32
	KangDi     uint32
	KangShui   uint32
	KangHuo    uint32
	KangFeng   uint32
	TattooID   uint32 // tattooId 纹身 id
	TattooTO   uint32 // tattooTO 纹身等级
	Jingjie    uint32
	FightPoint uint32
	PhyBaoji   uint32 // phy_baoji 物理暴击
	MagicBaoji uint32 // magic_baoji 法术暴击
	Resid      uint32 // 客户端资源 id
	Qinmi      uint32 // 亲密值
	OldTypeID  uint32 // old_type_id
	Rarity     uint32 // 1 常见 / 2 稀有 / 3 珍品 / 4 连城
	Usefeather uint32 // 涅槃进度：已投入材料数（面板 411 的 use_feather_count）

	// 服务端扩展：struct66 summon_skill_t 三数组 + 内丹槽 + 资质
	Skills       []string
	SkillLib     []string
	TalentSkills []string
	Neidans      []NeidanSlot // 内丹槽

	// 资质（struct65 summon_talent_t 的 15 项）。属性由实例资质驱动：
	// Att = IniAtt + ZzAtt×(Grade-1)，其余同构。P2 的培养/洗练在此之上提升。
	ZzHP, ZzMP, ZzAtt, ZzFangyu, ZzSpe, ZzQiangfa, ZzKangfa        uint32
	IniHP, IniMP, IniAtt, IniFangyu, IniSpe, IniQiangfa, IniKangfa uint32
	Lianyao                                                        uint32
	TalentInit                                                     bool // false = 旧口径档（Grade 曾是品质档），Normalize 时迁移
	// SkillVer 是技能形态版本（旧存档缺该 key → 读出 0 → 天然当"待迁移"标记）。
	// 与 TalentInit 同型：Normalize 里独立分支判定，迁移函数内置当前版本。
	// 1 = 把 SkillLib 误写成完整 id（已推翻）；2 = 归一回「SkillLib=base、
	// Skills/TalentSkills=完整 id」的正确分工，跑过 v1 的存档靠它再迁一次。
	SkillVer uint32
}

// SummonTalentDraft 是一次炼妖算出的 14 项新资质草稿（7 慧根 + 7 资质）。
//
// 为什么要草稿：客户端确认面板（panel2/summon/summon_lianyao_confirm_panel.lua.dec:331）
// 明确提示「关闭会导致新属性无法保存」，所以 443/459 只能算、不能落库；
// 玩家点「替换」（463/460）时才把草稿写回实例，直接关面板即丢弃。
// 草稿只存内存（PlayerState.SummonTalentDraft 标了 msgpack:"-"），不落盘。
type SummonTalentDraft struct {
	SummonID                                                       uint32
	IniHP, IniMP, IniAtt, IniFangyu, IniSpe, IniQiangfa, IniKangfa uint32
	ZzHP, ZzMP, ZzAtt, ZzFangyu, ZzSpe, ZzQiangfa, ZzKangfa        uint32
	// LockAtMax 记录本次是否为高级炼妖（已满项自动锁定），仅用于日志排查。
	LockAtMax bool
}

// applyFields 只覆盖 14 项资质，不重算派生属性（Preview 用）。
func (d *SummonTalentDraft) applyFields(s *SummonInstance) {
	if d == nil || s == nil {
		return
	}
	s.IniHP, s.IniMP, s.IniAtt = d.IniHP, d.IniMP, d.IniAtt
	s.IniFangyu, s.IniSpe = d.IniFangyu, d.IniSpe
	s.IniQiangfa, s.IniKangfa = d.IniQiangfa, d.IniKangfa
	s.ZzHP, s.ZzMP, s.ZzAtt = d.ZzHP, d.ZzMP, d.ZzAtt
	s.ZzFangyu, s.ZzSpe = d.ZzFangyu, d.ZzSpe
	s.ZzQiangfa, s.ZzKangfa = d.ZzQiangfa, d.ZzKangfa
}

// ApplyTo 把草稿写回实例并重算派生属性（确认「替换」时调用）。
// 草稿与实例 id 不匹配时返回 false（防止串到另一只灵兽）。
func (d *SummonTalentDraft) ApplyTo(s *SummonInstance) bool {
	if d == nil || s == nil || d.SummonID != s.SummonID {
		return false
	}
	d.applyFields(s)
	ApplySummonGrowth(s)
	return true
}

// Preview 返回套用草稿后的副本，供 427/426/425 组包使用（不改实例）。
// 派生属性（MaxHP/Att 等）不重算：这几个包只读 14 项资质与 lianyao。
func (d *SummonTalentDraft) Preview(s *SummonInstance) SummonInstance {
	if s == nil {
		return SummonInstance{}
	}
	tmp := *s
	d.applyFields(&tmp)
	return tmp
}

// FabaoInstance 法宝实例，必须用 NewFabaoInstance 创建（保证 Props/Fazhen 非 nil）。
// Name 为法阵名（fabao_set_chant 修改）。
type FabaoInstance struct {
	FabaoID uint32 // 实例 id
	TypeID  uint32 // 配置 id
	Pos     int32  // 栏位下标
	Name    string // 法阵名
	Jingjie uint32
	Grade   uint32 // 法宝等级（温养提升，默认 1；25 级开启法阵）
	Exp     uint32 // 当前等级经验
	Fazhen  []FazhenSlot
	Props   map[int32]int32
}

// FlyTool 玩家拥有的飞行器（坐骑）。
// Time 是获得时间（unix 秒），客户端面板按它显示有效期（-1 表示不限时）。
// 不进背包、不占物品实例 id，随 PlayerState 全量落盘。
type FlyTool struct {
	Type string `json:"type"`
	Time int32  `json:"time"`
}

// FazhenSlot 法宝法阵槽：Index 为法阵下标，Props 为属性 kv。
// 必须用 NewFazhenSlot 创建，直接写 FazhenSlot{} 会得到不可写的 nil Props。
type FazhenSlot struct {
	Index int32
	Props map[int32]int32
}

// NeidanSlot 内丹实例/槽位。OwnerID=-1 表示挂在英雄身上，否则为灵兽实例 id。
// Pos 统一为客户端索引（1 起），灵兽格子数按境界派生。
type NeidanSlot struct {
	ID      uint32
	TypeID  uint32
	OwnerID int32
	Pos     int32
	Exp     uint32
	Level   uint32
	SType   string // 内丹类型
}

const (
	// NeidanMaxCap 内丹收纳格上限（客户端格子总数）。
	NeidanMaxCap int32 = 20
	// neidanMaxLevel 内丹等级上限（info_neidan_exp 只有 grade_1..grade_12）。
	neidanMaxLevel uint32 = 12
)

// neidanUsedCap 收纳区已放内丹占用的最大格位（旧档兼容：已放丹的格子视为已开）。
func neidanUsedCap(st *PlayerState) int32 {
	var max int32
	for _, s := range st.NeidanPack {
		if s.OwnerID == NeidanStorageOwnerID && s.Pos > max {
			max = s.Pos
		}
	}
	return max
}

// NeidanCapOf 返回内丹收纳格已开数：未开格就是 0（用户口径 2026-12-12：
// 孔位没开启时不凭空给格子，炼化按已开孔位数量生成）。
// 旧档已有内丹的格子一律视为已开，避免内丹落在“未开格”里被隐藏。
func NeidanCapOf(st *PlayerState) int32 {
	if st == nil {
		return 0
	}
	c := st.NeidanCap
	if c < 0 {
		c = 0
	}
	if used := neidanUsedCap(st); used > c {
		c = used
	}
	if c > NeidanMaxCap {
		c = NeidanMaxCap
	}
	return c
}

// NeidanSummonCap 灵兽内丹格数：min(5, 等级派生的境界)。
// 与客户端「第 idx 格需第 idx 境界、第 6 格暂未开放」的文案一致。
func NeidanSummonCap(s *SummonInstance) int32 {
	if s == nil {
		return 0
	}
	n := int32(SummonJingjieByGrade(s.Grade))
	if n > 5 {
		n = 5
	}
	if n < 0 {
		n = 0
	}
	return n
}

// NeidanOwnerCap 某 owner 的内丹格数：英雄走 NeidanCap，灵兽走境界派生值。
func NeidanOwnerCap(st *PlayerState, ownerID int32) int32 {
	if ownerID == -1 {
		return NeidanCapOf(st)
	}
	if st == nil {
		return 0
	}
	for i := range st.Summons {
		if int32(st.Summons[i].SummonID) == ownerID {
			return NeidanSummonCap(&st.Summons[i])
		}
	}
	return 0
}

// NeidanFreePos 返回 owner 名下第一个空槽位（1 起）；满格返回 cap+1，调用方判失败。
func NeidanFreePos(st *PlayerState, ownerID int32) int32 {
	cap := NeidanOwnerCap(st, ownerID)
	for pos := int32(1); pos <= cap; pos++ {
		taken := false
		for i := range st.NeidanPack {
			if st.NeidanPack[i].OwnerID == ownerID && st.NeidanPack[i].Pos == pos {
				taken = true
				break
			}
		}
		if !taken {
			return pos
		}
	}
	return cap + 1
}
