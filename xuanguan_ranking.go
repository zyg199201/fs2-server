package fs2server

// xuanguan_ranking.go —— 无极玄关排行榜。
//
// 排行规则：
//   - 按历史最好成绩（XuanGuanBestLevel）降序排序
//   - 相同层数按「先达到该成绩者」在前（XuanGuanBestAt 升序；老档无时间按 UID）
//   - 显示前 100 名

import (
	"sort"
)

// XuanGuanRankInfo 排行榜条目。
// 字段与 1114 的 rankinfo_t（uid/rank/name/level/mod_rank/school）一一对应。
type XuanGuanRankInfo struct {
	UID       uint32
	Name      string
	Level     int32 // 客户端榜单展示的层数（填历史最好成绩）
	BestLevel int32 // 历史最好成绩（排序依据）
	BestAt    int64 // 达到该成绩的时间（Unix 秒，0 = 老档无记录）
	School    int32 // 门派 id（客户端 get_school_name）
	ModRank   int32 // 排名升降值（无历史快照时为 0 = 不变）
	Rank      int32 // 排名（1-based）
}

// xuanGuanRankPageSize 与客户端榜单面板每页行数一致。
const xuanGuanRankPageSize = 10

// collectXuanGuanRanking 从玩家档案快照收集榜单，按境界过滤后排序。
// jingjie<=0 表示全境界。
//
// 入参必须是快照（Server.PlayerSnapshot），不能是裸 map：榜单页是玩家主动
// 打开的高频入口，直接 range s.Players 会与并发建号撞成 fatal error（审查 P1-1）。
func collectXuanGuanRanking(players []*PlayerState, jingjie int32) []XuanGuanRankInfo {
	out := make([]XuanGuanRankInfo, 0, len(players))
	for _, st := range players {
		if st == nil || st.XuanGuanBestLevel <= 0 {
			continue
		}
		if jingjie > 0 && int32(st.JIngjie) != jingjie {
			continue
		}
		out = append(out, XuanGuanRankInfo{
			UID: st.UID, Name: st.Name,
			Level: st.XuanGuanBestLevel, BestLevel: st.XuanGuanBestLevel,
			BestAt: st.XuanGuanBestAt,
			School: st.School,
		})
	}
	return sortXuanGuanRanking(out)
}

// xuanGuanRankPage 取指定页（1-based），返回该页条目与总页数。
func xuanGuanRankPage(sorted []XuanGuanRankInfo, page int32) ([]XuanGuanRankInfo, int32) {
	if len(sorted) == 0 {
		return nil, 1
	}
	totalPage := int32((len(sorted) + xuanGuanRankPageSize - 1) / xuanGuanRankPageSize)
	if totalPage < 1 {
		totalPage = 1
	}
	if page < 1 {
		page = 1
	}
	if page > totalPage {
		page = totalPage
	}
	start := int((page - 1) * xuanGuanRankPageSize)
	end := start + xuanGuanRankPageSize
	if end > len(sorted) {
		end = len(sorted)
	}
	return sorted[start:end], totalPage
}

// sortXuanGuanRanking 按最好成绩降序排序；同层数按达成时间升序（先达成者在前）。
func sortXuanGuanRanking(players []XuanGuanRankInfo) []XuanGuanRankInfo {
	sorted := make([]XuanGuanRankInfo, len(players))
	copy(sorted, players)

	sort.Slice(sorted, func(i, j int) bool {
		// 优先按 BestLevel 降序
		if sorted[i].BestLevel != sorted[j].BestLevel {
			return sorted[i].BestLevel > sorted[j].BestLevel
		}
		// 相同层数按用时：先达到者在前。老档无时间（0）排在有记录的后面。
		if sorted[i].BestAt != sorted[j].BestAt {
			if sorted[i].BestAt == 0 {
				return false
			}
			if sorted[j].BestAt == 0 {
				return true
			}
			return sorted[i].BestAt < sorted[j].BestAt
		}
		// 时间也相同（或都缺）时按 UID，保证榜单稳定可复现
		return sorted[i].UID < sorted[j].UID
	})

	// 分配排名
	for i := range sorted {
		sorted[i].Rank = int32(i + 1)
	}

	return sorted
}

// getTopXuanGuanRanking 获取前 N 名。
func getTopXuanGuanRanking(players []XuanGuanRankInfo, topN int32) []XuanGuanRankInfo {
	sorted := sortXuanGuanRanking(players)
	if int32(len(sorted)) > topN {
		return sorted[:topN]
	}
	return sorted
}
