package agentruntime

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
)

func fileCall(t *testing.T, f *nativeFiles, req p.FileRequest) p.FileReply {
	t.Helper()
	reply, err := f.handle(t.Context(), req)
	if err != nil {
		t.Fatalf("%s: %v", req.Operation, err)
	}
	return reply
}

func fileRejected(t *testing.T, f *nativeFiles, req p.FileRequest) {
	t.Helper()
	if _, err := f.handle(t.Context(), req); err == nil {
		t.Fatalf("unexpected success for %s %s", req.Operation, req.Path)
	}
}

func TestNativeFiles(t *testing.T) {
	base := t.TempDir()
	f, err := newNativeFiles(base, false)
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	fileCall(t, f, p.FileRequest{Operation: p.FileMkdir, Path: "/目录"})
	const target = "/目录/a.bin"
	token := p.ID()
	buf := bytes.Repeat([]byte{0x00, 0x10, 0x80, 0xff}, p.FileChunkSize/4+13)
	size := int64(len(buf))
	fileCall(t, f, p.FileRequest{Operation: p.FileUpload, Path: target, TransferID: token, Size: size})
	fileCall(t, f, p.FileRequest{Operation: p.FileWrite, TransferID: token, Data: buf[:p.FileChunkSize]})
	fileCall(t, f, p.FileRequest{Operation: p.FileWrite, TransferID: token, Offset: p.FileChunkSize, Data: buf[p.FileChunkSize:]})
	if _, err = os.Stat(filepath.Join(base, target)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial upload visible: %v", err)
	}
	fileCall(t, f, p.FileRequest{Operation: p.FileFinish, TransferID: token, Offset: size})
	fileRejected(t, f, p.FileRequest{Operation: p.FileUpload, TransferID: p.ID(), Path: target})
	fileRejected(t, f, p.FileRequest{Operation: p.FileRemove, Path: "/目录"})
	fileCall(t, f, p.FileRequest{Operation: p.FileRename, Path: target, Destination: "/目录/moved"})
	list := fileCall(t, f, p.FileRequest{Operation: p.FileList, Path: "/目录"})
	if len(list.Entries) != 1 || list.Entries[0].Name != "moved" || list.Entries[0].Size != size || list.Entries[0].Directory {
		t.Fatalf("bad directory: %+v", list)
	}
	token = p.ID()
	if reply := fileCall(t, f, p.FileRequest{Operation: p.FileDownload, TransferID: token, Path: "/目录/moved"}); reply.Size != size {
		t.Fatalf("size %d", reply.Size)
	}
	var out bytes.Buffer
	for out.Len() < len(buf) {
		chunk := fileCall(t, f, p.FileRequest{Operation: p.FileRead, TransferID: token, Offset: int64(out.Len())})
		if len(chunk.Data) == 0 || len(chunk.Data) > p.FileChunkSize {
			t.Fatalf("bad chunk: %d", len(chunk.Data))
		}
		out.Write(chunk.Data)
	}
	fileCall(t, f, p.FileRequest{Operation: p.FileFinish, TransferID: token, Offset: size})
	if !bytes.Equal(out.Bytes(), buf) {
		t.Fatal("download changed data")
	}
	fileCall(t, f, p.FileRequest{Operation: p.FileRemove, Path: "/目录/moved"})
	fileCall(t, f, p.FileRequest{Operation: p.FileRemove, Path: "/目录"})
}

