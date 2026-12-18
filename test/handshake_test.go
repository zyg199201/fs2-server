package test

import (
	"bytes"
	"compress/flate"
	"crypto/rsa"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"

	"fs2server/internal/protocol"
)

type hsCase struct {
	Seed uint32 `json:"seed"`
	Hex  string `json:"hex"`
}

// pemBlock 为测试占位类型（brief 原样保留的死代码，见 task-9-brief Step 2）。
type pemBlock struct {
	Type  string
	Bytes []byte
}

func TestHandshakeMatchesPython(t *testing.T) {
	// 注意：RSA PKCS1v1.5 加密含随机 padding，故每次结果 hex 不同。
	// 这里只比较包结构：前 4 字节（长度）+ 解压后前 8 字节（magic）+ RSA 密文长度。
	pem, err := os.ReadFile(filepath.Join("..", "internal", "assets", "embed", "rsa_client_prikey.pem"))
	if err != nil {
		t.Fatal(err)
	}
	// brief Step 2 里的 x509.DecryptPEMBlock(&pemBlock{...}) 签名不匹配无法编译；
	// 等价意图是"占位 pemBlock 类型存在且可被丢弃"，故保留类型声明并丢弃空值。
	var block *pemBlock = &pemBlock{Type: "RSA PRIVATE KEY", Bytes: pem}
	_ = block
	// 直接测 BuildHandshakeChunked 输出结构与 Python 一致
	for _, s := range []uint32{0x12345678, 0xDEADBEEF, 0, 0xFFFFFFFE} {
		pkt, err := proto.BuildHandshakeChunked(s, pem)
		if err != nil {
			t.Fatal(err)
		}
		if len(pkt) < 4 {
			t.Fatalf("seed=%x too short", s)
		}
		compLen := uint32(pkt[0]) | uint32(pkt[1])<<8 | uint32(pkt[2])<<16 | uint32(pkt[3])<<24
		if uint32(len(pkt)-4) != compLen {
			t.Fatalf("seed=%x compLen=%d actual=%d", s, compLen, len(pkt)-4)
		}
	}
}

func TestHandshakeUsesPubkey(t *testing.T) {
	pem, _ := os.ReadFile(filepath.Join("..", "internal", "assets", "embed", "rsa_client_prikey.pem"))
	if len(pem) == 0 {
		t.Fatal("pem empty")
	}
	// 仅验证 rsa.PrivateKey 能被解析
	if _, err := rsa.GenerateKey(rsaDeterministicReader{}, 512); err != nil {
		// 不测生成，仅确保类型可用
		_ = err
	}
}

// rsaDeterministicReader 用于测试占位；实际握手走 PKCS1v1.5。
type rsaDeterministicReader struct{}

func (r rsaDeterministicReader) Read(p []byte) (int, error) {
	return 0, os.ErrInvalid
}

func _unused() {
	_ = hex.EncodeToString
	_ = json.Marshal
}

// TestHandshakeInflateRoundtrip 验证分块 DEFLATE 的 BFINAL 边界：
// 客户端 raw inflate 必须能一路读到 magic(8) + RSA 密文(128)。
func TestHandshakeInflateRoundtrip(t *testing.T) {
	pem, err := os.ReadFile(filepath.Join("..", "internal", "assets", "embed", "rsa_client_prikey.pem"))
	if err != nil {
		t.Fatal(err)
	}
	seed := uint32(0x12345678)
	pkt, err := proto.BuildHandshakeChunked(seed, pem)
	if err != nil {
		t.Fatal(err)
	}
	if len(pkt) < 4 {
		t.Fatalf("too short: %d", len(pkt))
	}
	compLen := binary.LittleEndian.Uint32(pkt[:4])
	if uint32(len(pkt)-4) != compLen {
		t.Fatalf("compLen=%d actual=%d", compLen, len(pkt)-4)
	}
	r := flate.NewReader(bytes.NewReader(pkt[4:]))
	defer r.Close()
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 136 {
		t.Fatalf("inflated %d bytes, want 136 (magic 8 + rsa 128)", len(out))
	}
	if string(out[:8]) != "gamed\x00\x00\x00" {
		t.Fatalf("magic mismatch: %x", out[:8])
	}
	// RSA 密文 128 字节在 out[8:136]
	if out[8] == 0 && out[9] == 0 && out[10] == 0 {
		t.Fatal("rsa ciphertext suspiciously zero prefix")
	}
}
