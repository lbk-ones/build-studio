package agentwire

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

type archiveLink struct {
	name   string
	target string
	hard   bool
}

func UnpackTool(ctx context.Context, filename, dir string, zipped bool) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	remaining := int64(3 << 30)
	var links []archiveLink
	add := func(name string, mode fs.FileMode, size int64, r io.Reader) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if name = path.Clean(name); !safeArchivePath(name) {
			return fmt.Errorf("压缩包路径无效：%s", name)
		}
		if mode.IsDir() {
			return root.MkdirAll(name, 0755)
		}
		if size < 0 || size > remaining {
			return fmt.Errorf("解压后的文件超出大小限制")
		}
		remaining -= size
		if mode&fs.ModeSymlink != 0 {
			if size > 4096 {
				return fmt.Errorf("压缩包链接过长：%s", name)
			}
			target, err := io.ReadAll(io.LimitReader(r, size+1))
			if err != nil {
				return err
			}
			links = append(links, archiveLink{
				name:   name,
				target: string(target),
			})
			return nil
		}
		if !mode.IsRegular() || name == "." {
			return fmt.Errorf("压缩包文件类型无效：%s", name)
		}
		if err := root.MkdirAll(path.Dir(name), 0755); err != nil {
			return err
		}
		file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode.Perm()|0600)
		if err != nil {
			return err
		}
		written, err := io.Copy(file, io.LimitReader(r, size+1))
		if err := errors.Join(err, file.Close()); err != nil {
			return err
		}
		if written != size {
			return fmt.Errorf("压缩包文件大小无效：%s", name)
		}
		return nil
	}
	if zipped {
		err = readToolZip(filename, add)
	} else {
		err = readToolTar(filename, add, &links)
	}
	if err != nil {
		return err
	}
	for _, link := range links {
		if err := ctx.Err(); err != nil {
			return err
		}
		target := path.Clean(link.target)
		if !link.hard {
			target = path.Join(path.Dir(link.name), link.target)
		}
		if link.name == "." || !safeArchivePath(link.name) || link.target == "" ||
			path.IsAbs(link.target) || strings.ContainsAny(link.target, `\:`) || !safeArchivePath(target) {
			return fmt.Errorf("压缩包链接无效：%s", link.name)
		}
		if err := root.MkdirAll(path.Dir(link.name), 0755); err != nil {
			return err
		}
		if link.hard {
			err = root.Link(target, link.name)
		} else {
			err = root.Symlink(filepath.FromSlash(link.target), link.name)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func safeArchivePath(name string) bool {
	return fs.ValidPath(name) && filepath.IsLocal(filepath.FromSlash(name)) && !strings.ContainsAny(name, `\:`)
}

func readToolZip(filename string, add func(string, fs.FileMode, int64, io.Reader) error) error {
	archive, err := zip.OpenReader(filename)
	if err != nil {
		return err
	}
	defer archive.Close()
	for _, file := range archive.File {
		reader, err := file.Open()
		if err != nil {
			return err
		}
		err = add(file.Name, file.Mode(), int64(file.UncompressedSize64), reader)
		reader.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func readToolTar(filename string, add func(string, fs.FileMode, int64, io.Reader) error, links *[]archiveLink) error {
	file, err := os.Open(filename)
	if err != nil {
		return err
	}
	defer file.Close()
	reader, err := gzip.NewReader(file)
	if err != nil {
		return err
	}
	defer reader.Close()
	archive := tar.NewReader(reader)
	for {
		entry, err := archive.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		switch entry.Typeflag {
		case tar.TypeLink:
			*links = append(*links, archiveLink{
				name:   path.Clean(entry.Name),
				target: entry.Linkname,
				hard:   true,
			})
		case tar.TypeSymlink:
			err = add(entry.Name, fs.ModeSymlink, int64(len(entry.Linkname)), strings.NewReader(entry.Linkname))
		default:
			err = add(entry.Name, entry.FileInfo().Mode(), entry.Size, archive)
		}
		if err != nil {
			return err
		}
	}
}
