package fs2server

// fly_state.go —— 飞行器（坐骑）状态写入边界。
// handler 只负责校验与回包，飞行速度/当前坐骑的赋值统一收口到这里。

// SetFlySpeed 记录当前飞行移速（0 表示未飞行），供服务端 37 方向积分使用。
func SetFlySpeed(st *PlayerState, speed int32) {
	if st == nil {
		return
	}
	st.FlySpeed = speed
}

// SetCurFlyTool 切换当前选中的飞行器 cType（调用方须先校验拥有关系）。
func SetCurFlyTool(st *PlayerState, cType string) {
	if st == nil {
		return
	}
	st.CurFlyTool = cType
}
