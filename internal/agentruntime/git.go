package agentruntime

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"

	p "build-studio/pkg/agentprotocol"
)

var commitPattern = regexp.MustCompile(`^(?:[0-9a-fA-F]{40}|[0-9a-fA-F]{64})$`)

func (r *Runtime) checkout(ctx context.Context, task *taskJournal, workspace p.Workspace, dir string) error {
	repository, err := url.Parse(workspace.Repository)
	if err != nil || repository.Scheme != "https" || repository.Hostname() == "" || repository.User != nil ||
		repository.RawQuery != "" || repository.Fragment != "" || !commitPattern.MatchString(workspace.Commit) {
		return fmt.Errorf("invalid Git repository or commit")
	}
	git, err := exec.LookPath("git")
	if err != nil {
		return err
	}
	env := []string{"GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=https", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_CONFIG_COUNT=0", "GIT_ASKPASS=", "SSH_ASKPASS="}
	stdout := taskOutput{r: r, task: task, stream: "stdout"}
	stderr := taskOutput{r: r, task: task, stream: "stderr"}
	initArgs := []string{"init", "--quiet"}
	if len(workspace.Commit) == 64 {
		initArgs = append(initArgs, "--object-format=sha256")
	}
	commands := [][]string{initArgs, {"-c", "http.followRedirects=false", "fetch", "--no-tags", "--depth=1", "--", repository.String(), workspace.Commit},
		{"checkout", "--detach", "FETCH_HEAD"}}
	for _, args := range commands {
		if err := r.runCommand(ctx, git, dir, args, env, nil, &stdout, &stderr); err != nil {
			return errors.Join(err, stdout.flush(true), stderr.flush(true))
		}
	}
	var head bytes.Buffer
	err = r.runCommand(ctx, git, dir, []string{"rev-parse", "HEAD"}, env, nil, &head, &stderr)
	if err == nil && !strings.EqualFold(strings.TrimSpace(head.String()), workspace.Commit) {
		err = fmt.Errorf("Git checkout commit mismatch")
	}
	return errors.Join(err, stdout.flush(true), stderr.flush(true))
}
