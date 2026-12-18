package fs2server

// npc_service.go —— s。
// NPCService 通过嵌入 *Server 访问运行时，无自有状态。

type NPCService struct {
	*Server
}

// NPC 返回对应服务视图。
func (s *Server) NPC() *NPCService {
	return &NPCService{Server: s}
}
