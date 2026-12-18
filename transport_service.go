package fs2server

// transport_service.go —— 场景传送落地标记与自动传送判断。
// TransportService 通过嵌入 *Server 访问运行时，无自有状态。

type TransportService struct {
	*Server
}

// Transport 返回对应服务视图。
func (s *Server) Transport() *TransportService {
	return &TransportService{Server: s}
}
