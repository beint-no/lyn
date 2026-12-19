package build

import (
	"bufio"
	"io"
	"sync"
)

var outBufs = sync.Pool{New: func() any { return new([]byte) }}

func getBuf(size int) *[]byte {
	bp := outBufs.Get().(*[]byte)
	if cap(*bp) < size {
		*bp = make([]byte, 0, size)
	} else {
		*bp = (*bp)[:0]
	}
	return bp
}

func putBuf(bp *[]byte) {
	if bp == nil || cap(*bp) > 1<<20 {
		return
	}
	*bp = (*bp)[:0]
	outBufs.Put(bp)
}

var bufWriters = sync.Pool{New: func() any { return bufio.NewWriterSize(nil, 4096) }}

func getWriter(w io.Writer) *bufio.Writer {
	bw := bufWriters.Get().(*bufio.Writer)
	bw.Reset(w)
	return bw
}

func putWriter(bw *bufio.Writer) {
	bw.Reset(nil)
	bufWriters.Put(bw)
}
