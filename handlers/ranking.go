package handlers

// handlers/ranking.go —— 排行榜窗口全部 rank_* 协议。
//
// 协议口径（逐条对过客户端与 rpc.cfg）：
//   - C2S 的 wire 参数 = rpc.cfg 声明参数去掉首个 ctx 槽位；
//   - S2C 的 wire 参数 = 声明参数去掉首个占位槽位（客户端 handler.lua.dec:349
//     从 arg_list[2] 开始解包，并把 self.context 注入为函数第一个参数）。
//   - 因此服务端 Send 的 values **不包含**请求者 uid；行结构内部的 uid 照常填。

import (
	"log"
	"math"

	"fs2server"
	"fs2server/internal/protocol"
)

// rankParseMode 描述 C2S 的业务参数顺序。
type rankParseMode int

const (
	rankParseVersionPage rankParseMode = iota
	rankParseVersionSchoolPage
	rankParseVersionJingjiePage
	rankParseVersionKindPage
	rankParseJingjieVersionPage
	rankParseFabaoTypeVersionPage
	rankParseShajie
	rankParseGroupTypeVersionPage
)

// rankRespMode 描述 S2C 的业务参数顺序。
type rankRespMode int

const (
	rankRespVersionPage rankRespMode = iota
	rankRespVersionSchoolPage
	rankRespVersionJingjiePage
	rankRespJingjieVersionPage
	rankRespFabao
	rankRespShajie
	rankRespGroupType
)

type rankPageSpec struct {
	Server string
	Client string
	Typ    int32
	Parse  rankParseMode
	Resp   rankRespMode
}

// rankPageSpecs 是排行榜窗口用到的全部列表协议。
// Typ=0 的两种（分系榜/法宝榜）从请求参数推导具体榜类型。
var rankPageSpecs = []rankPageSpec{
	{"rpc_server_rank_user_grade_page", "rpc_client_rank_user_grade_page", fs2server.RankTypeGradeAll, rankParseVersionPage, rankRespVersionPage},
	{"rpc_server_rank_user_grade_school_page", "rpc_client_rank_user_grade_school_page", fs2server.RankTypeGradeSchool, rankParseVersionSchoolPage, rankRespVersionSchoolPage},
	{"rpc_server_rank_user_achieve_page", "rpc_client_rank_user_achieve_page", fs2server.RankTypeAchieve, rankParseVersionPage, rankRespVersionPage},
	{"rpc_server_rank_user_ability_page", "rpc_client_rank_user_ability_page", fs2server.RankTypeAbilityAll, rankParseVersionPage, rankRespVersionPage},
	{"rpc_server_rank_user_ability_school_page", "rpc_client_rank_user_ability_school_page", fs2server.RankTypeAbilitySchool, rankParseVersionSchoolPage, rankRespVersionSchoolPage},
	{"rpc_server_rank_summon_page", "rpc_client_rank_summon_page", fs2server.RankTypeSummonSingle, rankParseVersionPage, rankRespVersionPage},
	{"rpc_server_rank_cash_page", "rpc_client_rank_cash_page", fs2server.RankTypeCash, rankParseVersionPage, rankRespVersionPage},
	{"rpc_server_rank_user_ability_jingjie_page", "rpc_client_rank_user_ability_jingjie_page", fs2server.RankTypeJingjieAbility, rankParseVersionJingjiePage, rankRespVersionJingjiePage},
	{"rpc_server_rank_zhanji_page", "rpc_client_rank_zhanji_page", fs2server.RankTypeWar, rankParseVersionPage, rankRespVersionPage},
	{"rpc_server_rank_zhanbao_page", "rpc_client_rank_zhanbao_page", fs2server.RankTypeZhanbao, rankParseVersionPage, rankRespVersionPage},
	{"rpc_server_rank_user_challenge_page", "rpc_client_rank_user_challenge_page", fs2server.RankTypeXuanGuan, rankParseVersionJingjiePage, rankRespVersionJingjiePage},
	{"rpc_server_rank_user_renqi_page", "rpc_client_rank_user_renqi_page", fs2server.RankTypeRenqiAll, rankParseVersionPage, rankRespVersionPage},
	{"rpc_server_rank_user_renqi_today_page", "rpc_client_rank_user_renqi_today_page", fs2server.RankTypeRenqiToday, rankParseVersionPage, rankRespVersionPage},
	{"rpc_server_rank_user_ability_kinds_page", "rpc_client_rank_user_ability_kinds_page", 0, rankParseVersionKindPage, rankRespVersionJingjiePage},
	{"rpc_server_rank_user_shajie", "rpc_client_rank_user_shajie", fs2server.RankTypeShajie, rankParseShajie, rankRespShajie},
	{"rpc_server_rank_user_summon_page", "rpc_client_rank_user_summon_page", fs2server.RankTypeSummonAll, rankParseVersionPage, rankRespVersionPage},
	{"rpc_server_rank_org_page", "rpc_client_rank_org_page", fs2server.RankTypeFamily, rankParseVersionPage, rankRespVersionPage},
	{"rpc_server_rank_fabao_page", "rpc_client_rank_fabao_page", 0, rankParseFabaoTypeVersionPage, rankRespFabao},
	{"rpc_server_rank_home_page", "rpc_client_rank_home_page", fs2server.RankTypeHome, rankParseVersionPage, rankRespVersionPage},
	{"rpc_server_rank_digong_page", "rpc_client_rank_digong_page", fs2server.RankTypeDigong, rankParseJingjieVersionPage, rankRespJingjieVersionPage},
	{"rpc_server_summ_arena_rank_page", "rpc_client_summ_arena_rank_page", fs2server.RankTypeDouShou, rankParseVersionPage, rankRespVersionPage},
	{"rpc_server_hero_party_rank_page", "rpc_client_hero_party_rank_page", fs2server.RankTypeKuafu, rankParseGroupTypeVersionPage, rankRespGroupType},
	{"rpc_server_rank_shijuezhen_page", "rpc_client_rank_shijuezhen_page", fs2server.RankTypeShijuezhen, rankParseVersionPage, rankRespVersionPage},
}

