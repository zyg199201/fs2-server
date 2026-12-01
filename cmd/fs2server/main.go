package main

import (
	"errors"
	"flag"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"

	"fs2server"
	"fs2server/handlers"
	"fs2server/proto"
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
	// -addr 覆盖监听地址（压测用）。默认空串 = 不覆盖，行为与改动前一致。
	addrFlag := flag.String("addr", "", "覆盖监听地址（压测用，默认读 server.ini 的 addr）")
	flag.Parse()

	// 1) 配置：不存在则自动生成默认值（计划文档 §7 的"首次启动自动生成"）。
	//    注意必须用 errors.Is 解包：LoadConfig 里 fmt.Errorf 的 %w 包着 *fs.PathError，
	//    os.IsNotExist 不解包 %w，以前这里永远判不中，首次启动必 fatal。
	cfg, err := fs2server.LoadConfig(iniPath)
	if errors.Is(err, fs.ErrNotExist) {
		cfg = fs2server.DefaultConfig()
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
	//    所以这里走 fs2server.EmbeddedFS() 拿同一个 embedAll。
	embedded := fs2server.EmbeddedFS()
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
	forbids := fs2server.LoadForbidFilter()

	// 3) 角色存档（首次启动目录为空是正常的）
	players, err := fs2server.ScanPlayers(cfg.PlayersDir)
	if err != nil {
		log.Fatalf("扫 %s: %v", cfg.PlayersDir, err)
	}
	logger.Printf("players: %d 个存档", len(players))

	// 3b) 宽松模式账号表在 srv 建好后由 srv.LoadAccounts() 载入（见下）。

	// 4) 运行时容器：World + 四个 manager
	world := fs2server.NewWorld()
	teams := fs2server.NewTeamManager(world, cfg)
	votes := fs2server.NewVoteManager(world, cfg)
	trades := fs2server.NewTradeManager(world, cfg)
	stalls := fs2server.NewStallManager(world)

	// 5) 六个玩法模块挂进同一张 dispatch 表。
	//    RegisterTradeHandlers 内部会连带注册摆摊与交易行（handlers/trade.go:305
	//    调 registerStallHandlers），所以不用单独再挂 Stalls。
	dispatch := map[int]handlers.Handler{}
	handlers.RegisterTeamHandlers(dispatch, rpcCfg, teams)
	handlers.RegisterVoteHandlers(dispatch, rpcCfg, votes, teams)
	handlers.RegisterChatHandlers(dispatch, rpcCfg, &handlers.ChatService{
		World:   world,
		Cfg:     rpcCfg,
		Forbids: forbids,
	})
	handlers.RegisterFriendHandlers(dispatch, &handlers.FriendService{
		World: world,
		Cfg:   rpcCfg,
	})
	handlers.RegisterTradeHandlers(dispatch, rpcCfg, &handlers.TradeService{
		World: world,
		Cfg:   rpcCfg,
		TM:    trades,
		SM:    stalls,
	})
	handlers.RegisterFightHandlers(dispatch, rpcCfg, &fs2server.FightState{
		Participants: map[uint32]*fs2server.FightMember{},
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
	logger.Printf("dispatch: %d 个 handler 已注册", len(dispatch))

	// 客户端 RSA 私钥（握手 chunk2 要用它推出的公钥加密）
	srvKey, err := fs.ReadFile(embedded, "embed/rsa_client_prikey.pem")
	if err != nil {
		log.Fatalf("读 embed/rsa_client_prikey.pem: %v", err)
	}

	// 6) 起服务
	srv := fs2server.NewServer(cfg)
	srv.Logger().SetOutput(logger.Writer())
	srv.World = world
	srv.RpcCfg = rpcCfg
	srv.Auto = proto.NewAutoResponder(rpcCfg)
	srv.Teams = teams
	srv.Votes = votes
	srv.Trades = trades
	srv.Stalls = stalls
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
	if err := srv.Start(); err != nil {
		log.Fatalf("server: %v", err)
	}
}
