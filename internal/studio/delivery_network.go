package studio

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"mime"
	"mime/quotedprintable"
	"net"
	"net/smtp"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/jlaffaye/ftp"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

type scopedConn struct {
	net.Conn
	stop func() bool
}

func (c *scopedConn) Close() error {
	c.stop()
	return c.Conn.Close()
}

func dialStep(ctx context.Context, network, address string) (net.Conn, error) {
	dialer := net.Dialer{Timeout: 15 * time.Second}
	conn, err := dialer.DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	return &scopedConn{Conn: conn, stop: context.AfterFunc(ctx, func() { _ = conn.Close() })}, nil
}

func connectSSH(ctx context.Context, item Credential, secret credentialSecret) (*ssh.Client, error) {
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
	var verify ssh.HostKeyCallback
	if item.HostKey != "" {
		verify = func(_ string, _ net.Addr, serverKey ssh.PublicKey) error {
			if ssh.FingerprintSHA256(serverKey) != item.HostKey {
				return fmt.Errorf("SSH 主机指纹与凭证不匹配")
			}
			return nil
		}
	} else {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		verify, err = knownhosts.New(filepath.Join(home, ".ssh", "known_hosts"))
		if err != nil {
			return nil, fmt.Errorf("请在 SSH 凭证中填写主机指纹，或配置本机 known_hosts")
		}
	}
	conn, err := dialStep(ctx, "tcp", address)
	if err != nil {
		return nil, err
	}
	handshake := time.Now().Add(15 * time.Second)
	if deadline, ok := ctx.Deadline(); ok && deadline.Before(handshake) {
		handshake = deadline
	}
	_ = conn.SetDeadline(handshake)
	client, channels, requests, err := ssh.NewClientConn(conn, address, &ssh.ClientConfig{
		User: item.Username, Auth: []ssh.AuthMethod{auth}, HostKeyCallback: verify,
	})
	if err != nil {
		conn.Close()
		return nil, err
	}
	deadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(deadline)
	return ssh.NewClient(client, channels, requests), nil
}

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

func uploadFiles(ctx context.Context, dir string, settings map[string]string, item Credential, secret credentialSecret, output *logWriter) error {
	local, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer local.Close()
	var names []string
	err = doublestar.GlobWalk(local.FS(), settings["source"], func(name string, entry os.DirEntry) error {
		if entry.Type().IsRegular() {
			if strings.ContainsAny(name, "\r\n\\") {
				return fmt.Errorf("上传文件名包含协议不支持的字符")
			}
			names = append(names, name)
		}
		return ctx.Err()
	}, doublestar.WithNoFollow(), doublestar.WithFailOnIOErrors())
	if err != nil {
		return err
	}
	if len(names) == 0 {
		return fmt.Errorf("未找到匹配 %s 的文件", settings["source"])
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
		input, err := local.Open(filepath.FromSlash(name))
		if err != nil {
			return err
		}
		info, err := input.Stat()
		if err != nil || !info.Mode().IsRegular() {
			input.Close()
			return fmt.Errorf("只能上传普通文件：%s", name)
		}
		err = store(tmp, &contextReader{ctx: ctx, reader: input})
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

func connectFTP(ctx context.Context, protocol string, item Credential, secret credentialSecret) (*ftp.ServerConn, error) {
	host, address, err := endpoint(item.Host, "21")
	if err != nil {
		return nil, err
	}
	tlsConfig := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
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
	tlsConfig := &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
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
