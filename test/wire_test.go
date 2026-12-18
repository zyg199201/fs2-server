package test

import (
	"bytes"
	"encoding/hex"
	"testing"

	"fs2server/internal/protocol"
)

// wireGolden 是**跨语言 golden 表**：hex 列不是本文件算出来的，而是先用
// Python 模拟器生成再写死在这里。生成命令（brief §3.4）：
//
//	cd /e/封神2/fs2_emu_dev && PYTHONPATH=. python -c "
//	  from fs2_emu.wire import encode_chunk; import binascii
//	  [print(binascii.hexlify(encode_chunk(p)).decode()) for p in [...]]"
//
// 两个方向的跨语言一致性都由这张表锁定：
//   - TestEncodeChunkGolden      Go 编码  == Python encode_chunk 输出（逐字节）
//   - TestDecodeChunkPythonGolden Go 解码  Python encode_chunk 输出 == 原 payload
//
// 任何位序（LSB-first）或补零差异都会在这张表上露出来。
var wireGolden = []struct {
	name    string
	payload []byte
	hex     string
	bytes   int // 期望输出字节数（独立核对补零边界）
}{
	{"空 payload（只有 EOB）", []byte{}, "0101", 2},
	{"全零 4 字节", []byte{0, 0, 0, 0}, "0000000000000101", 8},
	{"gamed + 3 个 0", []byte("gamed\x00\x00\x00"), "6710066d50066400000000000101", 14},
	{"32 字节升序", bytesRange(32), "0010000230000450000670000890000ab0000cd0000ef0001010011230011450011670011890011ab0011cd0011ef0010101", 50},
	// 256 字节降序（覆盖全部 256 个 byte 值，且高位先出现）
	{"256 字节降序", bytesRangeDesc(255), "ffe00ffdc00ffba00ff9800ff7600ff5400ff3200ff1000fefe00eedc00eeba00ee9800ee7600ee5400ee3200ee1000edfe00dddc00ddba00dd9800dd7600dd5400dd3200dd1000dcfe00ccdc00ccba00cc9800cc7600cc5400cc3200cc1000cbfe00bbdc00bbba00bb9800bb7600bb5400bb3200bb1000bafe00aadc00aaba00aa9800aa7600aa5400aa3200aa1000a9fe0099dc0099ba0099980099760099540099320099100098fe0088dc0088ba0088980088760088540088320088100087fe0077dc0077ba0077980077760077540077320077100076fe0066dc0066ba0066980066760066540066320066100065fe0055dc0055ba0055980055760055540055320055100054fe0044dc0044ba0044980044760044540044320044100043fe0033dc0033ba0033980033760033540033320033100032fe0022dc0022ba0022980022760022540022320022100021fe0011dc0011ba0011980011760011540011320011100010fe0000dc0000ba0000980000760000540000320000100000101", 386},
	{"3 字节", []byte{0x01, 0x02, 0x03}, "012000031010", 6},
	{"4 字节高位", []byte{0xde, 0xad, 0xbe, 0xef}, "ded00abef00e0101", 8},
}

// TestEncodeChunkGolden Go 编码方向：逐条断言与 Python encode_chunk 逐字节一致。
func TestEncodeChunkGolden(t *testing.T) {
	for _, c := range wireGolden {
		assertEncodedHex(t, c.payload, c.hex, c.bytes)
	}
}

// TestDecodeChunkPythonGolden Go 解码方向：把 Python 产出的字节喂给 DecodeChunk，
// 必须原样读出 payload 且 consumed 精确等于 Python 的编码长度。
func TestDecodeChunkPythonGolden(t *testing.T) {
	for _, c := range wireGolden {
		raw, err := hex.DecodeString(c.hex)
		if err != nil {
			t.Fatalf("golden hex 非法 %q: %v", c.hex, err)
		}
		got, consumed := proto.DecodeChunk(raw)
		if !bytes.Equal(got, c.payload) {
			t.Fatalf("%s: Go 解码 Python 输出 = %d 字节，期望 %d 字节 (%x)",
				c.name, len(got), len(c.payload), got)
		}
		if consumed != len(raw) {
			t.Fatalf("%s: consumed=%d，Python 编码长度 %d（consumed 必须含 EOB 后的对齐消耗）",
				c.name, consumed, len(raw))
		}
	}
}

func assertEncodedHex(t *testing.T, payload []byte, wantHex string, wantBytes int) {
	t.Helper()
	got := proto.EncodeChunk(payload)
	if wantBytes > 0 && len(got) != wantBytes {
		t.Fatalf("payload=%q: EncodeChunk 输出 %d 字节，期望 %d", payload, len(got), wantBytes)
	}
	if h := hex.EncodeToString(got); h != wantHex {
		t.Fatalf("payload=%q: Go=%s\n       Python golden=%s", payload, h, wantHex)
	}
}

// bytesRange 生成 [0,1,...,n-1]。
func bytesRange(n int) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = byte(i)
	}
	return out
}

// bytesRangeDesc 生成 [255,254,...,0]（每个 byte 值各出现一次）。
func bytesRangeDesc(top byte) []byte {
	out := make([]byte, 0, 256)
	for i := top; ; i-- {
		out = append(out, i)
		if i == 0 {
			return out
		}
	}
}

