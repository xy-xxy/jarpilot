package agent

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"jarpilot/internal/proto"
	"jarpilot/internal/securefile"
	"jarpilot/internal/sysinfo"
)

type rpmTestSpec struct {
	Name         string
	Version      string
	Release      string
	Epoch        uint32
	HasEpoch     bool
	Arch         string
	LeadType     uint16
	SourceRPM    string
	HasSourceTag bool
}

func buildTestRPMPackage(s rpmTestSpec) []byte {
	var idx, store bytes.Buffer
	entries := uint32(0)

	addString := func(tag uint32, val string) {
		if val == "" {
			return
		}
		for _, v := range []uint32{tag, 6, uint32(store.Len()), 1} {
			_ = binary.Write(&idx, binary.BigEndian, v)
		}
		store.WriteString(val)
		store.WriteByte(0)
		entries++
	}
	addInt32 := func(tag, val uint32) {
		for store.Len()%4 != 0 {
			store.WriteByte(0)
		}
		for _, v := range []uint32{tag, 4, uint32(store.Len()), 1} {
			_ = binary.Write(&idx, binary.BigEndian, v)
		}
		_ = binary.Write(&store, binary.BigEndian, val)
		entries++
	}

	addString(rpmTagName, s.Name)
	addString(rpmTagVersion, s.Version)
	addString(rpmTagRelease, s.Release)
	if s.HasEpoch {
		addInt32(rpmTagEpoch, s.Epoch)
	}
	addString(rpmTagArch, s.Arch)
	if s.SourceRPM != "" {
		addString(rpmTagSourceRPM, s.SourceRPM)
	}
	if s.HasSourceTag {
		addString(rpmTagSource, "foo-1.0.tar.gz")
	}

	var mainHdr bytes.Buffer
	mainHdr.Write(rpmHeaderMagic)
	for _, v := range []uint32{0, entries, uint32(store.Len())} {
		_ = binary.Write(&mainHdr, binary.BigEndian, v)
	}
	mainHdr.Write(idx.Bytes())
	mainHdr.Write(store.Bytes())

	var out bytes.Buffer
	lead := make([]byte, rpmLeadSize)
	copy(lead, rpmLeadMagic)
	binary.BigEndian.PutUint16(lead[6:8], s.LeadType)
	out.Write(lead)
	out.Write(rpmHeaderSection(map[uint32]string{1000: "sig"}))
	for out.Len()%8 != 0 {
		out.WriteByte(0)
	}
	out.Write(mainHdr.Bytes())
	return out.Bytes()
}

func buildArArchive(members []struct {
	name string
	data []byte
}) []byte {
	var out bytes.Buffer
	out.WriteString("!<arch>\n")
	for _, m := range members {
		var hdr [60]byte
		for i := range hdr {
			hdr[i] = ' '
		}
		copy(hdr[0:16], m.name)
		copy(hdr[16:28], "0")
		copy(hdr[28:34], "0")
		copy(hdr[34:40], "0")
		copy(hdr[40:48], "100644")
		copy(hdr[48:58], fmt.Sprintf("%d", len(m.data)))
		hdr[58] = 0x60
		hdr[59] = '\n'
		out.Write(hdr[:])
		out.Write(m.data)
		if len(m.data)%2 == 1 {
			out.WriteByte('\n')
		}
	}
	return out.Bytes()
}

func buildTestDEBPackage(controlMemberName, controlContent string) []byte {
	var tarBuf bytes.Buffer
	tw := tar.NewWriter(&tarBuf)
	_ = tw.WriteHeader(&tar.Header{
		Name:     "./control",
		Mode:     0o644,
		Size:     int64(len(controlContent)),
		Typeflag: tar.TypeReg,
	})
	_, _ = tw.Write([]byte(controlContent))
	_ = tw.Close()

	controlPayload := tarBuf.Bytes()
	switch controlMemberName {
	case "control.tar.gz":
		var gzBuf bytes.Buffer
		gw := gzip.NewWriter(&gzBuf)
		_, _ = gw.Write(controlPayload)
		_ = gw.Close()
		controlPayload = gzBuf.Bytes()
	case "control.tar.xz":
		controlPayload = []byte("fake-xz-payload")
	}

	// "2.0\n\x00" has odd length (5 bytes) to exercise ar 2-byte alignment padding.
	return buildArArchive([]struct {
		name string
		data []byte
	}{
		{name: "debian-binary", data: []byte("2.0\n!")},
		{name: controlMemberName + "/", data: controlPayload},
		{name: "data.tar.gz", data: []byte("payload")},
	})
}

type tarTestEntry struct {
	name     string
	typeflag byte
	linkname string
	data     []byte
}

