// cmd/fsreplay/main.go —— .fsrep 战斗录像解析器（设计 §4.8）。
//
// 加密 spike 结论（已实证）：客户端 win32.SaveToFile/LoadFromFile(path, text,
// "leonink") 的加密就是密钥 "leonink"（7 字节）的循环 XOR——用真机样本
// replay/100001/*.fsrep 验证：整文件逐字节 XOR key[i%7] 后完整还原为
// "FSRE;coding,utf8;录像信息,服务器,cn1;…" 可读明文。纯 Go 对称实现如下。
//
// 文件格式（fight_info.lua.dec:1500-1518 save_replay_msg、fight_replay.lua.dec
// set_replay_msgs）：
//
//	FSRE;coding,<gbk|utf8>;录像信息,服务器,<名>;录像信息,人物ID,<id>;…;<消息流>
//
// 消息流与 321 下行流同构：";" 分隔消息、"," 分隔字段；按"回合结束"（20）
// 分桶；回放侧与 321 解析同一套代码，故摘要解码直接复用根包 fs2server 的
// DecodeMsgs（一份解码逻辑，方案 a）。
//
// 客户端 fight_replay.lua.dec:108-114 的 fix_fight_msg 旧样本归一化
// （",死亡,"→",die," 等）未移植——仅显示层差异，不影响分桶与解码语义，
// 官方老样本到达后再补。
//
// 用法：fsreplay <file.fsrep> [--no-redact]
// 默认数值脱敏（纯整数字段 → "#"），--no-redact 全量输出。
package main

import (
	"bytes"
	"fmt"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"

	"fs2server"
)

// replayKey 客户端录像加密密钥（fight_replay.lua.dec:179 win32.LoadFromFile 第二参）。
const replayKey = "leonink"

// xorLeonink leonink 循环 XOR（加解密同一实现，对称）。
func xorLeonink(data []byte) []byte {
	out := make([]byte, len(data))
	for i, b := range data {
		out[i] = b ^ replayKey[i%len(replayKey)]
	}
	return out
}

// Replay 一份解析后的录像。
type Replay struct {
	Coding string            // 头部 coding 字段（gbk|utf8），其余内容按此转成 UTF-8
	Info   []replayInfoField // 录像信息键值（按文件出现顺序）
	Turns  [][]string        // 按回合结束（20）分桶，桶内为原始消息段（","未拆）
}

type replayInfoField struct {
	Key, Value string
}

// ParseReplay 解密并解析 .fsrep 原始字节。
// 与客户端一致：录像信息行单独收纳；其余消息按出现顺序进桶，
// "回合结束"（20）本身留在当前桶内再开新桶（fight_replay.lua.dec:291-300）；
// 文件末尾无 20 收尾的残留消息进尾桶。
// 客户端同处还按 msg_no_replay 名单（fight_replay.lua.dec:3-16）过滤交互类
// 消息，Go 侧有意不过滤——保留全部消息便于排查服务器多发命令。
func ParseReplay(raw []byte) (*Replay, error) {
	dec := xorLeonink(raw)
	if !bytes.HasPrefix(dec, []byte("FSRE;")) {
		return nil, fmt.Errorf("缺少 FSRE; 头（解密后前缀 %q）", dec[:min(len(dec), 8)])
	}
	rest := dec[len("FSRE;"):]

	// 第一段是 coding,<gbk|utf8>；gbk 时其余字节转 UTF-8。
	// 切分依据 ";" / ","——GBK 双字节第二字节范围不含这两个 ASCII，字节级切分安全。
	idx := bytes.IndexByte(rest, ';')
	if idx < 0 {
		return nil, fmt.Errorf("头部缺少 coding 段")
	}
	r := &Replay{}
	coding := string(rest[:idx])
	if !strings.HasPrefix(coding, "coding,") {
		return nil, fmt.Errorf("头段 %q 不是 coding,<gbk|utf8>", coding)
	}
	r.Coding = strings.TrimPrefix(coding, "coding,")
	rest = rest[idx+1:]
	if r.Coding == "gbk" {
		decoded, err := simplifiedchinese.GBK.NewDecoder().Bytes(rest)
		if err != nil {
			return nil, fmt.Errorf("GBK 转码失败: %w", err)
		}
		rest = decoded
	}

	for _, seg := range strings.Split(string(rest), ";") {
		if seg == "" {
			continue
		}
		fields := strings.Split(seg, ",")
		// 录像信息行：只收进 Info，不进消息桶
		if fields[0] == "录像信息" && len(fields) >= 3 {
			r.Info = append(r.Info, replayInfoField{Key: fields[1], Value: fields[2]})
			continue
		}
		if len(r.Turns) == 0 {
			r.Turns = append(r.Turns, []string{})
		}
		cur := &r.Turns[len(r.Turns)-1]
		*cur = append(*cur, seg)
		if isTurnEnd(fields[0]) {
			r.Turns = append(r.Turns, []string{})
		}
	}
	// 去掉末尾的空桶（文件以 20 收尾时最后一个桶为空）
	if n := len(r.Turns); n > 0 && len(r.Turns[n-1]) == 0 {
		r.Turns = r.Turns[:n-1]
	}
	return r, nil
}

