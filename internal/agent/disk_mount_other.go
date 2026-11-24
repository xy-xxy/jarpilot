//go:build !linux

package agent

func newDiskTool() (*diskTool, string) {
	return nil, "只有 Linux 机器支持在这里挂载磁盘"
}
