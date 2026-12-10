package fs2server

// home_comment.go —— 庭院留言评分核心规则（§14，1185/1204）。
//
// home_key 是服务端下发（S2C 1158）、客户端原样回传的字符串，编码由服务端定：
// 用 uid 的十进制表示。留言挂在被评家园主的 HomeData.Comments 上，
// 追加不覆盖、上限 50 条（超出挤最旧）。本文件只做纯状态变更，
// 跨 actor 投递与存档 IO 在 handler 层。

import "strconv"

// HomeCommentCap 留言条数上限：超出时挤掉最旧一条。
const HomeCommentCap = 50

// HomeCommentKey 把 uid 编成 home_key（十进制字符串）。
func HomeCommentKey(uid uint32) string {
	return strconv.FormatUint(uint64(uid), 10)
}

// ParseHomeCommentKey 解析 home_key，非法返回 ok=false。
func ParseHomeCommentKey(key string) (uint32, bool) {
	if key == "" {
		return 0, false
	}
	v, err := strconv.ParseUint(key, 10, 32)
	if err != nil {
		return 0, false
	}
	return uint32(v), true
}

// HomeAddComment 给家园添加一条留言。
// name 是留言者名字、uid 是其 uid、count 是 1-7 星评分、comment 是文本、now 是 unix 秒。
// 返回空串表示成功，否则为提示文本；拒绝路径不改动状态。
func HomeAddComment(st *PlayerState, uid uint32, name string, count int32, comment string, now int64) string {
	if st == nil {
		return "家园数据异常"
	}
	if comment == "" {
		return "留言内容不能为空"
	}
	if count < 1 || count > 7 {
		return "请给出 1-7 星评分"
	}
	c := HomeComment{
		Name:    name,
		UID:     uid,
		Count:   count,
		Comment: comment,
		Time:    int32(now),
	}
	st.Home.Comments = append(st.Home.Comments, c)
	if len(st.Home.Comments) > HomeCommentCap {
		// 挤掉最旧：去掉头部（保留后 cap 条）。
		st.Home.Comments = append([]HomeComment(nil), st.Home.Comments[len(st.Home.Comments)-HomeCommentCap:]...)
	}
	return ""
}

// HomeCommentApplyMsg 在家园主 actor goroutine 内追加留言并存档。
// 在线被评家园用 Apply 投递，避免跨 goroutine 直接改其 State。
type HomeCommentApplyMsg struct {
	Comment HomeComment
	Dir     string
	// Push 由 main.go 注入，在目标 actor goroutine 内发 1150（跨 goroutine 发帧安全）。
	Push func(rows []interface{})
}

func (m HomeCommentApplyMsg) Apply(st *PlayerState, a *PlayerActor) {
	if st == nil {
		return
	}
	_ = HomeAddComment(st, m.Comment.UID, m.Comment.Name, m.Comment.Count, m.Comment.Comment, int64(m.Comment.Time))
	if m.Push != nil {
		m.Push(HomeCommentRows([]HomeComment{m.Comment}))
	}
	dir := m.Dir
	if dir == "" && a != nil {
		dir = a.PlayersDir
	}
	if dir != "" {
		_ = SavePlayer(dir, st.UID, st)
	}
}

// HomeCommentRows 把留言数组转成 S2C 的 home_comment_t[]（map 字段名，顺序无关）。
func HomeCommentRows(comments []HomeComment) []interface{} {
	rows := make([]interface{}, 0, len(comments))
	for _, c := range comments {
		rows = append(rows, map[string]interface{}{
			"name":    c.Name,
			"uid":     c.UID,
			"count":   c.Count,
			"comment": c.Comment,
			"time":    c.Time,
		})
	}
	return rows
}
