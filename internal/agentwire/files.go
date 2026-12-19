package agentwire

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

const ChunkSize int64 = 4 << 20
const FileLimit int64 = 16 << 30

func LocalPath(value string) (string, bool) {
	name, err := filepath.Localize(value)
	return name, err == nil && fs.ValidPath(value) && !strings.ContainsAny(value, "\\:\x00")
}

func Digest(ctx context.Context, path string) (int64, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()
	hash := sha256.New()
	size, err := io.Copy(hash, ContextReader{ctx, f})
	return size, fmt.Sprintf("%x", hash.Sum(nil)), err
}

type ContextReader struct {
	Context context.Context
	Reader  io.Reader
}

func (r ContextReader) Read(data []byte) (int, error) {
	if err := r.Context.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(data)
}

func Bundle(ctx context.Context, source string, out io.Writer) error {
	return bundle(ctx, source, out, nil)
}

func BundleSource(ctx context.Context, project, source string, out io.Writer, includeIgnored bool, excludes string) error {
	filter := &sourceFilter{git: !includeIgnored, rules: map[string][]ignoreRule{}, extra: parseRules(excludes)}
	if err := ValidateExcludes(excludes); err != nil {
		return err
	}
	if filter.git && project != source {
		if err := filter.loadParents(project, source); err != nil {
			return err
		}
	}
	return bundle(ctx, source, out, filter)
}

func bundle(ctx context.Context, source string, out io.Writer, filter *sourceFilter) error {
	root, err := os.OpenRoot(source)
	if err != nil {
		return err
	}
	defer root.Close()
	z := zip.NewWriter(out)
	var total int64
	err = fs.WalkDir(root.FS(), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.EqualFold(entry.Name(), ".git") || filter != nil && filter.excluded(name, entry.IsDir()) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if filter != nil && filter.git && entry.IsDir() {
			if err := filter.load(root, name); err != nil {
				return err
			}
		}
		if name == "." {
			return nil
		}
		if _, ok := LocalPath(name); !ok {
			return fmt.Errorf("无法打包不可移植路径 %q", name)
		}
		if !entry.IsDir() && !entry.Type().IsRegular() {
			return fmt.Errorf("源码包仅支持目录和普通文件: %s", name)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		h, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		h.Name, h.Method = name, zip.Deflate
		if entry.IsDir() {
			h.Name += "/"
			h.Method = zip.Store
		}
		w, err := z.CreateHeader(h)
		if err != nil || entry.IsDir() {
			return err
		}
		f, err := root.Open(filepath.FromSlash(name))
		if err != nil {
			return err
		}
		defer f.Close()
		current, err := f.Stat()
		if err != nil || !current.Mode().IsRegular() {
			return fmt.Errorf("源码文件类型已变化: %s", name)
		}
		n, err := io.Copy(w, io.LimitReader(ContextReader{ctx, f}, FileLimit-total+1))
		total += n
		if total > FileLimit {
			return fmt.Errorf("源码包超过大小限制")
		}
		return err
	})
	return errors.Join(err, z.Close())
}

func ExtractBundle(ctx context.Context, file, dir string) error {
	z, err := zip.OpenReader(file)
	if err != nil {
		return err
	}
	defer z.Close()
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	var total uint64
	for _, item := range z.File {
		name, ok := LocalPath(strings.TrimSuffix(item.Name, "/"))
		if !ok || name == "." || (!item.Mode().IsDir() && !item.Mode().IsRegular()) {
			return fmt.Errorf("源码包包含无效文件 %q", item.Name)
		}
		if item.Mode().IsDir() {
			if err := root.MkdirAll(name, 0700); err != nil {
				return err
			}
			continue
		}
		if item.UncompressedSize64 > uint64(FileLimit)-total {
			return fmt.Errorf("源码包解压超过大小限制")
		}
		total += item.UncompressedSize64
		if err := root.MkdirAll(filepath.Dir(name), 0700); err != nil {
			return err
		}
		if err := extractFile(ctx, root, name, item); err != nil {
			return err
		}
	}
	return nil
}

func extractFile(ctx context.Context, root *os.Root, name string, item *zip.File) error {
	in, err := item.Open()
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600|item.Mode().Perm()&0111)
	if err != nil {
		return err
	}
	n, err := io.Copy(out, io.LimitReader(ContextReader{ctx, in}, int64(item.UncompressedSize64)+1))
	if err == nil && uint64(n) != item.UncompressedSize64 {
		err = fmt.Errorf("源码包文件大小不符: %s", name)
	}
	return errors.Join(err, out.Close())
}
