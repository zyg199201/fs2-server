package fs2server

// fabao_service.go —— 战斗内法宝自动施放入口。
// FabaoService 通过嵌入 *Server 访问运行时，无自有状态。

type FabaoService struct {
	*Server
}

// Fabao 返回对应服务视图。
func (s *Server) Fabao() *FabaoService {
	return &FabaoService{Server: s}
}
