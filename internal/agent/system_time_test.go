package agent

import (
	"errors"
	"strings"
	"testing"
	"time"

	"jarpilot/internal/proto"
)

func TestSyncSystemTimeUsesBrowserClockAndZone(t *testing.T) {
	p := proto.SystemTimePayload{ClientUTCMS: 1793000000000, TimeZone: "Asia/Shanghai", EstimatedOneWayMS: 75}
	start := time.UnixMilli(1793000010000)
	calls := 0
	clock := func() time.Time {
		calls++
		if calls == 1 {
			return start
		}
		return start.Add(250 * time.Millisecond)
	}
	var got time.Time
	zoneCalled := false
	info, err := syncSystemTime(p, func(zone string) error {
		zoneCalled = true
		if zone != "Asia/Shanghai" {
			t.Fatalf("zone %q", zone)
		}
		return nil
	}, func(target time.Time) error {
		if !zoneCalled {
			t.Fatal("clock changed before zone")
		}
		got = target
		return nil
	}, clock)
	if err != nil {
		t.Fatal(err)
	}
	if want := time.UnixMilli(p.ClientUTCMS + 325); !got.Equal(want) {
		t.Fatalf("clock target %s, want %s", got, want)
	}
	if info.TimeZone != p.TimeZone || info.OffsetMinutes != 480 {
		t.Fatalf("result %+v", info)
	}
}

func TestSyncSystemTimeRejectsInvalidInputBeforeMutation(t *testing.T) {
	for _, p := range []proto.SystemTimePayload{
		{ClientUTCMS: 1, TimeZone: "Asia/Shanghai"},
		{ClientUTCMS: 1793000000000, TimeZone: "../UTC"},
		{ClientUTCMS: 1793000000000, TimeZone: "Asia/Shanghai", EstimatedOneWayMS: 6000},
	} {
		_, err := syncSystemTime(p, func(string) error { t.Fatal("setZone called"); return nil }, func(time.Time) error { t.Fatal("setClock called"); return nil }, time.Now)
		if err == nil {
			t.Fatalf("accepted %+v", p)
		}
	}
}

func TestSyncSystemTimeReportsPartialFailure(t *testing.T) {
	p := proto.SystemTimePayload{ClientUTCMS: 1793000000000, TimeZone: "Etc/UTC"}
	_, err := syncSystemTime(p, func(string) error { return nil }, func(time.Time) error { return errors.New("permission denied") }, time.Now)
	if err == nil || !strings.Contains(err.Error(), "时区已更新") {
		t.Fatalf("unexpected error: %v", err)
	}
}
