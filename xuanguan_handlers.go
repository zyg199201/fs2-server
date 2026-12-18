package fs2server

import (
	dungeoncfg "fs2server/internal/dungeon"
	"log"
)

// xuanguan_handlers.go —— 无极玄关协议处理器。
//
// 协议列表（客户端 task.lua.dec / ranking.lua.dec 为准）：
//   - 1120 rpc_server_start_challenge: 开始挑战
//   - 1117 rpc_server_pop_skip_panel: 请求跳层面板（服务端回 1116）
//   - 1119 rpc_server_skip_challenge_levels: 执行跳层（ctx,min_level,max_level）
//   - 1118 rpc_server_rank_user_challenge_page: 排行榜请求（ctx,version,jingjie,page）
//   - 1116 rpc_client_skip_challenge_levels: 跳层范围与单价（min,max,yuanbao_level）
//   - 1114 rpc_client_rank_user_challenge_page: 排行榜数据（rankinfo_t[]）

// xuanGuanIntArg 把 rpc 解码出的数字参数统一成 int32。
func xuanGuanIntArg(args []interface{}, i int) (int32, bool) {
	if i < 0 || i >= len(args) {
		return 0, false
	}
	switch v := args[i].(type) {
	case int32:
		return v, true
	case int64:
		return int32(v), true
	case uint32:
		return int32(v), true
	case float64:
		return int32(v), true
	}
	return 0, false
}

// BuildSkipChallengeLevels 构造 1116：可跳层范围与每层元宝单价。
// 客户端按 (max-min+1)*yuanbao_level 展示所需元宝。
func BuildSkipChallengeLevels(minLevel, maxLevel, yuanbaoLevel int32) []byte {
	p := u32LE(1116)
	p = append(p, i32LE(minLevel)...)
	p = append(p, i32LE(maxLevel)...)
	p = append(p, i32LE(yuanbaoLevel)...)
	return p
}

// BuildRankUserChallengePage 构造 1114：版本/境界/页码/总页数 + rankinfo_t[]。
// rankinfo_t 字段顺序：uid, rank, name, level, mod_rank, school。
func BuildRankUserChallengePage(version, jingjie, page, totalPage int32, ranks []XuanGuanRankInfo) []byte {
	p := u32LE(1114)
	p = append(p, i32LE(version)...)
	p = append(p, i32LE(jingjie)...)
	p = append(p, i32LE(page)...)
	p = append(p, i32LE(totalPage)...)
	p = append(p, u32LE(uint32(len(ranks)))...)
	for _, r := range ranks {
		p = append(p, i32LE(int32(r.UID))...)
		p = append(p, i32LE(r.Rank)...)
		p = append(p, strLE(r.Name)...)
		p = append(p, i32LE(r.Level)...)
		p = append(p, i32LE(r.ModRank)...)
		p = append(p, i32LE(r.School)...)
	}
	return p
}

// XuanGuanStartChallenge 1120 开始挑战处理器
type XuanGuanStartChallenge struct {
	Server *Server
}

// Handle 处理开始挑战请求
func (h XuanGuanStartChallenge) Handle(a *PlayerActor, args []interface{}) {
	if h.Server == nil || a == nil {
		return
	}
	sess := h.Server.lookupSession(a.UID)
	if sess == nil {
		return
	}
	h.Server.XuanGuan().startXuanGuanFight(sess)
}

// XuanGuanPopSkipPanel 1117 请求跳层面板处理器
type XuanGuanPopSkipPanel struct {
	Server *Server
}

// Handle 处理跳层面板请求：回 1116 可跳范围与单价。
func (h XuanGuanPopSkipPanel) Handle(a *PlayerActor, args []interface{}) {
	if h.Server == nil || a == nil {
		return
	}
	sess := h.Server.lookupSession(a.UID)
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}
	st := sess.actor.State

	cfg := dungeoncfg.LoadXuanGuanConfig()
	if cfg == nil {
		return
	}

	// 可跳到的最大层：历史最好成绩；最好成绩不高于当前层时保底给当前这一层。
	maxSkipLevelNow := maxSkipLevel(st)
	minSkipLevel := st.XuanGuanLevel + 1
	if maxSkipLevelNow <= st.XuanGuanLevel {
		h.Server.sendPacket(sess, BuildNPCTalk(31009, "无极", "挑战宗师", "暂无可跳的关卡。"))
		return
	}

	log.Printf("xuanguan: uid=%d 请求跳层（%d-%d，单价%d元宝）",
		a.UID, minSkipLevel, maxSkipLevelNow, cfg.SkipCost.YuanbaoPerLevel)
	h.Server.sendPacket(sess, BuildSkipChallengeLevels(minSkipLevel, maxSkipLevelNow, cfg.SkipCost.YuanbaoPerLevel))
}

