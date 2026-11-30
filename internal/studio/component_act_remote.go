package studio

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/pkg/sftp"
)

func runActRemote(ctx context.Context, input stepExecution, run actRun, staged string) (failure error) {
	item, secret, err := readDeliveryCredential(input)
	if err != nil {
		return err
	}
	sshClient, err := connectSSH(ctx, item, secret)
	if err != nil {
		return err
	}
	defer sshClient.Close()
	client, err := sftp.NewClient(sshClient)
	if err != nil {
		return err
	}
	defer client.Close()
	dataDir := cmp.Or(input.step.Settings["remoteDataDir"], ".build-studio")
	if !path.IsAbs(dataDir) {
		home, err := client.Getwd()
		if err != nil {
			return err
		}
		dataDir = path.Join(home, strings.TrimPrefix(dataDir, "~/"))
	}
	cache := path.Join(dataDir, "cache", "act")
	if err := client.MkdirAll(cache); err != nil {
		return err
	}
	base := path.Join(dataDir, "runs")
	if err := client.MkdirAll(base); err != nil {
		return err
	}
	tmp := path.Join(base, id())
	if err := client.Mkdir(tmp); err != nil {
		return err
	}
	defer func() {
		if ctx.Err() == nil {
			failure = errors.Join(failure, client.RemoveAll(tmp))
			return
		}
		cleanupCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer stop()
		connection, err := connectSSH(cleanupCtx, item, secret)
		if err == nil {
			defer connection.Close()
			sftpClient, err := sftp.NewClient(connection)
			if err == nil {
				defer sftpClient.Close()
				err = sftpClient.RemoveAll(tmp)
			}
			if err == nil {
				return
			}
		}
		input.output.Note("远程临时目录清理失败 · %s", tmp)
	}()
	if err := client.Chmod(tmp, 0700); err != nil {
		return err
	}
	remoteSource := path.Join(tmp, "workspace")
	input.output.Note("正在同步项目到 SSH 主机 %s", item.Host)
	if err := uploadActWorkspace(ctx, client, run.source, remoteSource); err != nil {
		return fmt.Errorf("同步 Act 项目 · %w", err)
	}
	relative, err := filepath.Rel(run.source, run.dir)
	if err != nil || !filepath.IsLocal(relative) {
		return fmt.Errorf("Act 工作目录必须位于项目根目录内")
	}
	remoteDir := path.Join(remoteSource, filepath.ToSlash(relative))
	remoteArtifacts := path.Join(tmp, "artifacts")
	if run.Artifacts {
		if err := client.Mkdir(remoteArtifacts); err != nil {
			return err
		}
		if run.ArtifactPort == "" {
			run.ArtifactPort = strconv.Itoa(49152 + rand.IntN(16384))
		}
	}
	var event string
	if run.EventPath != "" {
		event = path.Join(remoteSource, filepath.ToSlash(run.EventPath))
	}
	executable := cmp.Or(input.step.Settings["remoteExecutable"], "act")
	if strings.HasPrefix(executable, "-") {
		return fmt.Errorf("Act Remote 可执行程序路径无效")
	}
	args := run.args(remoteDir, path.Join(remoteSource, filepath.ToSlash(run.Workflow)), event, cache, remoteArtifacts)
	command := "cd " + quoteActShell(remoteDir) + " && exec " + quoteActShell(executable)
	for _, arg := range args {
		command += " " + quoteActShell(arg)
	}
	if run.requiresMac {
		command = `if [ "$(uname -s)" != Darwin ]; then echo "darwin-universal requires macOS" >&2; exit 2; fi; ` + command
	}
	session, err := sshClient.NewSession()
	if err != nil {
		return err
	}
	session.Stdout, session.Stderr = input.output, input.output
	err = session.Run(command)
	_ = session.Close()
	if run.Artifacts && ctx.Err() == nil {
		err = errors.Join(err, downloadActArtifacts(ctx, client, remoteArtifacts, staged))
	}
	return err
}

func quoteActShell(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

func uploadActWorkspace(ctx context.Context, client *sftp.Client, source, dest string) error {
	root, err := os.OpenRoot(source)
	if err != nil {
		return err
	}
	defer root.Close()
	return filepath.WalkDir(source, func(local string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		relative, err := filepath.Rel(source, local)
		if err != nil {
			return err
		}
		target := path.Join(dest, filepath.ToSlash(relative))
		if entry.IsDir() {
			return client.Mkdir(target)
		}
		if entry.Type()&os.ModeSymlink != 0 {
			link, err := root.Readlink(relative)
			if err != nil {
				return err
			}
			if filepath.IsAbs(link) || !filepath.IsLocal(filepath.Join(filepath.Dir(relative), link)) {
				return fmt.Errorf("SSH 工作区不支持指向项目外的链接：%s", relative)
			}
			return client.Symlink(filepath.ToSlash(link), target)
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		file, err := root.Open(relative)
		if err != nil {
			return err
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("同步过程中项目文件已变化：%s", relative)
		}
		remote, err := client.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
		if err != nil {
			return err
		}
		_, err = io.Copy(remote, &contextReader{ctx: ctx, reader: file})
		if err = errors.Join(err, remote.Close()); err != nil {
			return err
		}
		return client.Chmod(target, 0600|info.Mode().Perm()&0100)
	})
}

func downloadActArtifacts(ctx context.Context, client *sftp.Client, source, dest string) error {
	root, err := os.OpenRoot(dest)
	if err != nil {
		return err
	}
	defer root.Close()
	walker := client.Walk(source)
	for walker.Step() {
		if err := walker.Err(); err != nil {
			return err
		}
		info := walker.Stat()
		name := filepath.FromSlash(strings.TrimPrefix(walker.Path(), source+"/"))
		if !info.Mode().IsRegular() {
			continue
		}
		if !filepath.IsLocal(name) || name == "." {
			return fmt.Errorf("Act 远程制品路径无效")
		}
		if err := root.MkdirAll(filepath.Dir(name), 0700); err != nil {
			return err
		}
		file, err := client.Open(walker.Path())
		if err != nil {
			return err
		}
		out, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			_ = file.Close()
			return err
		}
		_, err = io.Copy(out, &contextReader{ctx: ctx, reader: file})
		if err := errors.Join(err, out.Close(), file.Close()); err != nil {
			_ = root.Remove(name)
			return err
		}
	}
	return nil
}
