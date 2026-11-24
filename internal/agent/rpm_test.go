package agent

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type cpioEntry struct {
	name  string
	mode  int
	data  string
	inode int
	nlink int
}

func buildCpio(entries ...cpioEntry) []byte {
	var out bytes.Buffer
	pad := func() {
		for out.Len()%4 != 0 {
			out.WriteByte(0)
		}
	}
	for i, e := range append(entries, cpioEntry{name: "TRAILER!!!"}) {
		if e.inode == 0 {
			e.inode = i + 1
		}
		if e.nlink == 0 {
			e.nlink = 1
		}
		fmt.Fprintf(&out, "070701%08x%08x%08x%08x%08x%08x%08x%08x%08x%08x%08x%08x%08x",
			e.inode, e.mode, 0, 0, e.nlink, 0, len(e.data), 0, 0, 0, 0, len(e.name)+1, 0)
		out.WriteString(e.name + "\x00")
		pad()
		out.WriteString(e.data)
		pad()
	}
	return out.Bytes()
}

func rpmHeaderSection(tags map[uint32]string) []byte {
	var index, data bytes.Buffer
	for tag, value := range tags {
		for _, v := range []uint32{tag, 6, uint32(data.Len()), 1} {
			_ = binary.Write(&index, binary.BigEndian, v)
		}
		data.WriteString(value + "\x00")
	}
	var out bytes.Buffer
	out.Write(rpmHeaderMagic)
	for _, v := range []uint32{0, uint32(len(tags)), uint32(data.Len())} {
		_ = binary.Write(&out, binary.BigEndian, v)
	}
	out.Write(index.Bytes())
	out.Write(data.Bytes())
	return out.Bytes()
}

func buildRPM(t *testing.T, compressor string, cpio []byte) []byte {
	t.Helper()
	var payload []byte
	switch compressor {
	case "gzip":
		var gz bytes.Buffer
		w := gzip.NewWriter(&gz)
		_, _ = w.Write(cpio)
		_ = w.Close()
		payload = gz.Bytes()
	case "xz", "zstd":
		cmd := exec.Command(compressor, "-c")
		cmd.Stdin = bytes.NewReader(cpio)
		out, err := cmd.Output()
		if err != nil {
			t.Skipf("%s is not available: %v", compressor, err)
		}
		payload = out
	default:
		payload = cpio
	}
	var out bytes.Buffer
	lead := make([]byte, rpmLeadSize)
	copy(lead, rpmLeadMagic)
	out.Write(lead)
	// Seven bytes of signature data force alignment padding before the header.
	out.Write(rpmHeaderSection(map[uint32]string{1000: "sig-xx"}))
	for out.Len()%8 != 0 {
		out.WriteByte(0)
	}
	out.Write(rpmHeaderSection(map[uint32]string{rpmTagArch: "x86_64", rpmTagPayloadComp: compressor}))
	out.Write(payload)
	return out.Bytes()
}

