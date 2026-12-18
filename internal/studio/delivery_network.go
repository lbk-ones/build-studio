package studio

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/smtp"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/jlaffaye/ftp"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// scopedConn 将网络连接与步骤上下文的取消回调关联。
type scopedConn struct {
	net.Conn
	stop func() bool
}

// Close 停止等待上下文取消的回调，再关闭底层连接。
func (c *scopedConn) Close() error {
	c.stop()
	return c.Conn.Close()
}

// dialStep 按步骤上下文建立连接并应用其截止时间。步骤取消时主动关闭连接，解除阻塞的网络读写。
func dialStep(ctx context.Context, network, address string) (net.Conn, error) {
	return dialStepBefore(ctx, network, address, time.Time{})
}

func dialStepBefore(ctx context.Context, network, address string, deadline time.Time) (net.Conn, error) {
	dialer := net.Dialer{
		Timeout:  15 * time.Second,
		Deadline: deadline,
	}
	conn, err := dialer.DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	return &scopedConn{
		Conn: conn,
		stop: context.AfterFunc(ctx, func() { _ = conn.Close() }),
	}, nil
}

// connectSSH 使用保存的密码或私钥建立 SSH 连接，并按已配置的指纹或本机 known_hosts 验证服务器。
// 握手受十五秒上限和步骤截止时间共同约束，握手后恢复步骤的连接截止时间。
func connectSSH(ctx context.Context, item Credential, secret credentialSecret) (*ssh.Client, error) {
	verify, err := sshHostVerifier(item)
	if err != nil {
		return nil, fmt.Errorf("请在 SSH 凭证中填写主机指纹，或配置本机 known_hosts")
	}
	return dialSSH(ctx, item, secret, verify)
}

type sshHostKeyMismatch struct {
	keyType     string
	fingerprint string
}

func (e *sshHostKeyMismatch) Error() string {
	return fmt.Sprintf("SSH 主机指纹与凭证不匹配（%s %s）", e.keyType, e.fingerprint)
}

// RSA 的多种签名算法共用同一把公钥，重试时应一并排除。
func (e *sshHostKeyMismatch) matchesAlgorithm(algo string) bool {
	switch algo {
	case ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSASHA512:
		return e.keyType == ssh.KeyAlgoRSA
	case ssh.CertAlgoRSASHA256v01, ssh.CertAlgoRSASHA512v01:
		return e.keyType == ssh.CertAlgoRSAv01
	}
	return algo == e.keyType
}

