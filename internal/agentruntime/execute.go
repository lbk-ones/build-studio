package agentruntime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"build-studio/internal/agentwire"
	"build-studio/internal/workflow"
	p "build-studio/pkg/agentprotocol"
	"github.com/bmatcuk/doublestar/v4"
)

func (r *Runtime) execute(parent context.Context, task *taskJournal, spec p.TaskSpec) {
	started := time.Now()
	ctx, cancel := context.WithTimeout(parent, time.Duration(spec.TimeoutSeconds)*time.Second)
	defer cancel()
	var artifacts []p.Artifact
	err := r.record(task, p.TaskState, p.Event{State: p.Preparing})
	if err == nil {
		artifacts, err = r.runSteps(ctx, task, spec)
	}
	outcome := p.Event{State: outcomeState(ctx, err), Artifacts: artifacts, DurationMS: time.Since(started).Milliseconds()}
	if err != nil {
		outcome.Error = r.redact(err.Error())
	}
	var execErr *exec.ExitError
	if errors.As(err, &execErr) {
		code := execErr.ExitCode()
		outcome.ExitCode = &code
	}
	if err := r.record(task, p.TaskResult, outcome); err != nil {
		log.Printf("Agent terminal journal: %v", err)
	}
}

func outcomeState(ctx context.Context, err error) string {
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return p.TimedOut
	case ctx.Err() != nil:
		return p.Cancelled
	case err != nil:
		return p.Failed
	}
	return p.Succeeded
}

