package fs2server

// xuanguan_service.go —— 无极玄关活动服务。
// 原先挂在 Server 上的玄关战斗/机制/结算方法迁入 XuanGuanService，通过嵌入 *Server 访问运行时。
// XuanGuanService 无自有状态，零值 Server 也可安全构造。

type XuanGuanService struct {
	*Server
}

// XuanGuan 返回无极玄关服务视图。
func (s *Server) XuanGuan() *XuanGuanService {
	return &XuanGuanService{Server: s}
}
