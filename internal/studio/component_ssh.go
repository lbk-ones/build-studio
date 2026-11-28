package studio

import (
	"context"
	"fmt"
)

// sshComponent 是流水线中用于标识 SSH 远程命令步骤的组件 ID。
const sshComponent = "ssh"

// init 注册 SSH 命令组件。交付组件统一校验和加载凭证，本组件负责命令配置、预览内容和远程执行。
func init() {
	stepComponents.register(componentRegistration{
		definition: Component{
			ID:          sshComponent,
			Name:        "SSH 命令",
			Category:    "部署",
			Version:     "1.0.0",
			Description: "使用 SSH 凭证连接远程主机并执行命令，远程输出写入构建日志。适合在上传完成后运行部署脚本或重启服务。",
		},
		handler: component_delivery{
			deliveryConfig: deliveryConfig{
				fields: []string{"script"},
				// 远程命令是必填字段。公共交付流程在校验后按凭证类型检查所选项。
				validateSettings: func(settings map[string]string) error {
					if !hasSettings(settings, "script") {
						return fmt.Errorf("请填写 SSH 命令")
					}
					return nil
				},
				credentialKind: func(map[string]string) string { return "ssh" },
			},
			// 在预览中同时显示凭证对应的主机和展开后的远程命令。
			planDelivery: func(_ componentPlan, result *PlannedStep, item Credential) error {
				result.Detail = item.Host + "\n" + result.Settings["script"]
				return nil
			},
			// 在已确认的主机上执行命令并写入日志。会话返回的错误可供调度器提取远程退出码。
			runDelivery: func(ctx context.Context, input stepExecution, item Credential, secret credentialSecret) error {
				return runSSH(ctx, input.step.Settings["script"], item, secret, input.output)
			},
		},
		order:           80,
		reportsExitCode: true,
	})
}
