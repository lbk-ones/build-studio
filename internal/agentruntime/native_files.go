package agentruntime

import (
	"context"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
)

// 同一终端的文件请求按顺序处理。目录游标、文件句柄和上传临时文件均不跨会话。
type nativeFiles struct {
	root     *os.Root
	home     string
	listing  *os.File
	listID   string
	transfer *nativeFileTransfer
}

func newNativeFiles(dir string, host bool) (*nativeFiles, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	f := &nativeFiles{root: root}
	if host {
		abs, err := filepath.Abs(dir)
		if err != nil {
			f.close()
			return nil, err
		}
		// Keep legacy semantics for unrepresentable initial paths (e.g. UNC).
		home := path.Join("/", filepath.ToSlash(abs))
		if _, _, err = nativeFilePath(home, true, true); err == nil {
			f.home = home
		}
	}
	return f, nil
}

func (f *nativeFiles) close() {
	f.closeListing()
	f.abort()
	_ = f.root.Close()
}

func (f *nativeFiles) closeListing() {
	if f.listing != nil {
		_ = f.listing.Close()
		f.listing = nil
	}
}

// 未协商主机路径时仍以会话目录为根。新会话以 / 或对应盘符为根，
// 仅能列出根目录，不能修改根目录或传入 UNC、设备路径和非规范路径。
func nativeFilePath(name string, host, list bool) (volume, relative string, err error) {
	invalid := errors.New("无效的远程路径")
	if !strings.HasPrefix(name, "/") || len(name) > 4096 {
		return "", "", invalid
	}
	name = name[1:]
	if host {
		volume = "/"
		if runtime.GOOS == "windows" {
			drive, rest, slash := strings.Cut(name, "/")
			drive = strings.ToUpper(drive)
			if len(drive) != 2 || drive[0] < 'A' || drive[0] > 'Z' || drive[1] != ':' || (slash && rest == "") {
				return "", "", invalid
			}
			volume, name = drive+"\\", rest
		}
	}
	if name == "" && list {
		return volume, ".", nil
	}
	relative, ok := agentwire.LocalPath(name)
	if !ok || relative == "." {
		return "", "", invalid
	}
	return volume, relative, nil
}

func (f *nativeFiles) handle(ctx context.Context, req p.FileRequest) (p.FileReply, error) {
	var reply p.FileReply
	if err := ctx.Err(); err != nil {
		return reply, err
	}
	switch req.Operation {
	case p.FileRead, p.FileWrite, p.FileFinish, p.FileAbort:
		return f.chunk(ctx, req)
	case p.FileListMore:
		if f.listing == nil || !p.ValidID(req.TransferID) || req.TransferID != f.listID {
			return reply, errors.New("目录读取已结束，请刷新")
		}
		return f.page(ctx)
	}
	if req.Operation == p.FileList {
		f.closeListing()
		if runtime.GOOS == "windows" && f.home != "" && req.Path == "/" {
			return nativeDrives()
		}
	}
	volume, name, err := nativeFilePath(req.Path, f.home != "", req.Operation == p.FileList)
	if err != nil {
		return reply, err
	}
	root := f.root
	if volume != "" {
		root, err = os.OpenRoot(volume)
		if err != nil {
			return reply, err
		}
		defer root.Close()
	}
	switch req.Operation {
	case p.FileList:
		dir, err := root.OpenRoot(name)
		if err != nil {
			return reply, err
		}
		defer dir.Close()
		f.listing, err = dir.Open(".")
		if err != nil {
			return reply, err
		}
		f.listID = req.TransferID
		return f.page(ctx)
	case p.FileMkdir:
		return reply, root.Mkdir(name, 0700)
	case p.FileRename:
		destVolume, dest, err := nativeFilePath(req.Destination, f.home != "", false)
		if err != nil {
			return reply, err
		}
		if destVolume != volume {
			return reply, errors.New("不支持跨磁盘移动文件")
		}
		if err = nativeAvailable(root, dest); err != nil {
			return reply, err
		}
		return reply, root.Rename(name, dest)
	case p.FileRemove:
		// 只删除文件、链接或空目录。
		return reply, root.Remove(name)
	case p.FileUpload, p.FileDownload:
		return f.begin(root, req, name)
	default:
		return reply, errors.New("未知的文件操作")
	}
}

func (f *nativeFiles) page(ctx context.Context) (reply p.FileReply, err error) {
	defer func() {
		if err != nil || !reply.More {
			f.closeListing()
		}
	}()
	list, err := f.listing.Readdir(p.FilePageSize)
	if err != nil && !errors.Is(err, io.EOF) {
		return reply, err
	}
	for _, info := range list {
		if err := ctx.Err(); err != nil {
			return reply, err
		}
		name := info.Name()
		if _, ok := agentwire.LocalPath(name); !ok || name == "." || len(name) > 1024 {
			continue
		}
		reply.Entries = append(reply.Entries, p.FileEntry{
			Name: name, Size: info.Size(), Modified: info.ModTime().UnixMilli(),
			Mode: info.Mode().String(), Directory: info.IsDir(), Link: info.Mode()&os.ModeSymlink != 0,
		})
	}
	reply.More = len(list) == p.FilePageSize
	return reply, nil
}

func nativeAvailable(root *os.Root, name string) error {
	_, err := root.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return errors.New("远程目标已存在，请更换名称")
}