func sshHostVerifier(item Credential) (ssh.HostKeyCallback, error) {
	if item.HostKey != "" {
		return func(_ string, _ net.Addr, serverKey ssh.PublicKey) error {
			if current := ssh.FingerprintSHA256(serverKey); current != item.HostKey {
				return &sshHostKeyMismatch{keyType: serverKey.Type(), fingerprint: current}
			}
			return nil
		}, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return knownhosts.New(filepath.Join(home, ".ssh", "known_hosts"))
}

func dialSSH(ctx context.Context, item Credential, secret credentialSecret, verify ssh.HostKeyCallback) (*ssh.Client, error) {
	_, address, err := endpoint(item.Host, "22")
	if err != nil {
		return nil, err
	}
	auth := ssh.Password(secret.Secret)
	if item.Auth == "key" {
		signer, err := parseSSHKey(secret.Secret, secret.Passphrase)
		if err != nil {
			return nil, err
		}
		auth = ssh.PublicKeys(signer)
	}
	handshake := time.Now().Add(15 * time.Second)
	if deadline, ok := ctx.Deadline(); ok && deadline.Before(handshake) {
		handshake = deadline
	}
	config := ssh.ClientConfig{
		User:            item.Username,
		Auth:            []ssh.AuthMethod{auth},
		HostKeyCallback: verify,
	}
	// 指纹不含密钥类型。首次沿用默认协商，仅在凭证指纹不匹配时排除已试过的
	// 主机密钥重新握手。每次都在发送登录凭证前校验同一个指纹。
	var received []string
	for {
		client, err := sshHandshake(ctx, address, handshake, config)
		if err == nil {
			return client, nil
		}
		mismatch, ok := errors.AsType[*sshHostKeyMismatch](err)
		if !ok {
			negotiation, ok := errors.AsType[*ssh.AlgorithmNegotiationError](err)
			if len(received) > 0 && ok && negotiation.What == "host key" {
				break // 服务器没有其他可协商的主机密钥。
			}
			return nil, err
		}
		received = append(received, mismatch.keyType+" "+mismatch.fingerprint)
		algorithms := config.HostKeyAlgorithms
		if algorithms == nil {
			algorithms = ssh.SupportedAlgorithms().HostKeys
			// 凭证页的指纹示例使用 Ed25519，重试时优先协商它。
			if i := slices.Index(algorithms, ssh.KeyAlgoED25519); i > 0 {
				copy(algorithms[1:], algorithms[:i])
				algorithms[0] = ssh.KeyAlgoED25519
			}
		}
		remaining := slices.DeleteFunc(algorithms, mismatch.matchesAlgorithm)
		if len(remaining) == 0 || len(remaining) == len(config.HostKeyAlgorithms) {
			break
		}
		config.HostKeyAlgorithms = remaining
	}
	return nil, fmt.Errorf("SSH 主机指纹与凭证不匹配。请通过服务器控制台核对主机、端口和主机公钥。收到的指纹为 %s", strings.Join(received, "、"))
}

func sshHandshake(ctx context.Context, address string, deadline time.Time, config ssh.ClientConfig) (*ssh.Client, error) {
	conn, err := dialStepBefore(ctx, "tcp", address, deadline)
	if err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(deadline)
	client, channels, requests, err := ssh.NewClientConn(conn, address, &config)
	if err != nil {
		conn.Close()
		return nil, err
	}
	stepDeadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(stepDeadline)
	return ssh.NewClient(client, channels, requests), nil
}

// runSSH 在经验证的 SSH 连接中执行远程命令，将标准输出和标准错误写入同一目标。
// 返回远程会话的结果，执行引擎可以从退出错误读取远程退出码。
func runSSH(ctx context.Context, script string, item Credential, secret credentialSecret, output io.Writer) error {
	client, err := connectSSH(ctx, item, secret)
	if err != nil {
		return err
	}
	defer client.Close()
	session, err := client.NewSession()
	if err != nil {
		return err
	}
	defer session.Close()
	session.Stdout, session.Stderr = output, output
	return session.Run(script)
}

// uploadFiles 使用 SFTP、FTP 或 FTPS 上传匹配文件，并保留文件相对于工作目录的路径。
// 每个文件先写入远端临时路径，上传完成后改名发布，出错时尝试删除临时文件。
func uploadFiles(ctx context.Context, dir string, settings map[string]string, item Credential, secret credentialSecret, output *logWriter) error {
	local, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer local.Close()
	names, err := matchingUploadFiles(ctx, local, settings["source"])
	if err != nil {
		return err
	}
	var store func(string, io.Reader) error
	var mkdir, remove func(string) error
	var rename func(string, string) error
	remote := settings["directory"]
	if settings["protocol"] == "sftp" {
		sshClient, err := connectSSH(ctx, item, secret)
		if err != nil {
			return err
		}
		defer sshClient.Close()
		client, err := sftp.NewClient(sshClient)
		if err != nil {
			return err
		}
		defer client.Close()
		mkdir, remove, rename = client.MkdirAll, client.Remove, client.Rename
		if _, ok := client.HasExtension("posix-rename@openssh.com"); ok {
			rename = client.PosixRename
		}
		store = func(name string, input io.Reader) error {
			file, err := client.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY)
			if err != nil {
				return err
			}
			_, err = io.Copy(file, input)
			closeErr := file.Close()
			if err != nil {
				return err
			}
			return closeErr
		}
	} else {
		client, err := connectFTP(ctx, settings["protocol"], item, secret)
		if err != nil {
			return err
		}
		defer client.Quit()
		if !path.IsAbs(remote) {
			cwd, err := client.CurrentDir()
			if err != nil {
				return err
			}
			remote = path.Join(cwd, remote)
		}
		mkdir = func(name string) error {
			for prefix, parts := "/", strings.Split(strings.TrimPrefix(path.Clean(name), "/"), "/"); len(parts) > 0; parts = parts[1:] {
				prefix = path.Join(prefix, parts[0])
				if err := client.ChangeDir(prefix); err != nil {
					if err := client.MakeDir(prefix); err != nil {
						return err
					}
				}
			}
			return nil
		}
		store, rename, remove = client.Stor, client.Rename, client.Delete
	}
	for _, name := range names {
		if err := ctx.Err(); err != nil {
			return err
		}
		target := path.Join(remote, name)
		if err := mkdir(path.Dir(target)); err != nil {
			return fmt.Errorf("创建远程目录 %s: %w", path.Dir(target), err)
		}
		tmp := target + ".build-studio-" + id()
		input, err := openUploadFile(local, name)
		if err != nil {
			return err
		}
		err = store(tmp, &contextReader{
			ctx:    ctx,
			reader: input,
		})
		input.Close()
		if err == nil {
			err = rename(tmp, target)
		}
		if err != nil {
			_ = remove(tmp)
			return fmt.Errorf("上传 %s: %w", name, err)
		}
		output.Note("%s → %s", name, target)
	}
	return nil
}

