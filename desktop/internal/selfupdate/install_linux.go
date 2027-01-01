//go:build linux

package selfupdate

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// Install replaces the running binary with the downloaded one and starts it
// again. Portable tar.gz packs are unpacked in memory (only the catTV binary
// is taken); a raw binary asset is also accepted. .deb packages are rejected.
func (m *Manager) Install() error {
	file, err := m.readyFile()
	if err != nil {
		return err
	}
	low := strings.ToLower(file)
	cur, err := os.Executable()
	if err != nil {
		m.setInstallError("无法定位当前程序")
		return errors.New("无法定位当前程序")
	}
	if resolved, rerr := filepath.EvalSymlinks(cur); rerr == nil {
		cur = resolved
	}
	cur = filepath.Clean(cur)
	dir := filepath.Dir(cur)

	var binPath string
	switch {
	case strings.HasSuffix(low, ".deb"):
		msg := "Linux 应用内更新不支持 .deb，请从发布页下载新的 deb 或使用便携包"
		m.setInstallError(msg)
		return errors.New(msg)
	case strings.HasSuffix(low, ".tar.gz") || strings.HasSuffix(low, ".tgz"):
		binPath, err = extractBinary(file)
		if err != nil {
			m.setInstallError("更新包内容无法识别：" + err.Error())
			return err
		}
	default:
		binPath = file
	}

	probe, perr := os.CreateTemp(dir, ".cattv-upd-*.tmp")
	if perr != nil {
		msg := "当前程序所在目录不可写，请从发布页手动更新"
		m.setInstallError(msg)
		return errors.New(msg)
	}
	probeName := probe.Name()
	probe.Close()
	_ = os.Remove(probeName)

	tmp := cur + ".new"
	if err := copyBinary(binPath, tmp); err != nil {
		m.setInstallError("准备更新文件失败：" + err.Error())
		return err
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		_ = os.Remove(tmp)
		m.setInstallError("设置执行权限失败")
		return err
	}
	if err := os.Rename(tmp, cur); err != nil {
		_ = os.Remove(tmp)
		m.setInstallError("替换程序失败：" + err.Error())
		return err
	}

	cmd := exec.Command(cur)
	cmd.Dir = dir
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		m.setInstallError("新版本启动失败，请手动打开 catTV")
		return err
	}
	_ = cmd.Process.Release()
	m.setInstalling()
	return nil
}

func copyBinary(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		_ = os.Remove(dst)
		return err
	}
	return out.Close()
}

// extractBinary pulls the catTV executable out of a portable tar.gz archive.
func extractBinary(archive string) (string, error) {
	f, err := os.Open(archive)
	if err != nil {
		return "", err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return "", err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		base := filepath.Base(hdr.Name)
		if !strings.HasPrefix(base, "catTV") || strings.HasSuffix(strings.ToLower(base), ".txt") || strings.HasSuffix(strings.ToLower(base), ".md") {
			continue
		}
		if hdr.Size < 500*1024 {
			continue
		}
		out, err := os.CreateTemp("", "catTV-update-bin-*")
		if err != nil {
			return "", err
		}
		if _, err := io.Copy(out, io.LimitReader(tr, 80<<20)); err != nil {
			out.Close()
			_ = os.Remove(out.Name())
			return "", err
		}
		if err := out.Close(); err != nil {
			_ = os.Remove(out.Name())
			return "", err
		}
		return out.Name(), nil
	}
	return "", errors.New("压缩包里没有找到 catTV 可执行文件")
}
