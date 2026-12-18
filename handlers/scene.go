package handlers

import (
	"fmt"

	"fs2server"
	"fs2server/internal/protocol"
	"fs2server/internal/validate"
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
	if a == nil || scene == nil {
		return
	}
	if !guardArgCount(a, "rpc_server_update_status", args, 2, 2) {
		return
	}
	x, ok := guardInt32(a, "rpc_server_update_status", args, 0, validate.MinInt32, validate.MaxInt32)
	if !ok {
		return
	}
	y, ok := guardInt32(a, "rpc_server_update_status", args, 1, validate.MinInt32, validate.MaxInt32)
	if !ok {
		return
	}
	scene.OnMove(a.UID, float32(x), float32(y))
}

// Send 给某个 actor 发一帧。handler 层通用出口。
// Out 满时非阻塞丢弃，避免把写压力反压到 actor goroutine。
func Send(a *fs2server.PlayerActor, cfg *proto.RpcConfig, fid int, values []interface{}) (err error) {
	if a == nil || a.Out == nil {
		return fmt.Errorf("send: actor %T with no Out", a)
	}
	pak, err := proto.PackCall(cfg, fid, values)
	if err != nil {
		return err
	}
	// 走 SendOut：Out 满或 actor 已关闭时返回 false，不会 panic。
	// 这里**不再 close 业务 channel**（审查 P1-2），保留 recover 作为未来回归的
	// 第二道防线——真机 2026-12-05 曾因向已关闭 Out 发送打崩过整个服务端。
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("send: actor channel closed: %v", r)
		}
	}()
	if !a.SendOut(pak.Bytes()) {
		// Out 满时丢弃（避免阻塞 actor goroutine），与旧行为一致。
		return nil
	}
	return nil
}
