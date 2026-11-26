package studio

import (
	"build-studio/internal/process"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func registryAddress(image string) string {
	first, _, found := strings.Cut(image, "/")
	if found && (first == "localhost" || strings.ContainsAny(first, ".:")) {
		return normalizeRegistry(first)
	}
	return "docker.io"
}

func normalizeRegistry(host string) string {
	host = strings.ToLower(host)
	if host == "index.docker.io" || host == "registry-1.docker.io" {
		return "docker.io"
	}
	return host
}

func (s *Studio) runDocker(ctx context.Context, dir string, step PlannedStep, credential Credential, secret credentialSecret, output *logWriter) error {
	args := step.Args
	env := environmentPairs(step.Env)
	if step.Component == dockerBuildComponent {
		root, err := os.OpenRoot(dir)
		if err != nil {
			return err
		}
		defer root.Close()
		context, err := root.Stat(args[6])
		if err != nil || !context.IsDir() {
			return fmt.Errorf("Docker 构建上下文不存在或不在工作目录内：%s", args[6])
		}
		file, err := root.Stat(args[2])
		if err != nil || !file.Mode().IsRegular() {
			return fmt.Errorf("Dockerfile 不存在或不在工作目录内：%s", args[2])
		}
	}
	if credential.ID != "" {
		tmp, err := os.MkdirTemp(s.root, ".docker-auth-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)
		if err := writeDockerConfig(tmp, credential, secret); err != nil {
			return err
		}
		args = append([]string{"--config", tmp}, args...)
	}
	return process.Run(ctx, step.Path, dir, args, env, output, output)
}

func writeDockerConfig(dir string, item Credential, secret credentialSecret) error {
	address := normalizeRegistry(item.Host)
	if address == "docker.io" {
		address = "https://index.docker.io/v1/"
	}
	config := struct {
		CurrentContext string                       `json:"currentContext,omitempty"`
		Auths          map[string]map[string]string `json:"auths,omitempty"`
	}{Auths: map[string]map[string]string{address: {
		"auth": base64.StdEncoding.EncodeToString([]byte(item.Username + ":" + secret.Secret)),
	}}}
	source := os.Getenv("DOCKER_CONFIG")
	if source == "" {
		if home, err := os.UserHomeDir(); err == nil {
			source = filepath.Join(home, ".docker")
		}
	}
	if source != "" {
		data, err := os.ReadFile(filepath.Join(source, "config.json"))
		if err == nil {
			var current struct {
				CurrentContext string `json:"currentContext"`
			}
			if json.Unmarshal(data, &current) != nil {
				return fmt.Errorf("无法读取现有 Docker 上下文配置")
			}
			config.CurrentContext = current.CurrentContext
		} else if !os.IsNotExist(err) {
			return err
		}
		contextName := os.Getenv("DOCKER_CONTEXT")
		if contextName == "" {
			contextName = config.CurrentContext
		}
		if contextName != "" && contextName != "default" {
			if err := os.CopyFS(filepath.Join(dir, "contexts"), os.DirFS(filepath.Join(source, "contexts"))); err != nil {
				return fmt.Errorf("无法复制 Docker 上下文: %w", err)
			}
		}
	}
	data, err := json.Marshal(config)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "config.json"), data, 0600)
}