// XuanGuanSkipLevels 1119 执行跳层处理器
type XuanGuanSkipLevels struct {
	Server *Server
}

// Handle 处理跳层请求：参数 (min_level, max_level)，以 max_level 为目标层。
func (h XuanGuanSkipLevels) Handle(a *PlayerActor, args []interface{}) {
	if h.Server == nil || a == nil {
		return
	}
	sess := h.Server.lookupSession(a.UID)
	if sess == nil || sess.actor == nil || sess.actor.State == nil {
		return
	}

	minLevel, okMin := xuanGuanIntArg(args, 0)
	maxLevel, okMax := xuanGuanIntArg(args, 1)
	if !okMin || !okMax || maxLevel <= 0 {
		log.Printf("xuanguan: uid=%d 跳层参数非法 args=%v", a.UID, args)
		return
	}
	// min_level 只用于客户端展示；服务端以角色当前层为权威，防止伪造最低层。
	if minLevel > sess.actor.State.XuanGuanLevel+1 {
		log.Printf("xuanguan: uid=%d 跳层 min_level=%d 与当前层不匹配，按当前层处理", a.UID, minLevel)
	}

	if err := doSkipLevel(sess, maxLevel); err != nil {
		h.Server.sendPacket(sess, BuildNPCTalk(31009, "无极", "挑战宗师", err.Error()))
		return
	}
	// 跳层成功：刷新挑战面板（层数/奖励预览均已变化）。
	h.Server.XuanGuan().sendXuanGuanPanel(sess)
}

// XuanGuanRankPage 1118 排行榜请求处理器
type XuanGuanRankPage struct {
	Server *Server
}

// Handle 处理排行榜请求：参数顺序与客户端一致 (version, jingjie, page)。
func (h XuanGuanRankPage) Handle(a *PlayerActor, args []interface{}) {
	if h.Server == nil || a == nil {
		return
	}
	sess := h.Server.lookupSession(a.UID)
	if sess == nil {
		return
	}

	version, _ := xuanGuanIntArg(args, 0)
	jingjie, _ := xuanGuanIntArg(args, 1)
	page, ok := xuanGuanIntArg(args, 2)
	if !ok {
		page = 1
	}

	sorted := collectXuanGuanRanking(h.Server.PlayerSnapshot(), jingjie)
	ranks, totalPage := xuanGuanRankPage(sorted, page)
	if page < 1 {
		page = 1
	}
	if page > totalPage {
		page = totalPage
	}

	log.Printf("xuanguan: uid=%d 请求排行 version=%d jingjie=%d page=%d/%d 条目=%d",
		a.UID, version, jingjie, page, totalPage, len(ranks))
	h.Server.sendPacket(sess, BuildRankUserChallengePage(version, jingjie, page, totalPage, ranks))
}

// GetXuanGuanHandlers 返回无极玄关协议处理器映射。
// 返回 map[协议ID]Handler，由调用方合并到 dispatch 表。
func GetXuanGuanHandlers(srv *Server) map[int]Handler {
	handlers := make(map[int]Handler)

	// 1120 开始挑战
	handlers[1120] = XuanGuanStartChallenge{Server: srv}

	// 1117 请求跳层面板
	handlers[1117] = XuanGuanPopSkipPanel{Server: srv}

	// 1119 执行跳层
	handlers[1119] = XuanGuanSkipLevels{Server: srv}

	// 1118 排行榜
	handlers[1118] = XuanGuanRankPage{Server: srv}

	log.Printf("xuanguan: 准备注册 4 个协议处理器（1120/1117/1119/1118）")
	return handlers
}