// TestEncodeChunkEmpty 空 payload 也是一个合法 chunk（只有 EOB）：
// Python wire.py 的自测表里有 b"" 这一条。
func TestEncodeChunkEmpty(t *testing.T) {
	got := proto.EncodeChunk([]byte{})
	if hex.EncodeToString(got) != "0101" {
		t.Fatalf("空 payload 编码 = %x，期望 0101（1 个 EOB 符号 12 bit 补齐到 2 字节）", got)
	}
	payload, consumed := proto.DecodeChunk(got)
	if payload != nil && len(payload) != 0 {
		t.Fatalf("空 chunk 解出 %d 字节：%x", len(payload), payload)
	}
	if consumed != len(got) {
		t.Fatalf("consumed=%d，期望精确吃掉 %d 字节", consumed, len(got))
	}
}

// TestEncodeChunkRoundtrip 每个 golden payload 都要能原样回读，
// 且 consumed 精确等于编码后的字节数（不多不少 —— 多算会吃掉下一个 chunk）。
func TestEncodeChunkRoundtrip(t *testing.T) {
	payloads := [][]byte{
		{},
		{0, 0, 0, 0},
		[]byte("gamed\x00\x00\x00"),
		bytesRange(32),
		bytesRangeDesc(255),
		{0x01, 0x02, 0x03},
		{0xde, 0xad, 0xbe, 0xef},
	}
	for _, p := range payloads {
		enc := proto.EncodeChunk(p)
		got, consumed := proto.DecodeChunk(enc)
		if !bytes.Equal(got, p) {
			t.Fatalf("payload=%x 回读不一致：%x", p, got)
		}
		if consumed != len(enc) {
			t.Fatalf("payload=%q 长度 %d: consumed=%d，期望 %d",
				p, len(p), consumed, len(enc))
		}
	}
}

// TestDecodeChunkCoalesced 验收 brief「重要 4」：上行是
// [4:len][pid][args...]，TCP 会粘包 —— 两个 chunk 可能到达在同一个 buf 里。
// 连续解码两次，第二次的 consumed 必须从第一次返回值处开始，不能重头数。
func TestDecodeChunkCoalesced(t *testing.T) {
	first := []byte{0x01, 0x02, 0x03}
	second := []byte("ABCDEFGH")
	buf := append(proto.EncodeChunk(first), proto.EncodeChunk(second)...)

	got1, consumed1 := proto.DecodeChunk(buf)
	if !bytes.Equal(got1, first) {
		t.Fatalf("第一个 chunk 解出 %x，期望 %x", got1, first)
	}
	rest := buf[consumed1:]
	if len(rest) != len(proto.EncodeChunk(second)) {
		t.Fatalf("第一次 consumed=%d，剩余 %d 字节，期望 %d（consumed 必须计入 EOB 后的字节对齐）",
			consumed1, len(rest), len(proto.EncodeChunk(second)))
	}

	got2, consumed2 := proto.DecodeChunk(buf[consumed1:])
	if !bytes.Equal(got2, second) {
		t.Fatalf("第二个 chunk 解出 %x，期望 %x", got2, second)
	}
	if consumed2 != len(rest) {
		t.Fatalf("第二次 consumed=%d，期望 %d", consumed2, len(rest))
	}
	if consumed1+consumed2 != len(buf) {
		t.Fatalf("两次 consumed 之和 %d != buf 长度 %d", consumed1+consumed2, len(buf))
	}
}

// TestDecodeChunkPartial 半包：给半个 chunk 必须返回 (nil, 0)，
// **且不吞数据**（buf 一个字节都不能被吃掉，否则下一次 recv 会把碎片丢掉）。
func TestDecodeChunkPartial(t *testing.T) {
	enc := proto.EncodeChunk([]byte{0xde, 0xad, 0xbe, 0xef})
	original := append([]byte(nil), enc...)

	for _, n := range []int{0, 1, 2, 3, 4, len(enc) - 1} {
		partial := enc[:n]
		got, consumed := proto.DecodeChunk(partial)
		if got != nil || consumed != 0 {
			t.Fatalf("前 %d 字节: got=%x consumed=%d，期望 (nil, 0)", n, got, consumed)
		}
		if !bytes.Equal(partial, enc[:n]) {
			t.Fatalf("前 %d 字节：buf 被改动", n)
		}
	}
	if !bytes.Equal(enc, original) {
		t.Fatal("DecodeChunk 改动了传入的 buf")
	}

	// 完整 chunk 前缀也必须是"等数据"：只有凑够 EOB 才能出帧
	if _, c := proto.DecodeChunk(enc[:len(enc)-1]); c != 0 {
		t.Fatalf("缺最后一个字节的 chunk consumed=%d，期望 0", c)
	}
}

// TestDecodeChunkDictRef 本任务不实现字典引用（0x102..0xFFF）：
// 遇到必须按"无法解码"处理 —— 报错且**保留 buf 不动**，不能猜一个字节。
// 0x102 = 0b1_0000_0010_0010，LSB-first 打包后是 12 10 两个字节。
func TestDecodeChunkDictRef(t *testing.T) {
	buf := []byte{0x12, 0x10}
	if _, consumed := proto.DecodeChunk(buf); consumed != 0 {
		t.Fatalf("字典引用符号 consumed=%d，期望 0（不消费）", consumed)
	}
	if _, _, err := proto.DecodeChunkErr(buf); err == nil {
		t.Fatal("字典引用符号应当返回错误")
	} else if !bytes.Equal(buf, []byte{0x12, 0x10}) {
		t.Fatalf("DecodeChunkErr 改动了 buf：%x", buf)
	}
}
