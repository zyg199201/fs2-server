package fs2server

// quest_service.go —— 任务系统服务。
// 原先挂在 Server 上的任务/追踪/任务 NPC/移动回调等方法按业务域迁入 QuestService，通过嵌入 *Server 访问运行时。
// QuestService 无自有状态，零值 Server 也可安全构造。

type QuestService struct {
	*Server
}

// Quest 返回任务服务视图。
func (s *Server) Quest() *QuestService {
	return &QuestService{Server: s}
}
