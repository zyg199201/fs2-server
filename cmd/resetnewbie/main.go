package main

import (
	"fmt"
	"os"

	"github.com/vmihailenco/msgpack/v5"
	"fs2server"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Println("用法: resetnewbie <msgpack文件>")
		os.Exit(1)
	}
	path := os.Args[1]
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
	oldStage, oldStep, oldCount := p.NewbieStage, p.NewbieStep, p.NewbieCount
	p.NewbieStage = 0
	p.NewbieStep = 0
	p.NewbieCount = 0
	p.SceneID = 1001
	p.PosX = 148
	p.PosY = 210
	newData, _ := msgpack.Marshal(p)
	if err := os.WriteFile(path, newData, 0644); err != nil {
		fmt.Println("写回失败:", err)
		os.Exit(1)
	}
	fmt.Printf("UID=%d 重置序章: Stage %d→%d Step %d→%d Count %d→%d\n",
		p.UID, oldStage, p.NewbieStage, oldStep, p.NewbieStep, oldCount, p.NewbieCount)
}
