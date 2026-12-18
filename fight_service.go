package fs2server

// fight_service.go —— 战斗流程服务。
// 原先挂在 Server 上的战斗流程/回合/触发器/气泡/面板/结算方法迁入 FightService，
// 通过嵌入 *Server 访问运行时。FightService 无自有状态，零值 Server 也可安全构造。

type FightService struct {
	*Server
}

// Fight 返回战斗流程服务视图。
func (s *Server) Fight() *FightService {
	return &FightService{Server: s}
}
