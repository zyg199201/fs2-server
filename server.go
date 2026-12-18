package fs2server

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"fs2server/internal/config"
	proto "fs2server/internal/protocol"
)

// server.go —— 服务端主循环：监听 + 4 段握手状态机 + 上行分派。
//
// 唯一权威参考是 E:\封神2\fs2_emu_dev\tools\stub_login.py（8463 行），
// 它能把原版 fsrunner.exe 一路跑到战斗。握手四段逐段照抄 handle() 7477-7569：
//
//	hello        收两块 -> 回 128 字节垃圾（state1 验签必然失败，客户端 patch
//	             接管落 state=3）-> wait_verify，记 verify_deadline = now+2.0s
//	wait_verify  pop_frame 取 [4:len][payload]；pid==60 记 pending_verify，
//	             **其余 pid 全部塞进 carry**；到 deadline -> 发 chunk2 -> wait_pid2
//	wait_pid2    取一帧，**此时才建 RC4**（decode_uplink）-> established；
//	             先补发 verify_return(266) + version_return(3)，再重放 carry，
//	             最后处理当前帧
//	established  循环 pop_frame -> RC4 解密 -> 按 pid 分派
//
// 四条硬约束（stub_login.py 第 1-32 行）：
//	重要 1  必须先发 chunk2 才能把客户端从 state 3 推到 4
//	重要 2  RC4 只加密上行 payload，下行不加密；seed 恒为 0
//	重要 3  下行帧是 [4:pid][args...]，**绝不能再加 [4:len]**
//	重要 4  上行帧是 [4:len][pid][args...]，TCP 会粘包
//
// 还有一条不在文件头里的：**不要主动关连接**。handle() 的 finally
// （7575-7577）故意不 close —— 客户端会把这条连接复用进 login 阶段，
// 一旦 close，客户端 socket 触发 on_error，弹"友情提示/服务器连接失败"。
// Go 侧等价做法：handleConn 在 Read 返回错误后**不落 conn.Close()**，
// 直接 logout + return，让 GC 回收。

// Handler 是主循环分派表用的一等接口：一个 rpc fid 的处理函数。
//
// **为什么要在本包再定义一遍**：handlers 包已经有一个完全同形状的接口
// （handlers/team.go:25-27），但 handlers 反向 import 了 fs2server（拿
// World/PlayerActor），fs2server 若再 import handlers 就是循环依赖。
// 两个接口的方法集一模一样，handlers 包里 RegisterXxxHandlers 注册进去的
// 值因此天然满足这里这个接口，main.go 直接把那张表赋给 Server.Dispatch。
// **没有改 handlers/team.go**（红线：handlers/*.go 不许动）。
type Handler interface {
	Handle(a *PlayerActor, args []interface{})
}

// verifyGrace 是 wait_verify 的宽限时长。stub_login.py:62 的 VERIFY_GRACE = 2.0。
// 真实客户端在这 2 秒内把明文 verify(60) 发上来；回环测试则靠它触发 chunk2。
const verifyGrace = 2 * time.Second

// establishedIdleTimeout 是 established 阶段允许的最长静默时间。
//
// 客户端 316 心跳约 15-20 秒一次；90 秒 = 4-6 个心跳周期，足够容忍一次网络抖动，
// 又能把"进程被杀/断网但没有 FIN"的半开连接在 1 分半内回收（审查 P1-4）。
// 没有这个判定时，这类连接会永远占着 session + actor + World 注册 + 场景成员，
// 表现为在线人数虚高、别人屏幕上留下不动的人物。
const establishedIdleTimeout = 90 * time.Second

// chunk2RandBytes 是 chunk2 明文里 seed 后面的随机段长度。stub_login.py:7468 的 60。
const chunk2RandBytes = 60

// keySeed 是 RC4 seed，**恒为 0**（stub_login.py:7469 `seed = 0`）。
// 注意 seed==0 不等于"未建立"：判定依据只能是 session.rc4 是否为 nil。
const keySeed uint32 = 0

// followKey 是"队长→队员"的跟随驱动节流键。按 pair 而不是只按队长 uid，
// 因为同一队里各队员的驱动时刻不同（到位快的不必再发）。
type followKey struct {
	leader   uint32
	follower uint32
}

