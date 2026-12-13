package fs2server

// quest_proto_extra.go —— 任务链缺的两个客户端展示协议（P0 Task 11）。
//
// 客户端来源：
//   - 477 rpc_client_show_reward_panel(ctx, task_id)        net/task.lua.dec
//   - 475 rpc_client_show_lyric(ctx, word, last_frame)     net/newbie.lua.dec
//
// 两者以前服务端都没发：交完任务没有奖励弹窗、剧情任务没有歌词条，
// 玩家只有一条小窗文字，体验上是「交了个寂寞」。

// BuildRewardPanel 构造 pid=477：[str task_id][i32 0]。
func BuildRewardPanel(taskID string) []byte {
	p := u32LE(477)
	p = append(p, strLE(taskID)...)
	return append(p, i32LE(0)...)
}

// BuildShowLyric 构造 pid=475：[str word][i32 last_frame]。
func BuildShowLyric(word string, lastFrame int32) []byte {
	p := u32LE(475)
	p = append(p, strLE(word)...)
	return append(p, i32LE(lastFrame)...)
}
