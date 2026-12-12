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
	return strconv.FormatInt(s.size, 10) + ":" + strconv.FormatInt(s.mod, 10) + ":" + strconv.FormatUint(s.ino, 10)
}
