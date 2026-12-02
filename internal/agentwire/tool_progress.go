package agentwire

import (
	"io"
	"time"

	p "build-studio/pkg/agentprotocol"
)

// ToolProgress 接收一条工具链安装进度。回调为 nil 时可通过 Step 跳过上报。
type ToolProgress func(p.ToolInstallProgress)

// Step 上报 stage 阶段和已处理的 bytes 字节数，total 为总字节数，未知时以零表示。
func (report ToolProgress) Step(stage string, bytes, total int64) {
	if report != nil {
		report(p.ToolInstallProgress{Stage: stage, Bytes: bytes, Total: max(0, total)})
	}
}

// ThrottleToolProgress 包装 report 回调并丢弃完全重复的进度。
// 同阶段的普通更新间隔至少 500 毫秒，阶段变化、起始和完成更新即时发送。
func ThrottleToolProgress(report ToolProgress) ToolProgress {
	if report == nil {
		return nil
	}
	var previous p.ToolInstallProgress
	var updated time.Time
	return func(progress p.ToolInstallProgress) {
		if progress == previous {
			return
		}
		if progress.Stage != previous.Stage || progress.Bytes == 0 ||
			progress.Total > 0 && progress.Bytes == progress.Total || time.Since(updated) >= 500*time.Millisecond {
			previous, updated = progress, time.Now()
			report(progress)
		}
	}
}

// CopyToolDownload 将 src 复制到 dst，通过 report 上报下载起始和实际写入字节数。
// total 为预期字节总数，未知时以零表示。返回复制的字节数和复制错误，校验仍由调用方负责。
func CopyToolDownload(dst io.Writer, src io.Reader, total int64, report ToolProgress) (int64, error) {
	if report == nil {
		return io.Copy(dst, src)
	}
	report.Step(p.ToolDownloading, 0, total)
	return io.Copy(&toolDownloadWriter{dst: dst, total: total, report: report}, src)
}

// toolDownloadWriter 包装目标写入器，累计写入字节并上报下载进度。
type toolDownloadWriter struct {
	dst          io.Writer
	bytes, total int64
	report       ToolProgress
}

// Write 将 data 写入目标，部分写入时仍按实际写入的字节数更新进度。
func (w *toolDownloadWriter) Write(data []byte) (int, error) {
	n, err := w.dst.Write(data)
	w.bytes += int64(n)
	w.report.Step(p.ToolDownloading, w.bytes, w.total)
	return n, err
}