// connectFTP 建立 FTP 或显式 TLS 的 FTPS 会话，并使用选定凭证登录。
// 数据连接使用控制连接的对端地址及服务器提供的端口，所有连接都受步骤上下文约束。
func connectFTP(ctx context.Context, protocol string, item Credential, secret credentialSecret) (*ftp.ServerConn, error) {
	host, address, err := endpoint(item.Host, "21")
	if err != nil {
		return nil, err
	}
	tlsConfig := &tls.Config{
		ServerName: host,
		MinVersion: tls.VersionTLS12,
	}
	var dataHost string
	options := []ftp.DialOption{ftp.DialWithContext(ctx), ftp.DialWithDialFunc(func(network, target string) (net.Conn, error) {
		if dataHost == "" {
			conn, err := dialStep(ctx, network, target)
			if err != nil {
				return nil, err
			}
			dataHost, _, _ = net.SplitHostPort(conn.RemoteAddr().String())
			return conn, nil
		}
		_, port, err := net.SplitHostPort(target)
		if err != nil {
			return nil, err
		}
		conn, err := dialStep(ctx, network, net.JoinHostPort(dataHost, port))
		if err != nil {
			return nil, err
		}
		if protocol == "ftps" {
			return tls.Client(conn, tlsConfig), nil
		}
		return conn, nil
	})}
	if protocol == "ftps" {
		options = append(options, ftp.DialWithExplicitTLS(tlsConfig))
	}
	client, err := ftp.Dial(address, options...)
	if err != nil {
		return nil, err
	}
	if err := client.Login(item.Username, secret.Secret); err != nil {
		_ = client.Quit()
		return nil, fmt.Errorf("FTP 登录失败，请检查凭证和服务器设置")
	}
	return client, nil
}

// sendMail 通过隐式 TLS 或 STARTTLS 建立 SMTP 会话并发送文本通知。
// 服务器成功处理邮件正文后视为已发送，最后尝试结束 SMTP 会话。
func sendMail(ctx context.Context, settings map[string]string, item Credential, secret credentialSecret) error {
	from, recipients, err := mailAddresses(settings)
	if err != nil {
		return err
	}
	implicit := settings["smtpMode"] == "tls"
	port := "587"
	if implicit {
		port = "465"
	}
	host, address, err := endpoint(item.Host, port)
	if err != nil {
		return err
	}
	conn, err := dialStep(ctx, "tcp", address)
	if err != nil {
		return err
	}
	defer conn.Close()
	tlsConfig := &tls.Config{
		ServerName: host,
		MinVersion: tls.VersionTLS12,
	}
	if implicit {
		conn = tls.Client(conn, tlsConfig)
	}
	client, err := smtp.NewClient(conn, host)
	if err != nil {
		return err
	}
	defer client.Close()
	if !implicit {
		if err := client.StartTLS(tlsConfig); err != nil {
			return fmt.Errorf("SMTP STARTTLS 失败: %w", err)
		}
	}
	if err := client.Auth(smtp.PlainAuth("", item.Username, secret.Secret, host)); err != nil {
		return fmt.Errorf("SMTP 认证失败，请检查凭证和服务器设置")
	}
	if err := client.Mail(from); err != nil {
		return err
	}
	names := make([]string, 0, len(recipients))
	for _, recipient := range recipients {
		if err := client.Rcpt(recipient.Address); err != nil {
			return err
		}
		names = append(names, recipient.String())
	}
	data, err := client.Data()
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(data, "From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n",
		from, strings.Join(names, ", "), mime.QEncoding.Encode("UTF-8", settings["title"])); err != nil {
		return err
	}
	body := quotedprintable.NewWriter(data)
	if _, err := io.WriteString(body, settings["message"]); err != nil {
		return err
	}
	if err := body.Close(); err != nil {
		return err
	}
	if err := data.Close(); err != nil {
		return err
	}
	// The server accepted the message when DATA completed.
	_ = client.Quit()
	return nil
}
