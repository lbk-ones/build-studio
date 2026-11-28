package studio

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
)

// uploadComponent 是 FTP、FTPS 和 SFTP 文件上传共用的组件 ID。
const uploadComponent = "upload"

// init 注册文件上传组件。上传复用交付组件的配置展开和凭证加载，并提供协议选择、预览和执行逻辑。
func init() {
	stepComponents.register(componentRegistration{
		definition: Component{
			ID:          uploadComponent,
			Name:        "文件上传",
			Category:    "交付",
			Version:     "1.0.0",
			Description: "按 Glob 规则选择项目中的文件，通过 FTP、FTPS 或 SFTP 上传到指定远程目录。选择与协议对应的上传凭证。",
		},
		handler: component_delivery{
			deliveryConfig: deliveryConfig{
				// 交付组件按此清单保留和展开上传设置。
				fields: []string{"protocol", "source", "directory"},
				// 保存和预览时都要检查文件匹配规则、远程目录和上传协议。
				validateSettings: func(settings map[string]string) error {
					if !hasSettings(settings, "source", "directory") {
						return fmt.Errorf("请填写本地文件规则和远程目录")
					}
					if mode := settings["protocol"]; mode != "sftp" && mode != "ftp" && mode != "ftps" {
						return fmt.Errorf("请选择文件上传协议")
					}
					return nil
				},
				// SFTP 复用 SSH 凭证，FTP 和 FTPS 使用 FTP 凭证。
				credentialKind: func(settings map[string]string) string {
					if settings["protocol"] == "sftp" {
						return "ssh"
					}
					return "ftp"
				},
			},
			planDelivery: planFileUpload,
			// 凭证加载成功后，使用已确认的工作目录、协议和目标路径执行上传。
			runDelivery: func(ctx context.Context, input stepExecution, item Credential, secret credentialSecret) error {
				return uploadFiles(ctx, input.plan.Dir, input.step.Settings, item, secret, input.output)
			},
		},
		order: 60,
	})
}

// planFileUpload 规范化本地 Glob 规则、校验远程目录格式，并生成包含来源、主机和目标目录的预览说明。
func planFileUpload(_ componentPlan, result *PlannedStep, credential Credential) error {
	settings := result.Settings
	// 本地匹配规则统一使用斜杠分隔，使不同操作系统下的计划采用相同格式。
	settings["source"] = filepath.ToSlash(strings.TrimSpace(settings["source"]))
	if err := validatePattern(settings["source"]); err != nil {
		return err
	}
	// 远程目录保留协议所用的斜杠分隔方式，并限制为单行路径。
	settings["directory"] = strings.TrimSpace(settings["directory"])
	if strings.ContainsAny(settings["directory"], "\r\n\\") {
		return fmt.Errorf("远程目录必须使用 / 分隔路径")
	}
	result.Detail = fmt.Sprintf("%s → %s · %s", settings["source"], credential.Host, settings["directory"])
	return nil
}