// Server 是全局运行时。
type Server struct {
	Cfg      *config.ServerConfig
	World    *World
	RpcCfg   *proto.RpcConfig
	Auto     *proto.AutoResponder
	Teams    *TeamManager
	Votes    *VoteManager
	Trades   *TradeManager
	Stalls   *StallManager
	Dispatch map[int]Handler
	Players  map[uint32]*PlayerState // ScanPlayers 的产物

	// gmAuditMu / gmAuditRing 是 GM 操作审计的环形缓冲（gmaudit.go），零值即可用。
	gmAuditMu   sync.Mutex
	gmAuditRing []GmAuditEntry

	// SceneTransport 是客户端跨场景传送表（info_scene_transport.lua 导出）。
	// 498 号协议 rpc_server_goto_position 的实参是本表的 1-based 索引
	// （跨场景传送点）或玩家 uid（跟随队长/跟随玩家），语义见 scene_transport.go。
	// nil = 不认识传送索引（未注入时保守回退：回 494 带自己当前坐标，不改坐标）。
	SceneTransport *SceneTransportDataFile

	// TeamPosPush 是"推送 341 队伍成员位置"的注入钩子（移动落点触发）。
	// 由 cmd/fs2server/main.go 注入为 hands.BroadcastTeamMemberPos 的包装；
	// nil = 不推（测试/未接线环境安全，不会 panic）。
	TeamPosPush func(uid uint32)

	// TeamStatePush 是"战斗中退出后推送 339/342 队伍状态"的注入钩子（S4-6）。
	// 根包不能反向 import handlers，故由 main 注入；nil = 不推，测试环境安全。
	TeamStatePush func(uid uint32)

	// FightMaxDuration 是整场战斗的最大时长（P2 兜底）：超过即强制失败收场，
	// 防止"既不发指令也不触发回合超时"的战斗永久卡住。<=0 用默认 10 分钟。
	FightMaxDuration time.Duration

	// FriendStatePush 是"好友上下线广播 541"的注入钩子。
	// 由 cmd/fs2server/main.go 注入为 handlers.BroadcastFriendState 的包装；
	// 在 spawnActor（Register 之后）与 logout（Unregister 之前）各调一次。
	// 放在 Server 侧注入是为了避免 fs2server 包反向 import handlers（循环依赖）。
	// nil = 不推（测试环境安全）。
	FriendStatePush func(st *PlayerState, online bool)

	// VoteDialogBroadcaster 是"起票后向全队弹投票窗 995"的注入钩子。
	// NPC 菜单「进入副本」起票成功后调用；根包不能反向 import handlers，
	// 由 cmd/fs2server/main.go 注入为 handlers.BroadcastPopVoteDialog 的包装。
	// nil = 不广播（测试/未接线环境安全，不会 panic）。
	VoteDialogBroadcaster func(uid uint32, difficult, rewardMethod string)

	// ShajieFightEnd 是杀劫副本战斗结算钩子（E5）。onFightEnd 按人调用；
	// 根包不能反向 import handlers，由 main 注入为 ShajieFlow.FinishRun 的包装。
	// FightResult 带胜负、保护单位是否死亡与敌方单位结算快照（成就判定数据）。
	// nil = 不结算（测试/未接线环境安全）。
	ShajieFightEnd func(uid uint32, r FightResult)

	// XuanGuanFightEnd 是无极玄关战斗结算钩子。onFightEnd 按人调用；
	// 战斗胜利后更新进度、发放奖励。nil = 不结算（测试/未接线环境安全）。
	XuanGuanFightEnd func(uid uint32, r FightResult)

	// EquipDurabilityChanged 是战斗结束扣耐久后的刷新钩子。onFightEnd 扣完调用；
	// 根包不能反向 import handlers，由 main 注入为「重发 1651 装备列表」的包装，
	// 让客户端 tips 上的耐久立刻变成新值。nil = 只改内存不推送。
	EquipDurabilityChanged func(uid uint32)

	// ShajieBossFight 是副本内点击 BOSS NPC 的开战入口（E4 流程修正）。
	// 进本后不再自动开战：玩家走到副本场景里的 BOSS NPC 点「挑战」才打当前关。
	// 返回 false 表示不是当前目标/已在战斗中，调用方给 NPC 话术反馈。
	ShajieBossFight func(uid uint32, bossName string) bool

	// ItemRewardFn 是 QuestEngine/序章引擎发物品奖励的注入钩子。
	// 根包不能反向 import handlers，由 main 注入为 handlers.GrantItem 的闭包
	// （捕获 cfg）；nil 时物品奖励静默跳过，安全兜底。
	ItemRewardFn func(actor *PlayerActor, cType string, amount uint32)

	// GrantBagItemFn 是 GM 控制台「直发背包」的注入钩子（mode=bag 的 POST /api/send）。
	// 根包不能反向 import handlers，由 main 注入：在线取 actor 调 handlers.GrantItem，
	// 离线返回错误（直发仅支持在线角色）。返回 error 表示发放失败（背包满等），
	// 会进 GM 响应的 fail 列表；nil 时 bag 模式报"未接线"错误，邮件模式不受影响。
	GrantBagItemFn func(uid uint32, cType string, amount uint32) error

	// ShajieBossHint 给副本内 BOSS NPC 的“不能挑战”提示补充当前任务信息。
	// nil = 用默认话术；由 main 注入为 ShajieFlow.BossHint 的包装。
	ShajieBossHint func(uid uint32, bossName string) string

	// ShajieStageSceneEntered 在本图 NPC 推完之后调用（进本 / 战斗回场 / 重登），
	// 由任务链阶段引擎生成当前节点的动态实体。nil = 不生成（测试安全）。
	ShajieStageSceneEntered func(uid uint32, sceneID int32)

	// ShajieStageEntityAction 是副本内动态实体的菜单动作入口（talk/fight/kill/drive）。
	// 返回 false 时 NPC 菜单给一句拒绝话术。nil = 动作不生效（测试安全）。
	ShajieStageEntityAction func(uid uint32, entityID int32, action string) bool

	// ShajieStageMove 在移动落点（37 路径推算 / 498 点地面）之后调用，
	// 供阶段引擎判定 reach 节点的区域到达。nil = 不判定（测试安全）。
	ShajieStageMove func(uid uint32, sceneID, x, y int32)

	// ShajiePlayerPos 返回玩家当前场景坐标（阶段引擎的传送点「站定复检」用）。
	// 37 移动包只在移动时发送，玩家停在传送阵上不再发包，stay_sec 等不到第二次
	// 判定；armPortalStay 延时后用这个钩子读最新坐标补跑一次。
	ShajiePlayerPos func(uid uint32) (sceneID, x, y int32, ok bool)

	// ShajieStaleSceneFix 在 spawnActor 之前修正“人在杀劫副本地图但没有副本身份”
	// 的旧档/脏档：按权威主表 ExitPos 送回城并落盘。返回 true 表示坐标已修正；
	// 必须在 World.JoinScene 之前调用，否则场景登记与存档不一致。
	// nil = 不修正（测试安全）。
	ShajieStaleSceneFix func(st *PlayerState) bool

	// ShajieLoginRestore 是登录 Pre 阶段钩子：恢复内存/任务状态并决定 stub 抑制。
	// 由 main 注入为 ShajieFlow.RestoreFromLogin 的包装；返回 true 表示
	// 已恢复任务链，sendEnterGame 跳过固定 stub 任务。nil = 不恢复（测试安全）。
	ShajieLoginRestore func(st *PlayerState) bool

	// ShajieLoginPost 是登录 Post 阶段钩子：在 300/472 之后、pushScenePlayers
	// 之前补发 648/647/649/650，或给无权威队伍/场景不一致的玩家补临时离开 NPC。
	// nil = 不补发（测试安全）。
	ShajieLoginPost func(st *PlayerState)

	// ShajieLeave 是副本内“离开副本”入口（副本执事 / 副本出口 NPC 菜单）的钩子。
	// 由 main 注入，与 658 **共用同一套决策**（副本内先暂离、暂离中再点才真退出）；
	// nil = 菜单不生效（测试环境安全）。
	ShajieLeave func(uid uint32)

	// ShajieAbandon 是 483 放弃杀劫任务（sj_*）时的钩子：真退出副本并同时离队。
	// 由 main 注入为 handlers.ShajieAbandonLeave + exitShajieCopy(a,false)；
	// 返回 false 表示退本未受理（无权威 ExitPos / 已有退本在途 / 会话异常），483 只提示不改状态。
	// nil = 视为拒绝（测试环境安全）。
	ShajieAbandon func(uid uint32) bool

	// ── GM 写路径（gmapply.go）：统一在线/离线写骨架的刷新钩子 ──────────
	// 根包不能反向 import handlers，由 main 注入；nil = 不推帧（测试环境安全）。
	// 这些钩子只在 actor goroutine 内被调用（gmApplyMsg.Apply），不要从 HTTP 调。
	//
	// GmPushAttrFn 推 100/101 属性帧（BuildIAttribute/BuildCAttribute）。
	GmPushAttrFn func(a *PlayerActor)
	// GmPushProfileFn 推档案类帧（等级/境界/技能列表/称号，login.go 的 BuildSkillList 段）。
	GmPushProfileFn func(a *PlayerActor)
	// GmPushMailFn 推邮箱（handlers.ReplayMail）。
	GmPushMailFn func(a *PlayerActor)
	// GmPushFlyFn 推飞行器（handlers.ReplayFlyTools）。
	GmPushFlyFn func(a *PlayerActor)
	// GmPushPetFn 推灵兽栏（login.go pushSummonBar 的逐只 406 推送）。
	GmPushPetFn func(a *PlayerActor)
	// GmPushSkillFn 推技能列表（BuildDepartSkillPackets / sendFightShortcut 抽的钩子）。
	GmPushSkillFn func(a *PlayerActor)
	// GmPushFabaoFn 推法宝（login.go 逐个 1099 推送）。
	GmPushFabaoFn func(a *PlayerActor)
	// GmPushHomeFn 推家园（handlers/home.go homeSend + home_scan.go homeScanSend）。
	GmPushHomeFn func(a *PlayerActor)
	// GmPushBagFn 推背包增量（365/366/367）：Add→365、Upd→366、Del→367。
	// 由 main 注入 handlers 包基于 rpc 帧构造的实现；delta 由 GmApply 在 actor 内算好。
	GmPushBagFn GmBagDeltaFn

	// gmApplyMu 守护 gmApplyBackupPath（GmApply 单请求内传递备份路径，避免改签名）。
	gmApplyMu         sync.Mutex
	gmApplyBackupPath string

	// ShajieReenter 是暂离者点杨戬「进入副本」时**直接重进**的钩子（不投票）。
	// handled=false 表示不适用（非暂离者/无有效进度锚点），调用方继续走正常起票；
	// handled=true 时 msg 是给玩家的 NPC 反馈。nil = 不重进（测试环境安全）。
	ShajieReenter func(uid uint32) (handled bool, msg string)

	// ItemReplay 登录后把 PlayerState.Items 以 365 重建到客户端 item_mgr。
	// 根包不能反向 import handlers，由 main 注入；nil = 不回放（测试安全）。
	ItemReplay func(a *PlayerActor)

	// FlyReplay 登录后主动下发 785 飞行面板（cur_tool + tools）。
	// 客户端飞行面板不读存档，只认 785；nil = 不回放（测试安全）。
	FlyReplay func(a *PlayerActor)

	// MailReplay 登录后补推玩家邮箱（逐封 mail_simple_info 727）。
	// 客户端邮箱面板不读存档、只认 727，不补推会"登录后邮箱空白"。
	// 由 main 注入为 handlers.ReplayMail 的包装；nil = 不补推（测试安全）。
	MailReplay func(a *PlayerActor)

	// ItemGrant 运行时给玩家发放一个物品并以 365/366 刷新客户端背包。
	// 根包不能反向 import handlers，由 main 注入 handlers.GrantShajieItem 的包装。
	// nil = 只改存档不发包（测试安全）。
	ItemGrant func(a *PlayerActor, cType string, amount uint32) error

	// ItemConsume 运行时扣减玩家物品并以 366/367 刷新客户端背包（护送玩法使用）。
	// 与 ItemGrant 同口径由 main 注入 handlers.ConsumeItem；nil = 直接扣存档。
	ItemConsume func(a *PlayerActor, cType string, amount uint32) error

	// SystemTip 给单个玩家发一条弹窗级系统提示（S2C 387 rpc_client_chat）。
	// 玄关发放物品时用于「获得 xxx」提醒。nil = 静默（测试安全）。
	SystemTip func(a *PlayerActor, msg string)

	// ChengtangChatTo 是成汤之乱单发聊天行钩子：登录活动提示、随机全服播报与
	// 战胜战报共用这一条下发原语（broadcastToAll 遍历在线玩家调它）。
	// 根包不能 import handlers，由 main 注入聊天广播闭包；nil 时静默跳过
	//（测试环境不接公告）。
	ChengtangChatTo func(a *PlayerActor, msg string)

	// AchievementReplay 登录后补发成就全量（517 + 522）。客户端成就面板不读存档，
	// 只认 517/516；nil = 不补发（测试安全）。
	AchievementReplay func(a *PlayerActor)

	// TeamReplay 登录后若玩家仍在队伍里，补发 339 队伍面板（含 290 成员详情）。
	// 客户端重登后 team_data 为空，不补发就"队伍信息空白、队员头像不显示"。
	// nil = 不补发（测试安全）。
	TeamReplay func(a *PlayerActor)

	// 跟随驱动（driveFollowers / TickFollow）的三张表，全部 key=队长 uid：
	//   followMoveAt — 队长最后一次移动落点时刻，用于判定"还在跑"还是"已停下"；
	//   followLast   — 该队长上次给某队员下发驱动的时刻（key 见 followKey），
	//                  移动中 900ms、停下后 400ms 内不重复下发，避免把客户端
	//                  寻路路径反复重置（真机：150ms 重发导致队员龟速追不上）。
	// 全部懒初始化（见 quest.go 的 followDue），零值可用。
	followMu     sync.Mutex
	followMoveAt map[uint32]time.Time
	followLast   map[followKey]time.Time

	// byUID 是 uid -> 连接会话的注册表（S1-1）：组队/战斗的 S2C 广播必须按
	// uid 找到 session 才能下发——World 只有 actor，握在下行连接手里的是 session。
	// byUIDMu 只保护这张表（与下方的 mu 无关），读多写少用 RWMutex。
	byUID   map[uint32]*session
	byUIDMu sync.RWMutex

	// battleReg 是"uid -> 当前战斗"的独立登记表（P2）：IsInBattle 与重复入场
	// 守卫都以它为准，不依赖 session.battle——重登后新 session 的 battle 可能
	// 还没回填，用 session 指针判会漏。注销时带 fs 校验，避免旧战斗误删新战斗。
	battleReg   map[uint32]*BattleState
	battleRegMu sync.Mutex

	// KeyPEM 是 embed/rsa_client_prikey.pem 的原始字节，
	// 握手 chunk2 用它推出的客户端公钥做 PKCS1v15 加密。
	KeyPEM []byte

	// Accounts 是宽松模式（LAX）下的账号表 ums -> *Account。
	Accounts map[string]*Account

	// DisableNPCPush 测试开关：关掉进图时的 NPC 推送，避免几百帧打乱帧序断言。
	// 生产恒为 false。
	DisableNPCPush bool

	// FinishDelay/RoundGaps 测试注入：StartFight 创建 BattleState 时带入
	//（收场演绎等待默认 4s；回合尾节奏缓冲默认 0.9s；324 等待兜底默认 8s；
	// <=0 用默认，测试注入短阈值避免真等）。
	FinishDelay  time.Duration
	TickGap      time.Duration
	DrawDoneWait time.Duration

	// logger 缺省时用标准 log（同时写 stdout 与 logs/server.log）。
	logger *log.Logger

	// sendMu 是本 server 的**下行发送锁**：它被传给本 server 的每一条
	// wireConn，因此同一 server 的所有下行 Write 全局串行。
	// 对齐 Python 参考实现的 send_lock（stub_login.py:7527 的
	// `self.send_lock = threading.Lock()`），见文件 wireConn 的说明。
	sendMu *sync.Mutex

	mu    sync.Mutex
	nextC int // 连接编号，只用于日志定位

	// posPersistMu / posPersistAt：498 客户端坐标上报的落盘节流（uid → 上次落盘时刻）。
	// 移动中上报可达数包/秒，逐包 SavePlayer 写 JSON 会放大磁盘 IO，这里按时间窗合并。
	posPersistMu sync.Mutex
	posPersistAt map[uint32]time.Time
}

