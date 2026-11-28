package studio

import (
	"context"
	"fmt"
	"strings"
)

const dockerPushComponent = "docker-push"

// component_docker_push 负责将本地镜像推送到目标仓库。
type component_docker_push struct {
	deliveryConfig
}

func init() {
	stepComponents.register(componentRegistration{
		definition: Component{
			ID:          dockerPushComponent,
			Name:        "镜像上传",
			Category:    "容器",
			Version:     "1.0.0",
			Description: "将本机已打标签的 Docker 镜像推送到 Harbor 或其他 Docker 仓库。需要登录时可选择与镜像仓库地址匹配的凭证。",
		},
		handler: component_docker_push{
			deliveryConfig: dockerConfig("image"),
		},
		order:           110,
		reportsExitCode: true,
	})
}

// plan 校验镜像名和仓库凭证归属，然后生成 Docker 推送命令。
func (c component_docker_push) plan(p componentPlan, step Step, result *PlannedStep) error {
	credential, err := c.preparePlan(p, step, result)
	if err != nil {
		return err
	}
	image, err := dockerImage(result.Settings)
	if err != nil {
		return err
	}
	if credential.ID != "" && registryAddress(image) != normalizeRegistry(credential.Host) {
		return fmt.Errorf("镜像仓库与所选凭证的主机不匹配")
	}
	if err := planDockerTool(p, result); err != nil {
		return err
	}
	result.Args = []string{"push", "--", image}
	result.Detail = image
	return nil
}

// execute 加载已确认的仓库凭证，使用计划中的参数启动 Docker 推送。
func (component_docker_push) execute(ctx context.Context, input stepExecution) error {
	credential, secret, err := readDeliveryCredential(input)
	if err != nil {
		return err
	}
	return runDocker(ctx, input, credential, secret)
}

// registryAddress 从镜像名确定仓库主机，未显式指定时使用 Docker Hub。
func registryAddress(image string) string {
	first, _, found := strings.Cut(image, "/")
	if found && (first == "localhost" || strings.ContainsAny(first, ".:")) {
		return normalizeRegistry(first)
	}
	return "docker.io"
}
