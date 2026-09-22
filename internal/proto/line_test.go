package proto

import (
	"bufio"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestReadLineLimit(t *testing.T) {
	for _, tc := range []struct {
		input string
		limit int
		want  string
		err   error
	}{
		{"abc\nnext\n", 4, "abc\n", nil},
		{"abc\n", 3, "", ErrLineTooLong},
		{strings.Repeat("x", 10000), 32, "", ErrLineTooLong},
		{"abc", 4, "abc", io.EOF},
	} {
		got, err := ReadLine(bufio.NewReaderSize(strings.NewReader(tc.input), 16), tc.limit)
		if string(got) != tc.want || !errors.Is(err, tc.err) {
			t.Fatalf("got %q, %v; want %q, %v", got, err, tc.want, tc.err)
		}
	}
}
