package fs2server

// login_service.go —— 登录与场景进入服务。
// 原先挂在 Server 上的登录、发包、重进场景、场景内角色/宠物/法宝等推送方法迁入 LoginService，
// 通过嵌入 *Server 访问运行时。LoginService 无自有状态，零值 Server 也可安全构造。

type LoginService struct {
	*Server
}

// Login 返回登录/场景服务视图。
func (s *Server) Login() *LoginService {
	return &LoginService{Server: s}
}
