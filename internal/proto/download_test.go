package proto

import "testing"

func TestNormalizeDownloadBase(t *testing.T) {
	for _, raw := range []string{"", "http:///", "ws://server:7700", "http://user:pass@server", "http://server?token=x", "https://server#fragment", "http://server:99999"} {
		if got, err := NormalizeDownloadBase(raw); err == nil {
			t.Errorf("accepted %q as %q", raw, got)
		}
	}
	for _, raw := range []string{"http://server:7700", "https://server/prefix", "https://[::1]:7700"} {
		if got, err := NormalizeDownloadBase(raw + "/"); err != nil || got != raw {
			t.Errorf("got %q, %v; want %q", got, err, raw)
		}
	}
}
