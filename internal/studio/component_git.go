package studio

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"build-studio/internal/process"
)

const gitComponent = "git-vcs"

type component_git struct{}

func init() {
	stepComponents.register(componentRegistration{
		definition: Component{
			ID: gitComponent, Name: "Git · VCS", Category: "版本控制", Version: "1.0.0",
			Description: "克隆、切换分支、创建分支、拉取、获取、提交、打标签、推送和查看状态。支持保存的 HTTP/HTTPS 凭证和系统 SSH 配置。",
		},
		handler: component_git{}, order: 16, reportsExitCode: true,
	})
}

func (component_git) toolName(Step) string { return "git" }

var gitSettings = map[string][]string{
	"clone": {"url", "branch", "destination"}, "checkout": {"ref"}, "new-branch": {"branch", "ref"},
	"pull": {"remote", "ref"}, "fetch": {"remote", "ref"}, "push": {"remote", "ref"},
	"tag": {"tag", "message", "ref"}, "commit": {"message", "paths"}, "status": {},
}

func gitNetwork(operation string) bool {
	return operation == "clone" || operation == "fetch" || operation == "pull" || operation == "push"
}

func (component_git) normalize(s *Studio, step *Step) error {
	operation := step.Settings["operation"]
	fields, ok := gitSettings[operation]
	if !ok {
		return fmt.Errorf("请选择 Git 操作")
	}
	settings := map[string]string{"operation": operation}
	for _, key := range fields {
		settings[key] = strings.TrimSpace(step.Settings[key])
	}
	if _, err := gitArguments(settings); err != nil {
		return err
	}
	if !gitNetwork(operation) {
		step.CredentialID = ""
	}
	if step.CredentialID != "" {
		item, err := s.credential(step.CredentialID)
		if err != nil || item.Kind != "git" {
			return fmt.Errorf("请选择 Git HTTP / HTTPS 凭证")
		}
	}
	if step.ToolVersion != "" && !versionLabel.MatchString(step.ToolVersion) {
		return fmt.Errorf("Git 工具版本无效")
	}
	step.Settings, step.Command, step.Args, step.Pattern = settings, "", nil, ""
	return nil
}

func gitArguments(settings map[string]string) ([]string, error) {
	op := settings["operation"]
	ref, branch, remote := settings["ref"], settings["branch"], settings["remote"]
	tag, message := settings["tag"], settings["message"]
	for _, value := range []string{ref, branch, remote, tag} {
		if strings.HasPrefix(value, "-") || strings.ContainsAny(value, "\x00\r\n") {
			return nil, fmt.Errorf("Git 分支、引用、标签或远程名称无效")
		}
	}
	switch op {
	case "clone":
		repo, dest := settings["url"], settings["destination"]
		if repo == "" || (!variable.MatchString(repo) && !validGit(repo)) {
			return nil, fmt.Errorf("请输入 HTTP、HTTPS 或 SSH 仓库地址")
		}
		if dest != "" && !variable.MatchString(dest) && !filepath.IsLocal(dest) {
			return nil, fmt.Errorf("克隆目标必须是工作目录内的相对路径")
		}
		args := gitCloneArgs()
		if branch != "" {
			args = append(args, "--branch", branch)
		}
		args = append(args, "--", repo)
		if dest != "" {
			args = append(args, dest)
		}
		return args, nil
	case "checkout":
		if ref != "" {
			return []string{"checkout", "--no-guess", ref, "--"}, nil
		}
	case "new-branch":
		if branch != "" {
			args := []string{"switch", "-c", branch}
			if ref != "" {
				args = append(args, ref)
			}
			return args, nil
		}
	case "pull", "fetch", "push":
		if remote == "" {
			remote = "origin"
		}
		args := []string{op}
		if op == "pull" {
			args = append(args, "--ff-only")
		}
		if op == "push" && strings.HasPrefix(ref, "+") {
			return nil, fmt.Errorf("推送引用不支持强制更新")
		}
		args = append(args, "--", remote)
		if ref != "" {
			args = append(args, ref)
		}
		return args, nil
	case "tag":
		if tag != "" {
			args := []string{"tag"}
			if message != "" {
				args = append(args, "-a", "-m", message)
			}
			args = append(args, "--", tag)
			if ref != "" {
				args = append(args, ref)
			}
			return args, nil
		}
	case "commit":
		if message != "" {
			return []string{"commit", "-m", message}, nil
		}
	case "status":
		return []string{"status", "--short", "--branch"}, nil
	}
	return nil, fmt.Errorf("请填写 Git 操作的必填字段")
}

func gitCloneArgs() []string {
	if runtime.GOOS == "windows" {
		return []string{"clone", "--config", "core.longpaths=true"}
	}
	return []string{"clone"}
}

