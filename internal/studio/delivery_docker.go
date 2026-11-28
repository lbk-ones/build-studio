package studio

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// dockerConfig 声明构建和推送共同的镜像名要求与仓库凭证类型。
func dockerConfig(fields ...string) deliveryConfig {
	return deliveryConfig{
		fields: fields,
		validateSettings: func(settings map[string]string) error {
			if !hasSettings(settings, "image") {
				return fmt.Errorf("请填写 Docker 镜像名")
			}
			return nil
		},
		credentialKind:     func(map[string]string) string { return "registry" },
		optionalCredential: true,
	}
}

func dockerImage(settings map[string]string) (string, error) {
	image := strings.TrimSpace(settings["image"])
	if image == "" || strings.HasPrefix(image, "-") || strings.ContainsAny(image, " \t\r\n\\@") {
		return "", fmt.Errorf("请输入有效的镜像名（仓库/镜像:标签）")
	}
	return image, nil
}

func planDockerTool(p componentPlan, result *PlannedStep) error {
	path, err := resolveTool("docker", "", p.projectTools, p.globalTools)
	if err != nil {
		return err
	}
	result.Path, result.Tool = path, "Docker"
	result.ToolVersion = toolVersionAtPath(p.versions["docker"], path)
	result.Env, err = toolEnvironment("docker", "", p.projectTools, p.globalTools, p.versions)
	return err
}

// normalizeRegistry 将仓库主机名统一为小写，并将 Docker Hub 的常用域名别名归一为 docker.io。
func normalizeRegistry(host string) string {
	host = strings.ToLower(host)
	if host == "index.docker.io" || host == "registry-1.docker.io" {
		return "docker.io"
	}
	return host
}

// runDocker 运行已解析的 Docker 命令。使用凭证时准备临时配置，并在命令结束后清理。
func runDocker(ctx context.Context, input stepExecution, credential Credential, secret credentialSecret) error {
	if credential.ID != "" {
		tmp, err := os.MkdirTemp(input.studio.root, ".docker-auth-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)
		if err := writeDockerConfig(tmp, credential, secret); err != nil {
			return err
		}
		input.step.Args = append([]string{"--config", tmp}, input.step.Args...)
	}
	return runPlannedCommand(ctx, input)
}

// writeDockerConfig 将指定仓库的认证信息写入临时配置，并在需要时复制所选 Docker 上下文的配置。
func writeDockerConfig(dir string, item Credential, secret credentialSecret) error {
	address := normalizeRegistry(item.Host)
	if address == "docker.io" {
		address = "https://index.docker.io/v1/"
	}
	config := struct {
		CurrentContext string                       `json:"currentContext,omitempty"`
		Auths          map[string]map[string]string `json:"auths,omitempty"`
	}{
		Auths: map[string]map[string]string{address: {
			"auth": base64.StdEncoding.EncodeToString([]byte(item.Username + ":" + secret.Secret)),
		}},
	}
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
