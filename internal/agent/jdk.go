package agent

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"jarpilot/internal/proto"
)

func jdkJavaPath(dir string) string {
	return filepath.Join(dir, "bin", "java"+exeSuffix())
}

func (c *Connector) JdkList() ([]proto.JdkInfo, error) {
	c.jdkMu.Lock()
	defer c.jdkMu.Unlock()
	root := c.paths.JDKDir()
	entries, err := os.ReadDir(root)
	if err != nil {
		if !os.IsNotExist(err) {
			return nil, err
		}
		entries = nil
	}
	out := []proto.JdkInfo{}
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		fi, ferr := e.Info()
		if ferr != nil {
			continue
		}
		dir := filepath.Join(root, e.Name())
		hasJava := false
		if _, err := os.Stat(jdkJavaPath(dir)); err == nil {
			hasJava = true
		}
		certs, certErr := readJdkCertRecords(dir)
		certError := ""
		if certErr != nil {
			certError = certErr.Error()
		}
		out = append(out, proto.JdkInfo{
			Name: e.Name(), Path: dir, HasJava: hasJava,
			ModTime:       fi.ModTime().Format("2006-01-02 15:04:05"),
			ImportedCerts: certs, CertError: certError,
		})
	}
	external, err := c.loadExternalJDKs()
	if err != nil {
		return nil, err
	}
	for _, registered := range external {
		info, statErr := os.Stat(jdkJavaPath(registered.Path))
		certs, certErr := readJdkCertRecords(registered.Path)
		item := proto.JdkInfo{Name: registered.Name, Path: registered.Path, External: true, HasJava: statErr == nil && info.Mode().IsRegular(), ImportedCerts: certs}
		if dirInfo, err := os.Stat(registered.Path); err == nil {
			item.ModTime = dirInfo.ModTime().Format("2006-01-02 15:04:05")
		}
		if certErr != nil {
			item.CertError = certErr.Error()
		}
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// JdkInstall 下载压缩包并解压到 jdk/<name>/；已存在则整体替换
func (c *Connector) JdkInstall(p proto.JdkInstallPayload, downloaders ...fileDownloader) (map[string]any, error) {
	c.jdkMu.Lock()
	defer c.jdkMu.Unlock()
	if !validFileName(p.Name) {
		return nil, fmt.Errorf("非法 JDK 名称 %q（如 jdk8、jdk17）", p.Name)
	}
	if external, err := c.externalJDKPath(p.Name); err != nil {
		return nil, err
	} else if external != "" {
		return nil, fmt.Errorf("名称已被机器已有 JDK 登记使用")
	}
	root := c.paths.JDKDir()
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, err
	}
	arc, err := containedPath(root, ".dl-"+p.Name)
	if err != nil {
		return nil, err
	}
	defer os.Remove(arc)
	if err := c.downloadPayload(p.FileID, arc, p.SHA256, p.Size, p.TransferID, p.DownloadBaseURL, downloaders...); err != nil {
		return nil, err
	}

	tmp := filepath.Join(root, ".tmp-"+p.Name)
	if err := os.RemoveAll(tmp); err != nil {
		return nil, fmt.Errorf("清理 JDK 临时目录失败: %w", err)
	}
	defer os.RemoveAll(tmp)
	switch p.Format {
	case "zip":
		_, err = extractZip(arc, tmp, true)
	case "tgz":
		err = extractTarGz(arc, tmp)
	default:
		return nil, fmt.Errorf("不支持的压缩格式 %q（仅 zip / tar.gz）", p.Format)
	}
	if err != nil {
		return nil, fmt.Errorf("解压失败: %w", err)
	}

	target := filepath.Join(root, p.Name)
	replaced := false
	if _, err := os.Stat(target); err == nil {
		replaced = true
		if err := os.RemoveAll(target); err != nil {
			return nil, fmt.Errorf("移除旧版本失败（可能有服务正在使用该 JDK，先停止相关服务）: %w", err)
		}
	}
	if err := os.Rename(tmp, target); err != nil {
		return nil, fmt.Errorf("安装失败: %w", err)
	}
	hasJava := false
	if _, err := os.Stat(jdkJavaPath(target)); err == nil {
		hasJava = true
	}
	return map[string]any{
		"result": "ok", "path": target, "replaced": replaced, "has_java": hasJava,
	}, nil
}

func (c *Connector) JdkDelete(p proto.JdkNamePayload) (map[string]any, error) {
	c.jdkMu.Lock()
	defer c.jdkMu.Unlock()
	if !validFileName(p.Name) {
		return nil, fmt.Errorf("非法 JDK 名称 %q", p.Name)
	}
	target := filepath.Join(c.paths.JDKDir(), p.Name)
	if _, err := os.Stat(target); err != nil {
		return nil, fmt.Errorf("JDK %q 不存在", p.Name)
	}
	// 有服务在用则拒绝
	var using []string
	if c.cfg.JavaHome != "" && pathsEqual(filepath.Clean(c.cfg.JavaHome), filepath.Clean(target)) {
		using = append(using, "agent 默认 JDK")
	}
	for _, spec := range c.mgr.AllSpecs() {
		if spec.JavaHome != "" && pathsEqual(filepath.Clean(spec.JavaHome), filepath.Clean(target)) {
			using = append(using, spec.Name)
		}
	}
	if len(using) > 0 {
		return nil, fmt.Errorf("以下服务正在使用该 JDK，无法删除: %s", strings.Join(using, "、"))
	}
	if err := os.RemoveAll(target); err != nil {
		return nil, fmt.Errorf("删除失败: %w", err)
	}
	return map[string]any{"result": "ok"}, nil
}

