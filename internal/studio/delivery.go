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

const (
	uploadComponent      = "upload"
	s3UploadComponent    = "s3-upload"
	sshComponent         = "ssh"
	notifyComponent      = "notify"
	dockerBuildComponent = "docker-build"
	dockerPushComponent  = "docker-push"
)

func deliveryFields(component string) []string {
	switch component {
	case uploadComponent:
		return []string{"protocol", "source", "directory"}
	case s3UploadComponent:
		return []string{"source", "bucket", "prefix", "region"}
	case sshComponent:
		return []string{"script"}
	case notifyComponent:
		return []string{"channel", "title", "message", "from", "to", "smtpMode"}
	case dockerBuildComponent:
		return []string{"image", "context", "dockerfile"}
	case dockerPushComponent:
		return []string{"image"}
	}
	return nil
}

func deliveryCredential(component string, settings map[string]string) string {
	switch component {
	case uploadComponent:
		if settings["protocol"] == "sftp" {
			return "ssh"
		}
		return "ftp"
	case s3UploadComponent:
		return "s3"
	case sshComponent:
		return "ssh"
	case notifyComponent:
		if settings["channel"] == "email" {
			return "smtp"
		}
	case dockerBuildComponent, dockerPushComponent:
		return "registry"
	}
	return ""
}

func validateDelivery(component, credentialID string, settings map[string]string) error {
	required := func(keys ...string) bool {
		for _, key := range keys {
			if strings.TrimSpace(settings[key]) == "" {
				return false
			}
		}
		return true
	}
	switch component {
	case uploadComponent:
		if !required("source", "directory") {
			return fmt.Errorf("请填写本地文件规则和远程目录")
		}
		if mode := settings["protocol"]; mode != "sftp" && mode != "ftp" && mode != "ftps" {
			return fmt.Errorf("请选择文件上传协议")
		}
	case s3UploadComponent:
		if !required("source", "bucket") {
			return fmt.Errorf("请填写本地文件规则和 S3 存储桶")
		}
	case sshComponent:
		if !required("script") {
			return fmt.Errorf("请填写 SSH 命令")
		}
	case notifyComponent:
		if !required("title", "message") {
			return fmt.Errorf("请填写通知标题和正文")
		}
		switch settings["channel"] {
		case "desktop":
		case "email":
			if !required("from", "to") {
				return fmt.Errorf("请填写发件人和收件人")
			}
			if mode := settings["smtpMode"]; mode != "tls" && mode != "starttls" {
				return fmt.Errorf("请选择 SMTP 加密方式")
			}
		default:
			return fmt.Errorf("请选择通知方式")
		}
	case dockerBuildComponent, dockerPushComponent:
		if !required("image") {
			return fmt.Errorf("请填写 Docker 镜像名")
		}
	default:
		return fmt.Errorf("组件 %s 不可用", component)
	}
	kind := deliveryCredential(component, settings)
	if kind != "" && component != dockerBuildComponent && component != dockerPushComponent && credentialID == "" {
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

func (s *Studio) planDelivery(result *PlannedStep, step Step, resolve func(string) (string, error),
	overrides, defaults map[string]string, versions map[string][]ToolVersion) error {
	settings := make(map[string]string)
	for _, key := range deliveryFields(step.Component) {
		value, err := resolve(step.Settings[key])
		if err != nil {
			return err
		}
		if strings.ContainsRune(value, 0) {
			return fmt.Errorf("组件参数包含无效字符")
		}
		settings[key] = value
	}
	result.Settings = settings
	result.CredentialID = step.CredentialID
	if err := validateDelivery(step.Component, step.CredentialID, settings); err != nil {
		return err
	}
	var credential Credential
	if step.CredentialID != "" {
		var err error
		credential, err = s.credential(step.CredentialID)
		if err != nil {
			return err
		}
		if credential.Kind != deliveryCredential(step.Component, settings) {
			return fmt.Errorf("凭证 %s 的类型与组件不匹配", credential.Name)
		}
		result.CredentialName, result.CredentialRevision = credential.Name, credential.Revision
	}
	switch step.Component {
	case uploadComponent:
		settings["source"] = filepath.ToSlash(strings.TrimSpace(settings["source"]))
		if err := validatePattern(settings["source"]); err != nil {
			return err
		}
		settings["directory"] = strings.TrimSpace(settings["directory"])
		if strings.ContainsAny(settings["directory"], "\r\n\\") {
			return fmt.Errorf("远程目录必须使用 / 分隔路径")
		}
		result.Detail = fmt.Sprintf("%s → %s · %s", settings["source"], credential.Host, settings["directory"])
	case s3UploadComponent:
		return planS3Upload(result, credential)
	case sshComponent:
		result.Detail = credential.Host + "\n" + settings["script"]
	case notifyComponent:
		if settings["channel"] == "email" {
			if _, _, err := mailAddresses(settings); err != nil {
				return err
			}
			result.Detail = settings["to"] + " · " + settings["title"]
		} else {
			result.Detail = "桌面 · " + settings["title"]
		}
	case dockerBuildComponent, dockerPushComponent:
		image := strings.TrimSpace(settings["image"])
		if image == "" || strings.HasPrefix(image, "-") || strings.ContainsAny(image, " \t\r\n\\@") {
			return fmt.Errorf("请输入有效的镜像名（仓库/镜像:标签）")
		}
		if step.Component == dockerPushComponent && credential.ID != "" && registryAddress(image) != normalizeRegistry(credential.Host) {
			return fmt.Errorf("镜像仓库与所选凭证的主机不匹配")
		}
		path, err := resolveTool("docker", "", overrides, defaults)
		if err != nil {
			return err
		}
		result.Path, result.Tool = path, "Docker"
		result.ToolVersion = toolVersionAtPath(versions["docker"], path)
		result.Env, err = toolEnvironment("docker", "", overrides, defaults, versions)
		if err != nil {
			return err
		}
		if step.Component == dockerBuildComponent {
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
		} else {
			result.Args = []string{"push", "--", image}
			result.Detail = image
		}
	}
	return nil
}

func (s *Studio) executeDelivery(ctx context.Context, dir string, step PlannedStep, output *logWriter) error {
	var credential Credential
	var secret credentialSecret
	if step.CredentialID != "" {
		var err error
		credential, secret, err = s.credentialSecret(step.CredentialID, step.CredentialRevision)
		if err != nil {
			return err
		}
	}
	settings := step.Settings
	switch step.Component {
	case uploadComponent:
		return uploadFiles(ctx, dir, settings, credential, secret, output)
	case s3UploadComponent:
		return uploadS3Files(ctx, dir, settings, credential, secret, output)
	case sshComponent:
		return runSSH(ctx, settings["script"], credential, secret, output)
	case notifyComponent:
		if settings["channel"] == "email" {
			return sendMail(ctx, settings, credential, secret)
		}
		if s.desktopNotifier == nil {
			return fmt.Errorf("桌面通知未启用")
		}
		s.desktopNotifier(settings["title"], settings["message"])
		return nil
	case dockerBuildComponent, dockerPushComponent:
		return s.runDocker(ctx, dir, step, credential, secret, output)
	}
	return fmt.Errorf("组件 %s 不可用", step.Component)
}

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