func TestNativeFileBoundaries(t *testing.T) {
	base := t.TempDir()
	f, err := newNativeFiles(base, false)
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	for _, name := range []string{"", "/", "relative", "/a/../b", "//host/share", "/../escape", "/C:/dir", "/a\\dir", "/a\x00b", "/."} {
		fileRejected(t, f, p.FileRequest{Operation: p.FileMkdir, Path: name})
	}
	fileRejected(t, f, p.FileRequest{Operation: p.FileDownload, TransferID: p.ID(), Path: "/"})
	fileRejected(t, f, p.FileRequest{Operation: p.FileUpload, TransferID: p.ID(), Path: "/large", Size: agentwire.FileLimit + 1})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = f.handle(ctx, p.FileRequest{Operation: p.FileMkdir, Path: "/cancelled"}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestNativeHostFileRoots(t *testing.T) {
	dir := t.TempDir()
	f, err := newNativeFiles(dir, true)
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	if want := path.Join("/", filepath.ToSlash(dir)); f.home != want {
		t.Fatalf("home %q, want %q", f.home, want)
	}
	list := fileCall(t, f, p.FileRequest{Operation: p.FileList, Path: "/"})
	if len(list.Entries) == 0 {
		t.Fatal("empty host root")
	}
	root := "/"
	if runtime.GOOS == "windows" {
		drive := strings.ToUpper(filepath.VolumeName(dir))
		found := false
		for _, entry := range list.Entries {
			if !entry.Directory || len(entry.Name) != 2 || entry.Name[1] != ':' {
				t.Fatalf("invalid drive %+v", entry)
			}
			found = found || entry.Name == drive
		}
		if !found {
			t.Fatalf("drive %s missing from %+v", drive, list)
		}
		root = "/" + drive
		fileCall(t, f, p.FileRequest{Operation: p.FileList, Path: root})
		for _, invalid := range []string{"/?:", "/1:", "/D:relative", "/C:/CON", "/C:/stream:ads", "/C:\\test"} {
			fileRejected(t, f, p.FileRequest{Operation: p.FileList, Path: invalid})
		}
	}
	for _, name := range []string{"/", root, f.home + "/..", f.home + "/.", "//host/share", f.home + "/a\\b", f.home + "/a\x00b"} {
		if _, _, err := nativeFilePath(name, true, false); err == nil {
			t.Errorf("unsafe host target accepted: %q", name)
		}
	}
}

func TestNativeFileRootSymlink(t *testing.T) {
	base := t.TempDir()
	target := t.TempDir()
	if err := os.Symlink(target, filepath.Join(base, "outside")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	f, err := newNativeFiles(base, false)
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	fileRejected(t, f, p.FileRequest{Operation: p.FileList, Path: "/outside"})
	fileRejected(t, f, p.FileRequest{Operation: p.FileMkdir, Path: "/outside/nested"})
	fileRejected(t, f, p.FileRequest{Operation: p.FileUpload, Path: "/outside/file", TransferID: p.ID()})
}

func TestNativeEmptyFile(t *testing.T) {
	base := t.TempDir()
	f, err := newNativeFiles(base, false)
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	for _, op := range []string{p.FileUpload, p.FileDownload} {
		id := p.ID()
		fileCall(t, f, p.FileRequest{Operation: op, TransferID: id, Path: "/empty"})
		fileCall(t, f, p.FileRequest{Operation: p.FileFinish, TransferID: id})
	}
	if info, err := os.Stat(filepath.Join(base, "empty")); err != nil || info.Size() != 0 {
		t.Fatal(info, err)
	}
}

func TestNativeAbortedUpload(t *testing.T) {
	base := t.TempDir()
	f, err := newNativeFiles(base, false)
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	id := p.ID()
	start := p.FileRequest{Operation: p.FileUpload, TransferID: id, Path: "/target", Size: 1}
	fileCall(t, f, start)
	fileRejected(t, f, p.FileRequest{Operation: p.FileWrite, TransferID: p.ID(), Data: []byte("x")})
	fileRejected(t, f, p.FileRequest{Operation: p.FileWrite, TransferID: id, Offset: 1, Data: []byte("x")})
	fileCall(t, f, start)
	fileRejected(t, f, p.FileRequest{Operation: p.FileFinish, TransferID: id})
	fileCall(t, f, start)
	fileCall(t, f, p.FileRequest{Operation: p.FileAbort, TransferID: id})
	fileCall(t, f, start)
	fileCall(t, f, p.FileRequest{Operation: p.FileWrite, TransferID: id, Data: []byte("x")})
	if err = os.WriteFile(filepath.Join(base, "target"), []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	fileRejected(t, f, p.FileRequest{Operation: p.FileFinish, TransferID: id, Offset: 1})
	if kept, err := os.ReadFile(filepath.Join(base, "target")); err != nil || string(kept) != "keep" {
		t.Fatalf("existing target changed: %s %v", kept, err)
	}
	start.Path = "/another"
	fileCall(t, f, start)
	f.close()
	if list, err := os.ReadDir(base); err != nil || len(list) != 1 || list[0].Name() != "target" {
		t.Fatalf("temporary files left after disconnect: %v %v", list, err)
	}
}

func TestNativeDirectoryPaging(t *testing.T) {
	base := t.TempDir()
	for i := 0; i <= p.FilePageSize; i++ {
		if err := os.WriteFile(filepath.Join(base, fmt.Sprintf("test-%d", i)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	f, err := newNativeFiles(base, false)
	if err != nil {
		t.Fatal(err)
	}
	defer f.close()
	id := p.ID()
	first := fileCall(t, f, p.FileRequest{Operation: p.FileList, Path: "/", TransferID: id})
	fileRejected(t, f, p.FileRequest{Operation: p.FileListMore, TransferID: p.ID()})
	second := fileCall(t, f, p.FileRequest{Operation: p.FileListMore, TransferID: id})
	if !first.More || second.More || len(first.Entries) != p.FilePageSize || len(second.Entries) != 1 || f.listing != nil {
		t.Fatal("invalid directory paging")
	}
}
