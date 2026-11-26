//go:build !windows

package upgradebackup

// Other systems let a file be renamed whoever has it open.
func fileBusy(error) bool { return false }

func checkReleased(string) error { return nil }
