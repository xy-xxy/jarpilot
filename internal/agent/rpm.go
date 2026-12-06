package agent

import (
	"bufio"
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// RPM payloads are unpacked directly instead of being installed with "rpm -i":
// the host's RPM database stays untouched, several instances can coexist and
// the Agent does not have to run as root. Package scripts are never executed.
const (
	rpmLeadSize        = 96
	rpmTagName         = 1000
	rpmTagVersion      = 1001
	rpmTagRelease      = 1002
	rpmTagEpoch        = 1003
	rpmTagSource       = 1018
	rpmTagArch         = 1022
	rpmTagSourceRPM    = 1044
	rpmTagPayloadComp  = 1125
	rpmMaxIndexEntries = 1 << 16
	rpmMaxHeaderBytes  = 64 << 20
	rpmUnpackTimeout   = 10 * time.Minute
	cpioMaxNameBytes   = 4096
	cpioMaxTailBytes   = 1 << 20
)

var (
	rpmLeadMagic   = []byte{0xed, 0xab, 0xee, 0xdb}
	rpmHeaderMagic = []byte{0x8e, 0xad, 0xe8, 0x01}
)

// rpmLookPath is overridable in tests.
var rpmLookPath = exec.LookPath

type rpmInfo struct {
	arch       string
	compressor string
	payload    int64 // offset of the compressed cpio archive
}

type rpmHeaderData struct {
	strings map[uint32]string
	ints    map[uint32]uint32
	present map[uint32]bool
}

type rpmPackageMeta struct {
	Name     string
	Version  string
	RawVer   string
	Release  string
	Epoch    uint32
	HasEpoch bool
	Arch     string
	Source   bool
}

func readRPMHeaderData(r io.Reader) (rpmHeaderData, int64, error) {
	var fixed [16]byte
	if _, err := io.ReadFull(r, fixed[:]); err != nil {
		return rpmHeaderData{}, 0, err
	}
	if !bytes.Equal(fixed[:4], rpmHeaderMagic) {
		return rpmHeaderData{}, 0, fmt.Errorf("RPM 头标识无效")
	}
	entries, size := binary.BigEndian.Uint32(fixed[8:12]), binary.BigEndian.Uint32(fixed[12:16])
	if entries > rpmMaxIndexEntries || size > rpmMaxHeaderBytes {
		return rpmHeaderData{}, 0, fmt.Errorf("RPM 头长度无效")
	}
	index := make([]byte, int(entries)*16)
	if _, err := io.ReadFull(r, index); err != nil {
		return rpmHeaderData{}, 0, err
	}
	data, err := io.ReadAll(io.LimitReader(r, int64(size)))
	if err != nil {
		return rpmHeaderData{}, 0, err
	}
	if len(data) != int(size) {
		return rpmHeaderData{}, 0, io.ErrUnexpectedEOF
	}
	hdr := rpmHeaderData{
		strings: make(map[uint32]string),
		ints:    make(map[uint32]uint32),
		present: make(map[uint32]bool),
	}
	for i := 0; i < len(index); i += 16 {
		tag := binary.BigEndian.Uint32(index[i:])
		kind := binary.BigEndian.Uint32(index[i+4:])
		offset := binary.BigEndian.Uint32(index[i+8:])
		count := binary.BigEndian.Uint32(index[i+12:])
		hdr.present[tag] = true
		switch kind {
		case 6: // STRING
			if offset < size {
				value := data[offset:]
				if end := bytes.IndexByte(value, 0); end >= 0 {
					hdr.strings[tag] = string(value[:end])
				}
			}
		case 4: // INT32
			if count >= 1 && uint64(offset)+4 <= uint64(size) {
				hdr.ints[tag] = binary.BigEndian.Uint32(data[offset : offset+4])
			}
		case 3: // INT16
			if count >= 1 && uint64(offset)+2 <= uint64(size) {
				hdr.ints[tag] = uint32(binary.BigEndian.Uint16(data[offset : offset+2]))
			}
		}
	}
	return hdr, 16 + int64(len(index)) + int64(size), nil
}

// readRPMHeader reads one header section and returns its string tags.
func readRPMHeader(r io.Reader) (map[uint32]string, int64, error) {
	hdr, total, err := readRPMHeaderData(r)
	if err != nil {
		return nil, 0, err
	}
	return hdr.strings, total, nil
}

func readRPMPackageMeta(path string) (rpmPackageMeta, error) {
	f, err := os.Open(path)
	if err != nil {
		return rpmPackageMeta{}, err
	}
	defer f.Close()
	r := bufio.NewReader(f)
	var lead [rpmLeadSize]byte
	if _, err := io.ReadFull(r, lead[:]); err != nil || !bytes.Equal(lead[:4], rpmLeadMagic) {
		return rpmPackageMeta{}, fmt.Errorf("不是有效的 RPM 安装包")
	}
	leadType := binary.BigEndian.Uint16(lead[6:8])
	_, sigSize, err := readRPMHeaderData(r)
	if err != nil {
		return rpmPackageMeta{}, fmt.Errorf("读取 RPM 签名头失败: %w", err)
	}
	padding := (8 - sigSize%8) % 8
	if _, err := io.CopyN(io.Discard, r, padding); err != nil {
		return rpmPackageMeta{}, fmt.Errorf("读取 RPM 签名头失败: %w", err)
	}
	hdr, _, err := readRPMHeaderData(r)
	if err != nil {
		return rpmPackageMeta{}, fmt.Errorf("读取 RPM 包头失败: %w", err)
	}
	name := strings.TrimSpace(hdr.strings[rpmTagName])
	rawVer := strings.TrimSpace(hdr.strings[rpmTagVersion])
	release := strings.TrimSpace(hdr.strings[rpmTagRelease])
	arch := strings.TrimSpace(hdr.strings[rpmTagArch])
	epoch, hasEpoch := hdr.ints[rpmTagEpoch]
	source := leadType == 1 || strings.EqualFold(arch, "src") || strings.EqualFold(arch, "nosrc") || (!hdr.present[rpmTagSourceRPM] && hdr.present[rpmTagSource])
	if name == "" || rawVer == "" {
		return rpmPackageMeta{}, fmt.Errorf("RPM 包头缺少包名或版本信息")
	}
	ver := rawVer
	if release != "" {
		ver = rawVer + "-" + release
	}
	if hasEpoch && epoch > 0 {
		ver = fmt.Sprintf("%d:%s", epoch, ver)
	}
	return rpmPackageMeta{
		Name:     name,
		Version:  ver,
		RawVer:   rawVer,
		Release:  release,
		Epoch:    epoch,
		HasEpoch: hasEpoch,
		Arch:     arch,
		Source:   source,
	}, nil
}

func readRPMInfo(r io.Reader) (rpmInfo, error) {
	var lead [rpmLeadSize]byte
	if _, err := io.ReadFull(r, lead[:]); err != nil || !bytes.Equal(lead[:4], rpmLeadMagic) {
		return rpmInfo{}, fmt.Errorf("不是有效的 RPM 安装包")
	}
	_, size, err := readRPMHeader(r)
	if err != nil {
		return rpmInfo{}, fmt.Errorf("读取 RPM 签名头失败: %w", err)
	}
	padding := (8 - size%8) % 8
	if _, err := io.CopyN(io.Discard, r, padding); err != nil {
		return rpmInfo{}, fmt.Errorf("读取 RPM 签名头失败: %w", err)
	}
	tags, headerSize, err := readRPMHeader(r)
	if err != nil {
		return rpmInfo{}, fmt.Errorf("读取 RPM 包头失败: %w", err)
	}
	compressor := tags[rpmTagPayloadComp]
	if compressor == "" {
		compressor = "gzip"
	}
	return rpmInfo{arch: tags[rpmTagArch], compressor: compressor, payload: rpmLeadSize + size + padding + headerSize}, nil
}

// extractRPM unpacks the files of an RPM below dest without running scripts.
func extractRPM(src, dest string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := readRPMInfo(bufio.NewReader(f))
	if err != nil {
		return err
	}
	if _, err := f.Seek(info.payload, io.SeekStart); err != nil {
		return err
	}
	switch info.compressor {
	case "gzip":
		gz, err := gzip.NewReader(bufio.NewReader(f))
		if err != nil {
			return fmt.Errorf("RPM 内容解压失败: %w", err)
		}
		defer gz.Close()
		return extractCpio(gz, dest)
	case "bzip2":
		return extractCpio(bzip2.NewReader(bufio.NewReader(f)), dest)
	}
	// Go's standard library has no xz/zstd decoder; both tools ship with the
	// distributions these packages are built for.
	tool := map[string]string{"xz": "xz", "lzma": "xz", "zstd": "zstd"}[info.compressor]
	if tool != "" {
		if path, err := rpmLookPath(tool); err == nil {
			return extractCpioFromCommand(f, dest, path, "-dc")
		}
	}
	if path, err := rpmLookPath("rpm2cpio"); err == nil {
		return extractCpioFromCommand(nil, dest, path, src)
	}
	if tool == "" {
		return fmt.Errorf("不支持的 RPM 压缩方式 %q，请改传 tar.gz", info.compressor)
	}
	return fmt.Errorf("此 RPM 使用 %s 压缩，目标机器缺少 %s 和 rpm2cpio 命令；请安装其一，或在其它 Linux 上解开后打成 tar.gz 再上传", info.compressor, tool)
}

func extractCpioFromCommand(stdin io.Reader, dest, name string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), rpmUnpackTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = stdin
	var stderr bytes.Buffer
	cmd.Stderr = &limitedWriter{w: &stderr, remaining: 4096}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动 %s 失败: %w", filepath.Base(name), err)
	}
	extractErr := extractCpio(stdout, dest)
	if extractErr != nil {
		cancel()
	}
	waitErr := cmd.Wait()
	if waitErr != nil && ctx.Err() != context.Canceled {
		return fmt.Errorf("%s 解压 RPM 失败: %v %s", filepath.Base(name), waitErr, strings.TrimSpace(stderr.String()))
	}
	return extractErr
}