// NewServer 建一个空的 Server，字段由调用方（main.go）按需填充。
func NewServer(cfg *config.ServerConfig) *Server {
	s := &Server{
		Cfg:       cfg,
		Players:   map[uint32]*PlayerState{},
		Accounts:  map[string]*Account{},
		byUID:     map[uint32]*session{},
		battleReg: map[uint32]*BattleState{},
		logger:    log.Default(),
	}
	// 玄关结算钩子默认接线：onFightEnd 只会对 FightModeXuanGuan 的战斗调用它，
	// 普通遇敌/副本战斗不会推进玄关进度。
	s.XuanGuanFightEnd = s.XuanGuan().onXuanGuanFightEnd
	return s
}

// lookupSession 按 uid 取当前连接（S1-1）；未登记/已下线返回 nil。
func (s *Server) lookupSession(uid uint32) *session {
	s.byUIDMu.RLock()
	defer s.byUIDMu.RUnlock()
	return s.byUID[uid]
}

// —— Server.Players 的并发安全访问 ——
//
// Players 是进程级共享的角色档案表（ScanPlayers 的产物）。写入发生在建号
// （NewCharacter），读取散布在登录、488 跟随、玄关排行等处。
// Go 对 concurrent map read/write 是 fatal error（无法 recover），
// 因此所有访问必须经下面三个方法，统一由 s.mu 保护。
//
// 约定：
//   - s.mu 只保护「map 结构本身」（取/放元素、遍历、长度），
//     不保护 *PlayerState 的字段——后者由各玩家自己的 actor goroutine 独占。
//   - 禁止持有 s.mu 时再调用 PlayerOf/SetPlayer/RangePlayers（会自死锁）。

