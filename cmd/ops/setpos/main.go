// setpos 直接改 players/<uid>.msgpack 里的坐标（不出协议、不跑服务端）。
//
// 用途：客户端 M1 不做碰撞与边界钳制，auto-walk 会一路走到地图外（场景 1002
// 世界宽 707 格，角色能被走到 1029 格，那一带没有瓦片，画面全黑、性能数据也不
// 真实）。这个工具把角色拉回场景内。
//
// **必须在服务端停止时运行**：服务端退出时会把内存里的状态写回存档，运行中改
// 会被覆盖。
//
//	go run ./cmd/setpos players/100009.msgpack 320 209 [sceneID]
package main

import (
	"fmt"
	"os"
	"strconv"

	"fs2server"

	"github.com/vmihailenco/msgpack/v5"
)

func main() {
	if len(os.Args) < 4 {
		fmt.Println("用法: setpos <msgpack文件> <x> <y> [sceneID]")
		os.Exit(1)
	}
	path := os.Args[1]
	x, errX := strconv.Atoi(os.Args[2])
	y, errY := strconv.Atoi(os.Args[3])
	if errX != nil || errY != nil {
		fmt.Println("x/y 必须是整数")
		os.Exit(1)
	}
	scene := 0
	if len(os.Args) >= 5 {
		if v, err := strconv.Atoi(os.Args[4]); err == nil {
			scene = v
		}
	}

	data, err := os.ReadFile(path)
	if err != nil {
		fmt.Println("读文件失败:", err)
		os.Exit(1)
	}
	var p fs2server.PlayerState
	if err := msgpack.Unmarshal(data, &p); err != nil {
		fmt.Println("解包失败:", err)
		os.Exit(1)
	}

	oldX, oldY, oldScene := p.PosX, p.PosY, p.SceneID
	p.PosX = int32(x)
	p.PosY = int32(y)
	if scene > 0 {
		p.SceneID = int32(scene)
	}

	out, _ := msgpack.Marshal(p)
	if err := os.WriteFile(path, out, 0644); err != nil {
		fmt.Println("写回失败:", err)
		os.Exit(1)
	}
	fmt.Printf("UID=%d 场景 %d→%d 坐标 (%d,%d)→(%d,%d)\n",
		p.UID, oldScene, p.SceneID, oldX, oldY, p.PosX, p.PosY)
}
