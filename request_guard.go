package fs2server

import (
	gatewaypkg "fs2server/internal/gateway"
	"time"
)

// RequestGuard 返回当前玩家会话的请求守卫。
// 序号去重窗口 2 分钟；无序号高风险操作防抖 200 毫秒。
// 懒初始化：直接构造的 PlayerActor（测试/离线工具）也能安全使用。
func (a *PlayerActor) RequestGuard() *gatewaypkg.Guard {
	if a == nil {
		return nil
	}
	a.reqGuardOnce.Do(func() {
		a.reqGuard = gatewaypkg.NewGuard(2*time.Minute, 200*time.Millisecond)
	})
	return a.reqGuard
}