type limitedWriter struct {
	w         io.Writer
	remaining int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	n := len(p)
	if n > l.remaining {
		p = p[:l.remaining]
	}
	l.remaining -= len(p)
	if len(p) > 0 {
		if _, err := l.w.Write(p); err != nil {
			return 0, err
		}
	}
	return n, nil
}

// extractCpio unpacks a "newc" cpio archive. Directories, regular files and
// contained relative symlinks are created; devices, sockets and absolute links
// are ignored. Links are created last so no entry is written through them.
func extractCpio(r io.Reader, dest string) error {
	br := bufio.NewReaderSize(r, 64<<10)
	budget := newArchiveBudget()
	type link struct{ target, to string }
	var links []link
	hardlinks := map[string][]string{} // inode -> names still waiting for data
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	for count := 0; ; count++ {
		if count > archiveEntryLimit {
			return fmt.Errorf("压缩包条目超过 %d 个，拒绝解压", archiveEntryLimit)
		}
		var header [110]byte
		if _, err := io.ReadFull(br, header[:]); err != nil {
			return fmt.Errorf("RPM 内容不完整: %w", err)
		}
		if magic := string(header[:6]); magic != "070701" && magic != "070702" {
			return fmt.Errorf("不支持的 RPM 内容格式")
		}
		field := func(i int) (int64, error) {
			v, err := strconv.ParseUint(string(header[6+i*8:14+i*8]), 16, 32)
			return int64(v), err
		}
		var values [13]int64
		for i := range values {
			v, err := field(i)
			if err != nil {
				return fmt.Errorf("RPM 内容头无效")
			}
			values[i] = v
		}
		inode, mode, nlink, size, nameSize := values[0], values[1], values[4], values[6], values[11]
		if nameSize < 1 || nameSize > cpioMaxNameBytes {
			return fmt.Errorf("RPM 内容文件名长度无效")
		}
		rawName := make([]byte, nameSize+(4-(110+nameSize)%4)%4)
		if _, err := io.ReadFull(br, rawName); err != nil {
			return fmt.Errorf("RPM 内容不完整: %w", err)
		}
		name := strings.TrimRight(string(rawName[:nameSize]), "\x00")
		if name == "TRAILER!!!" {
			break
		}
		body := io.LimitReader(br, size)
		rel, ok := sanitizeArchivePath(strings.TrimPrefix(name, "/"), "")
		kind := mode & 0o170000
		var err error
		switch {
		case !ok:
		case kind == 0o040000:
			var target string
			if target, err = containedPath(dest, rel); err == nil {
				err = os.MkdirAll(target, 0o755)
			}
		case kind == 0o100000:
			key := fmt.Sprintf("%d:%d:%d", inode, values[7], values[8])
			if nlink > 1 && size == 0 {
				// Hard-linked files carry their data in the last entry only.
				hardlinks[key] = append(hardlinks[key], rel)
				break
			}
			err = writeCpioFile(budget, dest, rel, mode, body)
			if err == nil && nlink > 1 {
				for _, other := range hardlinks[key] {
					if err = copyCpioFile(budget, dest, rel, other, mode); err != nil {
						break
					}
				}
				delete(hardlinks, key)
			}
		case kind == 0o120000 && size <= cpioMaxNameBytes:
			var to []byte
			if to, err = io.ReadAll(body); err == nil && validRelativePath(string(to)) {
				var target string
				if target, err = containedPath(dest, rel); err == nil {
					links = append(links, link{target, string(to)})
				}
			}
		}
		if err != nil {
			return err
		}
		if _, err := io.Copy(io.Discard, body); err != nil {
			return fmt.Errorf("RPM 内容不完整: %w", err)
		}
		if n, err := io.CopyN(io.Discard, br, (4-size%4)%4); err != nil {
			return fmt.Errorf("RPM 内容不完整: 缺少 %d 字节", (4-size%4)%4-n)
		}
	}
	// Reading to the end lets the decompressor verify its checksum and exit;
	// only a little padding may follow the trailer.
	if n, err := io.Copy(io.Discard, io.LimitReader(br, cpioMaxTailBytes+1)); err != nil {
		return fmt.Errorf("RPM 内容不完整: %w", err)
	} else if n > cpioMaxTailBytes {
		return fmt.Errorf("RPM 内容末尾有多余数据")
	}
	// Hard links whose data never arrived are genuinely empty files.
	for _, names := range hardlinks {
		for _, rel := range names {
			if err := writeCpioFile(budget, dest, rel, 0o644, strings.NewReader("")); err != nil {
				return err
			}
		}
	}
	for _, l := range links {
		rel, err := filepath.Rel(dest, filepath.Join(filepath.Dir(l.target), l.to))
		if err != nil {
			return err
		}
		if _, err := containedPath(dest, filepath.ToSlash(rel)); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(l.target), 0o755); err != nil {
			return err
		}
		if err := os.Symlink(l.to, l.target); err != nil {
			return err
		}
	}
	return nil
}

func writeCpioFile(budget *archiveBudget, dest, rel string, mode int64, body io.Reader) error {
	target, err := containedPath(dest, rel)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	perm := os.FileMode(0o644)
	if mode&0o111 != 0 {
		perm = 0o755
	}
	out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	_, err = budget.copy(out, body)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return err
}

func copyCpioFile(budget *archiveBudget, dest, from, to string, mode int64) error {
	source, err := containedPath(dest, from)
	if err != nil {
		return err
	}
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	return writeCpioFile(budget, dest, to, mode, in)
}
