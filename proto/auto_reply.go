package proto

import (
	"strings"
)

// proto/auto_reply.go —— 兜底零值应答器，移植 fs2_emu/rpc_auto.py 的 AutoResponder。
//
// 核心作用：任何一个 rpc_server_* 请求，只要没被专门 handler 处理，就用同名
// rpc_client_* 回一个**全零参数包** —— 客户端拿到空数据不报错。这正是 Python
// 模拟器（tools/stub_login.py，8463 行）能把原版 fsrunner.exe 全链路跑通的关键。
//
// 命名方向（实测，不是猜的，详见 handlers/friend.go 文件头）：
// rpc_client_* = S2C（服务端发），rpc_server_* = C2S（客户端发）。
//
// 参数口径（rpc_auto.py:9-16 的实测结论）：
//	arg_list[0] 是 context 占位；arg_list[1] 对应 cfg 里第一个 arg_type 条目，
//	但客户端序列化时**并不发送**这个首项（它恒为 i32）。因此真正要发的是
//	arg_list[2:] —— 与 proto.PackCall 的 `len(values) == len(arg_list)-2` 一致。
//
// 零值编码规则（rpc_auto.py:60-111）：
//	array == -1（长度前缀）→ 只发 count=0
//	array > 0（定长）      → 发 array 个零值
//	array == -2（单值）    → 发 1 个零值
//	field_type/art_type 0 = int32  → <i 0
//	                  1 = string → <I 0（长度前缀 0，**不是** 4 字节 0x00）
//	                  2 = 嵌套结构体 → 递归
//	未知类型              → 不发（见下方偏差说明）
//
// **落地方式**：零值构造成 PackCall 能吃的 `values []interface{}`，复用
// proto.PackCall 打包，不另写一套字节拼装（brief §3.3 的明确要求）。
//
// **对 Python 的一处有意偏差**：rpc_auto.py:82 / :111 遇到未知 art_type /
// field_type 时返回 b""，即**一个字节都不发**，帧会整体错位。Go 这边
// PackCall 要求 len(values) == len(arg_list)-2，没法"少发一个参数"，所以
// 遇到编码不了的类型时改为 fail-closed：BuildEmptyForServer 返回 (nil, false)，
// 宁可不回包也不回一个错位的帧。当前 rpc.cfg 里 client 函数的参数只有
// art_type 0/1/2 三种（arg_type:3/4/5 出现在 server 函数或 class_index>0 的
// 结构体参数上），该分支实际不会触发。

const autoReplyMaxDepth = 4 // rpc_auto.py:27，防止自引用结构无限展开

// AutoResponder 持有 rpc.cfg 与 server→client 的 fid 映射表。
type AutoResponder struct {
	cfg            *RpcConfig
	serverToClient map[int]int
}

// handMapped 是名字不同名的关键请求，手工补映射（rpc_auto.py:48-57，登录主链路）。
var handMapped = map[int]int{
	2:  3,   // rpc_server_version           -> rpc_client_version_return
	60: 266, // rpc_server_verify            -> rpc_client_verify_return
	62: 264, // rpc_server_request_login_key -> rpc_client_response_login_key
	63: 275, // rpc_server_use_login_key     -> rpc_client_use_login_key_return
	64: 270, // rpc_server_login             -> rpc_client_login_return
	66: 271, // rpc_server_new_uid           -> rpc_client_new_uid_return
	71: 260, // rpc_server_fast_register     -> rpc_client_fast_register_return
	80: 82,  // rpc_server_update_player     -> rpc_client_player_info
}

const (
	prefixServer = "rpc_server_"
	prefixClient = "rpc_client_"
)

// NewAutoResponder 建表：去掉 rpc_server_ / rpc_client_ 前缀后同名即配对，
// 再叠加 8 条手工映射（后者覆盖前者，与 rpc_auto.py 的 update 顺序一致）。
func NewAutoResponder(cfg *RpcConfig) *AutoResponder {
	ar := &AutoResponder{cfg: cfg, serverToClient: map[int]int{}}
	clientByBase := map[string]int{}
	for cid, fi := range cfg.ClientFuncs {
		if strings.HasPrefix(fi.Name, prefixClient) {
			clientByBase[fi.Name[len(prefixClient):]] = cid
		}
	}
	for sid, fi := range cfg.ServerFuncs {
		if !strings.HasPrefix(fi.Name, prefixServer) {
			continue
		}
		if cid, ok := clientByBase[fi.Name[len(prefixServer):]]; ok {
			ar.serverToClient[sid] = cid
		}
	}
	for sid, cid := range handMapped {
		ar.serverToClient[sid] = cid
	}
	return ar
}

// ClientFor 返回与 serverPID 配对的 client fid；找不到返回 0（fid 0 不存在，
// 与 Python 的 `return None` 语义一致，0 在这里是安全的"没有"）。
func (ar *AutoResponder) ClientFor(serverPID int) int {
	return ar.serverToClient[serverPID]
}