// PlayerOf 取 uid 的角色档案；未登记返回 nil。
func (s *Server) PlayerOf(uid uint32) *PlayerState {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Players[uid]
}

// SetPlayer 登记/覆盖 uid 的角色档案。
func (s *Server) SetPlayer(uid uint32, st *PlayerState) {
	if s == nil || st == nil {
		return
	}
	s.mu.Lock()
	// 测试夹具/最小构造可能不初始化 Players（只给了 Cfg），这里兜一层，
	// 避免「离线发信同步内存」这类新路径在夹具里 panic。
	if s.Players == nil {
		s.Players = map[uint32]*PlayerState{}
	}
	s.Players[uid] = st
	s.mu.Unlock()
}

// RemovePlayer 从档案表摘除 uid（目前无调用方；建号失败回滚用得到）。
func (s *Server) RemovePlayer(uid uint32) {
	if s == nil {
		return
	}
	s.mu.Lock()
	delete(s.Players, uid)
	s.mu.Unlock()
}

// RangePlayers 持锁拷贝一份指针快照，锁外再回调。
// 回调里可以安全地做 IO/发包等耗时操作，不会阻塞其他玩家的登录。
func (s *Server) RangePlayers(fn func(uid uint32, st *PlayerState)) {
	if s == nil || fn == nil {
		return
	}
	s.mu.Lock()
	snapshot := make([]*PlayerState, 0, len(s.Players))
	for _, st := range s.Players {
		snapshot = append(snapshot, st)
	}
	s.mu.Unlock()
	for _, st := range snapshot {
		if st != nil {
			fn(st.UID, st)
		}
	}
}

// PlayerCount 返回档案表条目数（登录 273 计数、排障用）。
func (s *Server) PlayerCount() int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.Players)
}

// PlayerSnapshot 返回全部档案指针的拷贝（只读场景用，如玄关排行榜）。
func (s *Server) PlayerSnapshot() []*PlayerState {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*PlayerState, 0, len(s.Players))
	for _, st := range s.Players {
		if st != nil {
			out = append(out, st)
		}
	}
	return out
}

// allocUID 分配一个新的 uid（当前表内最大值 +1）并**立刻占用**该号。
//
// 只"取最大值 +1"是不够的：并发建号会各自读到同一个 max、返回同一个 uid
// （我在 TestNextUIDUnderLock 里实测 200 并发全部撞成 100003）。
// 因此这里在锁内写入一个占位项，把号先占住；调用方建好 PlayerState 后必须
// 用 SetPlayer 覆盖它。占位值为 nil 时，PlayerOf 返回 nil，与"未登记"等价，
// 现有调用点（login 的 st == nil 分支）行为不变。
func (s *Server) allocUID() uint32 {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var max uint32 = 100002 // Python 老库已有 100001/100002，新号从 100003 起
	for uid := range s.Players {
		if uid > max {
			max = uid
		}
	}
	uid := max + 1
	s.Players[uid] = nil // 占位：防止并发建号分配到同一个号
	return uid
}

// IsInBattle 判断 uid 是否正在战斗中（S1-18/19 解耦注入的 Server 能力）。
// battle 可能为 nil（未开战/已收场），判空后看 Active。
// 组队召回/归队（344/356）用它拒绝"战斗中"的双方，handlers 包经注入回调调用。
func (s *Server) IsInBattle(uid uint32) bool {
	s.battleRegMu.Lock()
	fs := s.battleReg[uid]
	s.battleRegMu.Unlock()
	if fs != nil && fs.Active && !fs.Finishing {
		return true
	}
	// 兼容手工构图/尚未登记的测试与旧路径：session 上挂着 Active 战斗也算。
	sess := s.lookupSession(uid)
	return sess != nil && sess.getBattle() != nil && sess.getBattle().Active && !sess.getBattle().Finishing
}

// registerBattle 把 uid 登记到某场战斗（StartPartyFight 成功后调用）。
func (s *Server) registerBattle(uid uint32, fs *BattleState) {
	if s == nil || uid == 0 || fs == nil {
		return
	}
	s.battleRegMu.Lock()
	if s.battleReg == nil {
		s.battleReg = map[uint32]*BattleState{}
	}
	s.battleReg[uid] = fs
	s.battleRegMu.Unlock()
}

// unregisterBattle 注销 uid 的战斗登记；带 fs 校验，旧战斗收场不会误删新战斗。
func (s *Server) unregisterBattle(uid uint32, fs *BattleState) {
	if s == nil || uid == 0 {
		return
	}
	s.battleRegMu.Lock()
	if cur := s.battleReg[uid]; fs == nil || cur == fs {
		delete(s.battleReg, uid)
	}
	s.battleRegMu.Unlock()
}

// registerSession 登记 uid 的当前连接（S1-2 在 spawnActor 末尾调用）。
// 同 uid 重复登录时覆盖：新连接才是可下行的那条。
func (s *Server) registerSession(uid uint32, sess *session) {
	if uid == 0 || sess == nil {
		return
	}
	s.byUIDMu.Lock()
	defer s.byUIDMu.Unlock()
	s.byUID[uid] = sess
}

// unregisterSession 注销 uid 的连接（S1-3 在 logout 里调用）。
// 只有"表里登记的仍是 sess"时才删除：重登录会覆盖成新连接，旧连接迟到的
// logout 若无条件删，会把新连接从表里踢掉。比较与删除在同一把锁内完成，
// 消除 owned 快照的 TOCTOU 窗口。
func (s *Server) unregisterSession(uid uint32, sess *session) {
	s.byUIDMu.Lock()
	defer s.byUIDMu.Unlock()
	if sess != nil && s.byUID[uid] != sess {
		return
	}
	delete(s.byUID, uid)
}

// Logger 返回本服务用的 logger。
func (s *Server) Logger() *log.Logger { return s.logger }

// serverID 取配置里的 server_id；Cfg 为空时退回 stub_login.py:64 的 SERVER_ID。
// 登录链路在握手阶段就可能被调用（62/63 是明文包），必须不依赖 sess。
func (s *Server) serverID(sess *session) int32 {
	if s.Cfg != nil && s.Cfg.ServerID != 0 {
		return s.Cfg.ServerID
	}
	return config.DefaultServerID
}

// Start 监听 Cfg.Addr + accept 循环，一连接一 goroutine。
// 对齐 stub_login.py:8504 main()：SO_REUSEADDR + listen(16)；端口被占直接返回错误。
func (s *Server) Start() error {
	addr := s.Cfg.Addr
	if addr == "" {
		addr = config.DefaultServerAddr
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("server: 监听 %s 失败（端口可能被占）: %w", addr, err)
	}
	return s.StartOn(l)
}

// StartOn 复用调用方已绑定的 listener 起 accept 循环（回环测试用 127.0.0.1:0 取随机端口）。
func (s *Server) StartOn(l net.Listener) error {
	s.logf("server: listening %s server_id=%d", l.Addr(), s.Cfg.ServerID)
	for {
		conn, err := l.Accept()
		if err != nil {
			s.logf("server: accept 失败: %v", err)
			continue
		}
		s.mu.Lock()
		s.nextC++
		cid := s.nextC
		s.mu.Unlock()
		go s.handleConn(cid, conn)
	}
}