type nativeFileTransfer struct {
	id           string
	file         *os.File
	offset, size int64
	// 上传始终在同一目录内写临时文件并发布，防止网络中断留下半成品。
	dir       *os.Root
	tmp, dest string
}

func (f *nativeFiles) abort() {
	t := f.transfer
	if t == nil {
		return
	}
	f.transfer = nil
	if t.file != nil {
		info, _ := t.file.Stat()
		_ = t.file.Close()
		if t.dir != nil {
			removeNativeFile(t.dir, t.tmp, info)
		}
	}
	if t.dir != nil {
		_ = t.dir.Close()
	}
}

func removeNativeFile(dir *os.Root, name string, info os.FileInfo) {
	if now, err := dir.Lstat(name); err == nil && info != nil && os.SameFile(now, info) {
		_ = dir.Remove(name)
	}
}

func (f *nativeFiles) begin(root *os.Root, req p.FileRequest, name string) (reply p.FileReply, err error) {
	if !p.ValidID(req.TransferID) || f.transfer != nil {
		return reply, errors.New("无效的传输标识或已有文件正在传输")
	}
	t := &nativeFileTransfer{id: req.TransferID}
	f.transfer = t
	defer func() {
		if err != nil {
			f.abort()
		}
	}()
	if req.Operation == p.FileUpload {
		t.size = req.Size
		if t.size < 0 || t.size > agentwire.FileLimit {
			return reply, errors.New("上传文件超过大小限制")
		}
		t.dir, err = root.OpenRoot(filepath.Dir(name))
		if err != nil {
			return reply, err
		}
		t.dest = filepath.Base(name)
		if err = nativeAvailable(t.dir, t.dest); err != nil {
			return reply, err
		}
		tmp := ".build-studio-" + p.ID()
		t.file, err = t.dir.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err != nil {
			return reply, err
		}
		t.tmp = tmp
	} else {
		info, err := root.Lstat(name)
		if err != nil {
			return reply, err
		}
		if !info.Mode().IsRegular() {
			return reply, errors.New("只能下载普通文件")
		}
		t.file, err = root.Open(name)
		if err != nil {
			return reply, err
		}
		current, err := t.file.Stat()
		if err != nil {
			return reply, err
		}
		if !current.Mode().IsRegular() || !os.SameFile(info, current) {
			return reply, errors.New("文件已发生变化，请刷新")
		}
		t.size = current.Size()
		if t.size < 0 || t.size > agentwire.FileLimit {
			return reply, errors.New("下载文件超过大小限制")
		}
	}
	return p.FileReply{Size: t.size}, nil
}

func (f *nativeFiles) chunk(ctx context.Context, req p.FileRequest) (reply p.FileReply, err error) {
	t := f.transfer
	if t == nil || t.id != req.TransferID {
		return reply, errors.New("文件传输会话不存在")
	}
	defer func() {
		if err != nil || req.Operation == p.FileFinish || req.Operation == p.FileAbort {
			f.abort()
		}
	}()
	if req.Operation == p.FileAbort {
		return reply, nil
	}
	if t.offset != req.Offset {
		return reply, errors.New("文件分块偏移不匹配")
	}
	remaining := t.size - t.offset
	switch req.Operation {
	case p.FileWrite:
		if t.dir == nil || len(req.Data) == 0 || len(req.Data) > p.FileChunkSize || int64(len(req.Data)) > remaining {
			return reply, errors.New("无效的上传分块")
		}
		n, err := t.file.Write(req.Data)
		t.offset += int64(n)
		return reply, err
	case p.FileRead:
		if t.dir != nil || remaining == 0 {
			return reply, errors.New("无效的下载分块")
		}
		reply.Data = make([]byte, min(remaining, p.FileChunkSize))
		n, err := io.ReadFull(t.file, reply.Data)
		t.offset += int64(n)
		return reply, err
	case p.FileFinish:
		info, err := t.file.Stat()
		if err != nil {
			return reply, err
		}
		if remaining != 0 || info.Size() != t.size {
			return reply, errors.New("传输期间文件大小发生变化")
		}
		if t.dir != nil {
			return reply, t.publish(ctx, info)
		}
		return reply, nil
	}
	return reply, errors.New("无效的文件操作")
}

func (t *nativeFileTransfer) publish(ctx context.Context, info os.FileInfo) error {
	if err := t.file.Sync(); err != nil {
		return err
	}
	if current, err := t.dir.Lstat(t.tmp); err != nil || !os.SameFile(current, info) {
		return errors.New("上传临时文件已发生变化")
	}
	// 先尝试原子发布。目标即使在上传过程中出现也不会被覆盖。
	if err := t.dir.Link(t.tmp, t.dest); err == nil {
		return nil
	}
	// 部分文件系统不支持硬链接。仍然独占创建目标，复制失败只清理本次创建的文件。
	out, err := t.dir.OpenFile(t.dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	created, err := out.Stat()
	if err == nil {
		src := agentwire.ContextReader{Context: ctx, Reader: io.NewSectionReader(t.file, 0, t.size)}
		_, err = io.CopyN(out, src, t.size)
	}
	if err = errors.Join(err, out.Close()); err != nil {
		removeNativeFile(t.dir, t.dest, created)
	}
	return err
}
