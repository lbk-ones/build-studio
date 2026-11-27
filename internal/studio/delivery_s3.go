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

func planS3Upload(result *PlannedStep, credential Credential) error {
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
			return aws.Credentials{AccessKeyID: item.Username, SecretAccessKey: secret.Secret, SessionToken: secret.SessionToken}, nil
		}),
		HTTPClient: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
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
		input := &transfermanager.UploadObjectInput{Bucket: aws.String(bucket), Key: aws.String(key), Body: file}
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
