package studio

import (
	"context"
	"fmt"
	"net/mail"
	"os"
	"path/filepath"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

// deliveryConfig 保存交付组件共同使用的字段和凭证规则。
type deliveryConfig struct {
	fields             []string
	validateSettings   func(map[string]string) error
	credentialKind     func(map[string]string) string
	optionalCredential bool
}

// component_delivery 将配置和凭证处理接到各组件提供的预览、执行函数。
type component_delivery struct {
	deliveryConfig
	planDelivery func(componentPlan, *PlannedStep, Credential) error
	runDelivery  func(context.Context, stepExecution, Credential, credentialSecret) error
}

func hasSettings(settings map[string]string, keys ...string) bool {
	for _, key := range keys {
		if strings.TrimSpace(settings[key]) == "" {
			return false
		}
	}
	return true
}

func (d deliveryConfig) validate(credentialID string, settings map[string]string) error {
	if err := d.validateSettings(settings); err != nil {
		return err
	}
	kind := d.credentialKind(settings)
	if kind != "" && !d.optionalCredential && credentialID == "" {
		return fmt.Errorf("请选择凭证")
	}
	if kind == "" && credentialID != "" {
		return fmt.Errorf("该组件不需要凭证")
	}
	if credentialID != "" && !validID(credentialID) {
		return fmt.Errorf("凭证标识无效")
	}
	return nil
}

// normalize 在保存时保留组件接受的配置键，并校验字段和凭证 ID。
func (d deliveryConfig) normalize(_ *Studio, step *Step) error {
	if err := d.validate(step.CredentialID, step.Settings); err != nil {
		return fmt.Errorf("步骤 %s · %w", step.Name, err)
	}
	settings := make(map[string]string, len(d.fields))
	for _, key := range d.fields {
		settings[key] = step.Settings[key]
	}
	step.Settings, step.Command, step.ToolVersion = settings, "", ""
	step.Args, step.Pattern = nil, ""
	return nil
}

// preparePlan 展开并校验配置，记录预览时的凭证元数据和修订号。
func (d deliveryConfig) preparePlan(p componentPlan, step Step, result *PlannedStep) (Credential, error) {
	settings := make(map[string]string, len(d.fields))
	for _, key := range d.fields {
		value, err := p.resolve(step.Settings[key])
		if err != nil {
			return Credential{}, err
		}
		if strings.ContainsRune(value, 0) {
			return Credential{}, fmt.Errorf("组件参数包含无效字符")
		}
		settings[key] = value
	}
	result.Settings, result.CredentialID = settings, step.CredentialID
	if err := d.validate(step.CredentialID, settings); err != nil {
		return Credential{}, err
	}
	var credential Credential
	if step.CredentialID != "" {
		var err error
		credential, err = p.studio.credential(step.CredentialID)
		if err != nil {
			return Credential{}, err
		}
		if credential.Kind != d.credentialKind(settings) {
			return Credential{}, fmt.Errorf("凭证 %s 的类型与组件不匹配", credential.Name)
		}
		result.CredentialName, result.CredentialRevision = credential.Name, credential.Revision
	}
	return credential, nil
}

func (d component_delivery) plan(p componentPlan, step Step, result *PlannedStep) error {
	credential, err := d.preparePlan(p, step, result)
	if err != nil {
		return err
	}
	return d.planDelivery(p, result, credential)
}

// readDeliveryCredential 按预览确认时的修订号读取凭证。允许匿名执行的步骤可以没有凭证。
func readDeliveryCredential(input stepExecution) (Credential, credentialSecret, error) {
	if input.step.CredentialID == "" {
		return Credential{}, credentialSecret{}, nil
	}
	return input.studio.credentialSecret(input.step.CredentialID, input.step.CredentialRevision)
}

func (d component_delivery) execute(ctx context.Context, input stepExecution) error {
	credential, secret, err := readDeliveryCredential(input)
	if err != nil {
		return err
	}
	return d.runDelivery(ctx, input, credential, secret)
}

// matchingUploadFiles 在工作目录中按 Glob 枚举可上传的普通文件。
// 匹配时检查文件名和取消信号，遇到读取错误或没有匹配文件时返回错误。
func matchingUploadFiles(ctx context.Context, local *os.Root, pattern string) ([]string, error) {
	var names []string
	err := doublestar.GlobWalk(local.FS(), pattern, func(name string, entry os.DirEntry) error {
		if entry.Type().IsRegular() {
			if strings.ContainsAny(name, "\r\n\\") {
				return fmt.Errorf("上传文件名包含协议不支持的字符")
			}
			names = append(names, name)
		}
		return ctx.Err()
	}, doublestar.WithNoFollow(), doublestar.WithFailOnIOErrors())
	if err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("未找到匹配 %s 的文件", pattern)
	}
	return names, nil
}

// openUploadFile 在受限的工作目录中打开要上传的文件，并再次确认它是普通文件。
func openUploadFile(local *os.Root, name string) (*os.File, error) {
	input, err := local.Open(filepath.FromSlash(name))
	if err != nil {
		return nil, err
	}
	info, err := input.Stat()
	if err != nil || !info.Mode().IsRegular() {
		input.Close()
		return nil, fmt.Errorf("只能上传普通文件：%s", name)
	}
	return input, nil
}

// mailAddresses 解析发件人和收件人列表，校验收件人非空且邮件标题只有一行。
func mailAddresses(settings map[string]string) (string, []*mail.Address, error) {
	from, err := mail.ParseAddress(settings["from"])
	if err != nil {
		return "", nil, fmt.Errorf("发件人邮箱无效")
	}
	to, err := mail.ParseAddressList(settings["to"])
	if err != nil || len(to) == 0 {
		return "", nil, fmt.Errorf("收件人邮箱无效，可用逗号分隔多个地址")
	}
	if strings.ContainsAny(settings["title"], "\r\n") {
		return "", nil, fmt.Errorf("邮件标题只能使用一行")
	}
	return from.Address, to, nil
}
