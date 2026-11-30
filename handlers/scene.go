package handlers

import (
	"fmt"

	"fs2server"
	"fs2server/proto"
)

// handlers 是 rpc.cfg 客户端函数 → 场景/状态变更的适配层。
//
// 本文件是骨架：目前只有 scene.go 的最小 handler 形状与通用出口 Send。
// Task 14+ 会在这里接入 rpc_client_update_status / rpc_client_update_move 等
// 真正的 function_id 分发。

// SceneUpdateStatus 处理 rpc_client_update_status 类协议。
// 具体 function_id 在 Task 14 起会用到。
type SceneUpdateStatus struct{}

func (SceneUpdateStatus) Name() string { return "rpc_server_update_status" }

func (SceneUpdateStatus) Handle(a *fs2server.PlayerActor, scene *fs2server.Scene, args []interface{}) {
	if len(args) < 2 {
		return
	}
	x, _ := args[0].(int32)
	y, _ := args[1].(int32)
	scene.OnMove(a.UID, float32(x), float32(y))
}

// Send 给某个 actor 发一帧。handler 层通用出口。
// Out 满时非阻塞丢弃，避免把写压力反压到 actor goroutine。
func Send(a *fs2server.PlayerActor, cfg *proto.RpcConfig, fid int, values []interface{}) error {
	if a == nil || a.Out == nil {
		return fmt.Errorf("send: actor %T with no Out", a)
	}
	pak, err := proto.PackCall(cfg, fid, values)
	if err != nil {
		return err
	}
	select {
	case a.Out <- pak.Bytes():
	default:
		// Out 满时丢弃（避免阻塞 actor goroutine）
	}
	return nil
}
