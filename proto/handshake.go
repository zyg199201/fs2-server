package proto

import (
	"compress/flate"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/binary"
	"encoding/pem"
	"fmt"
	"io"
)

const (
	MagicHandshake = "gamed\x00\x00\x00"
	xorLUA         = 0xFA5A5A54
	xorCPP         = 0xFA381194
)

// BuildHandshakeChunked 构造分块 DEFLATE 服务器首包。
// 参考 fs2_emu/handshake.py build_handshake_chunked。
// Go 标准库 flate.Writer 不暴露 Sync()，故用两个独立的
// flate.Writer 产生两个 DEFLATE 块（Close() 各自输出完整块）。
func BuildHandshakeChunked(seed uint32, prikeyPEM []byte) ([]byte, error) {
	pub, err := parseClientPubkey(prikeyPEM)
	if err != nil {
		return nil, err
	}

	onRecvKeyVal := seed ^ xorLUA
	raw4 := onRecvKeyVal ^ xorCPP
	raw4Bytes := make([]byte, 4)
	binary.LittleEndian.PutUint32(raw4Bytes, raw4)

	cipher, err := rsa.EncryptPKCS1v15(rand.Reader, pub, raw4Bytes)
	if err != nil {
		return nil, err
	}

	// 块0: MAGIC；块1: RSA 密文。两个独立 flate.Writer 各自输出完整 DEFLATE 流，
	// 拼接后等价于 Python 侧 zlib.compressobj + Z_SYNC_FLUSH + flush。
	var comp []byte
	w0 := &sliceWriter{p: &comp}
	dw0, err := flate.NewWriter(w0, flate.DefaultCompression)
	if err != nil {
		return nil, err
	}
	dw0.Write([]byte(MagicHandshake))
	if err := dw0.Close(); err != nil {
		return nil, err
	}
	w1 := &sliceWriter{p: &comp}
	dw1, err := flate.NewWriter(w1, flate.DefaultCompression)
	if err != nil {
		return nil, err
	}
	dw1.Write(cipher)
	if err := dw1.Close(); err != nil {
		return nil, err
	}

	out := make([]byte, 4+len(comp))
	binary.LittleEndian.PutUint32(out, uint32(len(comp)))
	copy(out[4:], comp)
	return out, nil
}

func parseClientPubkey(pemBytes []byte) (*rsa.PublicKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, fmt.Errorf("handshake: bad PEM")
	}
	key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	return &key.PublicKey, nil
}

// sliceWriter 把 *[]byte 适配为 io.Writer。
type sliceWriter struct {
	p *[]byte
}

func newWriter(p *[]byte) *sliceWriter {
	return &sliceWriter{p: p}
}

func (s *sliceWriter) Write(b []byte) (int, error) {
	*s.p = append(*s.p, b...)
	return len(b), nil
}

func (s *sliceWriter) Read(p []byte) (int, error) {
	return 0, io.EOF
}

var _ crypto.Signer // 占位