// stage 是握手的 4 段状态机。
type stage int

const (
	stageHello       stage = iota // 等客户端的两块（签名块 + challenge）
	stageWaitVerify               // 已发 chunk1，等明文 verify，计时到宽限
	stageWaitPID2                 // 已发 chunk2，等第一帧（此时才建 RC4）
	stageEstablished              // 常态：每帧 RC4 解密后分派
)

func (st stage) String() string {
	switch st {
	case stageHello:
		return "hello"
	case stageWaitVerify:
		return "wait_verify"
	case stageWaitPID2:
		return "wait_pid2"
	case stageEstablished:
		return "established"
	}
	return "unknown"
}

// sendLock 返回本 server 的下行发送锁。
//
// 这里给一个懒初始化，是为了让"用字面量直接构造 Server"的旧测试代码也能安全下行
// （拿到的仍是同一把锁）。
func (s *Server) sendLock() *sync.Mutex {
	if s.sendMu == nil {
		s.mu.Lock()
		if s.sendMu == nil {
			s.sendMu = &sync.Mutex{}
		}
		m := s.sendMu
		s.mu.Unlock()
		return m
	}
	return s.sendMu
}

// wireConn 是一条连接的**下行包装器**：把 proto.EncodeChunk 与发送锁都下沉进
// 它的 Write，让"一帧下行"这件事只有一个出口。
//
// **为什么编码要下沉到 conn 包装器，而不是散在各调用点**：
// 下行帧有两条产生路径 —— 登录链路/握手的 sendPacket 直写，以及六个玩法模块的
// `a.Out <- pak.Bytes()`（handlers/*.go、scene.go、stall.go、trade.go）由
// actor.Run() 写出去。两条路径共用同一个 session，一旦有一处忘了 EncodeChunk，
// 客户端收到的就是**未编码的裸 FPacket**：下行协议硬约束是"一个 chunk 就是一个
// 完整包"（proto/wire.go 的 12 位符号流，重要 3），裸字节流解不出包，六个模块的
// 全部 S2C 帧作废。收口到 wireConn.Write 之后，两条路径必然同编码。
//
// **发送锁同理**：Python 参考实现里有 `self.send_lock = threading.Lock()`
// （stub_login.py:7527），注释原话"后台自动走动线程与主线程共用 socket"，
// 因为后台线程与握手主循环会同时写同一个 socket。Go 侧的等价物就是这里的 mu：
// 同一 server 的所有 wireConn 共用一把锁（由 Server 持有并传给每条 conn），
// 因此 actor.Run() 的 goroutine 与 handleConn 的 goroutine 不会把两帧写进同一条
// TCP 流里交错。
//
// **上行不经过它**：Read 原样代理给 inner，RC4 解密仍由 handleConn 自己做
// （重要 2：只加密上行 payload）。
type wireConn struct {
	inner net.Conn
	mu    *sync.Mutex
}

// Write 是**唯一**的下行出口：payload 先 EncodeChunk，再持锁写入 inner。
//
// 返回的 n 是**原始 payload 的长度**（不是编码后的 wire 长度），
// 调用方 `for { conn.Write(p) }` 的语义保持不变。
func (c *wireConn) Write(p []byte) (int, error) {
	wire := proto.EncodeChunk(p)
	mu := c.mu
	if mu == nil {
		mu = &sync.Mutex{}
	}
	mu.Lock()
	_, err := c.inner.Write(wire)
	mu.Unlock()
	if err != nil {
		return 0, err
	}
	return len(p), nil
}

// 其余方法原样代理给 inner。
func (c *wireConn) Read(b []byte) (int, error)         { return c.inner.Read(b) }
func (c *wireConn) Close() error                       { return c.inner.Close() }
func (c *wireConn) LocalAddr() net.Addr                { return c.inner.LocalAddr() }
func (c *wireConn) RemoteAddr() net.Addr               { return c.inner.RemoteAddr() }
func (c *wireConn) SetDeadline(t time.Time) error      { return c.inner.SetDeadline(t) }
func (c *wireConn) SetReadDeadline(t time.Time) error  { return c.inner.SetReadDeadline(t) }
func (c *wireConn) SetWriteDeadline(t time.Time) error { return c.inner.SetWriteDeadline(t) }

// 下面两个不在 net.Conn 接口里，是 TCPConn 的扩展方法。inner 通常就是 *net.TCPConn，
// 接口断言拿不到它，所以这里单声明一个 superset 接口再断言（不是 net.Conn 的断言，
// net.Conn 上没有这两个方法）。inner 不支持时返回错误，本服务从不走这条路径。
type relayConn interface {
	net.Conn
	ReadFrom(net.Addr) (int, net.Addr, error)
	WriteTo(net.Addr) (int, error)
}

func (c *wireConn) ReadFrom(r net.Addr) (int, net.Addr, error) {
	if rc, ok := c.inner.(relayConn); ok {
		return rc.ReadFrom(r)
	}
	return 0, nil, errors.New("wireConn: inner 不支持 ReadFrom")
}

func (c *wireConn) WriteTo(w net.Addr) (int, error) {
	if rc, ok := c.inner.(relayConn); ok {
		return rc.WriteTo(w)
	}
	return 0, errors.New("wireConn: inner 不支持 WriteTo")
}

// session 是一条连接的状态。字段名与 stub_login.py:7371 的 Session 一一对应。
type session struct {
	s               *Server
	conn            net.Conn
	wire            *wireConn // 下行包装器：EncodeChunk + 发送锁都在它里面
	cid             int
	buf             []byte
	stage           stage
	deadline        time.Time // wait_verify 的宽限截止
	rc4             *proto.RC4
	pendingVerify   bool // wait_verify 阶段收到过 60，等 RC4 建立后补发 266+3
	verifyUIDs      int32
	carry           [][]byte // wait_verify 阶段收到的非 verify 包
	ums             string
	actor           *PlayerActor
	menuNPC         int32   // 当前点击的 NPC 实体 id（36 记、331 用）
	menuSnapshot    NPCMenu // 仙子/四魔念的动态菜单快照（331 回查，避免跨玩家共享缓存）
	menuSnapshotNPC int32   // 快照对应的 NPC 实体 id；0 = 无
	// battle 当前战斗状态（nil 表示不在战斗中）。
	// 必须经 getBattle/setBattle 访问：收场 goroutine、定时器与连接读循环会并发
	// 读写它，直接裸读会触发 data race（H-7）。
	battleMu   sync.RWMutex
	battle     *BattleState
	lastMoveAt time.Time // 上一个 37 移动包的到达时间（坐标时间积分基准）
	// moveAccX/Y 是 37 包位移的**亚格余量**（浮点，单位格）。
	//
	// 为什么需要：客户端是任意角度移动（原版口径），37 包只带 8 向字节。
	// 如果每包把位移取整成整数格，副轴永远进不了位 —— 实测客户端沿 -8.7°
	// 走了 28 格，服务端按 45° 走成了 48 格，垂直方向差 19 格。
	// 保留小数累计，8 度方向就是「约 7 包走一格 y」，长期平均方向正确。
	moveAccX   float64
	moveAccY   float64
	logoutOnce sync.Once
	// closed 连接已关闭/已进入 logout。sendBattleTo 用它判断战斗会话表里的
	// 条目是否还是活连接，避免把帧投给已死的旧连接。
	closed atomic.Bool

	// readBuf 是每连接复用的 8KB 读缓冲（审查 P2-5：原来每次 Read 都新分配）。
	readBuf []byte
	// lastRecv 是最后一次读到字节的时刻，用于 established 阶段的空闲超时（P1-4）。
	// 客户端进程被杀/断网不会发 FIN，没有这个判定服务端会永远留着 session+actor。
	lastRecv time.Time

	// newbieSpawnConfirm 序章动态 NPC 的"客户端已收到"确认标记。
	// newbieAdvance 跨环推蛇时可能撞上战斗回城收场演绎等客户端过场，
	// AddNPC 帧会被丢弃（实测 2026-12-11 M006 蛇不显示）——此时置 false，
	// 玩家下一次移动上报（能发移动=客户端已恢复游戏状态）时补推一次。
	// 登录/进场景路径的推蛇与场景重建帧同步，必然到达，推后直接置 true。
	newbieSpawnConfirm bool

	// NPC 视野同步状态（静态场景 NPC 按玩家坐标增量 add_npc/41 del_char）。
	// 此前每次进图都全量推送（如西岐 1002 有 101 个 NPC × 4 帧 = 404 帧），
	// 客户端瞬间灌满队列导致卡顿、动画加速。只维护玩家视野内 NPC 集合。
	npcViewMu    sync.Mutex
	npcViewScene int32
	npcViewIDs   map[int32]bool
}

