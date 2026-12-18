// Package validate 提供服务端权威层统一的请求参数校验。
//
// 约定：客户端帧解包出的 args 一律视为不可信输入。handler 入口应先用本包
// 校验参数数量、存在性、类型与范围，任何失败都返回 error，由调用方拒绝请求并留痕，
// 禁止用 `x, _ := args[0].(T)` 静默取零值。
package validate

import "fmt"

// int32 范围常量，供调用方做“全范围但校验类型”的参数解包。
const (
	MinInt32 = -1 << 31
	MaxInt32 = 1<<31 - 1
)

// ArgCount 检查参数个数是否在 [min, max] 内。
func ArgCount(args []interface{}, min, max int) error {
	if min < 0 {
		min = 0
	}
	if max >= 0 && max < min {
		return fmt.Errorf("invalid arg count range [%d,%d]", min, max)
	}
	if len(args) < min {
		return fmt.Errorf("too few args: got %d want >=%d", len(args), min)
	}
	if max >= 0 && len(args) > max {
		return fmt.Errorf("too many args: got %d want <=%d", len(args), max)
	}
	return nil
}

// Int32 从 args[idx] 取 int32，并校验闭区间 [min,max]。
func Int32(args []interface{}, idx int, min, max int32) (int32, error) {
	v, err := anyInt32(args, idx)
	if err != nil {
		return 0, err
	}
	if v < min || v > max {
		return 0, fmt.Errorf("arg %d out of range: %d not in [%d,%d]", idx, v, min, max)
	}
	return v, nil
}

func anyInt32(args []interface{}, idx int) (int32, error) {
	if idx < 0 || idx >= len(args) {
		return 0, fmt.Errorf("arg %d missing", idx)
	}
	v, ok := args[idx].(int32)
	if !ok {
		return 0, fmt.Errorf("arg %d: want int32, got %T", idx, args[idx])
	}
	return v, nil
}

// Uint64 从 args[idx] 取 uint64，并校验闭区间 [min,max]。
func Uint64(args []interface{}, idx int, min, max uint64) (uint64, error) {
	if idx < 0 || idx >= len(args) {
		return 0, fmt.Errorf("arg %d missing", idx)
	}
	v, ok := args[idx].(uint64)
	if !ok {
		return 0, fmt.Errorf("arg %d: want uint64, got %T", idx, args[idx])
	}
	if v < min || v > max {
		return 0, fmt.Errorf("arg %d out of range: %d not in [%d,%d]", idx, v, min, max)
	}
	return v, nil
}

// Uint64Wire 兼容真实线帧与测试两种正整数来源：
// rpc.cfg 的 arg_type:0 解包为 int32（非负则提升为 uint64），测试/内部调用可直接传 uint64。
// 其它类型一律拒绝。
func Uint64Wire(args []interface{}, idx int, min, max uint64) (uint64, error) {
	if idx < 0 || idx >= len(args) {
		return 0, fmt.Errorf("arg %d missing", idx)
	}
	var v uint64
	switch n := args[idx].(type) {
	case uint64:
		v = n
	case int32:
		if n < 0 {
			return 0, fmt.Errorf("arg %d negative: %d", idx, n)
		}
		v = uint64(n)
	default:
		return 0, fmt.Errorf("arg %d: want uint64/int32, got %T", idx, args[idx])
	}
	if v < min || v > max {
		return 0, fmt.Errorf("arg %d out of range: %d not in [%d,%d]", idx, v, min, max)
	}
	return v, nil
}

// String 从 args[idx] 取 string，并限制最大字节数 maxLen（<=0 表示不限制）。
func String(args []interface{}, idx, maxLen int) (string, error) {
	if idx < 0 || idx >= len(args) {
		return "", fmt.Errorf("arg %d missing", idx)
	}
	v, ok := args[idx].(string)
	if !ok {
		return "", fmt.Errorf("arg %d: want string, got %T", idx, args[idx])
	}
	if maxLen > 0 && len(v) > maxLen {
		return "", fmt.Errorf("arg %d too long: %d > %d", idx, len(v), maxLen)
	}
	return v, nil
}

// Map 从 args[idx] 取结构体 map。
func Map(args []interface{}, idx int) (map[string]interface{}, error) {
	if idx < 0 || idx >= len(args) {
		return nil, fmt.Errorf("arg %d missing", idx)
	}
	v, ok := args[idx].(map[string]interface{})
	if !ok || v == nil {
		return nil, fmt.Errorf("arg %d: want struct map, got %T", idx, args[idx])
	}
	return v, nil
}

// Enum 校验枚举值是否在 allowed 中。
func Enum(v int32, allowed ...int32) error {
	for _, a := range allowed {
		if v == a {
			return nil
		}
	}
	return fmt.Errorf("value %d not in enum %v", v, allowed)
}

// FieldInt32 从结构体 map 取 int32 字段，字段缺失/类型不符/越界均返回错误。
func FieldInt32(m map[string]interface{}, key string, min, max int32) (int32, error) {
	if m == nil {
		return 0, fmt.Errorf("nil struct map")
	}
	raw, ok := m[key]
	if !ok {
		return 0, fmt.Errorf("field %q missing", key)
	}
	v, ok := raw.(int32)
	if !ok {
		return 0, fmt.Errorf("field %q: want int32, got %T", key, raw)
	}
	if v < min || v > max {
		return 0, fmt.Errorf("field %q out of range: %d not in [%d,%d]", key, v, min, max)
	}
	return v, nil
}

// FieldString 从结构体 map 取 string 字段。
func FieldString(m map[string]interface{}, key string, maxLen int) (string, error) {
	if m == nil {
		return "", fmt.Errorf("nil struct map")
	}
	raw, ok := m[key]
	if !ok {
		return "", fmt.Errorf("field %q missing", key)
	}
	v, ok := raw.(string)
	if !ok {
		return "", fmt.Errorf("field %q: want string, got %T", key, raw)
	}
	if maxLen > 0 && len(v) > maxLen {
		return "", fmt.Errorf("field %q too long: %d > %d", key, len(v), maxLen)
	}
	return v, nil
}

// FieldMap 从结构体 map 取嵌套结构体 map 字段。
func FieldMap(m map[string]interface{}, key string) (map[string]interface{}, error) {
	if m == nil {
		return nil, fmt.Errorf("nil struct map")
	}
	raw, ok := m[key]
	if !ok {
		return nil, fmt.Errorf("field %q missing", key)
	}
	v, ok := raw.(map[string]interface{})
	if !ok || v == nil {
		return nil, fmt.Errorf("field %q: want struct map, got %T", key, raw)
	}
	return v, nil
}
