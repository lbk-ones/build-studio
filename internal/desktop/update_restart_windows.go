package desktop

import (
	"bufio"
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

//go:embed install_update.ps1
var updateScript string

func (s *Service) restartStagedUpdate(ctx context.Context) error {
	target, err := os.Executable()
	if err != nil {
		return fmt.Errorf("定位当前程序: %w", err)
	}
	staged := s.app.Updater.DownloadedPath()
	if staged == "" || s.updateDigest == "" {
		return fmt.Errorf("找不到已校验的更新包，请重新下载更新")
	}
	if err := startWindowsUpdate(ctx, target, staged, s.updateDigest, s.core.Root(), os.Getpid()); err != nil {
		return err
	}
	s.quit()
	return nil
}

// startWindowsUpdate waits for the script to verify the package and hold a handle
// to the old process. The caller can quit after that handoff succeeds.
func startWindowsUpdate(ctx context.Context, target, staged, digest, root string, parentPID int) error {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return fmt.Errorf("定位 Windows PowerShell: %w", err)
	}
	// PowerShell expects UTF-16LE for -EncodedCommand. Paths are passed as
	// environment variables so neither their contents nor release data become code.
	encoded, err := binary.Append(nil, binary.LittleEndian, utf16.Encode([]rune(updateScript)))
	if err != nil {
		return fmt.Errorf("编码更新脚本: %w", err)
	}
	cmd := exec.Command(filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe"),
		"-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand", base64.StdEncoding.EncodeToString(encoded))
	cmd.Env = append(os.Environ(),
		"BUILD_STUDIO_UPDATE_TARGET="+target,
		"BUILD_STUDIO_UPDATE_STAGED="+staged,
		"BUILD_STUDIO_UPDATE_SHA256="+digest,
		"BUILD_STUDIO_UPDATE_PARENT="+strconv.Itoa(parentPID),
		"BUILD_STUDIO_HOME="+root,
	)
	flags := uint32(windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP)
	var job windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	if err := windows.QueryInformationJobObject(0, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&job)), uint32(unsafe.Sizeof(job)), nil); err != nil ||
		job.BasicLimitInformation.LimitFlags&windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE != 0 {
		flags |= windows.CREATE_BREAKAWAY_FROM_JOB
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags, HideWindow: true}
	output, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("连接更新脚本: %w", err)
	}
	defer output.Close()
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动更新脚本: %w", err)
	}
	response := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(output).ReadString('\n')
		response <- strings.TrimSpace(line)
	}()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	select {
	case line := <-response:
		if line == "ready" {
			go func() { _ = cmd.Wait() }()
			return nil
		}
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if message, ok := strings.CutPrefix(line, "error "); ok {
			return fmt.Errorf("准备更新失败: %s", message)
		}
		return fmt.Errorf("更新脚本未能启动，请检查 Windows PowerShell 是否可用")
	case <-ctx.Done():
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return fmt.Errorf("等待更新脚本就绪: %w", ctx.Err())
	}
}
