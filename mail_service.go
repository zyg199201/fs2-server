package fs2server

// mail_service.go —— 邮件投递、附件 ID、邮件推送相关方法。
// MailService 通过嵌入 *Server 访问运行时，无自有状态。

type MailService struct {
	*Server
}

// Mail 返回对应服务视图。
func (s *Server) Mail() *MailService {
	return &MailService{Server: s}
}
