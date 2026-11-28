package studio

import (
	"context"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

const s3UploadComponent = "s3-upload"

func init() {
	stepComponents.register(componentRegistration{
		definition: Component{
			ID:          s3UploadComponent,
			Name:        "S3 上传",
			Category:    "交付",
			Version:     "1.0.0",
			Description: "按 Glob 规则将项目文件上传到 AWS S3 或 S3 兼容存储，保留相对于工作目录的路径。访问密钥可在凭证管理中维护。",
		},
		handler: component_delivery{
			deliveryConfig: deliveryConfig{
				fields: []string{"source", "bucket", "prefix", "region"},
				validateSettings: func(settings map[string]string) error {
					if !hasSettings(settings, "source", "bucket") {
						return fmt.Errorf("请填写本地文件规则和 S3 存储桶")
					}
					return nil
				},
				credentialKind: func(map[string]string) string { return "s3" },
			},
			planDelivery: planS3Upload,
			runDelivery: func(ctx context.Context, input stepExecution, item Credential, secret credentialSecret) error {
				return uploadS3Files(ctx, input.plan.Dir, input.step.Settings, item, secret, input.output)
			},
		},
		order: 70,
	})
}

var (
	s3BucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)
	s3RegionName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
)

func normalizeS3Endpoint(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	parsed, err := url.Parse(value)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil ||
		(parsed.Path != "" && parsed.Path != "/") || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return "", fmt.Errorf("请输入 S3 服务的 HTTP 或 HTTPS 端点，例如 https://s3.example.com")
	}
	if _, _, err := splitEndpoint(parsed.Host); err != nil {
		return "", err
	}
	return parsed.Scheme + "://" + parsed.Host, nil
}

// planS3Upload 校验并规范化上传规则、存储桶名、对象键前缀和区域，缺省区域使用 us-east-1。
// 将解析出的 S3 目标写入步骤详情，供用户预览确认。
func planS3Upload(_ componentPlan, result *PlannedStep, credential Credential) error {
	settings := result.Settings
	source := filepath.ToSlash(strings.TrimSpace(settings["source"]))
	if err := validatePattern(source); err != nil {
		return fmt.Errorf("本地文件规则必须是工作目录内的 Glob 路径")
	}
	bucket := strings.TrimSpace(settings["bucket"])
	if !s3BucketName.MatchString(bucket) || strings.Contains(bucket, "..") || net.ParseIP(bucket) != nil {
		return fmt.Errorf("请输入有效的 S3 存储桶名称")
	}
	region := strings.TrimSpace(settings["region"])
	if region == "" {
		region = "us-east-1"
	}
	if !s3RegionName.MatchString(region) {
		return fmt.Errorf("请输入有效的 S3 区域，例如 us-east-1")
	}
	prefix := strings.Trim(strings.TrimSpace(settings["prefix"]), "/")
	if strings.ContainsAny(prefix, "\r\n\\") {
		return fmt.Errorf("S3 对象键前缀必须使用 / 分隔路径")
	}
	for part := range strings.SplitSeq(prefix, "/") {
		if part == "." || part == ".." {
			return fmt.Errorf("S3 对象键前缀不能包含 . 或 .. 路径段")
		}
	}
	if prefix != "" {
		prefix += "/"
	}
	if len(prefix) >= 1024 || !utf8.ValidString(prefix) {
		return fmt.Errorf("S3 对象键前缀过长或包含无效字符")
	}
	settings["source"], settings["bucket"], settings["region"], settings["prefix"] = source, bucket, region, prefix
	result.Detail = fmt.Sprintf("%s → s3://%s/%s · %s", source, bucket, prefix, region)
	if credential.Host != "" {
		result.Detail += " · " + credential.Host
	}
	return nil
}

// uploadS3Files 将工作目录中匹配的文件上传到 S3，按对象键前缀加文件相对路径生成对象键。
// 上传前检查所有对象键。指定自定义端点时启用路径式访问，上传后逐项写入日志。
func uploadS3Files(ctx context.Context, dir string, settings map[string]string, item Credential, secret credentialSecret, output *logWriter) error {
	local, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer local.Close()
	names, err := matchingUploadFiles(ctx, local, settings["source"])
	if err != nil {
		return err
	}
	bucket, prefix := settings["bucket"], settings["prefix"]
	for _, name := range names {
		if len(prefix)+len(name) > 1024 || !utf8.ValidString(name) {
			return fmt.Errorf("S3 对象键过长或包含无效字符：%s", name)
		}
	}
	options := s3.Options{
		Region: settings["region"],
		Credentials: aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
			return aws.Credentials{
				AccessKeyID:     item.Username,
				SecretAccessKey: secret.Secret,
				SessionToken:    secret.SessionToken,
			}, nil
		}),
		HTTPClient: &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
	if item.Host != "" {
		options.BaseEndpoint = aws.String(item.Host)
		options.UsePathStyle = true
	}
	uploader := transfermanager.New(s3.New(options), func(options *transfermanager.Options) {
		options.FailTimeout = 10 * time.Second
		if item.Host != "" {
			// Some compatible endpoints do not implement AWS's optional checksum extensions.
			options.RequestChecksumCalculation = aws.RequestChecksumCalculationWhenRequired
		}
	})
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		file, err := openUploadFile(local, name)
		if err != nil {
			return err
		}
		key := prefix + name
		input := &transfermanager.UploadObjectInput{
			Bucket: aws.String(bucket),
			Key:    aws.String(key),
			Body:   file,
		}
		if contentType := mime.TypeByExtension(path.Ext(name)); contentType != "" {
			input.ContentType = aws.String(contentType)
		}
		_, err = uploader.UploadObject(ctx, input)
		file.Close()
		target := "s3://" + bucket + "/" + key
		if err != nil {
			var response *smithyhttp.ResponseError
			if errors.As(err, &response) {
				// A server's error body may contain signed request details.
				return fmt.Errorf("上传 %s 到 %s 失败，S3 返回 HTTP %d", name, target, response.HTTPStatusCode())
			}
			return fmt.Errorf("上传 %s 到 %s: %w", name, target, err)
		}
		output.Note("%s → %s", name, target)
		if err := output.Err(); err != nil {
			return err
		}
	}
	return nil
}
