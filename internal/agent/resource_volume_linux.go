//go:build linux

package agent

func resourceSameVolume(mount, path uint64, _, _ string) bool { return mount == path }