func buildTarGzBytes(t *testing.T, entries ...tarTestEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	for _, e := range entries {
		tf := e.typeflag
		if tf == 0 {
			tf = tar.TypeReg
		}
		hdr := &tar.Header{
			Name:     e.name,
			Mode:     0o644,
			Size:     int64(len(e.data)),
			Typeflag: tf,
			Linkname: e.linkname,
		}
		if tf == tar.TypeDir {
			hdr.Mode = 0o755
			hdr.Size = 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if len(e.data) > 0 {
			if _, err := tw.Write(e.data); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func buildZipBytes(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestSysPkgHostProbeAndNonRoot(t *testing.T) {
	id := func() sysinfo.SystemIdentity {
		return sysinfo.SystemIdentity{
			OS:            "linux",
			Arch:          "amd64",
			OSName:        "Rocky Linux",
			OSVersion:     "8.9",
			KernelVersion: "4.18.0-513.el8.x86_64",
			OSBits:        64,
		}
	}

	t.Run("non-linux", func(t *testing.T) {
		m := newSysPkgManager(t.TempDir(), sysPkgHost{
			goos:   "windows",
			goarch: "amd64",
			identity: func() sysinfo.SystemIdentity {
				return sysinfo.SystemIdentity{OS: "windows", Arch: "amd64", OSName: "Windows 10"}
			},
		})
		info := m.Info()
		if info.Supported || info.Reason != "仅支持 Linux 机器安装系统包" {
			t.Fatalf("unexpected non-linux info: %+v", info)
		}
	})

	t.Run("non-root-linux", func(t *testing.T) {
		m := newSysPkgManager(t.TempDir(), sysPkgHost{
			goos:        "linux",
			goarch:      "amd64",
			machineArch: "x86_64",
			geteuid:     func() int { return 1000 },
			identity:    id,
			lookPath: func(name string) (string, error) {
				if name == "dnf" || name == "rpm" {
					return "/usr/bin/" + name, nil
				}
				return "", errors.New("missing")
			},
		})
		info := m.Info()
		if info.Supported || info.Reason != "Agent 不是以 root 运行，无法安装系统包" {
			t.Fatalf("unexpected non-root info: %+v", info)
		}
		if info.MachineArch != "x86_64" || info.OSName != "Rocky Linux" || info.PackageFamily != "rpm" {
			t.Fatalf("expected identity fields populated even when non-root: %+v", info)
		}
	})

	t.Run("missing-managers", func(t *testing.T) {
		m := newSysPkgManager(t.TempDir(), sysPkgHost{
			goos:     "linux",
			goarch:   "arm64",
			geteuid:  func() int { return 0 },
			identity: id,
			lookPath: func(string) (string, error) { return "", errors.New("missing") },
		})
		info := m.Info()
		if info.Supported || !strings.Contains(info.Reason, "rpm 或 dpkg") || info.MachineArch != "aarch64" {
			t.Fatalf("unexpected missing-manager info: %+v", info)
		}
	})
}

func TestRPMPackageMetaAndArchValidation(t *testing.T) {
	dir := t.TempDir()
	rpmWithEpoch := filepath.Join(dir, "openssl.rpm")
	if err := os.WriteFile(rpmWithEpoch, buildTestRPMPackage(rpmTestSpec{
		Name:      "openssl-libs",
		Version:   "1.1.1k",
		Release:   "9.el8",
		Epoch:     1,
		HasEpoch:  true,
		Arch:      "x86_64",
		SourceRPM: "openssl-1.1.1k-9.el8.src.rpm",
	}), 0o600); err != nil {
		t.Fatal(err)
	}
	meta, err := readRPMPackageMeta(rpmWithEpoch)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Name != "openssl-libs" || meta.Version != "1:1.1.1k-9.el8" || meta.Arch != "x86_64" || meta.Source {
		t.Fatalf("unexpected rpm meta: %+v", meta)
	}

	srpmPath := filepath.Join(dir, "foo.src.rpm")
	if err := os.WriteFile(srpmPath, buildTestRPMPackage(rpmTestSpec{
		Name:     "foo",
		Version:  "1.0",
		Release:  "1",
		Arch:     "x86_64",
		LeadType: 1,
	}), 0o600); err != nil {
		t.Fatal(err)
	}
	sMeta, err := readRPMPackageMeta(srpmPath)
	if err != nil || !sMeta.Source {
		t.Fatalf("expected SRPM lead type=1 to be flagged as Source: meta=%+v err=%v", sMeta, err)
	}

	if !rpmArchCompatible("amd64", "x86_64") || !rpmArchCompatible("amd64", "noarch") || rpmArchCompatible("amd64", "aarch64") {
		t.Fatal("amd64 rpm arch compatibility mismatch")
	}
	if !rpmArchCompatible("arm64", "aarch64") || !rpmArchCompatible("arm64", "noarch") || rpmArchCompatible("arm64", "x86_64") {
		t.Fatal("arm64 rpm arch compatibility mismatch")
	}
	if !rpmArchCompatible("386", "i686") || !rpmArchCompatible("386", "i386") || rpmArchCompatible("386", "x86_64") {
		t.Fatal("386 rpm arch compatibility mismatch")
	}
}

func TestDEBPackageMetaAndDpkgDebFallback(t *testing.T) {
	dir := t.TempDir()
	controlText := strings.Join([]string{
		"Package: google-chrome-stable",
		"Version: 120.0.6099.109-1",
		"Description: Web browser from Google",
		" Multi-line description folding line",
		" .",
		" Another paragraph",
		"Architecture: amd64",
		"",
	}, "\n")

	gzDeb := "0001_chrome.deb"
	if err := os.WriteFile(filepath.Join(dir, gzDeb), buildTestDEBPackage("control.tar.gz", controlText), 0o600); err != nil {
		t.Fatal(err)
	}
	meta, err := readDEBPackageMeta(context.Background(), sysPkgHost{}, dir, gzDeb)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Name != "google-chrome-stable" || meta.Version != "120.0.6099.109-1" || meta.Arch != "amd64" {
		t.Fatalf("unexpected deb meta: %+v", meta)
	}

	xzDeb := "0002_xzpkg.deb"
	if err := os.WriteFile(filepath.Join(dir, xzDeb), buildTestDEBPackage("control.tar.xz", ""), 0o600); err != nil {
		t.Fatal(err)
	}
	var gotArgs []string
	host := sysPkgHost{
		lookPath: func(name string) (string, error) {
			if name == "dpkg-deb" {
				return "/usr/bin/dpkg-deb", nil
			}
			return "", errors.New("missing")
		},
		runCmd: func(_ context.Context, cmdDir string, _ []string, name string, args ...string) (sysPkgCmdResult, error) {
			if cmdDir != dir || name != "dpkg-deb" {
				t.Fatalf("unexpected command dir=%q name=%q", cmdDir, name)
			}
			gotArgs = append([]string(nil), args...)
			return sysPkgCmdResult{
				Output:   "Package: libgbm1\nVersion: 22.3.6-1+deb12u1\nArchitecture: amd64\n",
				ExitCode: 0,
			}, nil
		},
	}
	xzMeta, err := readDEBPackageMeta(context.Background(), host, dir, xzDeb)
	if err != nil {
		t.Fatal(err)
	}
	if xzMeta.Name != "libgbm1" || xzMeta.Version != "22.3.6-1+deb12u1" || xzMeta.Arch != "amd64" {
		t.Fatalf("unexpected xz deb meta: %+v", xzMeta)
	}
	if len(gotArgs) < 2 || gotArgs[0] != "-f" || gotArgs[1] != "./"+xzDeb {
		t.Fatalf("dpkg-deb was not invoked with ./<safeFile>: %v", gotArgs)
	}
}

func TestArchiveSecurityAndSanitization(t *testing.T) {
	validRPM := buildTestRPMPackage(rpmTestSpec{
		Name: "nss", Version: "3.90.0", Release: "2.el8", Arch: "x86_64", SourceRPM: "nss.src.rpm",
	})
	validDEB := buildTestDEBPackage("control.tar", "Package: libnss3\nVersion: 2:3.87-1\nArchitecture: amd64\n")

	t.Run("ignores-macos-junk-and-sanitizes-leading-dash", func(t *testing.T) {
		arcPath := filepath.Join(t.TempDir(), "pkgs.tar.gz")
		raw := buildTarGzBytes(t,
			tarTestEntry{name: "./", typeflag: tar.TypeDir},
			tarTestEntry{name: "__MACOSX/._nss.rpm", data: []byte("junk")},
			tarTestEntry{name: "sub/._hidden.rpm", data: []byte("junk")},
			tarTestEntry{name: "sub/.DS_Store", data: []byte("junk")},
			tarTestEntry{name: "sub/--evil-flag=sh.rpm", data: validRPM},
		)
		if err := os.WriteFile(arcPath, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		dest := filepath.Join(t.TempDir(), "batch")
		if err := os.MkdirAll(dest, 0o700); err != nil {
			t.Fatal(err)
		}
		format, pkgs, err := extractSysPkgArchive("tgz", arcPath, dest)
		if err != nil {
			t.Fatal(err)
		}
		if format != "rpm" || len(pkgs) != 1 {
			t.Fatalf("expected 1 rpm, got format=%q pkgs=%+v", format, pkgs)
		}
		if strings.HasPrefix(pkgs[0].SafeFile, "-") || !strings.HasPrefix(pkgs[0].SafeFile, "0001_") {
			t.Fatalf("unsafe staged filename: %q", pkgs[0].SafeFile)
		}
	})

	t.Run("rejects-traversal-symlink-empty-and-mixed", func(t *testing.T) {
		cases := map[string][]byte{
			"path-traversal": buildTarGzBytes(t, tarTestEntry{name: "../escape.rpm", data: validRPM}),
			"abs-path":       buildTarGzBytes(t, tarTestEntry{name: "/etc/escape.rpm", data: validRPM}),
			"symlink":        buildTarGzBytes(t, tarTestEntry{name: "link.rpm", typeflag: tar.TypeSymlink, linkname: "target"}),
			"empty":          buildTarGzBytes(t, tarTestEntry{name: "README.txt", data: []byte("hi")}),
			"mixed-formats": buildTarGzBytes(t,
				tarTestEntry{name: "a.rpm", data: validRPM},
				tarTestEntry{name: "b.deb", data: validDEB},
			),
		}
		for name, raw := range cases {
			t.Run(name, func(t *testing.T) {
				arcPath := filepath.Join(t.TempDir(), "bad.tgz")
				if err := os.WriteFile(arcPath, raw, 0o600); err != nil {
					t.Fatal(err)
				}
				dest := filepath.Join(t.TempDir(), "out")
				_ = os.MkdirAll(dest, 0o700)
				if _, _, err := extractSysPkgArchive("tgz", arcPath, dest); err == nil {
					t.Fatalf("expected %s archive to be rejected", name)
				}
			})
		}
	})

	t.Run("enforces-entry-limit", func(t *testing.T) {
		oldLimit := sysPkgArchiveEntryLimit
		t.Cleanup(func() { sysPkgArchiveEntryLimit = oldLimit })
		sysPkgArchiveEntryLimit = 2

		raw := buildZipBytes(t, map[string][]byte{
			"1.rpm": validRPM,
			"2.rpm": validRPM,
			"3.rpm": validRPM,
		})
		arcPath := filepath.Join(t.TempDir(), "many.zip")
		if err := os.WriteFile(arcPath, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		dest := filepath.Join(t.TempDir(), "out")
		_ = os.MkdirAll(dest, 0o700)
		if _, _, err := extractSysPkgArchive("zip", arcPath, dest); err == nil || !strings.Contains(err.Error(), "上限") {
			t.Fatalf("expected entry limit error, got %v", err)
		}
	})
}

func TestRPMPreflightCoreWarningsAndStreamingInstall(t *testing.T) {
	dataDir := t.TempDir()
	fakeRoot := t.TempDir()

	// Create fake installed executables and shared libraries for executable scanning.
	for _, rel := range []string{
		"usr/bin/google-chrome-stable",
		"opt/google/chrome/chrome",
		"usr/lib64/libgbm.so.1.0.0",
	} {
		full := filepath.Join(fakeRoot, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	var dbMu sync.Mutex
	installedDB := map[string]string{
		"glibc": "0:2.28-1.el8",
		"zlib":  "0:1.2.11-17.el8",
	}
	installStarted := make(chan struct{})
	allowFinish := make(chan struct{})

	host := sysPkgHost{
		goos:        "linux",
		goarch:      "amd64",
		machineArch: "x86_64",
		geteuid:     func() int { return 0 },
		identity: func() sysinfo.SystemIdentity {
			return sysinfo.SystemIdentity{OS: "linux", Arch: "amd64", OSName: "Rocky Linux", OSVersion: "8.9", KernelVersion: "4.18.0"}
		},
		lookPath: func(name string) (string, error) {
			if name == "dnf" || name == "rpm" {
				return "/usr/bin/" + name, nil
			}
			return "", errors.New("not found")
		},
		statFile: func(p string) (os.FileInfo, error) {
			return os.Stat(filepath.Join(fakeRoot, strings.TrimPrefix(p, "/")))
		},
		runCmd: func(_ context.Context, dir string, _ []string, name string, args ...string) (sysPkgCmdResult, error) {
			switch {
			case name == "rpm" && len(args) > 0 && args[0] == "-q":
				dbMu.Lock()
				defer dbMu.Unlock()
				var lines []string
				for _, pkg := range args[4:] {
					if ver, ok := installedDB[pkg]; ok {
						lines = append(lines, pkg+"\t"+ver)
					} else {
						lines = append(lines, fmt.Sprintf("package %s is not installed", pkg))
					}
				}
				return sysPkgCmdResult{Output: strings.Join(lines, "\n") + "\n", ExitCode: 1}, nil

			case name == "dnf" && len(args) > 1 && args[0] == "install" && args[1] == "--assumeno":
				for _, arg := range args[4:] {
					if !strings.HasPrefix(arg, "./0") {
						t.Fatalf("expected ./000x_ relative path argument, got %q", arg)
					}
					if _, err := os.Stat(filepath.Join(dir, arg)); err != nil {
						t.Fatalf("staged package missing in cmd.Dir: %v", err)
					}
				}
				// dnf --assumeno returns exit code 1 with "Operation aborted." when dependencies resolve cleanly!
				return sysPkgCmdResult{
					Output:   "Dependencies resolved.\nTransaction Summary\nInstall 2 Packages\nUpgrade 1 Package\nIs this ok [y/N]: Operation aborted.\n",
					ExitCode: 1,
				}, nil

			case name == "rpm" && len(args) > 1 && args[0] == "-Uvh" && args[1] == "--test":
				return sysPkgCmdResult{Output: "Verifying...\nPreparing...\n", ExitCode: 0}, nil

			case name == "rpm" && len(args) > 0 && args[0] == "-ql":
				return sysPkgCmdResult{
					Output:   "/usr/lib64/libgbm.so.1.0.0\n/opt/google/chrome/chrome\n/usr/bin/google-chrome-stable\n/usr/share/doc/chrome/README\n",
					ExitCode: 0,
				}, nil
			}
			return sysPkgCmdResult{}, fmt.Errorf("unexpected runCmd: %s %v", name, args)
		},
		streamCmd: func(_ context.Context, _ string, _ []string, out io.Writer, name string, args ...string) (int, error) {
			if name != "dnf" {
				return 1, fmt.Errorf("expected dnf install, got %s", name)
			}
			_, _ = out.Write([]byte("Installing : libgbm-21.3.0-1.el8.x86_64 1/3\n"))
			close(installStarted)
			<-allowFinish
			_, _ = out.Write([]byte("Upgrading  : glibc-2.28-9.el8.x86_64 2/3\n"))
			_, _ = out.Write([]byte("Installing : google-chrome-stable-120.0-1.x86_64 3/3\nComplete!\n"))
			dbMu.Lock()
			installedDB["libgbm"] = "0:21.3.0-1.el8"
			installedDB["glibc"] = "0:2.28-9.el8"
			installedDB["google-chrome-stable"] = "0:120.0-1"
			dbMu.Unlock()
			return 0, nil
		},
	}

	mgr := newSysPkgManager(dataDir, host)
	mgr.streamMaxBytes = 140 // small buffer to exercise head truncation

	archive := buildTarGzBytes(t,
		tarTestEntry{name: "google-chrome-stable.rpm", data: buildTestRPMPackage(rpmTestSpec{
			Name: "google-chrome-stable", Version: "120.0", Release: "1", Arch: "x86_64", SourceRPM: "chrome.src.rpm",
		})},
		tarTestEntry{name: "libgbm.rpm", data: buildTestRPMPackage(rpmTestSpec{
			Name: "libgbm", Version: "21.3.0", Release: "1.el8", Arch: "x86_64", SourceRPM: "mesa.src.rpm",
		})},
		tarTestEntry{name: "glibc.rpm", data: buildTestRPMPackage(rpmTestSpec{
			Name: "glibc", Version: "2.28", Release: "9.el8", Arch: "x86_64", SourceRPM: "glibc.src.rpm",
		})},
		tarTestEntry{name: "zlib.rpm", data: buildTestRPMPackage(rpmTestSpec{
			Name: "zlib", Version: "1.2.11", Release: "17.el8", Arch: "x86_64", SourceRPM: "zlib.src.rpm",
		})},
	)

	view, err := mgr.Preflight(proto.SystemPkgPreflightPayload{Filename: "chrome-deps.tar.gz", Size: int64(len(archive))}, func(dst string) error {
		return os.WriteFile(dst, archive, 0o600)
	})
	if err != nil {
		t.Fatalf("Preflight failed: %v", err)
	}
	if view.State != sysPkgStatePreflightReady || view.Format != "rpm" || view.Tool != "dnf" || view.TotalPackages != 4 {
		t.Fatalf("unexpected preflight view: %+v", view)
	}
	if len(view.NewPackages) != 2 || len(view.UpgradePackages) != 1 || !view.UpgradePackages[0].Core {
		t.Fatalf("unexpected package classification: new=%+v upgrade=%+v", view.NewPackages, view.UpgradePackages)
	}
	if len(view.CoreWarnings) != 1 || !strings.Contains(view.CoreWarnings[0], "glibc（2.28-1.el8 -> 2.28-9.el8）") {
		t.Fatalf("expected core warning for glibc upgrade, got: %+v", view.CoreWarnings)
	}
	if !strings.Contains(view.PreflightOutput, "zlib (1.2.11-17.el8)") {
		t.Fatalf("expected skipped identical package note in preflight output: %q", view.PreflightOutput)
	}

	batchDir := filepath.Join(dataDir, "run", "syspkg-"+view.BatchID)
	if _, err := os.Stat(batchDir); err != nil {
		t.Fatalf("expected staged batch directory to exist during preflight_ready: %v", err)
	}

	startedView, err := mgr.Install(proto.SystemPkgInstallPayload{BatchID: view.BatchID})
	if err != nil || startedView.State != sysPkgStateInstalling {
		t.Fatalf("Install start failed: view=%+v err=%v", startedView, err)
	}

	<-installStarted

	// Single-instance mutex must reject concurrent preflight, install and cancel while installing.
	if _, err := mgr.Preflight(proto.SystemPkgPreflightPayload{Filename: "x.tgz"}, func(string) error { return nil }); err == nil {
		t.Fatal("expected concurrent preflight during installing to be rejected")
	}
	if _, err := mgr.Install(proto.SystemPkgInstallPayload{BatchID: view.BatchID}); err == nil {
		t.Fatal("expected duplicate install during installing to be rejected")
	}
	if err := mgr.Cancel(proto.SystemPkgCancelPayload{BatchID: view.BatchID}); err == nil {
		t.Fatal("expected cancel during installing to be rejected")
	}

	firstChunk, err := mgr.Output(proto.SystemPkgOutputPayload{BatchID: view.BatchID, Offset: 0, WaitMS: 200})
	if err != nil {
		t.Fatal(err)
	}
	if firstChunk.Done || firstChunk.Offset == 0 {
		t.Fatalf("expected partial live output while installing: %+v", firstChunk)
	}

	close(allowFinish)

	// Poll from offset 0 after buffer overflow to verify Truncated=true and final completion.
	var finalOut *proto.SystemPkgOutputResult
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		res, err := mgr.Output(proto.SystemPkgOutputPayload{BatchID: view.BatchID, Offset: 0, WaitMS: 200})
		if err != nil {
			t.Fatal(err)
		}
		if res.Done {
			finalOut = res
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if finalOut == nil {
		t.Fatal("timed out waiting for install completion")
	}
	if !finalOut.Truncated || finalOut.ExitCode != 0 || finalOut.State != sysPkgStateSucceeded || finalOut.Batch == nil {
		t.Fatalf("unexpected final output result: %+v", finalOut)
	}
	if len(finalOut.Batch.ChangedPackages) != 3 {
		t.Fatalf("expected 3 changed packages (libgbm, glibc, google-chrome-stable), got: %+v", finalOut.Batch.ChangedPackages)
	}
	if len(finalOut.Batch.Executables) != 2 || finalOut.Batch.Executables[0] != "/usr/bin/google-chrome-stable" || finalOut.Batch.Executables[1] != "/opt/google/chrome/chrome" {
		t.Fatalf("unexpected filtered executables (should exclude .so): %+v", finalOut.Batch.Executables)
	}
	if _, err := os.Stat(batchDir); !os.IsNotExist(err) {
		t.Fatalf("expected batch directory to be cleaned up before Done, err=%v", err)
	}
}

func TestDEBPartialFailureAndPreflightFailureCleanup(t *testing.T) {
	dataDir := t.TempDir()
	fakeRoot := t.TempDir()
	binPath := filepath.Join(fakeRoot, "usr/bin/chromium")
	if err := os.MkdirAll(filepath.Dir(binPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binPath, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	installed := map[string]string{}
	failDryRun := true

	host := sysPkgHost{
		goos:        "linux",
		goarch:      "amd64",
		machineArch: "x86_64",
		geteuid:     func() int { return 0 },
		identity: func() sysinfo.SystemIdentity {
			return sysinfo.SystemIdentity{OS: "linux", Arch: "amd64", OSName: "Ubuntu", OSVersion: "22.04"}
		},
		lookPath: func(name string) (string, error) {
			switch name {
			case "apt-get", "dpkg", "dpkg-query":
				return "/usr/bin/" + name, nil
			}
			return "", errors.New("missing")
		},
		statFile: func(p string) (os.FileInfo, error) {
			return os.Stat(filepath.Join(fakeRoot, strings.TrimPrefix(p, "/")))
		},
		runCmd: func(_ context.Context, _ string, _ []string, name string, args ...string) (sysPkgCmdResult, error) {
			switch name {
			case "dpkg-query":
				mu.Lock()
				defer mu.Unlock()
				var lines []string
				for _, pkg := range args[3:] {
					if ver, ok := installed[pkg]; ok {
						lines = append(lines, fmt.Sprintf("%s\tii \t%s", pkg, ver))
					}
				}
				return sysPkgCmdResult{Output: strings.Join(lines, "\n"), ExitCode: 1}, nil
			case "apt-get":
				if failDryRun {
					return sysPkgCmdResult{
						Output:   "The following packages have unmet dependencies:\n chromium : Depends: libatk1.0-0 but it is not installable\n",
						ExitCode: 100,
					}, nil
				}
				return sysPkgCmdResult{Output: "Inst libnss3 (2:3.87-1 local)\nInst chromium (120.0-1 local)\n", ExitCode: 0}, nil
			case "dpkg":
				if len(args) > 0 && args[0] == "-L" {
					return sysPkgCmdResult{Output: "/usr/bin/chromium\n", ExitCode: 0}, nil
				}
			}
			return sysPkgCmdResult{}, fmt.Errorf("unexpected cmd %s %v", name, args)
		},
		streamCmd: func(_ context.Context, _ string, _ []string, out io.Writer, _ string, _ ...string) (int, error) {
			_, _ = out.Write([]byte("Unpacking libnss3 ...\nSetting up libnss3 ...\nUnpacking chromium ...\ndpkg: error processing package chromium (--configure): post-installation script returned 1\n"))
			mu.Lock()
			installed["libnss3"] = "2:3.87-1"
			mu.Unlock()
			return 100, errors.New("apt-get 退出码 100")
		},
	}

	mgr := newSysPkgManager(dataDir, host)
	debZip := buildZipBytes(t, map[string][]byte{
		"libnss3.deb":  buildTestDEBPackage("control.tar.gz", "Package: libnss3\nVersion: 2:3.87-1\nArchitecture: amd64\n"),
		"chromium.deb": buildTestDEBPackage("control.tar.gz", "Package: chromium\nVersion: 120.0-1\nArchitecture: amd64\n"),
	})

	// 1. Preflight failure must immediately remove temporary directories.
	if _, err := mgr.Preflight(proto.SystemPkgPreflightPayload{Filename: "deps.zip", Size: int64(len(debZip))}, func(dst string) error {
		return os.WriteFile(dst, debZip, 0o600)
	}); err == nil || !strings.Contains(err.Error(), "libatk1.0-0") {
		t.Fatalf("expected unmet dependency error, got: %v", err)
	}
	entries, _ := os.ReadDir(filepath.Join(dataDir, "run"))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "syspkg-") || strings.HasPrefix(e.Name(), ".dl-syspkg-") {
			t.Fatalf("failed preflight leaked temporary entry: %s", e.Name())
		}
	}

	// 2. Partial failure during install still reports changed packages and cleans up temp dir.
	failDryRun = false
	view, err := mgr.Preflight(proto.SystemPkgPreflightPayload{Filename: "deps.zip", Size: int64(len(debZip))}, func(dst string) error {
		return os.WriteFile(dst, debZip, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Install(proto.SystemPkgInstallPayload{BatchID: view.BatchID}); err != nil {
		t.Fatal(err)
	}

	var doneRes *proto.SystemPkgOutputResult
	for i := 0; i < 100; i++ {
		res, err := mgr.Output(proto.SystemPkgOutputPayload{BatchID: view.BatchID, Offset: 0, WaitMS: 100})
		if err != nil {
			t.Fatal(err)
		}
		if res.Done {
			doneRes = res
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if doneRes == nil || doneRes.State != sysPkgStateFailed || doneRes.ExitCode != 100 {
		t.Fatalf("expected failed install result, got: %+v", doneRes)
	}
	if len(doneRes.Batch.ChangedPackages) != 1 || doneRes.Batch.ChangedPackages[0].Name != "libnss3" {
		t.Fatalf("expected partially installed libnss3 in ChangedPackages, got: %+v", doneRes.Batch.ChangedPackages)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "run", "syspkg-"+view.BatchID)); !os.IsNotExist(err) {
		t.Fatalf("expected temp batch dir removed after failed install, err=%v", err)
	}
}

func TestAgentRestartRecoversInFlightStateAndControlDispatch(t *testing.T) {
	dataDir := t.TempDir()
	runDir := filepath.Join(dataDir, "run")
	orphanDir := filepath.Join(runDir, "syspkg-orphan999")
	if err := os.MkdirAll(orphanDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(orphanDir, "0001_a.rpm"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	inFlight := persistedSysPkgState{
		Batch: proto.SystemPkgBatchView{
			BatchID:       "batch-crash-01",
			State:         sysPkgStateInstalling,
			ArchiveName:   "deps.tar.gz",
			Format:        "rpm",
			Tool:          "dnf",
			TotalPackages: 5,
			StartedAt:     "2026-12-04T09:00:00Z",
		},
	}
	raw, _ := json.Marshal(inFlight)
	if err := securefile.WriteFile(filepath.Join(runDir, "system_pkg_state.json"), raw); err != nil {
		t.Fatal(err)
	}

	host := sysPkgHost{
		goos:        "linux",
		goarch:      "amd64",
		machineArch: "x86_64",
		geteuid:     func() int { return 0 },
		identity:    func() sysinfo.SystemIdentity { return sysinfo.SystemIdentity{OS: "linux", Arch: "amd64"} },
		lookPath: func(name string) (string, error) {
			if name == "rpm" {
				return "/bin/rpm", nil
			}
			return "", errors.New("missing")
		},
	}
	mgr := newSysPkgManager(dataDir, host)

	if _, err := os.Stat(orphanDir); !os.IsNotExist(err) {
		t.Fatalf("expected orphan syspkg-* directory removed on startup, err=%v", err)
	}

	c := &Connector{paths: NewPaths(dataDir), mgr: NewManager(&AgentConfig{}, NewPaths(dataDir))}
	c.setSysPkgMgrForTest(mgr)

	respRaw, err := c.handle(&proto.Message{Action: proto.ActionSystemPkgInfo})
	if err != nil {
		t.Fatal(err)
	}
	var info proto.SystemPkgInfoResult
	if err := json.Unmarshal(respRaw, &info); err != nil {
		t.Fatal(err)
	}
	if info.Batch == nil || info.Batch.State != sysPkgStateFailed || info.Batch.Error != "Agent 在系统包安装期间重启，请检查机器包状态" {
		t.Fatalf("expected interrupted installing batch marked failed, got: %+v", info.Batch)
	}

	outPayload, _ := json.Marshal(proto.SystemPkgOutputPayload{BatchID: "batch-crash-01", Offset: 0})
	outRaw, err := c.handle(&proto.Message{Action: proto.ActionSystemPkgOutput, Payload: outPayload})
	if err != nil {
		t.Fatal(err)
	}
	var outRes proto.SystemPkgOutputResult
	if err := json.Unmarshal(outRaw, &outRes); err != nil {
		t.Fatal(err)
	}
	if !outRes.Done || outRes.State != sysPkgStateFailed || outRes.ExitCode != -1 {
		t.Fatalf("expected output request on recovered batch to return Done=true failed: %+v", outRes)
	}
}

func TestPreflightCancelExpiryAndRepoCacheFallback(t *testing.T) {
	dataDir := t.TempDir()
	var ranRPMTest bool
	host := sysPkgHost{
		goos:        "linux",
		goarch:      "amd64",
		machineArch: "x86_64",
		geteuid:     func() int { return 0 },
		identity:    func() sysinfo.SystemIdentity { return sysinfo.SystemIdentity{OS: "linux", Arch: "amd64"} },
		lookPath: func(name string) (string, error) {
			if name == "yum" || name == "rpm" {
				return "/usr/bin/" + name, nil
			}
			return "", errors.New("missing")
		},
		runCmd: func(_ context.Context, _ string, _ []string, name string, args ...string) (sysPkgCmdResult, error) {
			switch {
			case name == "rpm" && len(args) > 0 && args[0] == "-q":
				return sysPkgCmdResult{Output: "package nss is not installed\n", ExitCode: 1}, nil
			case name == "yum":
				return sysPkgCmdResult{Output: "Cannot find a valid baseurl for repo: base/7/x86_64\n", ExitCode: 1}, nil
			case name == "rpm" && len(args) > 1 && args[0] == "-Uvh" && args[1] == "--test":
				for _, a := range args {
					if a == "--nodeps" {
						t.Fatal("--nodeps must never be passed by default")
					}
				}
				ranRPMTest = true
				return sysPkgCmdResult{Output: "Preparing...\n", ExitCode: 0}, nil
			}
			return sysPkgCmdResult{}, fmt.Errorf("unexpected cmd %s %v", name, args)
		},
	}

	mgr := newSysPkgManager(dataDir, host)
	arc := buildTarGzBytes(t, tarTestEntry{
		name: "nss.rpm",
		data: buildTestRPMPackage(rpmTestSpec{Name: "nss", Version: "3.90", Release: "1.el7", Arch: "x86_64", SourceRPM: "nss.src.rpm"}),
	})

	view, err := mgr.Preflight(proto.SystemPkgPreflightPayload{Filename: "nss.tgz", Size: int64(len(arc))}, func(dst string) error {
		return os.WriteFile(dst, arc, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
	if !ranRPMTest || view.Tool != "rpm" {
		t.Fatalf("expected offline yum cache error to fall back to rpm -Uvh --test, got tool=%q ranRPMTest=%v", view.Tool, ranRPMTest)
	}

	batchDir := filepath.Join(dataDir, "run", "syspkg-"+view.BatchID)
	if err := mgr.Cancel(proto.SystemPkgCancelPayload{BatchID: view.BatchID}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(batchDir); !os.IsNotExist(err) {
		t.Fatalf("expected Cancel to remove staged directory, err=%v", err)
	}
	if info := mgr.Info(); info.Batch != nil {
		t.Fatalf("expected Batch cleared after Cancel, got %+v", info.Batch)
	}

	// Verify TTL expiration cleans up staged directory and rejects Install.
	mgr.preflightTTL = 30 * time.Millisecond
	view2, err := mgr.Preflight(proto.SystemPkgPreflightPayload{Filename: "nss.tgz", Size: int64(len(arc))}, func(dst string) error {
		return os.WriteFile(dst, arc, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(80 * time.Millisecond)
	if _, err := mgr.Install(proto.SystemPkgInstallPayload{BatchID: view2.BatchID}); err == nil {
		t.Fatal("expected expired preflight batch to reject Install")
	}
	if _, err := os.Stat(filepath.Join(dataDir, "run", "syspkg-"+view2.BatchID)); !os.IsNotExist(err) {
		t.Fatalf("expected expired preflight directory removed, err=%v", err)
	}
}

func assertNoSysPkgRunTempResidue(t *testing.T, dataDir string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dataDir, "run"))
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		t.Fatalf("read run dir: %v", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, "syspkg-") || strings.HasPrefix(name, ".dl-syspkg-") {
			t.Fatalf("unexpected temporary residue in run dir: %s", name)
		}
	}
}

func newTestRPMHost(goarch string) sysPkgHost {
	return sysPkgHost{
		goos:        "linux",
		goarch:      goarch,
		machineArch: linuxMachineArch(goarch),
		geteuid:     func() int { return 0 },
		identity: func() sysinfo.SystemIdentity {
			return sysinfo.SystemIdentity{OS: "linux", Arch: goarch, OSName: "Rocky Linux", OSVersion: "9.3"}
		},
		lookPath: func(name string) (string, error) {
			if name == "dnf" || name == "rpm" {
				return "/usr/bin/" + name, nil
			}
			return "", errors.New("missing")
		},
		runCmd: func(_ context.Context, _ string, _ []string, name string, args ...string) (sysPkgCmdResult, error) {
			switch {
			case name == "rpm" && len(args) > 0 && args[0] == "-q":
				return sysPkgCmdResult{Output: "package not installed\n", ExitCode: 1}, nil
			case name == "dnf":
				return sysPkgCmdResult{Output: "Operation aborted.\n", ExitCode: 1}, nil
			case name == "rpm" && len(args) > 1 && args[0] == "-Uvh" && args[1] == "--test":
				return sysPkgCmdResult{Output: "Preparing...\n", ExitCode: 0}, nil
			}
			return sysPkgCmdResult{}, fmt.Errorf("unexpected cmd %s %v", name, args)
		},
	}
}

func newTestDEBHost(goarch string) sysPkgHost {
	return sysPkgHost{
		goos:        "linux",
		goarch:      goarch,
		machineArch: linuxMachineArch(goarch),
		geteuid:     func() int { return 0 },
		identity: func() sysinfo.SystemIdentity {
			return sysinfo.SystemIdentity{OS: "linux", Arch: goarch, OSName: "Debian GNU/Linux", OSVersion: "12"}
		},
		lookPath: func(name string) (string, error) {
			switch name {
			case "apt-get", "dpkg", "dpkg-query", "dpkg-deb":
				return "/usr/bin/" + name, nil
			}
			return "", errors.New("missing")
		},
		runCmd: func(_ context.Context, _ string, _ []string, name string, args ...string) (sysPkgCmdResult, error) {
			switch name {
			case "dpkg-query":
				return sysPkgCmdResult{Output: "", ExitCode: 1}, nil
			case "apt-get":
				return sysPkgCmdResult{Output: "Inst pkg (1.0 local)\n", ExitCode: 0}, nil
			}
			return sysPkgCmdResult{}, fmt.Errorf("unexpected cmd %s %v", name, args)
		},
	}
}

func TestPreflightBoundaryRejectionsAndZeroTempResidue(t *testing.T) {
	validRPMx86 := buildTestRPMPackage(rpmTestSpec{
		Name: "libfoo", Version: "1.0", Release: "1.el9", Arch: "x86_64", SourceRPM: "libfoo.src.rpm",
	})
	validRPMarm := buildTestRPMPackage(rpmTestSpec{
		Name: "libfoo", Version: "1.0", Release: "1.el9", Arch: "aarch64", SourceRPM: "libfoo.src.rpm",
	})
	validDEBx86 := buildTestDEBPackage("control.tar.gz", "Package: libfoo\nVersion: 1.0-1\nArchitecture: amd64\n")
	validDEBarm := buildTestDEBPackage("control.tar.gz", "Package: libfoo\nVersion: 1.0-1\nArchitecture: arm64\n")

	cases := []struct {
		name     string
		host     sysPkgHost
		filename string
		archive  []byte
		wantErr  string
	}{
		{
			name:     "mixed-rpm-and-deb-in-tgz",
			host:     newTestRPMHost("amd64"),
			filename: "mixed.tar.gz",
			archive: buildTarGzBytes(t,
				tarTestEntry{name: "a.rpm", data: validRPMx86},
				tarTestEntry{name: "b.deb", data: validDEBx86},
			),
			wantErr: "不能同时混装",
		},
		{
			name:     "mixed-rpm-and-deb-in-zip",
			host:     newTestDEBHost("amd64"),
			filename: "mixed.zip",
			archive: buildZipBytes(t, map[string][]byte{
				"dir1/a.deb": validDEBx86,
				"dir2/b.rpm": validRPMx86,
			}),
			wantErr: "不能同时混装",
		},
		{
			name:     "rpm-arch-mismatch-aarch64-on-amd64",
			host:     newTestRPMHost("amd64"),
			filename: "wrong-arch.tgz",
			archive:  buildTarGzBytes(t, tarTestEntry{name: "libfoo.aarch64.rpm", data: validRPMarm}),
			wantErr:  "不兼容",
		},
		{
			name:     "rpm-arch-mismatch-x86_64-on-arm64",
			host:     newTestRPMHost("arm64"),
			filename: "wrong-arch.zip",
			archive:  buildZipBytes(t, map[string][]byte{"libfoo.x86_64.rpm": validRPMx86}),
			wantErr:  "不兼容",
		},
		{
			name:     "deb-arch-mismatch-arm64-on-amd64",
			host:     newTestDEBHost("amd64"),
			filename: "wrong-deb-arch.tar.gz",
			archive:  buildTarGzBytes(t, tarTestEntry{name: "libfoo_arm64.deb", data: validDEBarm}),
			wantErr:  "不兼容",
		},
		{
			name:     "deb-arch-mismatch-amd64-on-arm64",
			host:     newTestDEBHost("arm64"),
			filename: "wrong-deb-arch.zip",
			archive:  buildZipBytes(t, map[string][]byte{"libfoo_amd64.deb": validDEBx86}),
			wantErr:  "不兼容",
		},
		{
			name:     "srpm-lead-type-1",
			host:     newTestRPMHost("amd64"),
			filename: "srpm-lead.tgz",
			archive: buildTarGzBytes(t, tarTestEntry{
				name: "foo.rpm",
				data: buildTestRPMPackage(rpmTestSpec{Name: "foo", Version: "1.0", Release: "1", Arch: "x86_64", LeadType: 1}),
			}),
			wantErr: "源码包",
		},
		{
			name:     "srpm-arch-src",
			host:     newTestRPMHost("amd64"),
			filename: "srpm-arch.tgz",
			archive: buildTarGzBytes(t, tarTestEntry{
				name: "foo.rpm",
				data: buildTestRPMPackage(rpmTestSpec{Name: "foo", Version: "1.0", Release: "1", Arch: "src", SourceRPM: "foo.src.rpm"}),
			}),
			wantErr: "源码包",
		},
		{
			name:     "srpm-header-source-tag-without-sourcerpm",
			host:     newTestRPMHost("amd64"),
			filename: "srpm-tag.tgz",
			archive: buildTarGzBytes(t, tarTestEntry{
				name: "foo.rpm",
				data: buildTestRPMPackage(rpmTestSpec{Name: "foo", Version: "1.0", Release: "1", Arch: "x86_64", HasSourceTag: true}),
			}),
			wantErr: "源码包",
		},
		{
			name:     "deb-source-arch",
			host:     newTestDEBHost("amd64"),
			filename: "src-deb.tgz",
			archive: buildTarGzBytes(t, tarTestEntry{
				name: "foo.deb",
				data: buildTestDEBPackage("control.tar.gz", "Package: foo\nVersion: 1.0-1\nArchitecture: source\n"),
			}),
			wantErr: "源码包",
		},
		{
			name:     "deb-on-rpm-only-host",
			host:     newTestRPMHost("amd64"),
			filename: "debs.tgz",
			archive:  buildTarGzBytes(t, tarTestEntry{name: "libfoo.deb", data: validDEBx86}),
			wantErr:  "不支持安装 .deb 包",
		},
		{
			name:     "rpm-on-deb-only-host",
			host:     newTestDEBHost("amd64"),
			filename: "rpms.tgz",
			archive:  buildTarGzBytes(t, tarTestEntry{name: "libfoo.rpm", data: validRPMx86}),
			wantErr:  "不支持安装 .rpm 包",
		},
		{
			name:     "duplicate-package-name-in-archive",
			host:     newTestRPMHost("amd64"),
			filename: "dup.tgz",
			archive: buildTarGzBytes(t,
				tarTestEntry{name: "dir1/libfoo-1.0.rpm", data: validRPMx86},
				tarTestEntry{name: "dir2/libfoo-2.0.rpm", data: buildTestRPMPackage(rpmTestSpec{
					Name: "libfoo", Version: "2.0", Release: "1.el9", Arch: "x86_64", SourceRPM: "libfoo.src.rpm",
				})},
			),
			wantErr: "重复的软件包",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dataDir := t.TempDir()
			mgr := newSysPkgManager(dataDir, tc.host)
			_, err := mgr.Preflight(proto.SystemPkgPreflightPayload{
				Filename: tc.filename,
				Size:     int64(len(tc.archive)),
			}, func(dst string) error {
				return os.WriteFile(dst, tc.archive, 0o600)
			})
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got: %v", tc.wantErr, err)
			}
			assertNoSysPkgRunTempResidue(t, dataDir)
			if info := mgr.Info(); info.Batch != nil {
				t.Fatalf("failed preflight must not leave active batch: %+v", info.Batch)
			}
		})
	}
}

func TestLeadingDashPackageFilenamesNeverBecomeCommandFlags(t *testing.T) {
	dataDir := t.TempDir()
	var mu sync.Mutex
	var invocations [][]string

	recordAndAssertSafeArgs := func(name string, args []string) {
		for _, a := range args {
			if strings.HasSuffix(a, ".deb") || strings.HasSuffix(a, ".rpm") {
				if strings.HasPrefix(a, "-") || !strings.HasPrefix(a, "./0") {
					t.Errorf("package filename argument %q in %s %v was not safely prefixed with ./0xxx_", a, name, args)
				}
			}
		}
		if name == "apt-get" || name == "dpkg" {
			dashIdx := -1
			for i, a := range args {
				if a == "--" {
					dashIdx = i
					break
				}
			}
			if dashIdx < 0 || dashIdx == len(args)-1 {
				t.Errorf("expected -- option terminator before package arguments in %s %v", name, args)
			}
		}
		mu.Lock()
		invocations = append(invocations, append([]string{name}, args...))
		mu.Unlock()
	}

	host := sysPkgHost{
		goos:        "linux",
		goarch:      "amd64",
		machineArch: "x86_64",
		geteuid:     func() int { return 0 },
		identity: func() sysinfo.SystemIdentity {
			return sysinfo.SystemIdentity{OS: "linux", Arch: "amd64", OSName: "Ubuntu", OSVersion: "22.04"}
		},
		lookPath: func(name string) (string, error) {
			switch name {
			case "apt-get", "dpkg", "dpkg-query", "dpkg-deb":
				return "/usr/bin/" + name, nil
			}
			return "", errors.New("missing")
		},
		runCmd: func(_ context.Context, _ string, _ []string, name string, args ...string) (sysPkgCmdResult, error) {
			recordAndAssertSafeArgs(name, args)
			switch name {
			case "dpkg-deb":
				return sysPkgCmdResult{Output: "Package: evil-xz\nVersion: 1.0-1\nArchitecture: amd64\n", ExitCode: 0}, nil
			case "dpkg-query":
				return sysPkgCmdResult{Output: "", ExitCode: 1}, nil
			case "apt-get":
				return sysPkgCmdResult{Output: "Inst evil-xz (1.0-1 local)\nInst dash-only (2.0-1 local)\n", ExitCode: 0}, nil
			case "dpkg":
				return sysPkgCmdResult{Output: "", ExitCode: 0}, nil
			}
			return sysPkgCmdResult{}, fmt.Errorf("unexpected cmd %s %v", name, args)
		},
		streamCmd: func(_ context.Context, _ string, _ []string, out io.Writer, name string, args ...string) (int, error) {
			recordAndAssertSafeArgs(name, args)
			_, _ = out.Write([]byte("Setting up packages...\n"))
			return 0, nil
		},
	}

	mgr := newSysPkgManager(dataDir, host)
	arc := buildTarGzBytes(t,
		tarTestEntry{
			name: "--pre-invoke=sh.deb",
			data: buildTestDEBPackage("control.tar.xz", ""),
		},
		tarTestEntry{
			name: "---.deb",
			data: buildTestDEBPackage("control.tar.gz", "Package: dash-only\nVersion: 2.0-1\nArchitecture: all\n"),
		},
	)

	view, err := mgr.Preflight(proto.SystemPkgPreflightPayload{Filename: "-evil-archive.tar.gz", Size: int64(len(arc))}, func(dst string) error {
		return os.WriteFile(dst, arc, 0o600)
	})
	if err != nil {
		t.Fatalf("Preflight failed: %v", err)
	}
	if _, err := mgr.Install(proto.SystemPkgInstallPayload{BatchID: view.BatchID}); err != nil {
		t.Fatalf("Install failed: %v", err)
	}
	for i := 0; i < 100; i++ {
		res, err := mgr.Output(proto.SystemPkgOutputPayload{BatchID: view.BatchID, Offset: 0, WaitMS: 100})
		if err != nil {
			t.Fatal(err)
		}
		if res.Done {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	assertNoSysPkgRunTempResidue(t, dataDir)
	mu.Lock()
	count := len(invocations)
	mu.Unlock()
	if count < 4 {
		t.Fatalf("expected dpkg-deb, dpkg-query, apt-get dry-run and apt-get install invocations, got %d", count)
	}
}

func TestControlSessionSysPkgDownloadAndConcurrentRace(t *testing.T) {
	// 1. Exercise downloadSysPkgControlFile fallback (without SHA256), chunk timeout retry, and corruption cleanup.
	validDEB := buildTestDEBPackage("control.tar.gz", "Package: fonts-liberation\nVersion: 1:1.07.4-11\nArchitecture: all\n")
	largeExtra := bytes.Repeat([]byte("padding!"), (proto.FileChunkSize/8)+17)
	archive := buildZipBytes(t, map[string][]byte{
		"fonts-liberation.deb": validDEB,
		"README.txt":           largeExtra,
	})

	t.Run("sequential-fallback-with-timeout-retry", func(t *testing.T) {
		var client *controlFileClient
		var attempts int
		client = newControlFileClient(func(req *proto.Message) error {
			attempts++
			if attempts == 1 {
				// Drop first chunk reply to trigger chunk timeout retry at offset 0.
				return nil
			}
			resp := chunkResponse(t, req, archive)
			go client.deliver(resp)
			return nil
		})
		defer client.close()
		client.chunkTimeout = 20 * time.Millisecond

		dst := filepath.Join(t.TempDir(), "downloaded.zip")
		if err := downloadSysPkgControlFile(client, testControlFileID, dst, "", int64(len(archive)), "tx-seq-1"); err != nil {
			t.Fatalf("sequential download failed: %v", err)
		}
		got, err := os.ReadFile(dst)
		if err != nil || !bytes.Equal(got, archive) {
			t.Fatalf("downloaded archive mismatch: err=%v len=%d want=%d", err, len(got), len(archive))
		}
	})

	t.Run("corrupted-chunk-removes-partial-file", func(t *testing.T) {
		var client *controlFileClient
		client = newControlFileClient(func(req *proto.Message) error {
			badChunk, _ := json.Marshal(proto.FileChunk{
				TransferID: "wrong-tx",
				FileID:     testControlFileID,
				Offset:     0,
				Data:       []byte("bad"),
				EOF:        true,
			})
			go client.deliver(&proto.Message{Type: proto.TypeFileResponse, ID: req.ID, OK: true, Data: badChunk})
			return nil
		})
		defer client.close()

		dst := filepath.Join(t.TempDir(), "partial.zip")
		if err := downloadSysPkgControlFile(client, testControlFileID, dst, "", int64(len(archive)), "tx-seq-2"); err == nil {
			t.Fatal("expected mismatched transfer_id/size to fail")
		}
		if _, err := os.Stat(dst); !os.IsNotExist(err) {
			t.Fatalf("partial file was not removed on failure: %v", err)
		}
	})

	// 2. Full Connector.serveRequest with controlFileClient + concurrent Info/Output/Install/Cancel race test.
	dataDir := t.TempDir()
	paths := NewPaths(dataDir)
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &AgentConfig{Token: "tok"}
	c, err := NewConnector(cfg, NewManager(cfg, paths), paths)
	if err != nil {
		t.Fatal(err)
	}

	var dbMu sync.Mutex
	installed := map[string]string{}
	host := sysPkgHost{
		goos:        "linux",
		goarch:      "amd64",
		machineArch: "x86_64",
		geteuid:     func() int { return 0 },
		identity: func() sysinfo.SystemIdentity {
			return sysinfo.SystemIdentity{OS: "linux", Arch: "amd64", OSName: "Rocky Linux", OSVersion: "9.3"}
		},
		lookPath: func(name string) (string, error) {
			if name == "dnf" || name == "rpm" {
				return "/usr/bin/" + name, nil
			}
			return "", errors.New("missing")
		},
		runCmd: func(_ context.Context, _ string, _ []string, name string, args ...string) (sysPkgCmdResult, error) {
			switch {
			case name == "rpm" && len(args) > 0 && args[0] == "-q":
				dbMu.Lock()
				defer dbMu.Unlock()
				if ver, ok := installed["nss"]; ok {
					return sysPkgCmdResult{Output: "nss\t" + ver + "\n", ExitCode: 0}, nil
				}
				return sysPkgCmdResult{Output: "package nss is not installed\n", ExitCode: 1}, nil
			case name == "dnf":
				return sysPkgCmdResult{Output: "Operation aborted.\n", ExitCode: 1}, nil
			case name == "rpm" && len(args) > 1 && args[0] == "-Uvh" && args[1] == "--test":
				return sysPkgCmdResult{Output: "Preparing...\n", ExitCode: 0}, nil
			case name == "rpm" && len(args) > 0 && args[0] == "-ql":
				return sysPkgCmdResult{Output: "/usr/share/doc/nss/README\n", ExitCode: 0}, nil
			}
			return sysPkgCmdResult{}, fmt.Errorf("unexpected cmd %s %v", name, args)
		},
		streamCmd: func(_ context.Context, _ string, _ []string, out io.Writer, name string, _ ...string) (int, error) {
			if name == "dnf" {
				// Simulate runtime repo cache failure so runInstall exercises muSetTool fallback to rpm under concurrent reads!
				_, _ = out.Write([]byte("Error: Failed to synchronize cache for repo 'appstream'\n"))
				return 1, errors.New("dnf 退出码 1")
			}
			for i := 0; i < 20; i++ {
				_, _ = out.Write([]byte(fmt.Sprintf("Updating / installing nss step %d...\n", i)))
				time.Sleep(3 * time.Millisecond)
			}
			dbMu.Lock()
			installed["nss"] = "0:3.90.0-2.el9"
			dbMu.Unlock()
			return 0, nil
		},
	}
	mgr := newSysPkgManager(dataDir, host)
	c.setSysPkgMgrForTest(mgr)

	rpmTarGz := buildTarGzBytes(t, tarTestEntry{
		name: "nss.rpm",
		data: buildTestRPMPackage(rpmTestSpec{Name: "nss", Version: "3.90.0", Release: "2.el9", Arch: "x86_64", SourceRPM: "nss.src.rpm"}),
	})

	replies := make(chan *proto.Message, 16)
	var files *controlFileClient
	send := func(m *proto.Message) error {
		if m.Type == proto.TypeFileRequest {
			resp := chunkResponse(t, m, rpmTarGz)
			go files.deliver(resp)
			return nil
		}
		replies <- m
		return nil
	}
	files = newControlFileClient(send)
	defer files.close()
	sess := &controlSession{send: send, files: files, close: func() {}}

	pfPayload, _ := json.Marshal(proto.SystemPkgPreflightPayload{
		Filename:   "nss-bundle.tar.gz",
		Size:       int64(len(rpmTarGz)),
		FileID:     testControlFileID,
		SHA256:     controlSHA(rpmTarGz),
		TransferID: "tx-preflight",
	})
	c.serveRequest(sess, &proto.Message{Type: proto.TypeReq, ID: "req-pf", Action: proto.ActionSystemPkgPreflight, Payload: pfPayload})
	pfReply := <-replies
	if !pfReply.OK {
		t.Fatalf("serveRequest preflight failed: %s", pfReply.Error)
	}
	var pfView proto.SystemPkgBatchView
	if err := json.Unmarshal(pfReply.Data, &pfView); err != nil {
		t.Fatal(err)
	}

	instPayload, _ := json.Marshal(proto.SystemPkgInstallPayload{BatchID: pfView.BatchID})
	c.serveRequest(sess, &proto.Message{Type: proto.TypeReq, ID: "req-inst", Action: proto.ActionSystemPkgInstall, Payload: instPayload})
	instReply := <-replies
	if !instReply.OK {
		t.Fatalf("serveRequest install failed: %s", instReply.Error)
	}

	// Hammer Info, Output, Preflight and Cancel concurrently while background install & fallback run.
	var wg sync.WaitGroup
	stopHammer := make(chan struct{})
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			var offset int64
			for {
				select {
				case <-stopHammer:
					return
				default:
				}
				_ = mgr.Info()
				out, err := mgr.Output(proto.SystemPkgOutputPayload{BatchID: pfView.BatchID, Offset: offset, WaitMS: 10})
				if err == nil {
					offset = out.Offset
				}
				if worker == 0 {
					_ = mgr.Cancel(proto.SystemPkgCancelPayload{BatchID: pfView.BatchID})
				}
			}
		}(w)
	}

	var finalOut *proto.SystemPkgOutputResult
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		res, err := mgr.Output(proto.SystemPkgOutputPayload{BatchID: pfView.BatchID, Offset: 0, WaitMS: 50})
		if err != nil {
			t.Fatal(err)
		}
		if res.Done {
			finalOut = res
			break
		}
	}
	close(stopHammer)
	wg.Wait()

	if finalOut == nil || finalOut.State != sysPkgStateSucceeded || finalOut.Batch == nil || finalOut.Batch.Tool != "rpm" {
		t.Fatalf("expected fallback install to succeed with tool=rpm, got: %+v", finalOut)
	}
	assertNoSysPkgRunTempResidue(t, dataDir)
}

func TestCompareDEBVersionAndCompareRPMEVR(t *testing.T) {
	debCases := []struct {
		a, b string
		want int
	}{
		{"1.0-1", "1.0-1", 0},
		{"0:1.0-1", "1.0-1", 0},
		{"1.0", "1.0-0", 0},
		{"1:1.0-1", "2.9-9", 1},
		{"1.0~rc1", "1.0", -1},
		{"1.0~beta1~svn1245", "1.0~beta1", -1},
		{"1.0~alpha", "1.0~beta", -1},
		{"1.0a", "1.0+", -1},
		{"1.0", "1.0-0~beta1", 1},
		{"2.35-0ubuntu3.8", "2.35-0ubuntu3.1", 1},
		{"22.3.6-1+deb12u2", "22.3.6-1+deb12u10", -1},
	}
	for _, tc := range debCases {
		if got := compareDEBVersion(tc.a, tc.b); got != tc.want {
			t.Errorf("compareDEBVersion(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
		if rev := compareDEBVersion(tc.b, tc.a); rev != -tc.want {
			t.Errorf("compareDEBVersion(%q, %q) = %d, want %d", tc.b, tc.a, rev, -tc.want)
		}
	}

	rpmCases := []struct {
		a, b string
		want int
	}{
		{"1.2.7-18.el7", "1.2.7-18.el7", 0},
		{"0:1.2.7-18.el7", "1.2.7-18.el7", 0},
		{"(none):1.2.7-18.el7", "1.2.7-18.el7", 0},
		{"1:1.0-1.el8", "2.5-9.el8", 1},
		{"1.2.7-21.el7_9", "1.2.7-18.el7", 1},
		{"1.2.7-18.el7_9", "1.2.7-18.el7", 1},
		{"2.17-326.el7_9.3", "2.17-317.el7", 1},
		{"1.1.1k-9.el8", "1.1.1b-9.el8", 1},
		{"1.0~rc1-1", "1.0-1", -1},
		{"1.0^20240101-1", "1.0-1", 1},
		{"1.0.1-1", "1.0^20240101-1", 1},
		{"1.0.1-1", "1.0.a-1", 1},
	}
	for _, tc := range rpmCases {
		if got := compareRPMEVR(tc.a, tc.b); got != tc.want {
			t.Errorf("compareRPMEVR(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
		if rev := compareRPMEVR(tc.b, tc.a); rev != -tc.want {
			t.Errorf("compareRPMEVR(%q, %q) = %d, want %d", tc.b, tc.a, rev, -tc.want)
		}
	}
}

func containsArgPair(args []string, first, second string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == first && args[i+1] == second {
			return true
		}
	}
	return false
}

func argsAfterDoubleDash(args []string) []string {
	for i, a := range args {
		if a == "--" {
			return args[i+1:]
		}
	}
	return nil
}

func waitSysPkgInstallDone(t *testing.T, mgr *sysPkgManager, batchID string) *proto.SystemPkgOutputResult {
	t.Helper()
	var offset int64
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		res, err := mgr.Output(proto.SystemPkgOutputPayload{BatchID: batchID, Offset: offset, WaitMS: 100})
		if err != nil {
			t.Fatalf("Output(%s) failed: %v", batchID, err)
		}
		offset = res.Offset
		if res.Done {
			return res
		}
	}
	t.Fatalf("timed out waiting for batch %s install completion", batchID)
	return nil
}

func TestDEBPreflightInstallAptFlagSymmetryAndNewerHostSkip(t *testing.T) {
	t.Run("skips-higher-and-same-host-versions-with-symmetric-apt-flags", func(t *testing.T) {
		dataDir := t.TempDir()
		var mu sync.Mutex
		var dryRunArgs, installArgs []string
		installed := map[string]string{
			"libc6":   "2.35-0ubuntu3.8", // strictly newer than archive's 2.35-0ubuntu3.1
			"libgbm1": "22.3.6-1",        // identical to archive's 22.3.6-1
		}

		host := sysPkgHost{
			goos:        "linux",
			goarch:      "amd64",
			machineArch: "x86_64",
			geteuid:     func() int { return 0 },
			identity: func() sysinfo.SystemIdentity {
				return sysinfo.SystemIdentity{OS: "linux", Arch: "amd64", OSName: "Ubuntu", OSVersion: "22.04"}
			},
			lookPath: func(name string) (string, error) {
				switch name {
				case "apt-get", "dpkg", "dpkg-query":
					return "/usr/bin/" + name, nil
				}
				return "", errors.New("missing")
			},
			runCmd: func(_ context.Context, _ string, _ []string, name string, args ...string) (sysPkgCmdResult, error) {
				switch name {
				case "dpkg-query":
					mu.Lock()
					defer mu.Unlock()
					var lines []string
					for _, pkg := range argsAfterDoubleDash(args) {
						if ver, ok := installed[pkg]; ok {
							lines = append(lines, fmt.Sprintf("%s\tii \t%s", pkg, ver))
						}
					}
					return sysPkgCmdResult{Output: strings.Join(lines, "\n"), ExitCode: 0}, nil
				case "apt-get":
					mu.Lock()
					dryRunArgs = append([]string(nil), args...)
					mu.Unlock()
					return sysPkgCmdResult{Output: "Inst google-chrome-stable (120.0-1 local)\n", ExitCode: 0}, nil
				case "dpkg":
					if len(args) > 0 && args[0] == "-L" {
						return sysPkgCmdResult{Output: "", ExitCode: 0}, nil
					}
				}
				return sysPkgCmdResult{}, fmt.Errorf("unexpected runCmd: %s %v", name, args)
			},
			streamCmd: func(_ context.Context, _ string, _ []string, out io.Writer, name string, args ...string) (int, error) {
				if name != "apt-get" {
					return 1, fmt.Errorf("expected apt-get, got %s", name)
				}
				mu.Lock()
				installArgs = append([]string(nil), args...)
				installed["google-chrome-stable"] = "120.0-1"
				mu.Unlock()
				_, _ = out.Write([]byte("Setting up google-chrome-stable ...\n"))
				return 0, nil
			},
		}

		mgr := newSysPkgManager(dataDir, host)
		debZip := buildZipBytes(t, map[string][]byte{
			"libc6.deb":                buildTestDEBPackage("control.tar.gz", "Package: libc6\nVersion: 2.35-0ubuntu3.1\nArchitecture: amd64\n"),
			"libgbm1.deb":              buildTestDEBPackage("control.tar.gz", "Package: libgbm1\nVersion: 22.3.6-1\nArchitecture: amd64\n"),
			"google-chrome-stable.deb": buildTestDEBPackage("control.tar.gz", "Package: google-chrome-stable\nVersion: 120.0-1\nArchitecture: amd64\n"),
		})

		view, err := mgr.Preflight(proto.SystemPkgPreflightPayload{Filename: "ubuntu-chrome.zip", Size: int64(len(debZip))}, func(dst string) error {
			return os.WriteFile(dst, debZip, 0o600)
		})
		if err != nil {
			t.Fatalf("Preflight failed: %v", err)
		}
		if len(view.NewPackages) != 1 || view.NewPackages[0].Name != "google-chrome-stable" {
			t.Fatalf("expected only google-chrome-stable in NewPackages, got: %+v", view.NewPackages)
		}
		if len(view.UpgradePackages) != 0 || len(view.CoreWarnings) != 0 {
			t.Fatalf("higher host libc6 must be skipped without upgrade/core warning: upgrades=%+v warnings=%+v", view.UpgradePackages, view.CoreWarnings)
		}
		if !containsStr(dryRunArgs, "-s") || !containsStr(dryRunArgs, "-y") ||
			!containsArgPair(dryRunArgs, "-o", "Dir::Etc::sourcelist=/dev/null") ||
			!containsArgPair(dryRunArgs, "-o", "Dir::Etc::sourceparts=-") {
			t.Fatalf("apt-get preflight missing required flags: %v", dryRunArgs)
		}
		dryFiles := argsAfterDoubleDash(dryRunArgs)
		if len(dryFiles) != 1 || !strings.Contains(dryFiles[0], "google-chrome-stable.deb") {
			t.Fatalf("apt-get preflight should receive only pending google-chrome-stable.deb, got: %v", dryFiles)
		}

		if _, err := mgr.Install(proto.SystemPkgInstallPayload{BatchID: view.BatchID}); err != nil {
			t.Fatalf("Install failed: %v", err)
		}
		doneRes := waitSysPkgInstallDone(t, mgr, view.BatchID)
		if doneRes.State != sysPkgStateSucceeded {
			t.Fatalf("expected succeeded state, got: %+v", doneRes)
		}
		mu.Lock()
		gotInstallArgs := append([]string(nil), installArgs...)
		mu.Unlock()
		if !containsStr(gotInstallArgs, "-y") || !containsStr(gotInstallArgs, "--no-download") ||
			!containsArgPair(gotInstallArgs, "-o", "Dir::Etc::sourcelist=/dev/null") ||
			!containsArgPair(gotInstallArgs, "-o", "Dir::Etc::sourceparts=-") {
			t.Fatalf("apt-get install missing offline sourcelist isolation flags: %v", gotInstallArgs)
		}
		instFiles := argsAfterDoubleDash(gotInstallArgs)
		if len(instFiles) != 1 || !strings.Contains(instFiles[0], "google-chrome-stable.deb") {
			t.Fatalf("apt-get install should receive only pending google-chrome-stable.deb, got: %v", instFiles)
		}
		assertNoSysPkgRunTempResidue(t, dataDir)
	})

	t.Run("all-deb-packages-already-same-or-newer-is-idempotent-noop", func(t *testing.T) {
		dataDir := t.TempDir()
		host := sysPkgHost{
			goos:        "linux",
			goarch:      "amd64",
			machineArch: "x86_64",
			geteuid:     func() int { return 0 },
			identity: func() sysinfo.SystemIdentity {
				return sysinfo.SystemIdentity{OS: "linux", Arch: "amd64", OSName: "Debian"}
			},
			lookPath: func(name string) (string, error) {
				switch name {
				case "apt-get", "dpkg", "dpkg-query":
					return "/usr/bin/" + name, nil
				}
				return "", errors.New("missing")
			},
			runCmd: func(_ context.Context, _ string, _ []string, name string, args ...string) (sysPkgCmdResult, error) {
				if name == "dpkg-query" {
					return sysPkgCmdResult{Output: "libc6\tii \t2.36-9+deb12u7\n", ExitCode: 0}, nil
				}
				return sysPkgCmdResult{}, fmt.Errorf("unexpected dry-run command when pending is empty: %s %v", name, args)
			},
			streamCmd: func(_ context.Context, _ string, _ []string, _ io.Writer, name string, args ...string) (int, error) {
				return 1, fmt.Errorf("unexpected install command when pending is empty: %s %v", name, args)
			},
		}
		mgr := newSysPkgManager(dataDir, host)
		debZip := buildZipBytes(t, map[string][]byte{
			"libc6.deb": buildTestDEBPackage("control.tar.gz", "Package: libc6\nVersion: 2.36-9+deb12u4\nArchitecture: amd64\n"),
		})
		view, err := mgr.Preflight(proto.SystemPkgPreflightPayload{Filename: "noop.zip", Size: int64(len(debZip))}, func(dst string) error {
			return os.WriteFile(dst, debZip, 0o600)
		})
		if err != nil {
			t.Fatalf("Preflight failed: %v", err)
		}
		if view.Tool != "apt-get" || len(view.NewPackages) != 0 || len(view.UpgradePackages) != 0 {
			t.Fatalf("unexpected noop preflight view: %+v", view)
		}
		if _, err := mgr.Install(proto.SystemPkgInstallPayload{BatchID: view.BatchID}); err != nil {
			t.Fatalf("Install failed: %v", err)
		}
		doneRes := waitSysPkgInstallDone(t, mgr, view.BatchID)
		if doneRes.State != sysPkgStateSucceeded || doneRes.ExitCode != 0 {
			t.Fatalf("expected noop install succeeded, got: %+v", doneRes)
		}
		assertNoSysPkgRunTempResidue(t, dataDir)
	})
}

func TestCentOS7YumNewerHostPatchSkipAndAllInstalledNoop(t *testing.T) {
	t.Run("centos7-yum-skips-higher-patch-host-rpms-and-accepts-does-not-update", func(t *testing.T) {
		dataDir := t.TempDir()
		var mu sync.Mutex
		var yumDryArgs, rpmTestArgs, yumInstallArgs []string
		installed := map[string]string{
			"zlib":  "0:1.2.7-21.el7_9", // newer patch than archive's 1.2.7-18.el7
			"glibc": "0:2.17-326.el7_9", // newer patch than archive's 2.17-317.el7
		}

		host := sysPkgHost{
			goos:        "linux",
			goarch:      "amd64",
			machineArch: "x86_64",
			geteuid:     func() int { return 0 },
			identity: func() sysinfo.SystemIdentity {
				return sysinfo.SystemIdentity{OS: "linux", Arch: "amd64", OSName: "CentOS Linux", OSVersion: "7"}
			},
			lookPath: func(name string) (string, error) {
				if name == "yum" || name == "rpm" {
					return "/usr/bin/" + name, nil
				}
				return "", errors.New("missing")
			},
			runCmd: func(_ context.Context, _ string, _ []string, name string, args ...string) (sysPkgCmdResult, error) {
				switch {
				case name == "rpm" && len(args) > 0 && args[0] == "-q":
					mu.Lock()
					defer mu.Unlock()
					var lines []string
					for _, pkg := range argsAfterDoubleDash(args) {
						if ver, ok := installed[pkg]; ok {
							lines = append(lines, pkg+"\t"+ver)
						} else {
							lines = append(lines, fmt.Sprintf("package %s is not installed", pkg))
						}
					}
					return sysPkgCmdResult{Output: strings.Join(lines, "\n") + "\n", ExitCode: 1}, nil
				case name == "yum" && len(args) > 1 && args[0] == "install" && args[1] == "--assumeno":
					mu.Lock()
					yumDryArgs = append([]string(nil), args...)
					mu.Unlock()
					// Exercise CentOS 7 yum --assumeno output including "does not update installed package." + "Exiting on user command" (exit 1).
					return sysPkgCmdResult{
						Output:   "Examining ./0001_dep.rpm\n./0001_dep.rpm: does not update installed package.\nResolving Dependencies\n--> Running transaction check\nIs this ok [y/N]: Exiting on user command\n",
						ExitCode: 1,
					}, nil
				case name == "rpm" && len(args) > 1 && args[0] == "-Uvh" && args[1] == "--test":
					mu.Lock()
					rpmTestArgs = append([]string(nil), args...)
					mu.Unlock()
					return sysPkgCmdResult{Output: "Preparing...\n", ExitCode: 0}, nil
				case name == "rpm" && len(args) > 0 && args[0] == "-ql":
					return sysPkgCmdResult{Output: "", ExitCode: 0}, nil
				}
				return sysPkgCmdResult{}, fmt.Errorf("unexpected cmd %s %v", name, args)
			},
			streamCmd: func(_ context.Context, _ string, _ []string, out io.Writer, name string, args ...string) (int, error) {
				if name != "yum" {
					return 1, fmt.Errorf("expected yum install, got %s", name)
				}
				mu.Lock()
				yumInstallArgs = append([]string(nil), args...)
				installed["chromium"] = "0:120.0-1.el7"
				mu.Unlock()
				_, _ = out.Write([]byte("Installed:\n  chromium.x86_64 0:120.0-1.el7\nComplete!\n"))
				return 0, nil
			},
		}

		mgr := newSysPkgManager(dataDir, host)
		arc := buildTarGzBytes(t,
			tarTestEntry{name: "zlib.rpm", data: buildTestRPMPackage(rpmTestSpec{
				Name: "zlib", Version: "1.2.7", Release: "18.el7", Arch: "x86_64", SourceRPM: "zlib.src.rpm",
			})},
			tarTestEntry{name: "glibc.rpm", data: buildTestRPMPackage(rpmTestSpec{
				Name: "glibc", Version: "2.17", Release: "317.el7", Arch: "x86_64", SourceRPM: "glibc.src.rpm",
			})},
			tarTestEntry{name: "chromium.rpm", data: buildTestRPMPackage(rpmTestSpec{
				Name: "chromium", Version: "120.0", Release: "1.el7", Arch: "x86_64", SourceRPM: "chromium.src.rpm",
			})},
		)

		view, err := mgr.Preflight(proto.SystemPkgPreflightPayload{Filename: "el7-deps.tar.gz", Size: int64(len(arc))}, func(dst string) error {
			return os.WriteFile(dst, arc, 0o600)
		})
		if err != nil {
			t.Fatalf("CentOS 7 yum Preflight failed: %v", err)
		}
		if view.Tool != "yum" || len(view.NewPackages) != 1 || len(view.UpgradePackages) != 0 || len(view.CoreWarnings) != 0 {
			t.Fatalf("unexpected CentOS 7 preflight view: %+v", view)
		}
		for label, files := range map[string][]string{
			"yum dry-run": argsAfterDoubleDash(yumDryArgs),
			"rpm --test":  argsAfterDoubleDash(rpmTestArgs),
		} {
			if len(files) != 1 || !strings.Contains(files[0], "chromium.rpm") {
				t.Fatalf("%s should only receive pending chromium.rpm, got: %v", label, files)
			}
		}

		if _, err := mgr.Install(proto.SystemPkgInstallPayload{BatchID: view.BatchID}); err != nil {
			t.Fatalf("Install failed: %v", err)
		}
		doneRes := waitSysPkgInstallDone(t, mgr, view.BatchID)
		if doneRes.State != sysPkgStateSucceeded {
			t.Fatalf("expected CentOS 7 install succeeded, got: %+v", doneRes)
		}
		mu.Lock()
		gotYumInstallArgs := append([]string(nil), yumInstallArgs...)
		mu.Unlock()
		instFiles := argsAfterDoubleDash(gotYumInstallArgs)
		if len(instFiles) != 1 || !strings.Contains(instFiles[0], "chromium.rpm") {
			t.Fatalf("yum install should only receive pending chromium.rpm, got: %v", instFiles)
		}
		assertNoSysPkgRunTempResidue(t, dataDir)
	})

	t.Run("centos7-yum-all-packages-same-or-newer-avoids-nothing-to-do", func(t *testing.T) {
		dataDir := t.TempDir()
		host := sysPkgHost{
			goos:        "linux",
			goarch:      "amd64",
			machineArch: "x86_64",
			geteuid:     func() int { return 0 },
			identity: func() sysinfo.SystemIdentity {
				return sysinfo.SystemIdentity{OS: "linux", Arch: "amd64", OSName: "CentOS Linux"}
			},
			lookPath: func(name string) (string, error) {
				if name == "yum" || name == "rpm" {
					return "/usr/bin/" + name, nil
				}
				return "", errors.New("missing")
			},
			runCmd: func(_ context.Context, _ string, _ []string, name string, args ...string) (sysPkgCmdResult, error) {
				if name == "rpm" && len(args) > 0 && args[0] == "-q" {
					return sysPkgCmdResult{Output: "zlib\t0:1.2.7-21.el7_9\nnss\t0:3.90.0-2.el7\n", ExitCode: 0}, nil
				}
				// If yum were invoked here, CentOS 7 would exit 1 with "Error: Nothing to do".
				return sysPkgCmdResult{Output: "Error: Nothing to do\n", ExitCode: 1}, nil
			},
			streamCmd: func(_ context.Context, _ string, _ []string, _ io.Writer, name string, args ...string) (int, error) {
				return 1, fmt.Errorf("unexpected install invocation when all RPMs already installed: %s %v", name, args)
			},
		}
		mgr := newSysPkgManager(dataDir, host)
		arc := buildTarGzBytes(t,
			tarTestEntry{name: "zlib.rpm", data: buildTestRPMPackage(rpmTestSpec{
				Name: "zlib", Version: "1.2.7", Release: "18.el7", Arch: "x86_64", SourceRPM: "zlib.src.rpm",
			})},
			tarTestEntry{name: "nss.rpm", data: buildTestRPMPackage(rpmTestSpec{
				Name: "nss", Version: "3.90.0", Release: "2.el7", Arch: "x86_64", SourceRPM: "nss.src.rpm",
			})},
		)

		view, err := mgr.Preflight(proto.SystemPkgPreflightPayload{Filename: "el7-all-installed.tgz", Size: int64(len(arc))}, func(dst string) error {
			return os.WriteFile(dst, arc, 0o600)
		})
		if err != nil {
			t.Fatalf("expected all-installed RPM bundle to pass preflight, got: %v", err)
		}
		if view.Tool != "yum" || len(view.NewPackages) != 0 || len(view.UpgradePackages) != 0 {
			t.Fatalf("unexpected preflight view: %+v", view)
		}
		if _, err := mgr.Install(proto.SystemPkgInstallPayload{BatchID: view.BatchID}); err != nil {
			t.Fatalf("Install failed: %v", err)
		}
		doneRes := waitSysPkgInstallDone(t, mgr, view.BatchID)
		if doneRes.State != sysPkgStateSucceeded || doneRes.ExitCode != 0 {
			t.Fatalf("expected noop yum install succeeded, got: %+v", doneRes)
		}
		assertNoSysPkgRunTempResidue(t, dataDir)
	})
}

func TestCancelAfterClockExpiryDeletesBatchDir(t *testing.T) {
	dataDir := t.TempDir()
	var clockMu sync.Mutex
	curNow := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

	host := newTestRPMHost("amd64")
	host.now = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return curNow
	}
	mgr := newSysPkgManager(dataDir, host)

	arc := buildTarGzBytes(t, tarTestEntry{
		name: "libfoo.rpm",
		data: buildTestRPMPackage(rpmTestSpec{Name: "libfoo", Version: "1.0", Release: "1.el9", Arch: "x86_64", SourceRPM: "libfoo.src.rpm"}),
	})

	// 1. Cancel matching batch_id after logical clock advances past expiresAt (before wall-clock timer fires).
	view1, err := mgr.Preflight(proto.SystemPkgPreflightPayload{Filename: "pkg1.tgz", Size: int64(len(arc))}, func(dst string) error {
		return os.WriteFile(dst, arc, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
	batchDir1 := filepath.Join(dataDir, "run", "syspkg-"+view1.BatchID)
	if _, err := os.Stat(batchDir1); err != nil {
		t.Fatalf("expected batchDir1 to exist before Cancel: %v", err)
	}

	clockMu.Lock()
	curNow = curNow.Add(sysPkgDefaultPreflightTTL + time.Minute)
	clockMu.Unlock()

	if err := mgr.Cancel(proto.SystemPkgCancelPayload{BatchID: view1.BatchID}); err != nil {
		t.Fatalf("Cancel on clock-expired batch failed: %v", err)
	}
	if _, err := os.Stat(batchDir1); !os.IsNotExist(err) {
		t.Fatalf("expected Cancel after expiresAt to delete batchDir1, stat err=%v", err)
	}
	assertNoSysPkgRunTempResidue(t, dataDir)

	// 2. Cancel with mismatched batch_id after logical clock advances past expiresAt must also clean staleDir.
	view2, err := mgr.Preflight(proto.SystemPkgPreflightPayload{Filename: "pkg2.tgz", Size: int64(len(arc))}, func(dst string) error {
		return os.WriteFile(dst, arc, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
	batchDir2 := filepath.Join(dataDir, "run", "syspkg-"+view2.BatchID)
	clockMu.Lock()
	curNow = curNow.Add(sysPkgDefaultPreflightTTL + time.Minute)
	clockMu.Unlock()

	if err := mgr.Cancel(proto.SystemPkgCancelPayload{BatchID: "stale-other-id"}); err != nil {
		t.Fatalf("Cancel after expiry failed: %v", err)
	}
	if _, err := os.Stat(batchDir2); !os.IsNotExist(err) {
		t.Fatalf("expected batchDir2 removed even when Cancel carried another batch_id, stat err=%v", err)
	}
	assertNoSysPkgRunTempResidue(t, dataDir)
}

func writeRawUSTARTarRecord(buf *bytes.Buffer, name string, typeflag byte, payload []byte) {
	var hdr [512]byte
	copy(hdr[0:100], name)
	copy(hdr[100:108], "0000644\x00")
	copy(hdr[108:116], "0000000\x00")
	copy(hdr[116:124], "0000000\x00")
	copy(hdr[124:136], fmt.Sprintf("%011o\x00", len(payload)))
	copy(hdr[136:148], "00000000000\x00")
	for i := 148; i < 156; i++ {
		hdr[i] = ' '
	}
	hdr[156] = typeflag
	copy(hdr[257:263], "ustar\x00")
	copy(hdr[263:265], "00")

	var sum uint32
	for _, b := range hdr {
		sum += uint32(b)
	}
	copy(hdr[148:156], fmt.Sprintf("%06o\x00 ", sum))

	buf.Write(hdr[:])
	if len(payload) > 0 {
		buf.Write(payload)
		if rem := len(payload) % 512; rem != 0 {
			buf.Write(make([]byte, 512-rem))
		}
	}
}

func TestTarGzPAXExtendedHeadersPreflight(t *testing.T) {
	validRPM := buildTestRPMPackage(rpmTestSpec{
		Name: "libfoo", Version: "1.0", Release: "1.el9", Arch: "x86_64", SourceRPM: "libfoo.src.rpm",
	})

	paxRecord := func(k, v string) []byte {
		// Standard POSIX.1-2001 PAX extended header record: "<len> <key>=<value>\n"
		body := " " + k + "=" + v + "\n"
		total := len(body) + 2
		for len(fmt.Sprintf("%d%s", total, body)) != total {
			total = len(fmt.Sprintf("%d%s", total, body))
		}
		return []byte(fmt.Sprintf("%d%s", total, body))
	}

	var tarBuf bytes.Buffer
	// Global PAX header with leading slash "/pax_global_header" as emitted by git archive / POSIX tar.
	writeRawUSTARTarRecord(&tarBuf, "/pax_global_header", tar.TypeXGlobalHeader, paxRecord("comment", "0123456789abcdef"))
	// Per-file PAX extended header ("PaxHeaders.0/libfoo.rpm") followed by the regular RPM file.
	writeRawUSTARTarRecord(&tarBuf, "PaxHeaders.0/libfoo.rpm", tar.TypeXHeader, paxRecord("mtime", "1700000000"))
	writeRawUSTARTarRecord(&tarBuf, "pkgs/libfoo.rpm", tar.TypeReg, validRPM)
	// Two 512-byte zero blocks mark end-of-archive.
	tarBuf.Write(make([]byte, 1024))

	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	if _, err := gw.Write(tarBuf.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	paxArchive := gzBuf.Bytes()

	dataDir := t.TempDir()
	mgr := newSysPkgManager(dataDir, newTestRPMHost("amd64"))
	view, err := mgr.Preflight(proto.SystemPkgPreflightPayload{Filename: "pax-bundle.tar.gz", Size: int64(len(paxArchive))}, func(dst string) error {
		return os.WriteFile(dst, paxArchive, 0o600)
	})
	if err != nil {
		t.Fatalf("Preflight rejected valid PAX tar.gz archive: %v", err)
	}
	if view.TotalPackages != 1 || len(view.NewPackages) != 1 || view.NewPackages[0].Name != "libfoo" {
		t.Fatalf("unexpected preflight view from PAX archive: %+v", view)
	}
	if err := mgr.Cancel(proto.SystemPkgCancelPayload{BatchID: view.BatchID}); err != nil {
		t.Fatal(err)
	}
	assertNoSysPkgRunTempResidue(t, dataDir)
}

func TestAgentUpdateRejectedWhileSysPkgInstalling(t *testing.T) {
	dataDir := t.TempDir()
	paths := NewPaths(dataDir)
	if err := paths.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	cfg := &AgentConfig{Token: "tok"}
	c, err := NewConnector(cfg, NewManager(cfg, paths), paths)
	if err != nil {
		t.Fatal(err)
	}

	installStarted := make(chan struct{})
	allowFinish := make(chan struct{})
	host := newTestRPMHost("amd64")
	host.streamCmd = func(_ context.Context, _ string, _ []string, out io.Writer, _ string, _ ...string) (int, error) {
		_, _ = out.Write([]byte("Installing libfoo...\n"))
		close(installStarted)
		<-allowFinish
		return 0, nil
	}
	mgr := newSysPkgManager(dataDir, host)
	c.setSysPkgMgrForTest(mgr)

	arc := buildTarGzBytes(t, tarTestEntry{
		name: "libfoo.rpm",
		data: buildTestRPMPackage(rpmTestSpec{Name: "libfoo", Version: "1.0", Release: "1.el9", Arch: "x86_64", SourceRPM: "libfoo.src.rpm"}),
	})
	view, err := mgr.Preflight(proto.SystemPkgPreflightPayload{Filename: "libfoo.tgz", Size: int64(len(arc))}, func(dst string) error {
		return os.WriteFile(dst, arc, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.Install(proto.SystemPkgInstallPayload{BatchID: view.BatchID}); err != nil {
		t.Fatal(err)
	}
	<-installStarted

	if _, err := c.AgentUpdate(proto.PutFilePayload{}); err == nil || !strings.Contains(err.Error(), "当前正在安装系统包") {
		t.Fatalf("expected AgentUpdate to be rejected during system package install, got: %v", err)
	}
	if c.mgr.UpgradeInProgress() {
		t.Fatal("rejected AgentUpdate must not leave UpgradeInProgress set")
	}

	close(allowFinish)
	waitSysPkgInstallDone(t, mgr, view.BatchID)
	assertNoSysPkgRunTempResidue(t, dataDir)
}
