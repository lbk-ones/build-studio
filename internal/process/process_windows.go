package process

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// command 为 Windows 构造外部命令。普通程序直接启动，批处理文件由系统的 cmd.exe 执行。
// 批处理路径与参数先检查 cmd.exe 的特殊字符，再逐项加引号构造命令行。
func command(path string, args []string) (*exec.Cmd, error) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".cmd", ".bat":
		if strings.ContainsAny(path, "%!\"\r\n") {
			return nil, fmt.Errorf("批处理路径包含无法安全传递的字符")
		}
		parts := []string{`"` + path + `"`}
		for _, arg := range args {
			if strings.ContainsAny(arg, "%!\"&|<>^()\r\n") {
				return nil, fmt.Errorf("批处理参数包含无法安全传递的字符")
			}
			parts = append(parts, `"`+arg+`"`)
		}
		system, err := windows.GetSystemDirectory()
		if err != nil {
			return nil, err
		}
		shell := filepath.Join(system, "cmd.exe")
		cmd := exec.Command(shell)
		cmd.SysProcAttr = &syscall.SysProcAttr{
			CmdLine: `"` + shell + `" /d /v:off /s /c "` + strings.Join(parts, " ") + `"`,
		}
		return cmd, nil
	default:
		return exec.Command(path, args...), nil
	}
}

// startTree 创建关闭即终止组内进程的 Windows Job Object。
// 先挂起启动进程，待其加入 Job 后恢复运行，确保它创建的后代也受清理约束。
func startTree(cmd *exec.Cmd) (func(), error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	stop := sync.OnceFunc(func() { _ = windows.CloseHandle(job) })
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		stop()
		return nil, err
	}

	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	// Enroll the suspended process before it can create descendants.
	cmd.SysProcAttr.CreationFlags = windows.CREATE_SUSPENDED | windows.CREATE_NO_WINDOW
	cmd.SysProcAttr.HideWindow = true
	if err := cmd.Start(); err != nil {
		stop()
		return nil, err
	}
	if err := enrollAndResume(job, cmd.Process); err != nil {
		_ = cmd.Process.Kill()
		stop()
		_ = cmd.Wait()
		return nil, err
	}
	return stop, nil
}

// enrollAndResume 将挂起的进程加入 Job Object，然后恢复执行。失败时由调用方终止并等待该进程。
func enrollAndResume(job windows.Handle, process *os.Process) error {
	const suspendResume = 0x0800
	access := uint32(windows.PROCESS_SET_QUOTA | windows.PROCESS_TERMINATE | suspendResume)
	handle, err := windows.OpenProcess(access, false, uint32(process.Pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	if err := windows.AssignProcessToJobObject(job, handle); err != nil {
		return err
	}
	resume := windows.NewLazySystemDLL("ntdll.dll").NewProc("NtResumeProcess")
	if err := resume.Find(); err != nil {
		return err
	}
	status, _, _ := resume.Call(uintptr(handle))
	if int32(status) < 0 {
		return fmt.Errorf("恢复构建进程失败（NTSTATUS %#x）", uint32(status))
	}
	return nil
}