// BuildEmptyForServer 为收到的 serverPID 构造应回复的 [4:pid][全零参数...] 帧。
// 帧**没有** [4:len] 外层长度（stub_login.py「重要 3」）。
// 没有配对 client，或参数里有编码不了的类型时返回 (nil, false)。
func (ar *AutoResponder) BuildEmptyForServer(serverPID int) ([]byte, bool) {
	cid := ar.ClientFor(serverPID)
	if cid == 0 {
		return nil, false
	}
	fi := ar.cfg.ClientFuncs[cid]
	if fi == nil {
		return nil, false
	}
	values, ok := ar.buildValues(fi)
	if !ok {
		return nil, false
	}
	pak, err := PackCall(ar.cfg, cid, values)
	if err != nil {
		return nil, false
	}
	return pak.Bytes(), true
}

// buildValues 按 arg_list[2:] 逐个构造零值（跳过 ctx 占位与不发送的首项）。
func (ar *AutoResponder) buildValues(fi *FuncInfo) ([]interface{}, bool) {
	n := len(fi.ArgList) - 2
	if n < 0 {
		return nil, false
	}
	values := make([]interface{}, 0, n)
	for i := 2; i < len(fi.ArgList); i++ {
		v, ok := ar.zeroArg(fi.ArgList[i], 0)
		if !ok {
			return nil, false
		}
		values = append(values, v)
	}
	return values, true
}

// zeroArg 序列化一个函数参数的零值（rpc_auto.py:92-100）。
func (ar *AutoResponder) zeroArg(a Arg, depth int) (interface{}, bool) {
	if depth > autoReplyMaxDepth {
		return ar.zeroDegenerate(a.ArtType, a.StructIndex), true
	}
	if a.Array == -1 {
		// 变长数组：发 count=0
		return []interface{}{}, true
	}
	if a.Array > 0 {
		out := make([]interface{}, 0, a.Array)
		for i := 0; i < a.Array; i++ {
			v, ok := ar.zeroArgOne(a, depth)
			if !ok {
				return nil, false
			}
			out = append(out, v)
		}
		return out, true
	}
	return ar.zeroArgOne(a, depth) // array == -2（或 0）：单值
}

// zeroArgOne 序列化单个参数的零值（rpc_auto.py:102-111）。
// Go 侧用 StructIndex != 0 判定结构体（Python 用 art_type == 2），
// 二者对 rpc.cfg 等价：cfg 里 class_index>0 的参数 art_type 都是 2。
func (ar *AutoResponder) zeroArgOne(a Arg, depth int) (interface{}, bool) {
	if a.StructIndex != 0 {
		return ar.zeroStruct(a.StructIndex, depth+1)
	}
	switch a.ArtType {
	case TpyInt32:
		return int32(0), true // <i 0
	case TpyString:
		return "", true // <I 0：长度前缀 0，不是 4 字节 0x00
	case TpyBuffer:
		// rpc.cfg 里 client 函数没有 buffer 参数，这里保留分支以便将来扩展
		return []byte{}, true
	}
	return nil, false
}

// zeroField 序列化一个结构体字段的零值（rpc_auto.py:60-71）。
func (ar *AutoResponder) zeroField(f Field, depth int) (interface{}, bool) {
	if depth > autoReplyMaxDepth {
		return ar.zeroDegenerate(f.FieldType, f.StructIndex), true
	}
	if f.Array == -1 {
		return []interface{}{}, true
	}
	if f.Array > 0 {
		out := make([]interface{}, 0, f.Array)
		for i := 0; i < f.Array; i++ {
			v, ok := ar.zeroFieldOne(f, depth)
			if !ok {
				return nil, false
			}
			out = append(out, v)
		}
		return out, true
	}
	return ar.zeroFieldOne(f, depth)
}

func (ar *AutoResponder) zeroFieldOne(f Field, depth int) (interface{}, bool) {
	if f.StructIndex != 0 {
		return ar.zeroStruct(f.StructIndex, depth+1)
	}
	switch f.FieldType {
	case TpyInt32:
		return int32(0), true
	case TpyString:
		return "", true
	case TpyBuffer:
		return []byte{}, true
	}
	return nil, false
}

// zeroStruct 把一个结构体展开成全零字段 map（rpc_auto.py:84-90）。
// map 是 packStruct 唯一认的结构体形状（test/friend_test.go 同款）。
func (ar *AutoResponder) zeroStruct(idx, depth int) (map[string]interface{}, bool) {
	st := ar.cfg.StructByIndex(idx)
	if st == nil {
		return nil, false
	}
	if depth > autoReplyMaxDepth {
		// Python 在这里返回 b""（整棵子树不发字节）。Go 的 PackCall 要求
		// 结构体值是一个 map，没法"零字节"，只能给个空 map —— 见文件头偏差说明。
		// 当前 rpc.cfg 的嵌套深度远小于 autoReplyMaxDepth，此分支不会触发。
		return map[string]interface{}{}, true
	}
	m := map[string]interface{}{}
	for _, f := range st.Fields {
		v, ok := ar.zeroField(f, depth)
		if !ok {
			return nil, false
		}
		m[f.FieldName] = v
	}
	return m, true
}

// zeroDegenerate 是递归超深时的退化零值（Python 对应位置直接 return b""）。
func (ar *AutoResponder) zeroDegenerate(artType, structIndex int) interface{} {
	if structIndex != 0 {
		return map[string]interface{}{}
	}
	switch artType {
	case TpyInt32:
		return int32(0)
	case TpyString:
		return ""
	case TpyBuffer:
		return []byte{}
	}
	return nil
}
