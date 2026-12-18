package config

import "strings"

// DecodeLuaStr 还原 Lua 字符串里的转义引号与换行。
func DecodeLuaStr(s string) string {
	s = strings.ReplaceAll(s, `\"`, `"`)
	s = strings.ReplaceAll(s, `\n`, "\n")
	return s
}
