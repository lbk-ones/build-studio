package studio

import (
	"context"
	"fmt"
)

// notifyComponent 是流水线中用于标识消息通知步骤的组件 ID。
const notifyComponent = "notify"

// init 注册消息通知组件，桌面与邮件渠道共用标题和正文配置，按渠道选择凭证要求。
func init() {
	stepComponents.register(componentRegistration{
		definition: Component{
			ID:          notifyComponent,
			Name:        "消息通知",
			Category:    "通知",
			Version:     "1.0.0",
			Description: "填写通知标题和正文，选择本机桌面弹窗或邮件。发送邮件时需选择 SMTP 凭证并填写发件人与收件人。",
		},
		handler: component_delivery{
			deliveryConfig: deliveryConfig{
				fields:           []string{"channel", "title", "message", "from", "to", "smtpMode"},
				validateSettings: validateNotification,
				// 邮件使用 SMTP 凭证。桌面渠道通过应用内的通知回调显示消息。
				credentialKind: func(settings map[string]string) string {
					if settings["channel"] == "email" {
						return "smtp"
					}
					return ""
				},
			},
			planDelivery: planNotification,
			runDelivery:  runNotification,
		},
		order: 90,
	})
}

// validateNotification 校验标题和正文，并检查渠道是否受支持。邮件渠道还需要发件人、收件人和 SMTP 加密方式。
func validateNotification(settings map[string]string) error {
	if !hasSettings(settings, "title", "message") {
		return fmt.Errorf("请填写通知标题和正文")
	}
	switch settings["channel"] {
	case "desktop":
	case "email":
		if !hasSettings(settings, "from", "to") {
			return fmt.Errorf("请填写发件人和收件人")
		}
		if mode := settings["smtpMode"]; mode != "tls" && mode != "starttls" {
			return fmt.Errorf("请选择 SMTP 加密方式")
		}
	default:
		return fmt.Errorf("请选择通知方式")
	}
	return nil
}

// planNotification 在预览阶段校验邮件地址并生成渠道摘要，供用户确认通知目标和标题。
func planNotification(_ componentPlan, result *PlannedStep, _ Credential) error {
	settings := result.Settings
	if settings["channel"] == "email" {
		if _, _, err := mailAddresses(settings); err != nil {
			return err
		}
		result.Detail = settings["to"] + " · " + settings["title"]
	} else {
		result.Detail = "桌面 · " + settings["title"]
	}
	return nil
}

// runNotification 根据确认的渠道发出邮件或触发桌面通知。
// 邮件连接使用步骤的上下文和已加载的 SMTP 凭证，桌面回调未配置时返回错误。
func runNotification(ctx context.Context, input stepExecution, item Credential, secret credentialSecret) error {
	settings := input.step.Settings
	if settings["channel"] == "email" {
		return sendMail(ctx, settings, item, secret)
	}
	if input.studio.desktopNotifier == nil {
		return fmt.Errorf("桌面通知未启用")
	}
	input.studio.desktopNotifier(settings["title"], settings["message"])
	return nil
}
