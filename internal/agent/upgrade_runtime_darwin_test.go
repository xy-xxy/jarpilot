//go:build darwin

package agent

import "testing"

func TestAgentUpgradeLaunchdPreservation(t *testing.T) {
	for _, tt := range []struct {
		body string
		want bool
	}{
		{`<key>AbandonProcessGroup</key><true/>`, true},
		{`<key>AbandonProcessGroup</key><false/>`, false},
		{`<key>AbandonProcessGroup</key><string>true</string>`, false},
		{`<!-- <key>AbandonProcessGroup</key><true/> -->`, false},
		{`<key>nested</key><dict><key>AbandonProcessGroup</key><true/></dict>`, false},
		{`<key>AbandonProcessGroup</key><true/><key>AbandonProcessGroup</key><false/>`, false},
		{`<key>AbandonProcessGroup</key><true/><key>AbandonProcessGroup</key>`, false},
	} {
		data := []byte(`<plist version="1.0"><dict>` + tt.body + `</dict></plist>`)
		if got := agentLaunchdPreservesChildren(data); got != tt.want {
			t.Errorf("plist %s: got %v, want %v", tt.body, got, tt.want)
		}
	}
	for _, tt := range []struct {
		print string
		want  bool
	}{
		{"\tproperties = keepalive | abandon process group | inferred program\n", true},
		{"properties = abandon process group\n", true},
		{"properties = keepalive\n", false},
		{"arguments = { abandon process group }\n", false},
		{"properties = no abandon process group\n", false},
	} {
		if got := agentLaunchdLoadedPreservesChildren([]byte(tt.print)); got != tt.want {
			t.Errorf("launchctl output %q: got %v", tt.print, got)
		}
	}
}
