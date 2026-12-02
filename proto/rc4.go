package proto

// RC4 是客户端 DisturbFunc2 变体的移植，参考 fs2_emu/rc4.py。
type RC4 struct {
	Seed uint32
	SBox [256]byte
	I, J byte
}

func NewRC4(seed uint32) *RC4 {
	r := &RC4{Seed: seed}
	for i := range r.SBox {
		r.SBox[i] = byte(i)
	}
	k := [4]byte{
		byte(seed),
		byte(seed >> 8),
		byte(seed >> 16),
		byte(seed >> 24),
	}
	j := 0
	for i := 0; i < 256; i++ {
		j = (j + int(r.SBox[i]) + int(k[i&3])) % 256
		r.SBox[i], r.SBox[j] = r.SBox[j], r.SBox[i]
	}
	r.I, r.J = 0, 0
	return r
}

func (r *RC4) next() byte {
	r.I++
	r.J += r.SBox[r.I]
	r.SBox[r.I], r.SBox[r.J] = r.SBox[r.J], r.SBox[r.I]
	return r.SBox[r.SBox[r.I]+r.SBox[r.J]]
}

func (r *RC4) Transform(data []byte) []byte {
	out := make([]byte, len(data))
	for i, b := range data {
		out[i] = b ^ r.next()
	}
	return out
}
