package proto

import (
	"errors"
	"fmt"
)

// proto/wire.go —— fsrunner.exe 的 wire 分帧编解码：12 位定长符号流，LSB-first。
//
// 唯一权威参考是 Python 模拟器 fs2_emu/wire.py（108 行，逆向自 sub_7a16c0 /
// sub_7a14c0 / sub_7a2720）。本文件的 EncodeChunk 与 wire.py:encode_symbols /
// encode_chunk **逐字节一致**（golden 对照见 test/wire_test.go），DecodeChunk 的
// 位偏移算法照抄 wire.py:decode_symbols（含 EOB 后的向上字节对齐）。
//
// 符号语义（wire.py:5-18 的模块 docstring，sub_7a16c0）：
//
//	0x000..0x0FF  literal 单字节，直接输出
//	0x100        重置字典（仅当 decoder+0x75d0 != 0）
//	0x101        EOB —— 结束当前输出块；chunk 边界 == EOB
//	0x102..0xFFF 字典引用（沿 decoder+0x4e8c 的 u16 前驱链回溯输出）
//
// 对齐规则（sub_7a14c0 @0x7a1656）：读完 EOB 后若位偏移非 8 的倍数，位偏移
// 补齐到下一字节边界、读指针同步 +1，因此**每个 chunk 天然字节对齐**。
//
// 帧格式（stub_login.py 第 1-32 行的 4 条"重要"注释）：
//
//	下行 S2C = [4:pid][args...]，**绝不能再加 [4:len] 外层长度** —— 客户端的
//	pak.get_pid() 读的就是 buffer 开头那个 u32，加了长度会把长度当成 pid，包被
//	丢给不相干的 C++ handler。一个 chunk 就是一个完整包。
//	上行 C2S = [4:len][pid][args...]，有长度前缀，TCP 会粘包 —— 所以
//	DecodeChunk 的 consumed 必须精确（含 EOB 后的对齐消耗），且半包时
//	一个字节都不能吞。
//
// **为什么不实现字典引用（0x102..0xFFF）**：wire.py:13-14 原话是"服务器只要发
// 「纯 literal + EOB」就能精确控制每个 chunk 的内容，不需要实现那套 LZ 匹配器"；
// 上行方向客户端同样只发 literal（stub_login.py:7446-7450 的 decode_uplink 拿到
// payload 后直接按 [4:len][pid][args...] 解析，全文件没有一处需要解引用）。
// 两侧都不会产生字典引用符号，因此遇到 >=0x102 的符号按"无法解码"处理：
// 返回 ErrWireDictRef 并**保留 buf 不动**，而不是猜一个字节出来。
const (
	WireSymReset      = 0x100
	WireSymEOB        = 0x101
	WireBitsPerSymbol = 12
	wireSymMask       = 0xFFF
)

// ErrWireIncomplete 表示数据不足以解出一个完整 chunk（半包，或还没读到 EOB）。
// 调用方必须保留 buf、等下一次 recv 再试。
var ErrWireIncomplete = errors.New("wire: 数据不足，等下一次 recv")

// ErrWireDictRef 表示流里出现了字典引用符号（0x102..0xFFF）。本实现只处理
// literal + EOB，见文件头说明。
var ErrWireDictRef = errors.New("wire: 出现字典引用符号，本实现只处理 literal + EOB")

// DecodeChunk 从 buf 开头解码**恰好一个** chunk，返回 (chunk 内容, 消耗的字节数)。
// 数据不足或未遇 EOB 时返回 nil, 0（调用方继续等数据，buf 一个字节都不要丢）。
// EOB 之后的字节对齐消耗也计入 consumed。
func DecodeChunk(buf []byte) ([]byte, int) {
	payload, consumed, _ := DecodeChunkErr(buf)
	return payload, consumed
}

