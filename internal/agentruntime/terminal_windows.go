package agentruntime

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

func openNativePTY(dir string, cols, rows int) (_ *nativePTY, err error) {
	if windows.NewLazySystemDLL("kernel32.dll").NewProc("CreatePseudoConsole").Find() != nil {
		return nil, fmt.Errorf("Agent 需要支持 ConPTY 的 Windows 版本")
	}
	in, writer, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer in.Close()
	defer func() {
		if err != nil {
			_ = writer.Close()
		}
	}()
	reader, out, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	defer out.Close()
	var console windows.Handle
	size := windows.Coord{X: int16(cols), Y: int16(rows)}
	if err := windows.CreatePseudoConsole(size, windows.Handle(in.Fd()), windows.Handle(out.Fd()), 0, &console); err != nil {
		_ = reader.Close()
		return nil, err
	}
	proc, job, err := startConsoleShell(console, dir)
	if err != nil {
		_ = reader.Close()
		windows.ClosePseudoConsole(console)
		return nil, err
	}
	killJob := sync.OnceFunc(func() { _ = windows.CloseHandle(job) })
	var mu sync.Mutex
	return &nativePTY{
		Reader: reader, Writer: writer,
		resize: func(cols, rows int) error {
			mu.Lock()
			defer mu.Unlock()
			if console == 0 {
				return os.ErrClosed
			}
			return windows.ResizePseudoConsole(console, windows.Coord{X: int16(cols), Y: int16(rows)})
		},
		close: func() error {
			// Never wait on ClosePseudoConsole here. Breaking the output pipe
			// unblocks conhost even when no client is draining a full buffer.
			killJob()
			return errors.Join(reader.Close(), writer.Close())
		},
		wait: func() error {
			defer windows.CloseHandle(proc)
			_, err := windows.WaitForSingleObject(proc, windows.INFINITE)
			killJob()
			// Closing the console flushes the last output and delivers EOF to Read.
			mu.Lock()
			windows.ClosePseudoConsole(console)
			console = 0
			mu.Unlock()
			if err != nil {
				return err
			}
			var code uint32
			if err := windows.GetExitCodeProcess(proc, &code); err != nil {
				return err
			}
			if code != 0 {
				return fmt.Errorf("exit status %d", code)
			}
			return nil
		},
	}, nil
}

func startConsoleShell(console windows.Handle, dir string) (_ windows.Handle, _ windows.Handle, err error) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return 0, 0, err
	}
	app, err := windows.UTF16PtrFromString(filepath.Join(system, "cmd.exe"))
	if err != nil {
		return 0, 0, err
	}
	cwd, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, 0, err
	}
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, 0, err
	}
	defer func() {
		if err != nil {
			_ = windows.CloseHandle(job)
		}
	}()
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		return 0, 0, err
	}
	attrs, err := windows.NewProcThreadAttributeList(1)
	if err != nil {
		return 0, 0, err
	}
	defer attrs.Delete()
	// This attribute takes the opaque HPCON pointer itself, unlike a HANDLE list.
	hpc := *(*unsafe.Pointer)(unsafe.Pointer(&console))
	if err := attrs.Update(windows.PROC_THREAD_ATTRIBUTE_PSEUDOCONSOLE, hpc, unsafe.Sizeof(console)); err != nil {
		return 0, 0, err
	}
	start := windows.StartupInfoEx{ProcThreadAttributeList: attrs.List()}
	start.Cb = uint32(unsafe.Sizeof(start))
	// Keep redirected Agent streams out of the child (microsoft/terminal#11276).
	start.Flags = windows.STARTF_USESTDHANDLES
	var pi windows.ProcessInformation
	flags := uint32(windows.EXTENDED_STARTUPINFO_PRESENT | windows.CREATE_SUSPENDED)
	command, _ := windows.UTF16PtrFromString("cmd.exe /d")
	if err := windows.CreateProcess(app, command, nil, nil, false, flags, nil, cwd, &start.StartupInfo, &pi); err != nil {
		return 0, 0, err
	}
	defer windows.CloseHandle(pi.Thread)
	// Enroll before resuming so child processes cannot escape session cleanup.
	if err := windows.AssignProcessToJobObject(job, pi.Process); err != nil {
		_ = windows.TerminateProcess(pi.Process, 1)
		_ = windows.CloseHandle(pi.Process)
		return 0, 0, err
	}
	if _, err := windows.ResumeThread(pi.Thread); err != nil {
		_ = windows.CloseHandle(pi.Process)
		return 0, 0, err
	}
	return pi.Process, job, nil
}
