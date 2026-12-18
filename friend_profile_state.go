package fs2server

// friend_profile_state.go —— 好友配置与个性签名状态写入边界。

// SetFriendConfig 写入玩家好友设置。
func SetFriendConfig(st *PlayerState, cfg FriendConfig) {
	if st == nil {
		return
	}
	st.FriendConfig = cfg
}

// SetProfile 写入玩家个性签名。
func SetProfile(st *PlayerState, text string) {
	if st == nil {
		return
	}
	st.Profile = text
}

// EnsureFriendComments 惰性初始化好友留言表。
func EnsureFriendComments(st *PlayerState) {
	if st == nil || st.FriendComments != nil {
		return
	}
	st.FriendComments = map[uint32]string{}
}
