package studio

import (
	"context"
	"errors"
	"io"
	"os"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
)

func (n *nativeSession) listFiles(ctx context.Context, directory string) (SSHDirectory, error) {
	// 初次读取、主目录和 ~/... 均从终端初始目录解析。旧 Agent 不返回
	// home，仍使用原来的虚拟根目录，不能将旧路径误解释为宿主机路径。
	dir := path.Clean(directory)
	if !path.IsAbs(directory) {
		dir = path.Join("/", n.home, directory)
	}
	if !validRemotePath(dir) {
		return SSHDirectory{}, errors.New("无效的远程路径")
	}
	result := SSHDirectory{
		Path: dir, Entries: []SSHEntry{}, HostFiles: n.home != "",
		Windows: len(n.home) >= 3 && n.home[2] == ':',
	}
	req := p.FileRequest{Operation: p.FileList, Path: dir, TransferID: p.ID()}
	for page := 0; page < 200; page++ {
		reply, err := n.file(ctx, req)
		if err != nil {
			return SSHDirectory{}, err
		}
		if len(reply.Entries) > p.FilePageSize {
			return SSHDirectory{}, errors.New("远程目录页超过限制")
		}
		for _, entry := range reply.Entries {
			if entry.Name == "" || entry.Name == "." || entry.Name == ".." || !utf8.ValidString(entry.Name) || strings.ContainsAny(entry.Name, "/\\\x00") {
				return SSHDirectory{}, errors.New("Agent 返回了无效的文件名")
			}
			result.Entries = append(result.Entries, SSHEntry(entry))
		}
		if !reply.More {
			return result, nil
		}
		req.Operation = p.FileListMore
	}
	return SSHDirectory{}, errors.New("远程目录过大，请输入具体子目录")
}

// 传输上下文可能已经取消，仍需通知在线的 Agent 关闭文件并删除上传临时文件。
func (n *nativeSession) abortFile(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, _ = n.file(ctx, p.FileRequest{Operation: p.FileAbort, TransferID: id})
}

func (n *nativeSession) uploadFile(m *sshMeter, dest string, in *os.File) (err error) {
	if m.Total < 0 || m.Total > agentwire.FileLimit {
		return errors.New("上传文件超过大小限制")
	}
	id := p.ID()
	defer func() {
		if err != nil {
			n.abortFile(id)
		}
	}()
	_, err = n.file(m.ctx, p.FileRequest{Operation: p.FileUpload, Path: dest, TransferID: id, Size: m.Total})
	if err != nil {
		return err
	}
	buf := make([]byte, p.FileChunkSize)
	for m.Transferred < m.Total {
		chunk := buf[:min(m.Total-m.Transferred, int64(len(buf)))]
		if _, err := io.ReadFull(in, chunk); err != nil {
			return err
		}
		_, err = n.file(m.ctx, p.FileRequest{Operation: p.FileWrite, TransferID: id, Offset: m.Transferred, Data: chunk})
		if err != nil {
			return err
		}
		if _, err = m.Write(chunk); err != nil {
			return err
		}
	}
	info, err := in.Stat()
	if err != nil {
		return err
	}
	if err = m.check(info.Size(), nil, nil); err != nil {
		return err
	}
	_, err = n.file(m.ctx, p.FileRequest{Operation: p.FileFinish, TransferID: id, Offset: m.Transferred})
	return err
}

func (n *nativeSession) downloadFile(m *sshMeter, remote, local string) (err error) {
	id := p.ID()
	defer func() {
		if err != nil {
			n.abortFile(id)
		}
	}()
	reply, err := n.file(m.ctx, p.FileRequest{Operation: p.FileDownload, Path: remote, TransferID: id})
	if err != nil {
		return err
	}
	if reply.Size < 0 || reply.Size > agentwire.FileLimit {
		return errors.New("下载文件超过大小限制")
	}
	m.Total = reply.Size
	return saveDownload(local, m, func(out io.Writer) (int64, error) {
		for m.Transferred < m.Total {
			chunk, err := n.file(m.ctx, p.FileRequest{Operation: p.FileRead, TransferID: id, Offset: m.Transferred})
			if err != nil {
				return m.Transferred, err
			}
			if len(chunk.Data) == 0 || len(chunk.Data) > p.FileChunkSize || int64(len(chunk.Data)) > m.Total-m.Transferred {
				return m.Transferred, errors.New("下载分块长度异常")
			}
			if _, err = out.Write(chunk.Data); err != nil {
				return m.Transferred, err
			}
		}
		_, err := n.file(m.ctx, p.FileRequest{Operation: p.FileFinish, TransferID: id, Offset: m.Transferred})
		return m.Transferred, err
	})
}