type rankPageHandler struct {
	svc      *fs2server.RankingService
	cfg      *proto.RpcConfig
	op       string
	typ      int32
	parse    rankParseMode
	resp     rankRespMode
	replyFid int
}

func (h rankPageHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.svc == nil || h.cfg == nil || a == nil || a.State == nil {
		return
	}
	var (
		typ     = h.typ
		filter  int32
		page    int32 = 1
		version int32
		echo    int32
		fabao   int32
		group   string
		copyID  int32
		bossID  int32
	)
	i32 := func(idx int, min, max int32) (int32, bool) {
		return guardInt32(a, h.op, args, idx, min, max)
	}
	var ok bool
	switch h.parse {
	case rankParseVersionPage:
		if !guardArgCount(a, h.op, args, 2, 2) {
			return
		}
		if version, ok = i32(0, math.MinInt32, math.MaxInt32); !ok {
			return
		}
		if page, ok = i32(1, 1, math.MaxInt32); !ok {
			return
		}
	case rankParseVersionSchoolPage:
		if !guardArgCount(a, h.op, args, 3, 3) {
			return
		}
		if version, ok = i32(0, math.MinInt32, math.MaxInt32); !ok {
			return
		}
		if filter, ok = i32(1, math.MinInt32, math.MaxInt32); !ok {
			return
		}
		if page, ok = i32(2, 1, math.MaxInt32); !ok {
			return
		}
		echo = filter
	case rankParseVersionJingjiePage:
		if !guardArgCount(a, h.op, args, 3, 3) {
			return
		}
		if version, ok = i32(0, math.MinInt32, math.MaxInt32); !ok {
			return
		}
		if filter, ok = i32(1, math.MinInt32, math.MaxInt32); !ok {
			return
		}
		if page, ok = i32(2, 1, math.MaxInt32); !ok {
			return
		}
		echo = filter
	case rankParseVersionKindPage:
		if !guardArgCount(a, h.op, args, 3, 3) {
			return
		}
		if version, ok = i32(0, math.MinInt32, math.MaxInt32); !ok {
			return
		}
		if typ, ok = i32(1, 0, math.MaxInt32); !ok {
			return
		}
		if page, ok = i32(2, 1, math.MaxInt32); !ok {
			return
		}
		echo = typ
	case rankParseJingjieVersionPage:
		if !guardArgCount(a, h.op, args, 3, 3) {
			return
		}
		if filter, ok = i32(0, math.MinInt32, math.MaxInt32); !ok {
			return
		}
		if version, ok = i32(1, math.MinInt32, math.MaxInt32); !ok {
			return
		}
		if page, ok = i32(2, 1, math.MaxInt32); !ok {
			return
		}
		echo = filter
	case rankParseFabaoTypeVersionPage:
		if !guardArgCount(a, h.op, args, 3, 3) {
			return
		}
		if fabao, ok = i32(0, 1, 2); !ok {
			return
		}
		if version, ok = i32(1, math.MinInt32, math.MaxInt32); !ok {
			return
		}
		if page, ok = i32(2, 1, math.MaxInt32); !ok {
			return
		}
		if fabao == 2 {
			typ = fs2server.RankTypeFabaoAssist
		} else {
			typ = fs2server.RankTypeFabaoAttack
		}
		echo = fabao
	case rankParseShajie:
		if !guardArgCount(a, h.op, args, 4, 4) {
			return
		}
		if version, ok = i32(0, math.MinInt32, math.MaxInt32); !ok {
			return
		}
		if copyID, ok = i32(1, 0, math.MaxInt32); !ok {
			return
		}
		if bossID, ok = i32(2, 0, math.MaxInt32); !ok {
			return
		}
		if page, ok = i32(3, 1, math.MaxInt32); !ok {
			return
		}
		echo = copyID
	case rankParseGroupTypeVersionPage:
		if !guardArgCount(a, h.op, args, 4, 4) {
			return
		}
		if group, ok = guardString(a, h.op, args, 0, 64, true); !ok {
			return
		}
		if echo, ok = i32(1, math.MinInt32, math.MaxInt32); !ok {
			return
		}
		if version, ok = i32(2, math.MinInt32, math.MaxInt32); !ok {
			return
		}
		if page, ok = i32(3, 1, math.MaxInt32); !ok {
			return
		}
	default:
		reject(a, h.op, "unsupported rank parse mode")
		return
	}

	total, rows := h.svc.Page(typ, filter, page, a.State)
	rowMaps := rankRowMaps(typ, rows)

	var values []interface{}
	switch h.resp {
	case rankRespVersionPage:
		values = []interface{}{version, page, total, rowMaps}
	case rankRespVersionSchoolPage:
		values = []interface{}{version, filter, page, total, rowMaps}
	case rankRespVersionJingjiePage:
		values = []interface{}{version, echo, page, total, rowMaps}
	case rankRespJingjieVersionPage:
		values = []interface{}{filter, version, page, total, rowMaps}
	case rankRespFabao:
		values = []interface{}{fabao, version, page, total, rowMaps}
	case rankRespShajie:
		values = []interface{}{version, copyID, bossID, page, total, rowMaps}
	case rankRespGroupType:
		values = []interface{}{version, page, total, group, echo, rowMaps}
	}
	if err := Send(a, h.cfg, h.replyFid, values); err != nil {
		log.Printf("rank: S2C %d 发送失败 uid=%d: %v", h.replyFid, a.UID, err)
	}
}

