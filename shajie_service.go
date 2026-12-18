package fs2server

// shajie_service.go —— 杀劫副本服务。
// 原先挂在 Server 上的杀劫实体/桥接/入口方法迁入 ShajieService，通过嵌入 *Server 访问运行时。
// ShajieService 无自有状态，零值 Server 也可安全构造。

type ShajieService struct {
	*Server
}

// Shajie 返回杀劫副本服务视图。
func (s *Server) Shajie() *ShajieService {
	return &ShajieService{Server: s}
}
