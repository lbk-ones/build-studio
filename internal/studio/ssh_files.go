package studio

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	p "build-studio/pkg/agentprotocol"
	"github.com/pkg/sftp"
)

type SSHDirectory struct {
	Path    string     `json:"path"`
	Entries []SSHEntry `json:"entries"`
	// Set only for Agent sessions that negotiated access to host paths.
	HostFiles bool `json:"hostFiles,omitempty"`
	Windows   bool `json:"windows,omitempty"`
}

type SSHEntry struct {
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	Modified  int64  `json:"modified"`
	Mode      string `json:"mode"`
	Directory bool   `json:"directory"`
	Link      bool   `json:"link"`
}

type SSHProgress struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Transferred int64  `json:"transferred"`
	Total       int64  `json:"total"`
}

func (s *Studio) SSHList(ctx context.Context, sessionID, directory string) (SSHDirectory, error) {
	if directory == "" || strings.ContainsRune(directory, 0) {
		return SSHDirectory{}, errors.New("无效的远程目录")
	}
	h, err := s.sshSession(sessionID)
	if err != nil {
		return SSHDirectory{}, err
	}
	if h.native != nil {
		return h.native.listFiles(ctx, directory)
	}
	client, err := h.files()
	if err != nil {
		return SSHDirectory{}, err
	}
	dir, err := client.RealPath(directory)
	if err != nil {
		return SSHDirectory{}, err
	}
	if !validRemotePath(dir) {
		return SSHDirectory{}, errors.New("服务器返回了无效的目录路径")
	}
	list, err := client.ReadDirContext(ctx, dir)
	if err != nil {
		return SSHDirectory{}, fmt.Errorf("无法读取目录: %w", err)
	}
	result := SSHDirectory{Path: dir, Entries: make([]SSHEntry, 0, len(list))}
	for _, info := range list {
		// 非 UTF-8 文件名传给 WebView 后会发生替换，避免用户误操作其他文件。
		name := info.Name()
		if name == "." || name == ".." || name == "" || !utf8.ValidString(name) || strings.ContainsAny(name, "/\x00") {
			continue
		}
		result.Entries = append(result.Entries, SSHEntry{
			Name: name, Size: info.Size(), Modified: info.ModTime().UnixMilli(),
			Mode: info.Mode().String(), Directory: info.IsDir(), Link: info.Mode()&os.ModeSymlink != 0,
		})
	}
	return result, nil
}

func validRemotePath(p string) bool {
	return path.IsAbs(p) && path.Clean(p) == p && utf8.ValidString(p) && !strings.ContainsRune(p, 0)
}

func remoteTarget(p string) error {
	if !validRemotePath(p) || p == "/" {
		return errors.New("请选择有效的远程文件或目录")
	}
	return nil
}

func (s *Studio) SSHMkdir(sessionID, remote string) error {
	if err := remoteTarget(remote); err != nil {
		return err
	}
	h, err := s.sshSession(sessionID)
	if err != nil {
		return err
	}
	if h.native != nil {
		_, err = h.native.file(h.ctx, p.FileRequest{Operation: p.FileMkdir, Path: remote})
		return err
	}
	client, err := h.files()
	if err != nil {
		return err
	}
	return client.Mkdir(remote)
}