// rankPersonalHandler 处理 913 → 904（个人名次）。
type rankPersonalHandler struct {
	svc      *fs2server.RankingService
	cfg      *proto.RpcConfig
	op       string
	replyFid int
}

func (h rankPersonalHandler) Handle(a *fs2server.PlayerActor, args []interface{}) {
	if h.svc == nil || h.cfg == nil || a == nil {
		return
	}
	if !guardArgCount(a, h.op, args, 2, 2) {
		return
	}
	typ, ok := guardInt32(a, h.op, args, 0, 0, math.MaxInt32)
	if !ok {
		return
	}
	version, ok := guardInt32(a, h.op, args, 1, math.MinInt32, math.MaxInt32)
	if !ok {
		return
	}
	rank, mod := h.svc.Personal(typ, a.State)
	if err := Send(a, h.cfg, h.replyFid, []interface{}{typ, version, rank, mod}); err != nil {
		log.Printf("rank: 904 发送失败 uid=%d type=%d: %v", a.UID, typ, err)
	}
}

// rankRowMaps 按榜类型把统一行映射成对应结构体的字段名。
// 空榜类型返回空切片（不是 nil），PackCall 才能正确写长度 0。
func rankRowMaps(typ int32, rows []fs2server.RankRow) []interface{} {
	out := make([]interface{}, 0, len(rows))
	for _, r := range rows {
		switch typ {
		case fs2server.RankTypeGradeAll:
			out = append(out, map[string]interface{}{
				"uid": r.UID, "rank": r.Rank, "mod_rank": r.ModRank,
				"name": r.Name, "org": r.Org, "school": r.School,
				"grade": rankInt32(r.Score),
			})
		case fs2server.RankTypeGradeSchool:
			out = append(out, map[string]interface{}{
				"uid": r.UID, "rank": r.Rank, "mod_rank": r.ModRank,
				"name": r.Name, "org": r.Org, "grade": rankInt32(r.Score),
			})
		case fs2server.RankTypeAchieve:
			out = append(out, map[string]interface{}{
				"uid": r.UID, "rank": r.Rank, "mod_rank": r.ModRank,
				"name": r.Name, "org": r.Org, "school": r.School,
				"achieve": rankInt32(r.Score),
			})
		case fs2server.RankTypeAbilityAll, fs2server.RankTypeJingjieAbility:
			out = append(out, map[string]interface{}{
				"uid": r.UID, "rank": r.Rank, "mod_rank": r.ModRank,
				"name": r.Name, "org": r.Org, "school": r.School,
				"ability": rankInt32(r.Score),
			})
		case fs2server.RankTypeAbilitySchool:
			out = append(out, map[string]interface{}{
				"uid": r.UID, "rank": r.Rank, "mod_rank": r.ModRank,
				"name": r.Name, "org": r.Org, "ability": rankInt32(r.Score),
			})
		case fs2server.RankTypeSummonSingle, fs2server.RankTypeSummonAll:
			out = append(out, map[string]interface{}{
				"rank": r.Rank, "mod_rank": r.ModRank, "owner_name": r.Name,
				"type": r.Type, "score": rankInt32(r.Score), "uid": r.UID,
				"summon_id": int32(r.SummonID), "grow": r.Grow,
			})
		case fs2server.RankTypeCash:
			out = append(out, map[string]interface{}{
				"rank": r.Rank, "mod_rank": r.ModRank, "name": r.Name,
				"org": r.Org, "cash": rankInt32(r.Score),
			})
		case fs2server.RankTypeXuanGuan:
			out = append(out, map[string]interface{}{
				"uid": r.UID, "rank": r.Rank, "name": r.Name,
				"level": rankInt32(r.Score), "mod_rank": r.ModRank,
				"school": r.School,
			})
		case fs2server.RankTypeStrengthKindOut, fs2server.RankTypeStrengthKindHeal,
			fs2server.RankTypeStrengthKindCtrl, fs2server.RankTypeStrengthKindDef:
			out = append(out, map[string]interface{}{
				"uid": r.UID, "rank": r.Rank, "mod_rank": r.ModRank,
				"name": r.Name, "org": r.Org,
				"occupations_ability": rankInt32(r.Score),
				"school_department":   r.SchoolDepartment,
			})
		case fs2server.RankTypeFabaoAttack, fs2server.RankTypeFabaoAssist:
			out = append(out, map[string]interface{}{
				"rank": r.Rank, "mod_rank": r.ModRank, "owner_name": r.Name,
				"type": r.Type, "score": rankInt32(r.Score), "uid": r.UID,
				"online": r.Online,
			})
		}
	}
	return out
}

