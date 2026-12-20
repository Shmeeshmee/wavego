package session

import (
	"bufio"
	"io"
)

// MaxParsedLine is the longest stream line that is parsed. A longer line is written to stream.jsonl as it
// comes, piece by piece, and is not parsed (SPEC §6).
const MaxParsedLine = 16 << 20

// lineBlock is the size of the blocks a line is gathered in; blocks avoid the copies of a growing slice.
const lineBlock = 256 << 10

// lineBuf gathers one line in fixed blocks. The first block is kept for the next line; the others are dropped.
type lineBuf struct {
	blocks [][]byte
	n      int
}

func (lb *lineBuf) add(p []byte) {
	lb.n += len(p)
	for len(p) > 0 {
		if len(lb.blocks) == 0 || len(lb.blocks[len(lb.blocks)-1]) == cap(lb.blocks[len(lb.blocks)-1]) {
			lb.blocks = append(lb.blocks, make([]byte, 0, lineBlock))
		}
		last := &lb.blocks[len(lb.blocks)-1]
		k := min(cap(*last)-len(*last), len(p))
		*last = append(*last, p[:k]...)
		p = p[k:]
	}
}

// bytes returns the gathered line; it is valid until the next reset.
func (lb *lineBuf) bytes() []byte {
	switch len(lb.blocks) {
	case 0:
		return nil
	case 1:
		return lb.blocks[0]
	}
	out := make([]byte, 0, lb.n)
	for _, b := range lb.blocks {
		out = append(out, b...)
	}
	return out
}

// writeTo writes the gathered pieces to w without joining them.
func (lb *lineBuf) writeTo(w io.Writer) {
	for _, b := range lb.blocks {
		_, _ = w.Write(b)
	}
}

func (lb *lineBuf) reset() {
	if len(lb.blocks) > 0 {
		lb.blocks[0] = lb.blocks[0][:0]
		clear(lb.blocks[1:])
		lb.blocks = lb.blocks[:1]
	}
	lb.n = 0
}

// copyLines reads r line by line. Every line is written to w, ending in a newline. A line of at most
// MaxParsedLine bytes is written whole once it is complete and then handed to parse; a longer one is
// written as it comes and never parsed, so at most MaxParsedLine bytes of a line are held. activity is
// called whenever bytes arrive.
func copyLines(r io.Reader, w io.Writer, activity func(), parse func([]byte)) {
	br := bufio.NewReaderSize(r, 64<<10)
	var lb lineBuf
	long := false // the current line is above MaxParsedLine and is being passed through
	for {
		chunk, err := br.ReadSlice('\n')
		if len(chunk) > 0 {
			activity()
			switch {
			case long:
				_, _ = w.Write(chunk)
			case lb.n+len(chunk) > MaxParsedLine:
				long = true
				lb.writeTo(w)
				_, _ = w.Write(chunk)
				lb.blocks = nil // let the gathered blocks go
				lb.n = 0
			default:
				lb.add(chunk)
			}
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		// The line is complete, or the input ended.
		ended := len(chunk) > 0 && chunk[len(chunk)-1] == '\n'
		if long {
			if !ended {
				_, _ = w.Write([]byte{'\n'})
			}
			long = false
		} else if lb.n > 0 {
			if !ended {
				lb.add([]byte{'\n'})
			}
			b := lb.bytes()
			_, _ = w.Write(b)
			parse(b)
		}
		lb.reset()
		if err != nil {
			return
		}
	}
}
