// escortdebug —— 护送玩法实机验证辅助工具（临时排查用）。
//
// 用法:
//
//	go run ./cmd/escortdebug <players目录> <uid> <scene> <x> <y> [escortTaskID]
//
// 作用：把玩家存档的所在场景与坐标改到指定位置，并可预置一个进行中的护送任务，
// 让客户端登录后立刻拿到 482 追踪包（含 LookNpc 可点击链接），用于实机验证
// 「点追踪栏链接 → 客户端自动寻路」。
package main

import (
	"fmt"
	"os"
	"strconv"

	"fs2server"
)

func main() {
	if len(os.Args) < 6 {
		fmt.Println("用法: escortdebug <players目录> <uid> <scene> <x> <y> [escortTaskID]")
		return
	}
	uid64, err := strconv.ParseUint(os.Args[2], 10, 32)
	if err != nil {
		fmt.Println("uid 非法:", err)
		return
	}
	scene, _ := strconv.Atoi(os.Args[3])
	x, _ := strconv.Atoi(os.Args[4])
	y, _ := strconv.Atoi(os.Args[5])

	uid := uint32(uid64)
	dir := os.Args[1]
	st, err := fs2server.LoadPlayer(dir, uid)
	if err != nil {
		fmt.Println("加载失败:", err)
		return
	}
	st.Normalize()

	oldScene, oldX, oldY := st.SceneID, st.PosX, st.PosY
	st.SceneID = int32(scene)
	st.PosX = int32(x)
	st.PosY = int32(y)

	// 预置护送任务（可选）：任务 ID 形如 cg_hslvM001 / cg_hschengM001。
	// 目的地场景与坐标按任务档位推断，登录后服务端 restoreEscortMission 会补发 482。
	if len(os.Args) > 6 && os.Args[6] != "" {
		taskID := os.Args[6]
		st.EscortTaskID = taskID
		st.EscortKind = 1
		st.EscortIndex = 3
		st.EscortEndScene = 1001 // 绿档 → 安阳
		st.EscortInDest = false
		st.EscortArrived = false
		fmt.Printf("预置护送任务 task=%s kind=%d endScene=%d\n", taskID, st.EscortKind, st.EscortEndScene)
	}

	if err := fs2server.SavePlayer(dir, uid, st); err != nil {
		fmt.Println("保存失败:", err)
		return
	}
	fmt.Printf("uid=%d 场景 %d(%d,%d) -> %d(%d,%d)\n", uid, oldScene, oldX, oldY, scene, x, y)
	fmt.Println("已保存")
}
