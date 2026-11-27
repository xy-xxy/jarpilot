//go:build !windows

package upgradebackup

// Other systems let a file be renamed whoever has it open.
func fileBusy(error) bool { return false }

// Only Windows reports a file blocked by antivirus as its own error.
func fileInfected(error) bool { return false }

func checkReleased(string) error { return nil }
