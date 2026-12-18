package fs2server

// gm_service.go —— GM 控制台/审计/写路径服务。
// 原先挂在 Server 上的 GM 方法按业务域迁入 GMService，通过嵌入 *Server 访问运行时字段与方法。
// GMService 无自有状态，零值 Server 也可安全构造（按需返回轻量视图）。

type GMService struct {
	*Server
}

// GM 返回 GM 服务视图。
func (s *Server) GM() *GMService {
	return &GMService{Server: s}
}