func (component_git) plan(p componentPlan, step Step, result *PlannedStep) error {
	result.Settings = make(map[string]string, len(step.Settings))
	for key, value := range step.Settings {
		resolved, err := p.resolve(value)
		if err != nil {
			return err
		}
		if strings.ContainsRune(resolved, 0) {
			return fmt.Errorf("Git 参数包含无效字符")
		}
		result.Settings[key] = resolved
	}
	if result.Settings["operation"] == "clone" {
		repo := result.Settings["url"]
		if !validGit(repo) {
			return fmt.Errorf("请输入 HTTP、HTTPS 或 SSH 仓库地址")
		}
		dest := result.Settings["destination"]
		if dest == "" {
			dest = "."
		}
		if !filepath.IsLocal(dest) {
			return fmt.Errorf("克隆目标必须是工作目录内的相对路径")
		}
		result.Settings["destination"] = filepath.Clean(dest)
	}
	args, err := gitArguments(result.Settings)
	if err != nil {
		return err
	}
	result.Args, result.Detail = args, "Git "+args[0]
	result.CredentialID = step.CredentialID
	if step.CredentialID != "" {
		item, err := p.studio.credential(step.CredentialID)
		if err != nil || item.Kind != "git" {
			return fmt.Errorf("请选择 Git HTTP / HTTPS 凭证")
		}
		if args[0] == "clone" {
			if _, err := gitCredentialURL(result.Settings["url"], item); err != nil {
				return err
			}
		}
		result.CredentialName, result.CredentialRevision = item.Name, item.Revision
	}
	step.Args = nil
	return p.planCommand(step, "git", result)
}

func (component_git) execute(ctx context.Context, input stepExecution) error {
	step, dir := input.step, input.plan.Dir
	settings := step.Settings
	repo := settings["url"]
	if settings["operation"] == "clone" {
		root, err := os.OpenRoot(dir)
		if err != nil {
			return err
		}
		defer root.Close()
		dest := settings["destination"]
		if err := root.MkdirAll(filepath.Dir(dest), 0700); err != nil {
			return fmt.Errorf("创建 Git 克隆目标的上级目录 · %w", err)
		}
		if _, err := root.Lstat(dest); err == nil {
			if _, err := workspaceSubdir(dir, dest); err != nil {
				return err
			}
		} else if !os.IsNotExist(err) {
			return err
		}
		if _, err := workspaceSubdir(dir, filepath.Dir(dest)); err != nil {
			return err
		}
	} else if step.CredentialID != "" {
		remote := settings["remote"]
		if remote == "" {
			remote = "origin"
		}
		args := []string{"remote", "get-url", "--all"}
		if settings["operation"] == "push" {
			args = append(args, "--push")
		}
		var out bytes.Buffer
		if err := process.Run(ctx, step.Path, dir, append(args, "--", remote), environmentPairs(step.Env), &out, input.output); err != nil {
			return fmt.Errorf("无法读取 Git 远程仓库：%w", err)
		}
		repo = strings.TrimSpace(out.String())
		if strings.ContainsAny(repo, "\r\n") {
			return fmt.Errorf("使用保存的凭证时，Git 远程必须只有一个地址")
		}
	}
	prefix, env, err := input.studio.gitAuthentication(repo, step.CredentialID, step.CredentialRevision, environmentPairs(step.Env))
	if err != nil {
		return err
	}
	if settings["operation"] == "commit" && settings["paths"] != "" {
		args := []string{"--literal-pathspecs", "add", "--"}
		for line := range strings.SplitSeq(settings["paths"], "\n") {
			if path := strings.TrimSpace(line); path != "" {
				if !filepath.IsLocal(path) {
					return fmt.Errorf("暂存路径必须是工作目录内的相对路径")
				}
				args = append(args, path)
			}
		}
		if err := process.Run(ctx, step.Path, dir, args, env, input.output, input.output); err != nil {
			return err
		}
	}
	return process.Run(ctx, step.Path, dir, append(prefix, step.Args...), env, input.output, input.output)
}

func gitCredentialURL(value string, item Credential) (*url.URL, error) {
	repo, err := url.Parse(value)
	if err != nil || !validGit(value) || (repo.Scheme != "http" && repo.Scheme != "https") {
		return nil, fmt.Errorf("Git 仓库凭证用于 HTTP 或 HTTPS 仓库")
	}
	port := "443"
	if repo.Scheme == "http" {
		port = "80"
	}
	_, repoEndpoint, repoErr := endpoint(repo.Host, port)
	_, credentialEndpoint, credentialErr := endpoint(item.Host, port)
	if repoErr != nil || credentialErr != nil || item.Kind != "git" || repoEndpoint != credentialEndpoint {
		return nil, fmt.Errorf("Git 仓库地址与所选凭证的类型或主机不匹配")
	}
	return repo, nil
}

func (s *Studio) gitAuthentication(value, credentialID, revision string, env []string) ([]string, []string, error) {
	env = append(env, "GIT_TERMINAL_PROMPT=0", "GIT_SSH_COMMAND=ssh -o BatchMode=yes -o StrictHostKeyChecking=yes")
	if credentialID == "" {
		return nil, env, nil
	}
	credential, secret, err := s.credentialSecret(credentialID, revision)
	if err != nil {
		return nil, nil, err
	}
	repo, err := gitCredentialURL(value, credential)
	if err != nil {
		return nil, nil, err
	}
	header := base64.StdEncoding.EncodeToString([]byte(credential.Username + ":" + secret.Secret))
	env = append(env, "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=http."+repo.Scheme+"://"+repo.Host+"/.extraHeader",
		"GIT_CONFIG_VALUE_0=Authorization: Basic "+header, "GIT_TRACE=0", "GIT_TRACE_CURL=0", "GIT_CURL_VERBOSE=0",
		"GIT_TRACE2=0", "GIT_TRACE2_EVENT=0", "GIT_TRACE2_PERF=0")
	return []string{"-c", "credential.helper=", "-c", "http.followRedirects=false"}, env, nil
}
