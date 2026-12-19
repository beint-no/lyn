package filestamp

import (
	"io/fs"
	"strconv"
	"syscall"
)

type Stamp struct {
	size int64
	mod  int64
	ino  uint64
}

func New(fi fs.FileInfo) Stamp {
	s := Stamp{size: fi.Size(), mod: fi.ModTime().UnixNano()}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		s.ino = uint64(st.Ino)
	}
	return s
}

func (s Stamp) String() string {
	var b [64]byte
	p := strconv.AppendInt(b[:0], s.size, 10)
	p = append(p, ':')
	p = strconv.AppendInt(p, s.mod, 10)
	p = append(p, ':')
	p = strconv.AppendUint(p, s.ino, 10)
	return string(p)
}