// isTurnEnd 回合桶边界：20 回合结束（非数字首列宽容直通，与客户端 to_string_key 一致）。
func isTurnEnd(head string) bool {
	return head == "20" || head == "回合结束"
}

// Summary 输出逐回合消息序列摘要：命令 id + 命令名 + 参数骨架。
// redact=true 时纯整数字段替换为 "#"（伤害值等数值脱敏）。
func Summary(r *Replay, redact bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "coding: %s\n", r.Coding)
	for _, f := range r.Info {
		fmt.Fprintf(&b, "录像信息: %s=%s\n", f.Key, f.Value)
	}
	total := 0
	for _, t := range r.Turns {
		total += len(t)
	}
	fmt.Fprintf(&b, "回合桶数: %d（共 %d 条消息）\n", len(r.Turns), total)
	for i, turn := range r.Turns {
		fmt.Fprintf(&b, "== 回合 %d（%d 条）==\n", i+1, len(turn))
		cmds := fs2server.DecodeMsgs(strings.Join(turn, ";"))
		for _, c := range cmds {
			name := c.Name
			if name == strconv.Itoa(c.ID) { // 未收录命令名（如 69）：不重复打印
				name = ""
			}
			fmt.Fprintf(&b, "  %d %s: %s\n", c.ID, name, skeleton(c.Fields, redact))
		}
	}
	return b.String()
}

// skeleton 参数骨架：redact 时纯整数字段 → "#"，其余原样。
// 真机样本实证的混合编码兜底（replay/100001/*.fsrep）：mini 客户端写
// coding,utf8 头，但消息流是服务器 321 GBK 流的原样拼接（如 62 添加战士的
// 名字字段），只有个别命令（65）是 UTF-8——非法 UTF-8 字段按 GBK 转码显示。
func skeleton(fields []string, redact bool) string {
	if len(fields) == 0 {
		return ""
	}
	parts := make([]string, len(fields))
	for i, f := range fields {
		if !utf8.ValidString(f) {
			if dec, err := simplifiedchinese.GBK.NewDecoder().String(f); err == nil {
				f = dec
			}
		}
		if redact && isIntField(f) {
			parts[i] = "#"
		} else {
			parts[i] = f
		}
	}
	return strings.Join(parts, ",")
}

// isIntField 纯整数字段（含负数，如伤害 -496）。
func isIntField(s string) bool {
	_, err := strconv.Atoi(s)
	return err == nil
}

func main() {
	// 手动扫参：任务规定的 CLI 形态是 fsreplay <file.fsrep> [--no-redact]，
	// flag 包要求 flag 前置，不满足该顺序，故自行解析。
	noRedact := false
	file := ""
	for _, a := range os.Args[1:] {
		if strings.HasPrefix(a, "-") && strings.TrimLeft(a, "-") != "no-redact" {
			// 防 fsreplay file --verbose 这类笔误落进文件参数报"读文件失败"的误导错误
			fmt.Fprintf(os.Stderr, "未知参数 %q\n用法: fsreplay <file.fsrep> [--no-redact]\n", a)
			os.Exit(2)
		}
		switch strings.TrimLeft(a, "-") {
		case "no-redact":
			noRedact = true
		default:
			file = a
		}
	}
	if file == "" {
		fmt.Fprintln(os.Stderr, "用法: fsreplay <file.fsrep> [--no-redact]")
		os.Exit(2)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		fmt.Fprintf(os.Stderr, "读文件失败: %v\n", err)
		os.Exit(1)
	}
	r, err := ParseReplay(data)
	if err != nil {
		fmt.Fprintf(os.Stderr, "解析失败: %v\n", err)
		os.Exit(1)
	}
	fmt.Print(Summary(r, !noRedact))
}
