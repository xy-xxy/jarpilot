package agent

import (
	"encoding/binary"
	"reflect"
	"testing"
)

func TestParseDarwinProcessArgs(t *testing.T) {
	want := []string{"java", "-jar", "/path with spaces/app.jar", "", "a\nb", "quoted\"value"}
	raw := make([]byte, 4)
	binary.LittleEndian.PutUint32(raw, uint32(len(want)))
	raw = append(raw, []byte("/real/bin/java\x00\x00\x00")...)
	for _, arg := range want {
		raw = append(raw, append([]byte(arg), 0)...)
	}
	raw = append(raw, []byte("SECRET_ENV=not-an-argument\x00")...)
	executable, got, err := parseDarwinProcessArgs(raw)
	if err != nil || executable != "/real/bin/java" || !reflect.DeepEqual(got, want) {
		t.Fatalf("path=%q args=%q err=%v", executable, got, err)
	}
	for _, bad := range [][]byte{nil, raw[:4], raw[:20]} {
		if _, _, err := parseDarwinProcessArgs(bad); err == nil {
			t.Fatal("truncated data accepted")
		}
	}
}