func remoteAvailable(client *sftp.Client, remote string) error {
	_, err := client.Lstat(remote)
	if err == nil {
		return errors.New("远程目标已存在，请更换名称")
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (s *Studio) SSHRename(sessionID, remote, dest string) error {
	if err := remoteTarget(remote); err != nil {
		return err
	}
	if err := remoteTarget(dest); err != nil {
		return err
	}
	h, err := s.sshSession(sessionID)
	if err != nil {
		return err
	}
	if h.native != nil {
		_, err = h.native.file(h.ctx, p.FileRequest{Operation: p.FileRename, Path: remote, Destination: dest})
		return err
	}
	client, err := h.files()
	if err != nil {
		return err
	}
	if err := remoteAvailable(client, dest); err != nil {
		return err
	}
	return client.Rename(remote, dest)
}

func (s *Studio) SSHRemove(sessionID, remote string) error {
	if err := remoteTarget(remote); err != nil {
		return err
	}
	h, err := s.sshSession(sessionID)
	if err != nil {
		return err
	}
	if h.native != nil {
		_, err = h.native.file(h.ctx, p.FileRequest{Operation: p.FileRemove, Path: remote})
		return err
	}
	client, err := h.files()
	if err != nil {
		return err
	}
	// SFTP Remove 只删除文件、符号链接或空目录。
	return client.Remove(remote)
}

func (s *Studio) SSHCancelTransfer(sessionID string) {
	if h, err := s.sshSession(sessionID); err == nil {
		h.transferMu.Lock()
		defer h.transferMu.Unlock()
		if h.cancelTransfer != nil {
			h.cancelTransfer()
		}
	}
}

type sshMeter struct {
	ctx context.Context
	SSHProgress
	report func(SSHProgress)
	last   time.Time
}

func (m *sshMeter) Write(p []byte) (int, error) {
	if err := m.ctx.Err(); err != nil {
		return 0, err
	}
	m.Transferred += int64(len(p))
	if m.Transferred > m.Total {
		return 0, errors.New("传输期间文件大小发生变化")
	}
	if m.report != nil && time.Since(m.last) >= 100*time.Millisecond {
		m.report(m.SSHProgress)
		m.last = time.Now()
	}
	return len(p), nil
}

func (m *sshMeter) check(n int64, copyErr, closeErr error) error {
	if err := m.ctx.Err(); err != nil {
		return err
	}
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if n != m.Total {
		return errors.New("传输期间文件大小发生变化")
	}
	return nil
}

func (s *Studio) sshTransfer(ctx context.Context, sessionID, name string, report func(SSHProgress), run func(*sshSession, *sshMeter) error) (bool, error) {
	h, err := s.sshSession(sessionID)
	if err != nil {
		return false, err
	}
	s.mu.Lock()
	if s.closed || h.ctx.Err() != nil {
		s.mu.Unlock()
		return false, errors.New("远程会话已关闭")
	}
	s.wg.Add(1)
	s.mu.Unlock()
	defer s.wg.Done()

	h.transferMu.Lock()
	if h.cancelTransfer != nil {
		h.transferMu.Unlock()
		return false, errors.New("当前会话中已有文件正在传输")
	}
	transfer, cancel := context.WithCancel(h.ctx)
	h.cancelTransfer = cancel
	h.transferMu.Unlock()
	stop := context.AfterFunc(ctx, cancel)
	defer func() {
		stop()
		cancel()
		h.transferMu.Lock()
		h.cancelTransfer = nil
		h.transferMu.Unlock()
	}()
	meter := &sshMeter{ctx: transfer, SSHProgress: SSHProgress{ID: sessionID, Name: name}, report: report}
	if err = run(h, meter); err != nil {
		if h.ctx.Err() != nil {
			return false, errors.New("传输中断，远程会话已关闭")
		}
		if transfer.Err() != nil {
			return false, nil
		}
		return false, err
	}
	if report != nil {
		report(meter.SSHProgress)
	}
	return true, nil
}

func (s *Studio) SSHUpload(ctx context.Context, sessionID, directory, local string, report func(SSHProgress)) (bool, error) {
	if !validRemotePath(directory) {
		return false, errors.New("无效的上传目录")
	}
	name := filepath.Base(local)
	dest := path.Join(directory, name)
	if err := remoteTarget(dest); err != nil {
		return false, err
	}
	return s.sshTransfer(ctx, sessionID, name, report, func(h *sshSession, m *sshMeter) error {
		in, err := os.Open(local)
		if err != nil {
			return err
		}
		defer in.Close()
		info, err := in.Stat()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("只能上传普通文件")
		}
		m.Total = info.Size()
		if h.native != nil {
			return h.native.uploadFile(m, dest, in)
		}
		client, err := h.files()
		if err != nil {
			return err
		}
		if err := remoteAvailable(client, dest); err != nil {
			return err
		}
		tmp := path.Join(directory, ".build-studio-"+id())
		out, err := client.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY)
		if err != nil {
			return err
		}
		// 在临时文件上并发写入，所有分块成功后才改名，避免暴露半成品。
		n, copyErr := out.ReadFromWithConcurrency(io.TeeReader(in, m), 16)
		err = m.check(n, copyErr, out.Close())
		if err == nil {
			err = remoteAvailable(client, dest)
		}
		if err == nil {
			err = client.Rename(tmp, dest)
		}
		if err != nil {
			_ = client.Remove(tmp)
		}
		return err
	})
}

func (s *Studio) SSHDownload(ctx context.Context, sessionID, remote, local string, report func(SSHProgress)) (bool, error) {
	if err := remoteTarget(remote); err != nil {
		return false, err
	}
	return s.sshTransfer(ctx, sessionID, path.Base(remote), report, func(h *sshSession, m *sshMeter) error {
		if h.native != nil {
			return h.native.downloadFile(m, remote, local)
		}
		client, err := h.files()
		if err != nil {
			return err
		}
		info, err := client.Stat(remote)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return errors.New("只能下载普通文件")
		}
		m.Total = info.Size()
		in, err := client.Open(remote)
		if err != nil {
			return err
		}
		defer in.Close()
		return saveDownload(local, m, in.WriteTo)
	})
}

func saveDownload(local string, m *sshMeter, copyTo func(io.Writer) (int64, error)) error {
	out, err := os.OpenFile(local, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) {
		return errors.New("本地目标已存在，请更换名称")
	}
	if err != nil {
		return err
	}
	n, copyErr := copyTo(io.MultiWriter(m, out))
	if err = m.check(n, copyErr, out.Close()); err != nil {
		_ = os.Remove(local)
	}
	return err
}
