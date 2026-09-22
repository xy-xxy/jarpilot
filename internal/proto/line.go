package proto

import (
	"bufio"
	"errors"
)

const MaxMessageSize = 32 << 20
const MaxTokenSize = 4096

var ErrLineTooLong = errors.New("control message exceeds size limit")

// ReadLine bounds allocation even when a peer never sends a newline. On error
// callers must close the connection instead of interpreting the remaining bytes.
func ReadLine(r *bufio.Reader, limit int) ([]byte, error) {
	var line []byte
	for {
		part, err := r.ReadSlice('\n')
		if len(part) > limit-len(line) {
			return nil, ErrLineTooLong
		}
		line = append(line, part...)
		if err == bufio.ErrBufferFull {
			continue
		}
		return line, err
	}
}
