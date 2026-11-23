package agent

import (
	"fmt"
	"io"
)

// Limits shared by every archive the Agent unpacks (JDK, Nacos, binary
// services, frontend ZIPs and frontend rollbacks) so a crafted archive cannot
// exhaust disk space or inodes.
const (
	archiveMaxEntries = 100000
	archiveMaxBytes   = int64(4 << 30)
)

// Overridable in tests.
var (
	archiveEntryLimit = archiveMaxEntries
	archiveByteLimit  = archiveMaxBytes
)

// archiveBudget tracks bytes actually written during extraction; sizes
// declared in archive headers are not trusted.
type archiveBudget struct{ remaining int64 }

func newArchiveBudget() *archiveBudget { return &archiveBudget{remaining: archiveByteLimit} }

func (b *archiveBudget) copy(dst io.Writer, src io.Reader) (int64, error) {
	n, err := io.Copy(dst, io.LimitReader(src, b.remaining+1))
	if n > b.remaining {
		b.remaining = 0
		return n, fmt.Errorf("压缩包解压后超过 %d MiB，拒绝解压", archiveByteLimit>>20)
	}
	b.remaining -= n
	return n, err
}
