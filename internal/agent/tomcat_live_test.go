package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jarpilot/internal/proto"
)

// TestLiveTomcatPackages deploys real Apache Tomcat packages (without
// starting them) when JARPILOT_LIVE_TOMCAT lists their paths, separated by
// the OS path list separator: only the HTTP port and the shutdown port of
// server.xml change, and the scripts of this platform are runnable.
func TestLiveTomcatPackages(t *testing.T) {
	raw := os.Getenv("JARPILOT_LIVE_TOMCAT")
	if raw == "" {
		t.Skip("JARPILOT_LIVE_TOMCAT is not set")
	}
	for _, archive := range filepath.SplitList(raw) {
		t.Run(filepath.Base(archive), func(t *testing.T) {
			format := "tgz"
			if strings.HasSuffix(archive, ".zip") {
				format = "zip"
			}
			original := filepath.Join(t.TempDir(), "original")
			var err error
			if format == "zip" {
				_, err = extractZip(archive, original, true)
			} else {
				err = extractTarGz(archive, original)
			}
			if err != nil {
				t.Fatal(err)
			}
			before, err := os.ReadFile(filepath.Join(original, "conf", "server.xml"))
			if err != nil {
				t.Fatal(err)
			}
			connector, _, paths := tomcatTestConnector(t)
			p := proto.TomcatInstallPayload{Name: "live", Format: format, Port: 18080, JavaHome: fakeJDK(t), RemoveSamples: true, TransferID: "test"}
			if _, err := connector.TomcatInstall(p, serveArchive(archive)); err != nil {
				t.Fatal(err)
			}
			home := filepath.Join(paths.AppsDir(), "live", "tomcat")
			after, err := os.ReadFile(filepath.Join(home, "conf", "server.xml"))
			if err != nil {
				t.Fatal(err)
			}
			oldLines, newLines := strings.Split(string(before), "\n"), strings.Split(string(after), "\n")
			if len(oldLines) != len(newLines) {
				t.Fatalf("server.xml changed length")
			}
			var changed []string
			for i := range oldLines {
				if oldLines[i] != newLines[i] {
					changed = append(changed, strings.TrimSpace(oldLines[i])+" → "+strings.TrimSpace(newLines[i]))
				}
			}
			if len(changed) != 2 || !strings.Contains(changed[0], `<Server port="-1"`) || !strings.Contains(changed[1], `<Connector port="18080" protocol="HTTP/1.1"`) {
				t.Fatalf("server.xml changes: %q", changed)
			}
			script := filepath.Join(home, "bin", tomcatScript())
			data, err := os.ReadFile(script)
			fi, statErr := os.Stat(script)
			if err != nil || statErr != nil {
				t.Fatal(err, statErr)
			}
			if tomcatScript() == "catalina.sh" && (strings.Contains(string(data), "\r") || fi.Mode()&0o111 == 0) {
				t.Fatalf("catalina.sh not runnable: CR=%v mode=%v", strings.Contains(string(data), "\r"), fi.Mode())
			}
			for _, app := range tomcatSamples {
				if _, err := os.Stat(filepath.Join(home, "webapps", app)); !os.IsNotExist(err) {
					t.Fatalf("sample %s kept", app)
				}
			}
			for _, dir := range []string{"webapps/ROOT", "logs", "temp", "work", "lib"} {
				if _, err := os.Stat(filepath.Join(home, filepath.FromSlash(dir))); err != nil {
					t.Fatalf("%s missing", dir)
				}
			}
			t.Logf("server.xml: %s; %s", changed[0], changed[1])
		})
	}
}
