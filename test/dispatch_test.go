package test

import (
	"testing"

	"fs2server"
)

// argProbe 记录 handler 实际收到的实参个数与内容，用于线帧级回归断言。
type argProbe struct {
	got []interface{}
}

func (p *argProbe) Handle(a *fs2server.PlayerActor, args []interface{}) { p.got = args }

// TestDispatchMsgPassesArgsThrough 守卫 DispatchMsg.Apply 的实参透传口径。
//
// 历史 bug（server.go 原实现）：`args, _ = m.Args[0].([]interface{})`
// 把 UnpackCall 的**扁平**产出当成"首元素是切片"再解一层 → 首参不是数组的
// handler 一律收到 nil。真机后果：348 create_team_with_info 静默丢弃（建队不落库）、
// 360 team_fetch_page 恒回空列表（看不到队伍、无法申请入队）。
// 这条用例走的是 Apply（真实分发路径），而不是直接调 Handle——
// 现有组队单测全部直接调用 Handle，所以一直照不出这个洞。
func TestDispatchMsgPassesArgsThrough(t *testing.T) {
	p := &argProbe{}
	m := fs2server.DispatchMsg{H: p, Args: []interface{}{int32(3), int32(0)}}
	st := &fs2server.PlayerState{UID: 7}
	a := actorOf(7, "probe")
	m.Apply(st, a)

	if len(p.got) != 2 {
		t.Fatalf("Apply 透传实参个数=%d want 2（原 bug 会得到 0）", len(p.got))
	}
	if p.got[0] != int32(3) || p.got[1] != int32(0) {
		t.Fatalf("Apply 透传实参=%v want [3 0]", p.got)
	}
}
