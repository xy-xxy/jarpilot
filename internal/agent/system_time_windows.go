//go:build windows

package agent

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"github.com/yaegashi/wtz.go"
	"golang.org/x/sys/windows"
)

var setSystemTimeProc = windows.NewLazySystemDLL("kernel32.dll").NewProc("SetSystemTime")

func windowsTZUtil() (string, error) {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "tzutil.exe"), nil
}

func currentSystemZone() string {
	tool, err := windowsTZUtil()
	if err != nil {
		return time.Now().Location().String()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, tool, "/g").Output()
	if err != nil {
		return time.Now().Location().String()
	}
	name := strings.TrimSpace(string(out))
	if zone, ok := wtz.WindowsToUnixMap[name]; ok {
		return zone
	}
	return name
}

func platformSetZone(zone string) error {
	name, ok := wtz.UnixToWindowsMap[zone]
	if !ok {
		return fmt.Errorf("Windows 不支持时区 %q 的自动映射", zone)
	}
	tool, err := windowsTZUtil()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, tool, "/s", name).CombinedOutput()
	if err != nil {
		return fmt.Errorf("tzutil /s %s: %w: %s", name, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func platformSetClock(target time.Time) error {
	utc := target.UTC()
	value := windows.Systemtime{Year: uint16(utc.Year()), Month: uint16(utc.Month()), Day: uint16(utc.Day()),
		DayOfWeek: uint16(utc.Weekday()), Hour: uint16(utc.Hour()), Minute: uint16(utc.Minute()),
		Second: uint16(utc.Second()), Milliseconds: uint16(utc.Nanosecond() / 1e6)}
	result, _, err := setSystemTimeProc.Call(uintptr(unsafe.Pointer(&value)))
	if result == 0 {
		return fmt.Errorf("SetSystemTime: %w", err)
	}
	return nil
}
