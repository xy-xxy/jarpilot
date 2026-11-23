//go:build linux

package sysinfo

import (
	"os"
	"runtime"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

func parseOSRelease(data string) (name, version string) {
	values := make(map[string]string)
	for _, line := range strings.Split(data, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		if strings.HasPrefix(value, `"`) || strings.HasPrefix(value, "'") {
			if unquoted, err := strconv.Unquote(value); err == nil {
				value = unquoted
			} else {
				value = strings.Trim(value, `"'`)
			}
		}
		values[strings.TrimSpace(key)] = value
	}
	name, version = values["NAME"], values["VERSION_ID"]
	if name == "" {
		name = values["PRETTY_NAME"]
	}
	switch {
	case strings.HasPrefix(strings.ToLower(name), "neokylin"):
		name = "中标麒麟"
	case strings.HasPrefix(strings.ToLower(name), "kylin linux advanced server"):
		name = "银河麒麟"
	case strings.HasPrefix(strings.ToLower(name), "kylin"):
		name = "麒麟"
	}
	return name, version
}

func systemIdentity() (name, version, kernel string, bits int) {
	name = "Linux"
	for _, path := range []string{"/etc/os-release", "/usr/lib/os-release"} {
		data, err := os.ReadFile(path)
		if err == nil {
			if found, release := parseOSRelease(string(data)); found != "" {
				name, version = found, release
			}
			break
		}
	}
	var info unix.Utsname
	if unix.Uname(&info) == nil {
		kernel = unix.ByteSliceToString(info.Release[:])
		machine := unix.ByteSliceToString(info.Machine[:])
		if strings.Contains(machine, "64") || machine == "aarch64" || machine == "s390x" {
			bits = 64
		} else if machine != "" {
			bits = 32
		}
	}
	if bits == 0 {
		if runtime.GOARCH == "amd64" || runtime.GOARCH == "arm64" {
			bits = 64
		} else {
			bits = 32
		}
	}
	return
}