func writeTemp(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestExtractRPMUnpacksFilesLinksAndModes(t *testing.T) {
	cpio := buildCpio(
		cpioEntry{name: "./opt/app", mode: 0o040755},
		cpioEntry{name: "./opt/app/bin/server", mode: 0o100755, data: "program"},
		cpioEntry{name: "/opt/app/conf/a.ini", mode: 0o100644, data: "port 1\n"},
		cpioEntry{name: "./opt/app/lib/liba.so", mode: 0o120777, data: "liba.so.1"},
		cpioEntry{name: "./opt/app/lib/liba.so.1", mode: 0o100755, data: "lib"},
		cpioEntry{name: "./opt/app/hard1", mode: 0o100644, inode: 90, nlink: 2},
		cpioEntry{name: "./opt/app/hard2", mode: 0o100644, inode: 90, nlink: 2, data: "shared"},
		cpioEntry{name: "./opt/app/empty", mode: 0o100644},
		cpioEntry{name: "./dev/null0", mode: 0o020666},
	)
	for _, compressor := range []string{"gzip", "xz", "zstd"} {
		t.Run(compressor, func(t *testing.T) {
			dest := filepath.Join(t.TempDir(), "out")
			if err := extractRPM(writeTemp(t, "a.rpm", buildRPM(t, compressor, cpio)), dest); err != nil {
				t.Fatal(err)
			}
			for rel, want := range map[string]string{"bin/server": "program", "conf/a.ini": "port 1\n", "hard1": "shared", "hard2": "shared", "empty": ""} {
				got, err := os.ReadFile(filepath.Join(dest, "opt/app", rel))
				if err != nil || string(got) != want {
					t.Fatalf("%s = %q, %v", rel, got, err)
				}
			}
			if runtime.GOOS != "windows" {
				if info, err := os.Stat(filepath.Join(dest, "opt/app/bin/server")); err != nil || info.Mode().Perm()&0o100 == 0 {
					t.Fatalf("program is not executable: %v", err)
				}
				if got, err := os.ReadFile(filepath.Join(dest, "opt/app/lib/liba.so")); err != nil || string(got) != "lib" {
					t.Fatalf("relative link was not restored: %q %v", got, err)
				}
			}
			if _, err := os.Lstat(filepath.Join(dest, "dev/null0")); !os.IsNotExist(err) {
				t.Fatal("device node was created")
			}
		})
	}
}

func TestExtractRPMStaysInsideDestination(t *testing.T) {
	parent := t.TempDir()
	dest := filepath.Join(parent, "out")
	outside := filepath.Join(parent, "outside")
	cpio := buildCpio(
		cpioEntry{name: "../escape", mode: 0o100644, data: "x"},
		cpioEntry{name: "./a/../../escape2", mode: 0o100644, data: "x"},
		cpioEntry{name: "./abs", mode: 0o120777, data: outside},
		cpioEntry{name: "./up", mode: 0o120777, data: "../outside"},
		// Writing below a link name must create a real directory, not follow it.
		cpioEntry{name: "./link", mode: 0o120777, data: "sub"},
		cpioEntry{name: "./ok", mode: 0o100644, data: "fine"},
	)
	if err := extractRPM(writeTemp(t, "a.rpm", buildRPM(t, "gzip", cpio)), dest); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(parent)
	if err != nil || len(entries) != 1 {
		t.Fatalf("files were created outside the destination: %v %v", entries, err)
	}
	for _, name := range []string{"abs", "up"} {
		if _, err := os.Lstat(filepath.Join(dest, name)); !os.IsNotExist(err) {
			t.Fatalf("escaping link %s was created", name)
		}
	}
	if got, err := os.ReadFile(filepath.Join(dest, "ok")); err != nil || string(got) != "fine" {
		t.Fatalf("entry after rejected ones is missing: %v", err)
	}
}

func TestExtractRPMRejectsDamagedPackages(t *testing.T) {
	good := buildRPM(t, "gzip", buildCpio(cpioEntry{name: "./a", mode: 0o100644, data: strings.Repeat("x", 5000)}))
	plain := buildCpio(cpioEntry{name: "./a", mode: 0o100644, data: strings.Repeat("x", 5000)})
	hugeHeader := append([]byte{}, good...)
	binary.BigEndian.PutUint32(hugeHeader[rpmLeadSize+8:], 1<<31)
	badName := append([]byte{}, plain...)
	copy(badName[94:102], "ffffffff")
	for name, data := range map[string][]byte{
		"empty": nil, "lead only": good[:rpmLeadSize], "header cut": good[:rpmLeadSize+40], "payload cut": good[:len(good)-12],
		"huge header": hugeHeader, "not rpm": []byte("plain text"), "no trailer": buildRPM(t, "gzip", plain[:len(plain)-130]),
		"bad name size": buildRPM(t, "gzip", badName), "wrong format": buildRPM(t, "gzip", []byte(strings.Repeat("070707", 40))),
	} {
		t.Run(name, func(t *testing.T) {
			if err := extractRPM(writeTemp(t, "a.rpm", data), filepath.Join(t.TempDir(), "out")); err == nil {
				t.Fatal("damaged package was accepted")
			}
		})
	}
}

func TestExtractRPMEnforcesArchiveLimits(t *testing.T) {
	oldEntries, oldBytes := archiveEntryLimit, archiveByteLimit
	t.Cleanup(func() { archiveEntryLimit, archiveByteLimit = oldEntries, oldBytes })
	archiveByteLimit = 100
	big := buildCpio(cpioEntry{name: "./a", mode: 0o100644, data: strings.Repeat("x", 80)}, cpioEntry{name: "./b", mode: 0o100644, data: strings.Repeat("x", 80)})
	if err := extractRPM(writeTemp(t, "a.rpm", buildRPM(t, "gzip", big)), filepath.Join(t.TempDir(), "out")); err == nil {
		t.Fatal("byte limit was not enforced")
	}
	// Hard links multiply the stored bytes, so every copy counts.
	archiveByteLimit = 150
	linked := buildCpio(cpioEntry{name: "./a", mode: 0o100644, inode: 7, nlink: 2}, cpioEntry{name: "./b", mode: 0o100644, inode: 7, nlink: 2, data: strings.Repeat("x", 80)})
	if err := extractRPM(writeTemp(t, "a.rpm", buildRPM(t, "gzip", linked)), filepath.Join(t.TempDir(), "out")); err == nil {
		t.Fatal("hard-linked copies were not counted")
	}
	archiveByteLimit, archiveEntryLimit = oldBytes, 3
	var many []cpioEntry
	for i := 0; i < 8; i++ {
		many = append(many, cpioEntry{name: fmt.Sprintf("./f%d", i), mode: 0o100644, data: "x"})
	}
	if err := extractRPM(writeTemp(t, "a.rpm", buildRPM(t, "gzip", buildCpio(many...))), filepath.Join(t.TempDir(), "out")); err == nil {
		t.Fatal("entry limit was not enforced")
	}
}

func TestExtractRPMExplainsMissingTools(t *testing.T) {
	old := rpmLookPath
	t.Cleanup(func() { rpmLookPath = old })
	rpmLookPath = func(string) (string, error) { return "", errors.New("missing") }
	path := writeTemp(t, "a.rpm", buildRPM(t, "lzma", buildCpio()))
	if err := extractRPM(path, filepath.Join(t.TempDir(), "out")); err == nil || !strings.Contains(err.Error(), "rpm2cpio") {
		t.Fatalf("missing tools were not explained: %v", err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	// rpm2cpio is used when the decompressor itself is not installed.
	cpio := writeTemp(t, "cpio", buildCpio(cpioEntry{name: "./a", mode: 0o100644, data: "via rpm2cpio"}))
	script := writeTemp(t, "rpm2cpio", []byte("#!/bin/sh\ncat '"+cpio+"'\n"))
	if err := os.Chmod(script, 0o755); err != nil {
		t.Fatal(err)
	}
	rpmLookPath = func(name string) (string, error) {
		if name == "rpm2cpio" {
			return script, nil
		}
		return "", errors.New("missing")
	}
	dest := filepath.Join(t.TempDir(), "out")
	if err := extractRPM(path, dest); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dest, "a")); string(got) != "via rpm2cpio" {
		t.Fatalf("rpm2cpio output was not unpacked: %q", got)
	}
}
