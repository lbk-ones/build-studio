package desktop

import (
	"build-studio/internal/studio"
	"context"
	"path"
	"path/filepath"
	"strings"
)

func (s *Service) FetchSSHHostKey(ctx context.Context, host string) (studio.SSHHostKey, error) {
	return studio.FetchSSHHostKey(ctx, host)
}

func (s *Service) SSHOpen(ctx context.Context, credentialID, revision, confirmedFingerprint string, cols, rows int, filesOnly bool) (studio.SSHConnection, error) {
	return s.core.SSHOpen(ctx, credentialID, revision, confirmedFingerprint, cols, rows, filesOnly)
}

func (s *Service) SSHRead(ctx context.Context, id string) (studio.SSHOutput, error) {
	return s.core.SSHRead(ctx, id)
}

func (s *Service) SSHWrite(id, data string) error {
	return s.core.SSHWrite(id, data)
}

func (s *Service) SSHResize(id string, cols, rows int) error {
	return s.core.SSHResize(id, cols, rows)
}

func (s *Service) SSHClose(id string) {
	s.core.SSHClose(id)
}

func (s *Service) SSHList(ctx context.Context, id, directory string) (studio.SSHDirectory, error) {
	return s.core.SSHList(ctx, id, directory)
}

func (s *Service) SSHMkdir(id, path string) error {
	return s.core.SSHMkdir(id, path)
}

func (s *Service) SSHRename(id, path, newPath string) error {
	return s.core.SSHRename(id, path, newPath)
}

func (s *Service) SSHRemove(id, path string) error {
	return s.core.SSHRemove(id, path)
}

func (s *Service) sshProgress(progress studio.SSHProgress) {
	s.app.Event.Emit("ssh:progress", progress)
}

// 只有原生文件对话框能指定本机读写路径，前端仅传递会话标识和远程路径。
func (s *Service) SSHUpload(ctx context.Context, id, directory string) (bool, error) {
	local, err := dialogSelection(s.app.Dialog.OpenFile().SetTitle("上传文件到服务器").CanChooseFiles(true).
		CanChooseDirectories(false).AttachToWindow(s.window).PromptForSingleSelection())
	if err != nil || local == "" {
		return false, err
	}
	return s.core.SSHUpload(ctx, id, directory, local, s.sshProgress)
}

func (s *Service) SSHDownload(ctx context.Context, id, remote string) (bool, error) {
	name := path.Base(remote)
	if !filepath.IsLocal(name) || name == "." || strings.ContainsAny(name, "\\:*?\"<>|\r\n\x00") {
		name = "download"
	}
	local, err := dialogSelection(s.app.Dialog.SaveFile().SetFilename(name).AttachToWindow(s.window).PromptForSingleSelection())
	if err != nil || local == "" {
		return false, err
	}
	return s.core.SSHDownload(ctx, id, remote, local, s.sshProgress)
}

func (s *Service) SSHCancelTransfer(id string) {
	s.core.SSHCancelTransfer(id)
}
