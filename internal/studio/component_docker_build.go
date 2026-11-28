package studio

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const dockerBuildComponent = "docker-build"

// component_docker_build 负责 Docker 镜像构建，复用统一的交付配置和凭证规则。
type component_docker_build struct {
	deliveryConfig
}

func init() {
	stepComponents.register(componentRegistration{
		definition: Component{
			ID:          dockerBuildComponent,
			Name:        "Docker 镜像制作",
			Category:    "容器",
			Version:     "1.0.0",
			Description: "使用本机 Docker，根据项目内的构建上下文及 Dockerfile 构建镜像，并打上指定标签。构建时需要启动 Docker。",
		},
		handler: component_docker_build{
			deliveryConfig: dockerConfig("image", "context", "dockerfile"),
		},
		order:           100,
		reportsExitCode: true,
	})
}

// plan 解析镜像名、构建上下文和 Dockerfile，并生成 Docker 构建命令。
func (c component_docker_build) plan(p componentPlan, step Step, result *PlannedStep) error {
	if _, err := c.preparePlan(p, step, result); err != nil {
		return err
	}
	settings := result.Settings
	image, err := dockerImage(settings)
	if err != nil {
		return err
	}
	if err := planDockerTool(p, result); err != nil {
		return err
	}
	dir, file := strings.TrimSpace(settings["context"]), strings.TrimSpace(settings["dockerfile"])
	if dir == "" {
		dir = "."
	}
	if file == "" {
		file = filepath.Join(dir, "Dockerfile")
	}
	if !filepath.IsLocal(dir) || !filepath.IsLocal(file) {
		return fmt.Errorf("Docker 构建上下文与 Dockerfile 必须位于工作目录内")
	}
	result.Args = []string{"build", "--file", file, "--tag", image, "--", dir}
	result.Detail = image + " · " + file
	return nil
}

// execute 在启动 Docker 前重新确认构建目录和 Dockerfile 位于工作目录内。
func (component_docker_build) execute(ctx context.Context, input stepExecution) error {
	credential, secret, err := readDeliveryCredential(input)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(input.plan.Dir)
	if err != nil {
		return err
	}
	defer root.Close()
	args := input.step.Args
	dir, err := root.Stat(args[6])
	if err != nil || !dir.IsDir() {
		return fmt.Errorf("Docker 构建上下文不存在或不在工作目录内：%s", args[6])
	}
	file, err := root.Stat(args[2])
	if err != nil || !file.Mode().IsRegular() {
		return fmt.Errorf("Dockerfile 不存在或不在工作目录内：%s", args[2])
	}
	return runDocker(ctx, input, credential, secret)
}
