package main

import (
	"flag"
	"fmt"
	"log"
	"os"
	"sync"
	"time"

	loadtest "fs2server/test/loadtest"
)

// fakeloader —— 压测驱动器。
//
// 起一个假客户端，每个走完整握手 + 登录链路，然后持续 ping 到 duration 到点，
// 最后打印一份分类统计的汇总报告。
//
// 用法：
//
//	go run ./load_test/cmd/fakeloader <addr> <n> <seconds>
//	go run ./load_test/cmd/fakeloader -players=1 127.0.0.1:29800 50 30
//
//	<addr>    服务端监听地址（压测走 127.0.0.1:29800，绝不碰被占用的 19800）
//	<n>       假客户端数量
//	<seconds> 压测持续秒数（从全部客户端登录成功后起算）
//
// -players  可选：先在工作目录生成 n 份存档（uid 从 100001 起）。压测脚本 loadtest.ps1
//           通常已用 PreparePlayers 预置过；这里保留 -players=1 以便手工自检。

func main() {
	players := flag.Int("players", 0, ">0 时先在工作目录生成 n 份存档再压测（uid 从 100001 起）")
	prefix := flag.String("prefix", "lotest", "预置存档的 ums 前缀（配合 -players）")
	verbose := flag.Bool("v", false, "打印每个客户端的成败细节")
	prep := flag.Bool("prep", false, "只生成 -players 份存档就退出，不连服务端（压测脚本预置用）")
	flag.Parse()

	// -prep 模式：只生成存档，不需要 addr/n/seconds。
	if *prep {
		if *players <= 0 {
			log.Fatalf("-prep 需要 -players=N（N>0）")
		}
		work, err := os.Getwd()
		if err != nil {
			log.Fatalf("取工作目录: %v", err)
		}
		pdir, accounts, err := loadtest.PreparePlayers(work, *prefix, *players)
		if err != nil {
			log.Fatalf("预置存档失败: %v", err)
		}
		log.Printf("已预置 %d 份存档到 %s", len(accounts), pdir)
		return
	}

	args := flag.Args()
	if len(args) != 3 {
		fmt.Fprintf(os.Stderr, "用法: fakeloader <addr> <n> <seconds>\n  例: fakeloader 127.0.0.1:29800 50 30\n")
		os.Exit(2)
	}
	addr := args[0]
	var n int
	var secs int
	if _, err := fmt.Sscanf(args[1], "%d", &n); err != nil || n <= 0 {
		log.Fatalf("客户端数量 n=%q 不是正整数", args[1])
	}
	if _, err := fmt.Sscanf(args[2], "%d", &secs); err != nil || secs <= 0 {
		log.Fatalf("持续秒数 seconds=%q 不是正整数", args[2])
	}

	// 可选：预置存档（手工自检用；loadtest.ps1 通常已预置）
	if *players > 0 {
		work, err := os.Getwd()
		if err != nil {
			log.Fatalf("取工作目录: %v", err)
		}
		pdir, accounts, err := loadtest.PreparePlayers(work, *prefix, *players)
		if err != nil {
			log.Fatalf("预置存档失败: %v", err)
		}
		log.Printf("已预置 %d 份存档到 %s", len(accounts), pdir)
	}

	report := &loadtest.Report{Total: n}
	stop := make(chan struct{})
	var wg sync.WaitGroup

	start := time.Now()
	log.Printf("压测开始 addr=%s n=%d seconds=%d", addr, n, secs)

	for i := 0; i < n; i++ {
		uid := uint32(100001 + i)
		ums := fmt.Sprintf("%s%03d", *prefix, i)
		c := loadtest.NewFakeClient(i, ums, uid)
		wg.Add(1)
		go func(c *loadtest.FakeClient) {
			defer wg.Done()
			loadtest.RunMany(c, addr, time.Duration(secs)*time.Second, stop, report)
			if *verbose {
				log.Printf("客户端 %d 完成: pings=%d replies=%d lost=%d broken=%d",
					c.ID, c.Pings, c.Replies, c.Lost, c.Broken)
			}
		}(c)
	}

	// 等全部客户端跑完（各自登录 + ping 到 duration）
	wg.Wait()
	close(stop)
	elapsed := time.Since(start)

	report.Finish()
	printReport(report, elapsed)
}

// printReport 打印汇总表。任何一项拿不到数字就如实说明，不填看起来合理的值。
func printReport(r *loadtest.Report, elapsed time.Duration) {
	fmt.Println("\n===== 压测汇总 =====")
	fmt.Printf("客户端总数        : %d\n", r.Total)
	fmt.Printf("成功登录并进图    : %d\n", r.Connected)
	fmt.Printf("  连接失败        : %d\n", r.FailDial)
	fmt.Printf("  握手失败        : %d\n", r.FailHand)
	fmt.Printf("  登录失败        : %d\n", r.FailLogin)
	fmt.Printf("ping 帧发出       : %d\n", r.Pings)
	fmt.Printf("ping 应答收到     : %d\n", r.Replies)
	fmt.Printf("ping 超时         : %d\n", r.Lost)
	fmt.Printf("  ping 阶段超时客户端: %d\n", r.FailPingTO)
	fmt.Printf("中途断连          : %d\n", r.Disconnect)
	fmt.Printf("RTT P99           : %.2f ms\n", r.RTTP99Ms)
	fmt.Printf("RTT Max           : %.2f ms\n", r.RTTMaxMs)
	fmt.Printf("实际墙钟耗时      : %v\n", elapsed.Round(time.Millisecond))

	if r.Pings > 0 && elapsed.Seconds() > 0 {
		fmt.Printf("上行 ping 速率    : %.1f 帧/秒\n", float64(r.Pings)/elapsed.Seconds())
	}
	if r.Connected == 0 {
		fmt.Println("\n[警告] 没有客户端成功登录——检查服务端是否监听、端口是否对、")
		fmt.Println("       players 目录里是否有对应存档。上行速率与 RTT 不可用。")
	}
}
