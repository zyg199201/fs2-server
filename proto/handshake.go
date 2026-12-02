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
// 整条流只有一次 final block（块1），故块0（MAGIC）必须手工 emit 为
// BFINAL=0 的 stored block，否则客户端 raw inflate 会在块0 就 EOF。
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

	// 块0: MAGIC，手工 emit 为 BFINAL=0 的 stored block（BTYPE=00）；
	// 块1: RSA 密文，flate.Writer.Close() 会 emit BFINAL=1。
	comp := []byte{0x00, byte(len(MagicHandshake)), 0, 0xf7, 0xff}
	comp = append(comp, []byte(MagicHandshake)...)

	var block1 []byte
	w2 := &sliceWriter{p: &block1}
	dw2, err := flate.NewWriter(w2, flate.DefaultCompression)
	if err != nil {
		return nil, err
	}
	dw2.Write(cipher)
	if err := dw2.Close(); err != nil {
		return nil, err
	}
	comp = append(comp, block1...)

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
