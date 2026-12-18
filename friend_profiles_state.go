package fs2server

// friend_profiles_state.go —— 好友申请/收件箱/分组等状态写入边界。

// EnsureFriendRequests 惰性初始化好友申请来源表。
func EnsureFriendRequests(st *PlayerState) {
	if st == nil || st.FriendRequests != nil {
		return
	}
	st.FriendRequests = map[uint32]string{}
}

// AppendFriendInbox 追加一条好友申请。
func AppendFriendInbox(st *PlayerState, ap FriendApply) {
	if st == nil {
		return
	}
	st.FriendInbox = append(st.FriendInbox, ap)
}

// SetFriendInbox 写入新的好友申请列表。
func SetFriendInbox(st *PlayerState, inbox []FriendApply) {
	if st == nil {
		return
	}
	st.FriendInbox = inbox
}

// EnsureFriends 惰性初始化好友关系表。
func EnsureFriends(st *PlayerState) {
	if st == nil || st.Friends != nil {
		return
	}
	st.Friends = map[uint32]string{}
}

// SetFriendApplyDelivered 标记离线好友申请已投递。
func SetFriendApplyDelivered(st *PlayerState) {
	if st == nil {
		return
	}
	st.FriendApplyDelivered = true
}

// EnsureFriendSections 惰性初始化好友分组相关表。
func EnsureFriendSections(st *PlayerState) {
	if st == nil {
		return
	}
	if st.FriendSections == nil {
		st.FriendSections = map[int32]string{}
	}
	if st.FriendSectionOf == nil {
		st.FriendSectionOf = map[uint32]int32{}
	}
	if st.FriendComments == nil {
		st.FriendComments = map[uint32]string{}
	}
}

// SetFriendNextSection 设置下一个可用好友分组 id。
func SetFriendNextSection(st *PlayerState, next int32) {
	if st == nil {
		return
	}
	st.FriendNextSection = next
}
