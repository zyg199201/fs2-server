package handlers

// handlers/equip_guard.go —— 装备/宝石域 C2S 参数的统一严格解包。
//
// 所有失败都经 reject 留痕并返回 false；handler 只在全部参数合法后才可读写状态。

import (
	"fs2server"
	"fs2server/internal/validate"
)

func guardArgCount(a *fs2server.PlayerActor, op string, args []interface{}, min, max int) bool {
	if err := validate.ArgCount(args, min, max); err != nil {
		rejectErr(a, op, err)
		return false
	}
	return true
}

func guardInt32(a *fs2server.PlayerActor, op string, args []interface{}, idx int, min, max int32) (int32, bool) {
	v, err := validate.Int32(args, idx, min, max)
	if err != nil {
		rejectErr(a, op, err)
		return 0, false
	}
	return v, true
}

func guardString(a *fs2server.PlayerActor, op string, args []interface{}, idx, maxLen int, allowEmpty bool) (string, bool) {
	s, err := validate.String(args, idx, maxLen)
	if err != nil {
		rejectErr(a, op, err)
		return "", false
	}
	if !allowEmpty && s == "" {
		reject(a, op, "empty string")
		return "", false
	}
	return s, true
}

// guardInt32List 严格解析 array<int32>：只接受 []int32 或元素全为 int32 的 []interface{}，
// 空列表和超长列表一律拒绝，避免静默丢元素或一次请求放大。
func guardInt32List(a *fs2server.PlayerActor, op string, args []interface{}, idx, maxItems int) ([]int32, bool) {
	return guardInt32ListOpt(a, op, args, idx, maxItems, false)
}

// guardInt32ListAllowEmpty 与 guardInt32List 相同，但允许合法的空列表（用于“清空”语义的入口）。
func guardInt32ListAllowEmpty(a *fs2server.PlayerActor, op string, args []interface{}, idx, maxItems int) ([]int32, bool) {
	return guardInt32ListOpt(a, op, args, idx, maxItems, true)
}

func guardInt32ListOpt(a *fs2server.PlayerActor, op string, args []interface{}, idx, maxItems int, allowEmpty bool) ([]int32, bool) {
	if idx < 0 || idx >= len(args) {
		reject(a, op, "missing list argument")
		return nil, false
	}
	var out []int32
	switch v := args[idx].(type) {
	case []int32:
		out = v
	case []interface{}:
		out = make([]int32, 0, len(v))
		for _, item := range v {
			n, ok := item.(int32)
			if !ok {
				reject(a, op, "list element not int32")
				return nil, false
			}
			out = append(out, n)
		}
	default:
		reject(a, op, "list argument wrong type")
		return nil, false
	}
	if (!allowEmpty && len(out) == 0) || (maxItems > 0 && len(out) > maxItems) {
		reject(a, op, "list argument length out of range")
		return nil, false
	}
	return out, true
}

// guardStringList 严格解析 array<string>：拒绝非字符串元素、空列表和超长列表。
func guardStringList(a *fs2server.PlayerActor, op string, args []interface{}, idx, maxItems int) ([]string, bool) {
	return guardStringListOpt(a, op, args, idx, maxItems, false)
}

// guardStringListAllowEmpty 与 guardStringList 相同，但允许合法的空列表。
func guardStringListAllowEmpty(a *fs2server.PlayerActor, op string, args []interface{}, idx, maxItems int) ([]string, bool) {
	return guardStringListOpt(a, op, args, idx, maxItems, true)
}

func guardStringListOpt(a *fs2server.PlayerActor, op string, args []interface{}, idx, maxItems int, allowEmpty bool) ([]string, bool) {
	if idx < 0 || idx >= len(args) {
		reject(a, op, "missing list argument")
		return nil, false
	}
	var out []string
	switch v := args[idx].(type) {
	case []string:
		out = v
	case []interface{}:
		out = make([]string, 0, len(v))
		for _, item := range v {
			s, ok := item.(string)
			if !ok {
				reject(a, op, "list element not string")
				return nil, false
			}
			out = append(out, s)
		}
	default:
		reject(a, op, "list argument wrong type")
		return nil, false
	}
	if (!allowEmpty && len(out) == 0) || (maxItems > 0 && len(out) > maxItems) {
		reject(a, op, "list argument length out of range")
		return nil, false
	}
	return out, true
}
