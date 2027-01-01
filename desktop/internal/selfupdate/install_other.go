//go:build !windows && !linux

package selfupdate

import "errors"

// Install is not supported on this platform.
func (m *Manager) Install() error {
	msg := "当前平台暂不支持应用内更新，请从发布页下载"
	m.setInstallError(msg)
	return errors.New(msg)
}
