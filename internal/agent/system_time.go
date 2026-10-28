package agent

import (
	"fmt"
	"regexp"
	"strings"
	"time"
	_ "time/tzdata"

	"jarpilot/internal/proto"
)

var systemTimeZoneName = regexp.MustCompile(`^[A-Za-z0-9_+.-]+(?:/[A-Za-z0-9_+.-]+)*$`)

type SystemTimeInfo struct {
	UTCMS         int64  `json:"utc_ms"`
	LocalTime     string `json:"local_time"`
	TimeZone      string `json:"time_zone"`
	OffsetMinutes int    `json:"offset_minutes"`
}

func currentSystemTime() SystemTimeInfo {
	zone := currentSystemZone()
	if zone == "" {
		zone = "Local"
	}
	return systemTimeInfo(time.Now(), zone)
}

func systemTimeInfo(now time.Time, zone string) SystemTimeInfo {
	loc := time.Local
	if candidate, err := time.LoadLocation(zone); err == nil {
		loc = candidate
	}
	local := now.In(loc)
	_, offset := local.Zone()
	return SystemTimeInfo{UTCMS: now.UnixMilli(), LocalTime: local.Format(time.RFC3339), TimeZone: zone, OffsetMinutes: offset / 60}
}

func validateSystemTimePayload(p proto.SystemTimePayload) error {
	if p.ClientUTCMS < 946684800000 || p.ClientUTCMS > 4102444800000 {
		return fmt.Errorf("电脑时间须在 2000–2100 年之间")
	}
	if p.EstimatedOneWayMS < 0 || p.EstimatedOneWayMS > 5000 {
		return fmt.Errorf("连接延迟估计须在 0–5000 毫秒之间")
	}
	if len(p.TimeZone) == 0 || len(p.TimeZone) > 128 || !systemTimeZoneName.MatchString(p.TimeZone) || p.TimeZone == "." || p.TimeZone == ".." || strings.Contains(p.TimeZone, "../") || strings.HasSuffix(p.TimeZone, "/..") {
		return fmt.Errorf("电脑时区名称无效")
	}
	if _, err := time.LoadLocation(p.TimeZone); err != nil {
		return fmt.Errorf("目标 Agent 不认识电脑时区 %q: %w", p.TimeZone, err)
	}
	return nil
}

func syncSystemTime(p proto.SystemTimePayload, setZone func(string) error, setClock func(time.Time) error, now func() time.Time) (SystemTimeInfo, error) {
	if err := validateSystemTimePayload(p); err != nil {
		return SystemTimeInfo{}, err
	}
	start := now()
	if err := setZone(p.TimeZone); err != nil {
		return SystemTimeInfo{}, fmt.Errorf("设置系统时区失败: %w", err)
	}
	elapsed := now().Sub(start)
	if elapsed < 0 || elapsed > 5*time.Second {
		elapsed = 0
	}
	target := time.UnixMilli(p.ClientUTCMS + p.EstimatedOneWayMS).Add(elapsed)
	if err := setClock(target); err != nil {
		return SystemTimeInfo{}, fmt.Errorf("时区已更新，但设置系统时间失败: %w", err)
	}
	return systemTimeInfo(now(), p.TimeZone), nil
}