// getBattle 并发安全地读取当前战斗状态（nil = 不在战斗中）。
func (sess *session) getBattle() *BattleState {
	if sess == nil {
		return nil
	}
	sess.battleMu.RLock()
	defer sess.battleMu.RUnlock()
	return sess.battle
}

// setBattle 并发安全地覆盖当前战斗状态（含清空）。
func (sess *session) setBattle(fs *BattleState) {
	if sess == nil {
		return
	}
	sess.battleMu.Lock()
	sess.battle = fs
	sess.battleMu.Unlock()
}

// sendPacket 下行：payload 交给 sess.wire，由它 EncodeChunk 并持锁写入。
// **不加 [4:len] 外层长度**（重要 3）。
func (s *Server) sendPacket(sess *session, payload []byte) {
	writeDown(sess, func() (int, error) {
		return sess.wire.Write(payload)
	}, func(err error) {
		s.logf("conn %d: 写失败: %v", sess.cid, err)
	})
}

// sendRawChunk 是握手用的 sendPacket（stub_login.py:7436 send_raw_chunk 同名同义）。
func (s *Server) sendRawChunk(sess *session, payload []byte, tag string) {
	s.logf("conn %d: S->C %-20s wire=%dB", sess.cid, tag, len(proto.EncodeChunk(payload)))
	writeDown(sess, func() (int, error) {
		return sess.wire.Write(payload)
	}, func(err error) {
		s.logf("conn %d: 写 %s 失败: %v", sess.cid, tag, err)
	})
}

// writeDown 把"sess 可能为 nil / wire 可能未建"的判空收在一处，
// 然后调 fn 发帧；出错时调 onErr（nil 表示不打日志）。
func writeDown(sess *session, fn func() (int, error), onErr func(error)) {
	if sess == nil || sess.wire == nil {
		return
	}
	if _, err := fn(); err != nil && onErr != nil {
		onErr(err)
	}
}

// sendKeyChunk 发 chunk2：明文 = [u32 seed LE][60 字节随机]，用客户端公钥加密。
// 客户端用 CLIENT_PRIKEY 私钥解密后取明文前 4 字节作 RC4 seed。
// 照抄 stub_login.py:7495 的 send_key_chunk。
func (s *Server) sendKeyChunk(sess *session) error {
	chunk, err := proto.NewKeyChunk(keySeed, s.KeyPEM, chunk2RandBytes)
	if err != nil {
		return err
	}
	s.sendRawChunk(sess, chunk, "chunk2(rc4 key)")
	sess.rc4 = proto.NewRC4(keySeed)
	s.logf("conn %d: rc4 seed = 0x%08x", sess.cid, keySeed)
	return nil
}

// handleConn 是一条连接的 4 段状态机。
// **不在这里关连接**：Read 出错后只做 logout，把 socket 交给 GC（重要：不能主动 close）。
func (s *Server) handleConn(cid int, conn net.Conn) {
	sess := &session{
		s:    s,
		conn: conn,
		// 下行统一走 wireConn：EncodeChunk 与发送锁都在它的 Write 里。
		wire: &wireConn{inner: conn, mu: s.sendLock()},
		cid:  cid,
	}
	s.logf("conn %d: accepted %s", cid, conn.RemoteAddr())

	// state 0：必须先送 chunk0 = [4:len=8][8B 随机]，客户端拿它做 RSA priv_enc。
	// 照抄 handle() 7513 行。
	chunk0 := make([]byte, 12)
	binary.LittleEndian.PutUint32(chunk0, 8)
	if _, err := rand.Read(chunk0[4:]); err != nil {
		s.logf("conn %d: 生成 chunk0 随机段失败: %v", cid, err)
	}
	s.sendRawChunk(sess, chunk0, "chunk0")
	sess.stage = stageHello

	for {
		// 有缓冲就先处理：握手阶段每前进一次都会改 stage，
		// 已入 buf 的帧必须立刻消化，不能等下一次 Read。
		if len(sess.buf) > 0 {
			// 只有真正消化了数据才立刻再进状态机；半包则落到下面的 Read，
			// 否则 hello 第一块会让外层永远看不到第二块。
			if s.drain(sess) {
				continue
			}
		}
		data, err := s.readOnce(sess)
		if err != nil {
			s.logf("conn %d: 客户端断开/recv 错误: %v", cid, err)
			s.Login().logout(sess)
			return
		}
		if len(data) == 0 {
			// established 阶段的"读到空"只可能是 90s 软超时：判定为空闲连接并登出。
			if sess.stage == stageEstablished && !sess.lastRecv.IsZero() &&
				time.Since(sess.lastRecv) >= establishedIdleTimeout {
				s.logf("conn %d: 空闲超时 %v，主动登出", cid, time.Since(sess.lastRecv))
				s.Login().logout(sess)
				return
			}
			// 握手期读到空 = 宽限检查；到点就发 chunk2 转下一段。
			s.tickGrace(sess)
			continue
		}
		sess.lastRecv = time.Now()
		sess.buf = append(sess.buf, data...)
		// established 阶段的移动包 3-5 包/秒，逐包 hex 会让日志线性膨胀；
		// 只保留握手/校验阶段的逐包记录，established 以后交由业务日志与异常日志。
		if sess.stage != stageEstablished {
			s.logf("conn %d: C->S raw %dB (total %dB, stage=%s): %x",
				cid, len(data), len(sess.buf), sess.stage, data)
		}
		s.drain(sess)
	}
}

// drain 按当前 stage 消化 sess.buf，直到 buf 空或该 stage 无事可做。
// 各 do* 只在自己这一段的语义内推进（doWaitVerify 到宽限就发 chunk2 转 wait_pid2，
// doWaitPID2 取走一帧后转 established），**不越段消费** —— 下一段由外层循环再进。
//
// 返回值表示"这一轮是否真正消化了数据"。半包（例如 hello 只到第一块）必须返回
// false，外层才能再 Read 取后续字节；否则 buf 永远非空，循环会空转等不到第二块。
func (s *Server) drain(sess *session) bool {
	switch sess.stage {
	case stageHello:
		return s.doHello(sess)
	case stageWaitVerify:
		return s.doWaitVerify(sess)
	case stageWaitPID2:
		return s.doWaitPID2(sess)
	case stageEstablished:
		return s.processFrames(sess)
	}
	return false
}

