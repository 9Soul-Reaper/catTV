//go:build windows

package selfupdate

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// batEscape neutralises cmd.exe metacharacters inside quoted batch paths.
func batEscape(s string) string {
	r := strings.NewReplacer("%", "%%", "^", "^^", "&", "^&", "|", "^|", "<", "^<", ">", "^>")
	return r.Replace(s)
}

func copyFile(src, dst string) error {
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
	if err := out.Close(); err != nil {
		_ = os.Remove(dst)
		return err
	}
	return nil
}

// Install places the downloaded executable next to the running one and starts
// a detached helper script that waits for this process to exit, swaps the
// file in place (with retries) and launches the new version.
func (m *Manager) Install() error {
	file, err := m.readyFile()
	if err != nil {
		return err
	}
	if !strings.HasSuffix(strings.ToLower(file), ".exe") {
		m.setInstallError("更新包不是 Windows 可执行文件")
		return errors.New("更新包不是 Windows 可执行文件")
	}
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

	// Make sure the install directory is writable before promising a restart.
	probe, perr := os.CreateTemp(dir, ".cattv-upd-*.tmp")
	if perr != nil {
		msg := "当前程序所在目录不可写，无法自动替换，请从发布页手动下载"
		m.setInstallError(msg)
		return errors.New(msg)
	}
	probeName := probe.Name()
	probe.Close()
	_ = os.Remove(probeName)

	stage := filepath.Join(dir, ".catTV-update.new.exe")
	if err := copyFile(file, stage); err != nil {
		m.setInstallError("准备更新文件失败：" + err.Error())
		return err
	}

	pid := strconv.Itoa(os.Getpid())
	script := filepath.Join(filepath.Dir(file), "apply-update.cmd")
	var b strings.Builder
	b.WriteString("@echo off\r\nsetlocal\r\n")
	b.WriteString(":wait\r\n")
	b.WriteString("tasklist /FI \"PID eq " + pid + "\" /NH 2>nul | find \"" + pid + "\" >nul\r\n")
	b.WriteString("if not errorlevel 1 (\r\n  ping -n 1 127.0.0.1 >nul\r\n  goto wait\r\n)\r\n")
	b.WriteString("set tries=0\r\n:retry\r\n")
	b.WriteString("move /Y \"" + batEscape(stage) + "\" \"" + batEscape(cur) + "\" >nul 2>nul\r\n")
	b.WriteString("if not errorlevel 1 goto ok\r\n")
	b.WriteString("set /a tries=tries+1\r\n")
	b.WriteString("if %tries% GEQ 40 goto fail\r\n")
	b.WriteString("ping -n 1 127.0.0.1 >nul\r\ngoto retry\r\n")
	b.WriteString(":ok\r\n")
	b.WriteString("start \"\" \"" + batEscape(cur) + "\"\r\n")
	b.WriteString("del /F /Q \"%~f0\" >nul 2>nul\r\nexit /b 0\r\n")
	b.WriteString(":fail\r\nexit /b 1\r\n")
	if err := os.WriteFile(script, []byte(b.String()), 0o644); err != nil {
		m.setInstallError("无法写入更新脚本")
		return err
	}

	cmd := exec.Command("cmd.exe", "/C", script)
	cmd.Dir = filepath.Dir(script)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000 | 0x00000200, HideWindow: true}
	if err := cmd.Start(); err != nil {
		m.setInstallError("无法启动更新程序")
		return err
	}
	_ = cmd.Process.Release()
	m.setInstalling()
	return nil
}
