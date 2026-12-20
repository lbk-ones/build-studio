package agentruntime

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"

	p "build-studio/pkg/agentprotocol"
)

var commitPattern = regexp.MustCompile(`^(?:[0-9a-fA-F]{40}|[0-9a-fA-F]{64})$`)

func (r *Runtime) checkout(ctx context.Context, task *taskJournal, workspace *p.Workspace, dir string) error {
	repository, err := url.Parse(workspace.Repository)
	if err != nil || repository.Scheme != "https" || repository.Hostname() == "" || repository.User != nil ||
		repository.RawQuery != "" || repository.ForceQuery || repository.Fragment != "" {
		return fmt.Errorf("invalid Git repository or commit")
	}
	target := workspace.Commit
	if workspace.Mode == p.GitBranch {
		if !p.ValidGitBranch(workspace.Branch) {
			return fmt.Errorf("invalid Git branch")
		}
		target = "refs/heads/" + workspace.Branch
	} else if !commitPattern.MatchString(target) {
		return fmt.Errorf("invalid Git commit")
	}
	git, env, err := r.resolveTool("git", "", dir, nil)
	if err != nil {
		return err
	}
	env = append(env, "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=https", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_COUNT=0", "GIT_ASKPASS=", "SSH_ASKPASS=")
	stdout := taskOutput{r: r, task: task, stream: "stdout"}
	stderr := taskOutput{r: r, task: task, stream: "stderr"}
	initArgs := []string{"init", "--quiet"}
	if workspace.Mode != p.GitBranch && len(target) == 64 {
		initArgs = append(initArgs, "--object-format=sha256")
	}
	commands := [][]string{initArgs, {"-c", "http.followRedirects=false", "fetch", "--no-tags", "--depth=1", "--", repository.String(), target},
		{"checkout", "--detach", "FETCH_HEAD"}}
	for _, args := range commands {
		if err := r.runCommand(ctx, git, dir, args, env, nil, &stdout, &stderr); err != nil {
			return errors.Join(err, stdout.flush(true), stderr.flush(true))
		}
	}
	var head bytes.Buffer
	err = r.runCommand(ctx, git, dir, []string{"rev-parse", "HEAD"}, env, nil, &head, &stderr)
	revision := strings.TrimSpace(head.String())
	if err == nil {
		if !commitPattern.MatchString(revision) || workspace.Mode != p.GitBranch && !strings.EqualFold(revision, target) {
			err = fmt.Errorf("Git checkout commit mismatch")
		} else {
			workspace.Commit = revision
			err = r.record(task, p.TaskState, p.Event{State: p.Preparing, Data: revision})
		}
	}
	return errors.Join(err, stdout.flush(true), stderr.flush(true))
}
