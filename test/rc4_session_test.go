package test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/binary"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	"fs2server/internal/protocol"
)

// TestNewKeyChunk 验收握手 chunk2：明文 = [u32 seed LE][n 字节随机]，
// 用**客户端私钥的配对公钥**做 PKCS1v15 加密 —— 客户端拿 CLIENT_PRIKEY 私钥解出来
// 取前 4 字节作为 RC4 seed（stub_login.py:7467-7474）。
// 这里用同一把私钥做私钥解密，验证明文布局与长度。
func TestNewKeyChunk(t *testing.T) {
	pemBytes, err := os.ReadFile(filepath.Join("..", "internal", "assets", "embed", "rsa_client_prikey.pem"))
	if err != nil {
		t.Fatalf("读 embed/rsa_client_prikey.pem: %v", err)
	}
	key, err := parseTestPrikey(pemBytes)
	if err != nil {
		t.Fatalf("解析客户端私钥: %v", err)
	}
	keySize := key.PublicKey.N.BitLen() / 8

	for _, seed := range []uint32{0x00000000, 0xfa381194, 0x12345678} {
		chunk, err := proto.NewKeyChunk(seed, pemBytes, 60)
		if err != nil {
			t.Fatalf("NewKeyChunk(seed=0x%08x): %v", seed, err)
		}
		if len(chunk) != keySize {
			t.Fatalf("seed=0x%08x: chunk 长度 %d，期望密钥模长 %d", seed, len(chunk), keySize)
		}
		plain, err := rsa.DecryptPKCS1v15(rand.Reader, key, chunk)
		if err != nil {
			t.Fatalf("seed=0x%08x: 客户端私钥解不开（PKCS1v15 填充不对）: %v", seed, err)
		}
		if len(plain) != 4+60 {
			t.Fatalf("seed=0x%08x: 明文 %d 字节，期望 4+60=%d", seed, len(plain), 4+60)
		}
		got := binary.LittleEndian.Uint32(plain[:4])
		if got != seed {
			t.Fatalf("seed=0x%08x: 明文前 4 字节 = 0x%08x（seed 不是小端 4 字节）", seed, got)
		}
		if allZero(plain[4:]) {
			t.Fatalf("seed=0x%08x: 尾部随机段全零，randBytes 没有真正随机化", seed)
		}
	}

	// 明文不能超出 PKCS1v15 允许的长度（keySize-11）
	if _, err := proto.NewKeyChunk(0, pemBytes, keySize-10); err == nil {
		t.Fatal("超过 PKCS1v15 上限的 randBytes 应当返回错误")
	}
	if _, err := proto.NewKeyChunk(0, pemBytes, -1); err == nil {
		t.Fatal("负数 randBytes 应当返回错误")
	}
}

// TestUplinkDecrypt 上行 RC4 只在 seed 建立之后才作用；rc4==nil 时原样返回
// （对应 stub_login.py:7448 `if self.rc4 is None: return payload`）。
// seed==0 且未建立 → 原样；seed==0 且已建立 → 仍然要加密（客户端就是拿 0 当 seed）。
func TestUplinkDecrypt(t *testing.T) {
	payload := []byte{0x3c, 0x00, 0x00, 0x00, 0xab, 0xcd}

	if got := proto.UplinkDecrypt(nil, payload); !equalBytes(got, payload) {
		t.Fatalf("rc4==nil 应当原样返回：%x", got)
	}

	dec := proto.NewRC4(0)
	if got := proto.UplinkDecrypt(dec, payload); equalBytes(got, payload) {
		t.Fatal("已建立 RC4（seed=0）却没有改动 payload：上行加密被漏掉了")
	}

	// seed=0 是**合法 seed**（stub_login.py:7469 恒为 0），不是"未建立"的标记。
	// 交叉验证对称性：两把同 seed 的新上下文，一把加密一把解密，必须回到原文。
	a := proto.NewRC4(0)
	b := proto.NewRC4(0)
	enc := a.Transform(payload)
	round := b.Transform(enc)
	if !equalBytes(round, payload) {
		t.Fatalf("RC4 不满足对称性：%x -> %x -> %x", payload, enc, round)
	}
}

func equalBytes(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func allZero(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}

func parseTestPrikey(pemBytes []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, nil
	}
	return x509.ParsePKCS1PrivateKey(block.Bytes)
}
