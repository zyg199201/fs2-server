// reissue_summon_skills 把 players 目录下所有存档里的灵兽技能按标准口径重发（v3）。
//
// 用法:
//
//	go run ./cmd/reissue_summon_skills <players目录>             # 只统计，不写盘
//	go run ./cmd/reissue_summon_skills <players目录> --apply     # 备份 .bak_reissue_* 后覆盖
//	go run ./cmd/reissue_summon_skills <players目录> --apply --force  # 连 SkillVer=3 的也重发
//
// 为什么需要离线跑一遍：v3 的触发点是登录加载存档时的 Normalize，但存量账号在
// 重启前就已经是 v2，不登录不会迁移；用户要求「现有账号内所有宠物按标准重新下发」，
// 所以用本工具一次性落地。跑之前必须先停服，否则运行中的进程会用内存态覆盖回去。
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"fs2server"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Println("用法: _tmp_reissue <players目录> [--apply]")
		return
	}
	dir := os.Args[1]
	apply, force := false, false
	for _, a := range os.Args[2:] {
		switch a {
		case "--apply":
			apply = true
		case "--force":
			force = true
		}
	}
	ents, err := os.ReadDir(dir)
	if err != nil {
		fmt.Println("读目录失败:", err)
		return
	}
	var uids []uint32
	for _, e := range ents {
		n := e.Name()
		if !strings.HasSuffix(n, ".msgpack") || strings.Contains(n, ".bak") {
			continue
		}
		if u, err := strconv.ParseUint(strings.TrimSuffix(n, ".msgpack"), 10, 32); err == nil {
			uids = append(uids, uint32(u))
		}
	}
	sort.Slice(uids, func(i, j int) bool { return uids[i] < uids[j] })
	stamp := time.Now().Format("20060102_150405")
	totalPets, changedPets, changedFiles := 0, 0, 0
	for _, u := range uids {
		path := filepath.Join(dir, fmt.Sprintf("%d.msgpack", u))
		st, err := fs2server.LoadPlayer(dir, u)
		if err != nil {
			fmt.Printf("uid=%d 加载失败: %v\n", u, err)
			continue
		}
		n := 0
		for i := range st.Summons {
			totalPets++
			if force {
				st.Summons[i].SkillVer = 0
			}
			if fs2server.ReissueSummonSkills(&st.Summons[i]) {
				n++
				changedPets++
			}
		}
		if n == 0 {
			continue
		}
		changedFiles++
		fmt.Printf("uid=%d 重发 %d 只（共 %d 只）\n", u, n, len(st.Summons))
		if apply {
			bak := path + ".bak_reissue_" + stamp
			if data, err := os.ReadFile(path); err == nil {
				if err := os.WriteFile(bak, data, 0o644); err != nil {
					fmt.Printf("uid=%d 备份失败，跳过写盘: %v\n", u, err)
					continue
				}
			}
			if err := fs2server.SavePlayer(dir, u, st); err != nil {
				fmt.Printf("uid=%d 保存失败: %v\n", u, err)
			}
		}
	}
	fmt.Printf("完成：账号 %d/%d 有改动，灵兽 %d/%d 只重发，apply=%v\n",
		changedFiles, len(uids), changedPets, totalPets, apply)
}