func (r *Runtime) runSteps(ctx context.Context, task *taskJournal, spec p.TaskSpec) ([]p.Artifact, error) {
	platform := r.platform()
	need := spec.Requirements
	resources := r.resources()
	if need.OS != "" && need.OS != platform.OS || need.Arch != "" && need.Arch != platform.Arch ||
		resources.MemoryAvailable < need.MinMemory || resources.DiskAvailable < need.MinDisk {
		return nil, fmt.Errorf("Agent does not meet task requirements")
	}
	dir, err := os.MkdirTemp(r.work, task.Key()+"-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	workspace := filepath.Join(dir, "source")
	if err := os.Mkdir(workspace, 0700); err != nil {
		return nil, err
	}
	artifactDir := filepath.Join(dir, "artifacts")
	if err := os.Mkdir(artifactDir, 0700); err != nil {
		return nil, err
	}
	if err := r.prepareWorkspace(ctx, task, spec.Workspace, workspace); err != nil {
		return nil, err
	}
	if spec.Workspace.Mode == p.GitCommit {
		workspace, err = scopedDir(workspace, spec.Workspace.Path)
		if err != nil {
			return nil, err
		}
	}
	if err := r.record(task, p.TaskState, p.Event{State: p.Running}); err != nil {
		return nil, err
	}
	var artifacts []p.Artifact
	policies := make([]workflow.Policy, len(spec.Steps))
	for i, step := range spec.Steps {
		policies[i] = workflow.Policy{TimeoutSeconds: step.TimeoutSeconds, Always: step.Always, PostFor: step.PostFor}
	}
	failure := workflow.Run(ctx, policies, func(stepCtx context.Context, i int) (error, error) {
		step := spec.Steps[i]
		if err := r.record(task, p.TaskProgress, p.Event{State: p.Running, StepID: step.ID}); err != nil {
			return nil, err
		}
		stepDir, err := scopedDir(workspace, step.WorkingDirectory)
		var exit *int
		var stepArtifacts []p.Artifact
		if err == nil && step.Type == "archive" {
			stepArtifacts, err = r.archive(stepCtx, task, step, stepDir)
			if err == nil {
				artifacts = append(artifacts, stepArtifacts...)
			}
		} else if err == nil {
			exit, err = r.runProcess(stepCtx, task, spec, step, stepDir, workspace, artifactDir)
		}
		event := p.Event{State: outcomeState(stepCtx, err), StepID: step.ID, ExitCode: exit}
		if err != nil {
			event.Error = r.redact(err.Error())
			err = fmt.Errorf("%s: %w", step.Name, err)
		}
		return err, r.record(task, p.TaskProgress, event)
	})
	if failure == nil && len(spec.Artifacts.Include) > 0 {
		step := p.Step{ID: strconv.Itoa(len(spec.Steps) + 1), ArtifactPatterns: spec.Artifacts.Include}
		items, err := r.archive(ctx, task, step, workspace)
		artifacts, failure = append(artifacts, items...), err
	}
	return artifacts, failure
}

func scopedDir(root, relative string) (string, error) {
	if relative == "" {
		return root, nil
	}
	dir, ok := agentwire.LocalPath(relative)
	if !ok {
		return "", fmt.Errorf("invalid workspace directory %q", relative)
	}
	resolved, err := filepath.EvalSymlinks(filepath.Join(root, dir))
	if err != nil {
		return "", err
	}
	child, err := filepath.Rel(root, resolved)
	if err != nil || !filepath.IsLocal(child) {
		return "", fmt.Errorf("workspace directory is outside task workspace")
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("workspace directory is unavailable")
	}
	return resolved, nil
}

func (r *Runtime) prepareWorkspace(ctx context.Context, task *taskJournal, w p.Workspace, workspace string) error {
	switch w.Mode {
	case p.EmptyWorkspace:
		return nil
	case p.SourceBundle:
		if w.Bundle == nil {
			return fmt.Errorf("source bundle missing")
		}
		file := filepath.Join(filepath.Dir(workspace), "source.zip")
		if err := r.record(task, p.TransferProgress, p.Event{Data: w.Bundle.ID}); err != nil {
			return err
		}
		err := r.download(ctx, *w.Bundle, file)
		if err == nil {
			err = agentwire.ExtractBundle(ctx, file, workspace)
		}
		return r.transferEvent(task, w.Bundle.ID, err)
	case p.AuthorizedDirectory:
		dir, ok := r.config.Directories[w.Path]
		if !ok {
			return fmt.Errorf("unauthorized source directory")
		}
		filename := filepath.Join(filepath.Dir(workspace), "directory.zip")
		file, err := os.OpenFile(filename, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		if err := errors.Join(agentwire.Bundle(ctx, dir, file), file.Close()); err != nil {
			return err
		}
		return agentwire.ExtractBundle(ctx, filename, workspace)
	case p.GitCommit:
		return r.checkout(ctx, task, w, workspace)
	default:
		return fmt.Errorf("unsupported workspace mode %q", w.Mode)
	}
}

func (r *Runtime) transferEvent(task *taskJournal, id string, err error) error {
	kind, event := p.TransferComplete, p.Event{Data: id}
	if err != nil {
		kind, event.Error = p.TransferFailed, r.redact(err.Error())
	}
	return errors.Join(err, r.record(task, kind, event))
}

func (r *Runtime) runProcess(ctx context.Context, task *taskJournal, spec p.TaskSpec, step p.Step, cwd, workspace, artifacts string) (*int, error) {
	binary, toolEnv, err := r.resolveTool(step.Executable, step.ToolVersion, cwd, spec.Toolchains)
	if err != nil {
		return nil, err
	}
	dirs := strings.NewReplacer(p.WorkspaceVariable, workspace, p.ArtifactVariable, artifacts)
	args := slices.Clone(step.Arguments)
	for i, arg := range args {
		args[i] = dirs.Replace(arg)
	}
	var stdin io.Reader
	switch step.ScriptMode {
	case "stdin":
		stdin = strings.NewReader(dirs.Replace(step.Script))
	case "file":
		name, ok := agentwire.LocalPath(step.ScriptFile)
		if !ok {
			return nil, fmt.Errorf("invalid script file")
		}
		root, err := os.OpenRoot(cwd)
		if err != nil {
			return nil, err
		}
		info, err := root.Stat(name)
		root.Close()
		if err != nil || !info.Mode().IsRegular() {
			return nil, fmt.Errorf("script file is unavailable: %s", name)
		}
		for i, arg := range args {
			if arg == "__BUILDSTUDIO_SCRIPT_FILE__" {
				args[i] = filepath.Join(cwd, name)
				break
			}
		}
	case "taskfile", "groovy":
		ext, index := ".yml", 3
		if step.ScriptMode == "groovy" {
			ext, index = ".groovy", 0
		}
		if len(args) <= index {
			return nil, fmt.Errorf("invalid script argument position")
		}
		f, err := os.CreateTemp(cwd, ".buildstudio-*"+ext)
		if err != nil {
			return nil, err
		}
		defer os.Remove(f.Name())
		_, err = f.WriteString(dirs.Replace(step.Script))
		if err := errors.Join(err, f.Close()); err != nil {
			return nil, err
		}
		args[index] = f.Name()
	}
	for key, value := range step.Environment {
		toolEnv = append(toolEnv, key+"="+dirs.Replace(value))
	}
	out := taskOutput{r: r, task: task, step: step.ID, stream: "stdout"}
	stderr := taskOutput{r: r, task: task, step: step.ID, stream: "stderr"}
	err = r.runCommand(ctx, binary, cwd, args, toolEnv, stdin, &out, &stderr)
	var exit *int
	if err == nil {
		exit = new(int)
	} else {
		var execErr *exec.ExitError
		if errors.As(err, &execErr) {
			code := execErr.ExitCode()
			exit = &code
		}
	}
	return exit, errors.Join(err, out.flush(true), stderr.flush(true))
}

type taskOutput struct {
	r            *Runtime
	task         *taskJournal
	step, stream string
	buffer       []byte
}

func (w *taskOutput) Write(data []byte) (int, error) {
	w.buffer = append(w.buffer, data...)
	return len(data), w.flush(false)
}

func (w *taskOutput) flush(final bool) error {
	for len(w.buffer) != 0 {
		cut := min(len(w.buffer), 16<<10)
		if !final {
			for _, secret := range w.r.secrets {
				encoded := []byte(secret)
				begin := max(0, len(w.buffer)-len(secret)+1)
				for i := begin; i < cut; i++ {
					if bytes.HasPrefix(encoded, w.buffer[i:]) {
						cut = i
						break
					}
				}
			}
			for i := len(w.buffer) - 1; i >= max(0, len(w.buffer)-utf8.UTFMax); i-- {
				if utf8.RuneStart(w.buffer[i]) {
					if !utf8.FullRune(w.buffer[i:]) {
						cut = min(cut, i)
					}
					break
				}
			}
		}
		if cut == 0 {
			return nil
		}
		// Extend the emitted slice when a configured secret crosses a record boundary.
		for {
			before := cut
			for _, secret := range w.r.secrets {
				start := max(0, cut-len(secret)+1)
				if i := bytes.LastIndex(w.buffer[start:min(len(w.buffer), cut+len(secret)-1)], []byte(secret)); i >= 0 && start+i < cut {
					cut = max(cut, start+i+len(secret))
				}
			}
			if cut == before {
				break
			}
		}
		for cut < len(w.buffer) && !utf8.RuneStart(w.buffer[cut]) {
			cut++
		}
		line := strings.ToValidUTF8(w.r.redact(string(w.buffer[:cut])), "�")
		if err := w.r.record(w.task, p.TaskLogBatch, p.Event{StepID: w.step, Stream: w.stream, Data: line}); err != nil {
			return err
		}
		w.buffer = w.buffer[cut:]
	}
	return nil
}

func (r *Runtime) archive(ctx context.Context, task *taskJournal, step p.Step, dir string) ([]p.Artifact, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	var files []p.Artifact
	seen := make(map[string]bool)
	for _, pattern := range step.ArtifactPatterns {
		pattern = strings.TrimPrefix(pattern, "./")
		if _, ok := agentwire.LocalPath(pattern); !ok || !doublestar.ValidatePattern(pattern) {
			return nil, fmt.Errorf("invalid artifact pattern")
		}
		if !strings.ContainsAny(pattern, "*?[{") {
			if info, err := root.Lstat(filepath.FromSlash(pattern)); err == nil && info.IsDir() {
				pattern = path.Join(pattern, "**")
			}
		}
		err := doublestar.GlobWalk(root.FS(), pattern, func(name string, entry fs.DirEntry) error {
			if seen[name] || !entry.Type().IsRegular() || strings.HasSuffix(name, "-sources.jar") ||
				strings.HasSuffix(name, "-javadoc.jar") || strings.HasSuffix(name, ".tmp") {
				return nil
			}
			seen[name] = true
			file, err := root.Open(filepath.FromSlash(name))
			if err != nil {
				return err
			}
			defer file.Close()
			info, err := file.Stat()
			if err != nil || !info.Mode().IsRegular() {
				return fmt.Errorf("artifact is not a regular file")
			}
			hash := sha256.New()
			size, err := io.Copy(hash, io.LimitReader(agentwire.ContextReader{Context: ctx, Reader: file}, agentwire.FileLimit+1))
			if err != nil {
				return err
			}
			item, err := r.upload(ctx, p.UploadRequest{TaskRef: task.TaskRef, StepID: step.ID, Path: name,
				FileName: path.Base(name), Size: size, SHA256: fmt.Sprintf("%x", hash.Sum(nil))}, file)
			if err != nil {
				return err
			}
			files = append(files, item)
			if len(files) > 1000 {
				return fmt.Errorf("归档文件数超过单步限制")
			}
			return r.transferEvent(task, item.TransferID, nil)
		}, doublestar.WithNoFollow(), doublestar.WithFailOnIOErrors())
		if err != nil {
			return nil, err
		}
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("没有找到匹配规则的制品")
	}
	return files, nil
}
