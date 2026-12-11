package build

import (
	"encoding/binary"
	"math/bits"
	"unsafe"
)

const (
	wyp0 = 0xa0761d6478bd642f
	wyp1 = 0xe7037ed1a0b428db
	wyp2 = 0x8ebc6af09c88c6e3
	wyp3 = 0x589965cc75374cc3
)

func wymix(a, b uint64) uint64 {
	hi, lo := bits.Mul64(a, b)
	return hi ^ lo
}

func sum64Seed(b []byte, seed uint64) uint64 {
	n := uint64(len(b))
	seed ^= wyp0
	var a, c uint64
	if n <= 16 {
		if n >= 4 {
			a = uint64(binary.LittleEndian.Uint32(b))<<32 | uint64(binary.LittleEndian.Uint32(b[(n>>3)<<2:]))
			c = uint64(binary.LittleEndian.Uint32(b[n-4:]))<<32 | uint64(binary.LittleEndian.Uint32(b[n-4-((n>>3)<<2):]))
		} else if n > 0 {
			a = uint64(b[0])<<16 | uint64(b[n>>1])<<8 | uint64(b[n-1])
		}
	} else {
		i := n
		p := b
		if i > 48 {
			see1, see2 := seed, seed
			for i > 48 {
				seed = wymix(binary.LittleEndian.Uint64(p)^wyp1, binary.LittleEndian.Uint64(p[8:])^seed)
				see1 = wymix(binary.LittleEndian.Uint64(p[16:])^wyp2, binary.LittleEndian.Uint64(p[24:])^see1)
				see2 = wymix(binary.LittleEndian.Uint64(p[32:])^wyp3, binary.LittleEndian.Uint64(p[40:])^see2)
				p = p[48:]
				i -= 48
			}
			seed ^= see1 ^ see2
		}
		for i > 16 {
			seed = wymix(binary.LittleEndian.Uint64(p)^wyp1, binary.LittleEndian.Uint64(p[8:])^seed)
			p = p[16:]
			i -= 16
		}
		a = binary.LittleEndian.Uint64(b[n-16:])
		c = binary.LittleEndian.Uint64(b[n-8:])
	}
	return wymix(wyp1^n, wymix(a^wyp1, c^seed))
}

func sum64(b []byte) uint64 {
	return sum64Seed(b, 0)
}

func sumString64(s string) uint64 {
	return sum64Seed(unsafe.Slice(unsafe.StringData(s), len(s)), 0)
}

func sum128(b []byte) [16]byte {
	var out [16]byte
	binary.LittleEndian.PutUint64(out[:8], sum64Seed(b, 0))
	binary.LittleEndian.PutUint64(out[8:], sum64Seed(b, wyp2))
	return out
}

type hash64 struct {
	buf []byte
}

func newHash64() *hash64 {
	return &hash64{}
}

func (h *hash64) Write(p []byte) (int, error) {
	h.buf = append(h.buf, p...)
	return len(p), nil
}

func (h *hash64) WriteString(s string) (int, error) {
	h.buf = append(h.buf, s...)
	return len(s), nil
}

func (h *hash64) Sum64() uint64 {
	return sum64(h.buf)
}