// sanitizeArchivePath 校验并规范化压缩包内路径；top 非空时剥离顶层目录
func sanitizeArchivePath(name, top string) (string, bool) {
	rel := name
	rel = strings.TrimPrefix(rel, "./")
	rel = strings.TrimSuffix(rel, "/")
	if !validRelativePath(rel) {
		return "", false
	}
	if top != "" {
		if rel == top {
			return "", false
		}
		if !strings.HasPrefix(rel, top+"/") {
			return "", false
		}
		rel = strings.TrimPrefix(rel, top+"/")
	}
	if rel == "" {
		return "", false
	}
	return rel, true
}

// archiveTop 若所有条目共享同一个顶层目录则返回该目录名（jdk 压缩包通常带一层 jdk-xx 目录）
func archiveTop(names []string) string {
	top := ""
	for _, n := range names {
		rel, ok := sanitizeArchivePath(n, "")
		if !ok {
			continue
		}
		if rel == "" {
			continue
		}
		seg := strings.SplitN(rel, "/", 2)[0]
		if seg == "" {
			return ""
		}
		if top == "" {
			top = seg
		} else if seg != top {
			return ""
		}
		// 顶层就是普通文件（无嵌套）则不剥离
		if !strings.Contains(rel, "/") && !strings.HasSuffix(n, "/") {
			return ""
		}
	}
	return top
}

// extractZip 解压 zip；stripTop=true 时剥离共同顶层目录（JDK 包场景）
func extractZip(src, dest string, stripTop bool) (int, error) {
	count := 0
	r, err := zip.OpenReader(src)
	if err != nil {
		return 0, err
	}
	defer r.Close()
	if len(r.File) > archiveEntryLimit {
		return 0, fmt.Errorf("压缩包条目超过 %d 个，拒绝解压", archiveEntryLimit)
	}
	budget := newArchiveBudget()
	top := ""
	if stripTop {
		names := make([]string, 0, len(r.File))
		for _, f := range r.File {
			names = append(names, f.Name)
		}
		top = archiveTop(names)
	}
	for _, f := range r.File {
		rel, ok := sanitizeArchivePath(f.Name, top)
		if !ok {
			continue
		}
		if f.Mode()&os.ModeSymlink != 0 {
			continue
		}
		target, err := containedPath(dest, rel)
		if err != nil {
			return 0, err
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return 0, err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return 0, err
		}
		rc, err := f.Open()
		if err != nil {
			return 0, err
		}
		mode := os.FileMode(0o644)
		if f.Mode()&0o111 != 0 {
			mode = 0o755
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
		if err != nil {
			rc.Close()
			return 0, err
		}
		_, err = budget.copy(out, rc)
		rc.Close()
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return 0, err
		}
		count++
	}
	return count, nil
}

func extractTarGz(src, dest string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()

	// Inspect every entry before selecting a shared top-level directory. Inferring
	// it from the first header can silently relocate entries in mixed archives.
	tr := tar.NewReader(gz)
	var names []string
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if len(names) >= archiveEntryLimit {
			return fmt.Errorf("压缩包条目超过 %d 个，拒绝解压", archiveEntryLimit)
		}
		name := hdr.Name
		if hdr.Typeflag == tar.TypeDir && !strings.HasSuffix(name, "/") {
			name += "/"
		}
		names = append(names, name)
	}
	top := archiveTop(names)
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err := gz.Reset(f); err != nil {
		return err
	}
	tr = tar.NewReader(gz)
	budget := newArchiveBudget()
	type pendingLink struct{ target, link string }
	links := []pendingLink{}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		rel, ok := sanitizeArchivePath(hdr.Name, top)
		if !ok {
			continue
		}
		target, err := containedPath(dest, rel)
		if err != nil {
			return err
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(0o644)
			if hdr.FileInfo().Mode()&0o111 != 0 {
				mode = 0o755
			}
			out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
			if err != nil {
				return err
			}
			_, err = budget.copy(out, tr)
			if cerr := out.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return err
			}
		case tar.TypeSymlink:
			if !validRelativePath(hdr.Linkname) {
				continue
			}
			links = append(links, pendingLink{target: target, link: hdr.Linkname})
		}
	}
	for _, l := range links {
		rel, err := filepath.Rel(dest, filepath.Join(filepath.Dir(l.target), l.link))
		if err != nil {
			return err
		}
		if _, err := containedPath(dest, filepath.ToSlash(rel)); err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(l.target), 0o755); err != nil {
			return err
		}
		if err := os.Symlink(l.link, l.target); err != nil {
			return err
		}
	}
	return nil
}