// DecodeChunkErr 是带错误码的版本：区分"等数据"（ErrWireIncomplete）与
// "遇到不支持的字典引用"（ErrWireDictRef）。buf 永不被修改。
func DecodeChunkErr(buf []byte) ([]byte, int, error) {
	total := len(buf) * 8
	bitpos := 0
	var out []byte
	for {
		// sub_7a14c0: avail = (write - read) * 8 - (bitpos & 7)
		if total-bitpos < WireBitsPerSymbol {
			return nil, 0, ErrWireIncomplete
		}
		sym := wireReadSymbol(buf, bitpos)
		bitpos += WireBitsPerSymbol
		switch {
		case sym <= 0xFF:
			out = append(out, byte(sym))
		case sym == WireSymReset:
			// 0x100 重置字典：无输出。服务端不产生它，客户端上行也不会出现，
			// 这里按"跳过"处理，保持帧长不变。
		case sym == WireSymEOB:
			// EOB 后把位偏移向上对齐到字节边界（wire.py:81-83）
			if bitpos%8 != 0 {
				bitpos = (bitpos/8 + 1) * 8
			}
			return out, bitpos / 8, nil
		default:
			return nil, 0, fmt.Errorf("%w: 符号 0x%03x", ErrWireDictRef, sym)
		}
	}
}

// wireReadSymbol 按 12 位 LSB-first 规则从 buf 的 bitpos 处读一个符号。
// 照抄 wire.py:66-79 的跨字节取位逻辑；调用方必须保证 total-bitpos >= 12。
func wireReadSymbol(buf []byte, bitpos int) uint32 {
	idx := bitpos / 8
	off := bitpos % 8
	// 第一字节贡献 (8-off) 位（off=0 时就是整字节）
	acc := uint32(buf[idx]) >> uint(off)
	got := 8 - off
	for got < WireBitsPerSymbol {
		take := 8
		if rem := WireBitsPerSymbol - got; rem < take {
			take = rem
		}
		acc |= uint32(buf[idx+1]) & uint32(wireMask(take)) << uint(got)
		idx++
		got += take
	}
	return acc & wireSymMask
}

func wireMask(bits int) uint32 {
	if bits >= 32 {
		return ^uint32(0)
	}
	return (1 << uint(bits)) - 1
}

// EncodeChunk 把一个 payload 编码成一个 chunk：若干 literal 字节 + EOB，
// 12 位 LSB-first，末尾补 0 到字节边界。对应 wire.py:encode_chunk。
//
// 空 payload 合法（只有 EOB 一个符号，12 bit 补齐到 2 字节 "0101"）。
func EncodeChunk(payload []byte) []byte {
	symbols := len(payload) + 1 // literal 数 + 1 个 EOB
	nbytes := (symbols*WireBitsPerSymbol + 7) / 8
	out := make([]byte, nbytes)
	bit := 0
	for _, b := range payload {
		bit = wirePutSymbol(out, bit, uint32(b))
	}
	bit = wirePutSymbol(out, bit, WireSymEOB)
	// 自检：总位数必须恰好落在 nbytes 里（向上取整到字节）
	if bit <= (nbytes-1)*8 || bit > nbytes*8 {
		panic(fmt.Sprintf("wire: EncodeChunk 位长 %d 与分配字节数 %d 不符", bit, nbytes))
	}
	return out
}

// wirePutSymbol 把符号按 LSB-first 逐位写入 out，返回新的位偏移。
// 符号超出 12 位时直接 panic：调用方只能喂 literal（0..0xFF）与 EOB。
func wirePutSymbol(out []byte, bit int, sym uint32) int {
	if sym > wireSymMask {
		panic(fmt.Sprintf("wire: 符号 0x%03x 超出 12 位范围", sym))
	}
	for i := 0; i < WireBitsPerSymbol; i++ {
		if sym>>uint(i)&1 == 1 {
			out[bit/8] |= 1 << uint(bit%8)
		}
		bit++
	}
	return bit
}
