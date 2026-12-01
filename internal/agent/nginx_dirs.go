package agent

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

// nginx writes its error log, pid file, access log and temporary files where
// its build options say, often relative to its prefix: the Windows builds use
// logs\ and temp\ there. The official Windows zip carries both as empty
// folders, which a copy, a browser folder upload or a zip made from the files
// loses, and nginx then refuses to start ("CreateFile() …\logs/error.log
// failed (3: The system cannot find the path specified)"). The Agent creates
// those that are missing.

// nginxDefaultRuntimePaths are nginx's defaults for the options that write
// files, used when the build does not set them.
var nginxDefaultRuntimePaths = map[string]string{
	"--error-log-path":             "logs/error.log",
	"--pid-path":                   "logs/nginx.pid",
	"--http-log-path":              "logs/access.log",
	"--http-client-body-temp-path": "client_body_temp",
	"--http-proxy-temp-path":       "proxy_temp",
	"--http-fastcgi-temp-path":     "fastcgi_temp",
	"--http-uwsgi-temp-path":       "uwsgi_temp",
	"--http-scgi-temp-path":        "scgi_temp",
}

// nginxRuntimeDirsFrom reads `nginx -V` output and returns the directories
// under prefix that those files go into. Absolute paths (a system package's
// /var/log/nginx, say) are its package's to create and are left out.
func nginxRuntimeDirsFrom(versionOutput, prefix string) []string {
	if prefix == "" || !strings.Contains(versionOutput, "configure arguments:") {
		return nil
	}
	paths := make(map[string]string, len(nginxDefaultRuntimePaths))
	for key, value := range nginxDefaultRuntimePaths {
		paths[key] = value
	}
	for _, line := range strings.Split(versionOutput, "\n") {
		_, arguments, ok := strings.Cut(line, "configure arguments:")
		if !ok {
			continue
		}
		for _, field := range strings.Fields(arguments) {
			key, value, ok := strings.Cut(field, "=")
			if _, known := paths[key]; known && ok {
				paths[key] = strings.Trim(value, `'"`)
			}
		}
	}
	seen := map[string]bool{}
	var dirs []string
	for _, value := range paths {
		if value == "" || strings.HasPrefix(value, "/") || strings.HasPrefix(value, `\`) || filepath.IsAbs(value) || filepath.VolumeName(value) != "" {
			continue
		}
		dir := filepath.Dir(filepath.FromSlash(value))
		if dir == "." {
			continue // the prefix itself
		}
		full := filepath.Join(prefix, dir)
		if rel, err := filepath.Rel(prefix, full); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			continue
		}
		if !seen[full] {
			seen[full] = true
			dirs = append(dirs, full)
		}
	}
	sort.Strings(dirs)
	return dirs
}

// ensureNginxRuntimeDirs creates the missing directories this nginx writes
// into under its prefix, and returns those it created. An nginx that cannot
// be run, or a Crest proxy, is left alone.
func ensureNginxRuntimeDirs(ng NginxConfig) ([]string, error) {
	if ng.Type != "nginx" || ng.Prefix == "" {
		return nil, nil
	}
	if info, err := os.Stat(ng.Prefix); err != nil || !info.IsDir() {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), nginxExecTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, ng.Bin, "-V")
	cmd.Dir = ng.Prefix
	out, err := cmd.CombinedOutput()
	if err != nil && len(out) == 0 {
		return nil, nil
	}
	var created []string
	for _, dir := range nginxRuntimeDirsFrom(string(out), ng.Prefix) {
		if _, err := os.Lstat(dir); err == nil || !os.IsNotExist(err) {
			continue
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return created, err
		}
		created = append(created, dir)
	}
	return created, nil
}

// nginxCreatedNote says which directories were created, for the result shown
// on the page.
func nginxCreatedNote(created []string) string {
	if len(created) == 0 {
		return ""
	}
	return "已创建 nginx 运行需要的目录：" + strings.Join(created, "、")
}