// tickGrace 是"这次 Read 空手"时的宽限检查：wait_verify 到点就发 chunk2 转 wait_pid2。
// 其余阶段空读没有可推进的事，直接返回。
func (s *Server) tickGrace(sess *session) {
	if sess.stage != stageWaitVerify {
		return
	}
	if time.Now().After(sess.deadline) {
		if err := s.sendKeyChunk(sess); err != nil {
			s.logf("conn %d: chunk2 失败: %v", sess.cid, err)
			return
		}
		sess.stage = stageWaitPID2
		s.logf("conn %d: verify 宽限到期，已发 chunk2", sess.cid)
	}
}

// readOnce 做一次有超时的 Read：
//   - stageHello 用 3 秒超时（等客户端发 hello）
//   - 其余阶段用 50ms：用来"排干已有数据后检查宽限是否到期"
//     （Python 侧是 settimeout(0.35) 的短超时无限期轮询，等价做法）
//
// 返回 (数据, 错误)。err == nil 且 len(data) == 0 表示**超时**（不是断开），
// 调用方必须继续等；err != nil 才是真断开。
func (s *Server) readOnce(sess *session) ([]byte, error) {
	// established 之后不再需要 50ms 轮询：宽限/超时逻辑已由 lastRecv 的空闲判定接管
	//（见 handleConn）。这里改成**阻塞读**，空闲连接不再每秒唤醒 20 次。
	//
	// 为什么原来必须轮询：wait_verify 阶段要"读到空 → 检查宽限是否到期"。
	// 但那段只发生在握手期（几秒内），established 之后没有任何到期检查需要
	// 靠超时驱动，继续 50ms 轮询纯属空转：1000 个空闲连接 = 2 万次/秒系统调用
	//（审查 P2-5）。
	timeout := 3 * time.Second
	switch sess.stage {
	case stageHello:
		timeout = 3 * time.Second
	case stageWaitVerify, stageWaitPID2:
		timeout = 50 * time.Millisecond
	case stageEstablished:
		// 设一个较长的软超时（90s）而不是无限阻塞：这样"客户端进程被杀/断网"
		// 这类没有 FIN 的半开连接能在 90s 后被回收（审查 P1-4）。
		// 相比原来的 50ms，唤醒次数从 20 次/秒降到 1/90 秒，等于没有空转。
		timeout = establishedIdleTimeout
	}

	if timeout > 0 {
		_ = sess.conn.SetReadDeadline(time.Now().Add(timeout))
	} else {
		// 清掉之前握手阶段留下的 deadline，否则阻塞读会立刻超时。
		_ = sess.conn.SetReadDeadline(time.Time{})
	}

	// 复用每连接的 8KB 缓冲：原来每次 Read 都 make([]byte, 8192)，
	// 1000 连接 × 20 次/秒 = 160MB/s 垃圾（审查 P2-5）。
	if len(sess.readBuf) == 0 {
		sess.readBuf = make([]byte, 8192)
	}
	n, err := sess.conn.Read(sess.readBuf)
	if n > 0 {
		// 必须拷贝：调用方会把结果 append 进 sess.buf，若直接返回共享切片，
		// 下一轮 Read 会覆盖已入队的数据。
		out := make([]byte, n)
		copy(out, sess.readBuf[:n])
		return out, nil
	}
	if err == nil {
		return nil, nil
	}
	if errors.Is(err, os.ErrDeadlineExceeded) || netErrTimeout(err) {
		return nil, nil
	}
	return nil, err
}

// netErrTimeout 判定 net.Error 的超时。
func netErrTimeout(err error) bool {
	var ne net.Error
	if errors.As(err, &ne) {
		return ne.Timeout()
	}
	return false
}

// doHello 等两块收齐：两块 `[4:len][block]`，合计 8 字节头之外至少 12 字节。
// 收齐后回 128 字节垃圾（state1 验签必然失败 -> 客户端 patch 接管 -> state=3）。
// 照抄 handle() 7534-7543。返回 true 表示已经消费掉两块。
func (s *Server) doHello(sess *session) bool {
	if len(sess.buf) < 12 {
		return false
	}
	blocks, _ := parseBlocks(sess.buf)
	// 消费边界只取**前两块**（hello 恰好两块：签名块 + challenge）。不能像
	// Python 参考实现那样 sum(blocks)：客户端把两块 hello 与明文 verify(60)
	// 粘在同一个 TCP 段发上来是合法且常见的，verify 帧的 [4:len] 前缀恰好
	// 满足块格式，会被 parseBlocks 贪婪数成第三块 —— 用全量 sum 会把消费
	// 边界推过 verify 帧头，重切片后只剩几字节碎片，popFrame 读 n<4 永远
	// 返回 nil，缓冲卡死、后续上行帧全部丢失。
	if len(blocks) < 2 || 8+blocks[0]+blocks[1] > len(sess.buf) {
		return false
	}
	s.logf("conn %d: hello blocks=%v", sess.cid, blocks)
	// 只消费两块本身，尾随字节留在 buf 里交给下一段状态机（外层 drain 会立即
	// 以 wait_verify 继续）。重切片推进起点、不原地左移，与 popFrame 的
	// 别名覆写陷阱（login.go pop_frame 注释）同一惯例。
	sess.buf = sess.buf[8+blocks[0]+blocks[1]:]
	s.sendRawChunk(sess, make([]byte, 128), "chunk1(garbage)")
	sess.stage = stageWaitVerify
	sess.deadline = time.Now().Add(verifyGrace)
	return true
}

// parseBlocks 数 buf 开头的 `[4:len][block]` 序列，返回 (各块长度, 长度之和)。
// 等价于 stub_login.py:122 的 parse_blocks。
func parseBlocks(buf []byte) ([]int, int) {
	var out []int
	total := 0
	pos := 0
	for pos+4 <= len(buf) {
		n := int(binary.LittleEndian.Uint32(buf[pos:]))
		if n > 4096 || pos+4+n > len(buf) {
			break
		}
		out = append(out, n)
		total += n
		pos += 4 + n
	}
	return out, total
}

// doWaitVerify 排干现有帧：pid==60 记 pending_verify，**其余 pid 全部塞进 carry**。
// 到宽限就发 chunk2 并转 wait_pid2。照抄 handle() 7546-7562。
// 返回 true 表示取走了完整帧，或宽限已推进到 wait_pid2。
func (s *Server) doWaitVerify(sess *session) bool {
	progress := false
	for {
		payload := popFrame(&sess.buf)
		if payload == nil {
			break
		}
		progress = true
		pid := uint32(binary.LittleEndian.Uint32(payload))
		s.logf("conn %d: wait_verify 帧 pid=%d len=%d", sess.cid, pid, len(payload))
		s.handleInbound(sess, pid, payload)
	}
	if time.Now().After(sess.deadline) {
		if err := s.sendKeyChunk(sess); err != nil {
			s.logf("conn %d: chunk2 失败: %v", sess.cid, err)
			return progress
		}
		sess.stage = stageWaitPID2
		s.logf("conn %d: verify 宽限到期，已发 chunk2", sess.cid)
		return true
	}
	return progress
}

