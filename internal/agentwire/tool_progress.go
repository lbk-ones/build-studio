package agentwire

import (
	"io"
	"time"

	p "build-studio/pkg/agentprotocol"
)

type ToolProgress func(p.ToolInstallProgress)

func (report ToolProgress) Step(stage string, bytes, total int64) {
	if report != nil {
		report(p.ToolInstallProgress{Stage: stage, Bytes: bytes, Total: max(0, total)})
	}
}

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

// CopyToolDownload reports bytes written without changing the download's checksum or size checks.
func CopyToolDownload(dst io.Writer, src io.Reader, total int64, report ToolProgress) (int64, error) {
	if report == nil {
		return io.Copy(dst, src)
	}
	report.Step(p.ToolDownloading, 0, total)
	return io.Copy(&toolDownloadWriter{dst: dst, total: total, report: report}, src)
}

type toolDownloadWriter struct {
	dst          io.Writer
	bytes, total int64
	report       ToolProgress
}

func (w *toolDownloadWriter) Write(data []byte) (int, error) {
	n, err := w.dst.Write(data)
	w.bytes += int64(n)
	w.report.Step(p.ToolDownloading, w.bytes, w.total)
	return n, err
}
