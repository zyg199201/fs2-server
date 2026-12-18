package fs2server

// summon_service.go —— 战斗内召唤兽切换/收放与禁用提示方法。
// SummonService 通过嵌入 *Server 访问运行时，无自有状态。

type SummonService struct {
	*Server
}

// Summon 返回对应服务视图。
func (s *Server) Summon() *SummonService {
	return &SummonService{Server: s}
}
