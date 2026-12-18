package fs2server

// activity_service.go —— 活动答题流程（答题开始、选择与题目推送）。
// ActivityService 通过嵌入 *Server 访问运行时，无自有状态。

type ActivityService struct {
	*Server
}

// Activity 返回对应服务视图。
func (s *Server) Activity() *ActivityService {
	return &ActivityService{Server: s}
}