func rankInt32(v int64) int32 {
	if v > math.MaxInt32 {
		return math.MaxInt32
	}
	if v < math.MinInt32 {
		return math.MinInt32
	}
	return int32(v)
}

// RegisterRankingHandlers 注册排行榜窗口用到的全部协议。
func RegisterRankingHandlers(dispatch map[int]Handler, cfg *proto.RpcConfig, svc *fs2server.RankingService) {
	if dispatch == nil || cfg == nil || svc == nil {
		return
	}
	if sf := cfg.ByName("rpc_server_rank_personal"); sf != nil {
		if cf := cfg.ByName("rpc_client_rank_personal"); cf != nil {
			dispatch[sf.ID] = rankPersonalHandler{svc: svc, cfg: cfg, op: "rpc_server_rank_personal", replyFid: cf.ID}
		} else {
			log.Printf("rank: rpc.cfg 缺 rpc_client_rank_personal")
		}
	}
	for _, spec := range rankPageSpecs {
		sf := cfg.ByName(spec.Server)
		cf := cfg.ByName(spec.Client)
		if sf == nil || cf == nil {
			log.Printf("rank: rpc.cfg 缺协议 %s / %s", spec.Server, spec.Client)
			continue
		}
		dispatch[sf.ID] = rankPageHandler{
			svc: svc, cfg: cfg, op: spec.Server, typ: spec.Typ,
			parse: spec.Parse, resp: spec.Resp, replyFid: cf.ID,
		}
	}
}