// doWaitPID2 取一帧，**此时才建 RC4**，然后进 established。
// 照抄 handle() 7565-7584：补发 266+3 -> 重放 carry -> 处理当前帧。
func (s *Server) doWaitPID2(sess *session) bool {
	payload := popFrame(&sess.buf)
	if payload == nil {
		return false
	}
	dec := proto.UplinkDecrypt(sess.rc4, payload)
	pid := uint32(binary.LittleEndian.Uint32(dec))
	sess.stage = stageEstablished
	s.logf("conn %d: *** RC4 已建立，首帧 pid=%d len=%d", sess.cid, pid, len(dec))

	if sess.pendingVerify {
		s.sendPacket(sess, BuildVerifyReturn(s.Cfg.ServerID, sess.verifyUIDs, 0, ""))
		s.sendPacket(sess, BuildVersionReturn(0, "UTF-8"))
		sess.pendingVerify = false
	}
	for _, p := range sess.carry {
		pid2 := uint32(binary.LittleEndian.Uint32(p))
		s.handleRPC(sess, pid2, p)
	}
	sess.carry = nil
	s.handleRPC(sess, pid, dec)
	return true
}

// processFrames established 常态：循环取帧 -> RC4 解密 -> 分派。
// 照抄 handle() 7587-7597。返回 true 表示取走过至少一帧。
func (s *Server) processFrames(sess *session) bool {
	progress := false
	for {
		payload := popFrame(&sess.buf)
		if payload == nil {
			break
		}
		progress = true
		dec := proto.UplinkDecrypt(sess.rc4, payload)
		pid := uint32(binary.LittleEndian.Uint32(dec))
		// 同上：established 阶段不逐包打印 hex，只在握手/校验阶段记录。
		if sess.stage != stageEstablished {
			s.logf("conn %d: packet pid=%d len=%d: %x", sess.cid, pid, len(dec), dec)
		}
		s.handleRPC(sess, pid, dec)
	}
	return progress
}

// handleInbound 是 wait_verify 阶段的逐帧处理：
// pid==60 记 pending_verify，其余进 carry（此时 RC4 未建立，全部是明文）。
func (s *Server) handleInbound(sess *session, pid uint32, payload []byte) {
	if pid == uint32(pidVerify) {
		ums, pos := readStrLE(payload, 4)
		pwd, pos := readStrLE(payload, pos)
		utype := readI32(payload, pos)
		s.Login().ensureAccount(sess, ums, pwd, utype)
		sess.verifyUIDs = int32(len(s.Login().UIDsForUMS(sess.ums)))
		sess.pendingVerify = true
		return
	}
	s.logf("conn %d: carry pid=%d 进 established", sess.cid, pid)
	sess.carry = append(sess.carry, payload)
}

// handleRPC 是一个已解密的 pid+payload 的分派入口。
//
// 优先级（照 stub_login.py:8494 handle_rpc 的 else 语义）：
//  1. 登录链路 8 条 pid（2/60/62/63/64/66/71/80）——应答是手拼帧
//  2. 没有 actor（RC4 建立前的 62/63 明文包）-> 兜底应答
//  3. actor.Dispatch 命中 -> 投递进 actor goroutine（在 actor 自己的 goroutine 里跑，
//     避免跨 goroutine 读别人的 State）
//  4. 都没有 -> 兜底零值应答（有同名 rpc_client_* 才发）
//  5. 连兜底都没有 -> 打日志、**不回包**
func (s *Server) handleRPC(sess *session, pid uint32, dec []byte) {
	if sess == nil || len(dec) < 4 {
		return
	}
	pid = uint32(binary.LittleEndian.Uint32(dec))
	if s.Login().handleLogin(sess, pid, dec) {
		return
	}
	// 316 rpc_server_timeframe 是客户端单向心跳，任何阶段都不能回包：
	// 回零值会让客户端再发 297，297 又触发 316，形成无限循环（Python 基线
	// stub_login.py:8734 "no reply by design"）。真机曾刷出 38 万次把 UI 拖死。
	if pid == 316 {
		return
	}

	// 登录链路之外才有 actor；没登录就没有 Dispatch（62/63 在 carry 重放时已带 actor）
	if sess.actor == nil {
		if s.Auto != nil {
			if pkt, ok := s.Auto.BuildEmptyForServer(int(pid)); ok {
				s.sendPacket(sess, pkt)
				return
			}
		}
		s.logf("conn %d: 未登录帧 pid=%d（无 actor）", sess.cid, pid)
		return
	}
	// 注意：**不要**在这里排空 actor.Out。Out 现在只有一个消费者 —— actor.Run()，
	// 它把帧经 a.Conn（即 wireConn）写出。曾经这里还有一个 flushOut 消费者，
	// 与 Run() 抢同一个 channel（竞态取帧），且它对取到的帧重新 EncodeChunk，
	// 而 Run() 原样写裸字节：两条路必有一路发出未编码的 FPacket。
	h := s.Dispatch[int(pid)]
	if h != nil {
		pak, err := proto.ParseFPacket(dec)
		if err != nil {
			s.logf("conn %d: parse pid=%d 失败: %v", sess.cid, pid, err)
			return
		}
		args, err := proto.UnpackCall(s.RpcCfg, int(pid), pak)
		if err != nil {
			s.logf("conn %d: unpack pid=%d 失败: %v", sess.cid, pid, err)
			return
		}
		m := DispatchMsg{H: h, Args: args}
		if !sess.actor.Send(m) {
			s.logf("conn %d: actor In 满或已关闭，丢 pid=%d", sess.cid, pid)
		}
		return
	}

	if s.Auto != nil {
		// 316 rpc_server_timeframe 是客户端**单向心跳**，必须静默丢弃。
		// 回包（哪怕零值）会让客户端再发 297 rpc_client_timeframe，客户端收到
		// 297 又调 316 → 316→297→316 死循环（Python 基线 stub_login.py:8734
		// 明确 "no reply by design"）。真机代价：38 万次 316 把 UI 逻辑拖死，
		// 主界面宠物头像点不开（2026-12-03 用户报告）。
		if pid == 316 {
			return
		}
		if pkt, ok := s.Auto.BuildEmptyForServer(int(pid)); ok {
			s.sendPacket(sess, pkt)
			s.logf("conn %d: pid=%d 兜底零值应答", sess.cid, pid)
			return
		}
	}
	s.logf("conn %d: unhandled pid=%d (no client counterpart)", sess.cid, pid)
}

// DispatchMsg 把一次 handler 调用包成 Msg，投递进 actor 的 In。
// 这样 handler 跑在**该玩家自己的 goroutine** 里，可以安全读/写 State，
// 不必额外加锁（见 actor.go 文件头的约定）。
type DispatchMsg struct {
	H    Handler
	Args []interface{}
}

func (m DispatchMsg) Apply(st *PlayerState, a *PlayerActor) {
	if m.H == nil || a == nil {
		return
	}
	// Args 是 proto.UnpackCall 的**扁平产出**（args[0]=第 2 个声明参 …），
	// 必须原样透传。历史 bug：这里曾写成 `args, _ = m.Args[0].([]interface{})`，
	// 即"把首参当切片再解一层"——于是所有首参不是数组的 handler 全部收到 nil：
	// 348 建队静默丢弃、360 队伍列表恒空（真机现象）、393 聊天等同类全哑。
	// 单测都是直接调 Handle(args) 所以照不出这个洞，只能靠线帧级回归守。
	m.H.Handle(a, m.Args)
	a.FlushEquipCollectNotices()
}

func (s *Server) logf(format string, args ...interface{}) {
	if s.logger != nil {
		s.logger.Printf(format, args...)
	}
}
