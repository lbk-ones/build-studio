package studio

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"

	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
	"github.com/gogf/gf/v2/database/gdb"
)

// AgentControllerCertificate 只导出公钥证书。模板、手动登记和 SSH 部署使用同一份本机身份。
func (s *Studio) AgentControllerCertificate(id string) (string, error) {
	pem, _, err := s.controllerIdentity(id, true)
	return pem, err
}

// 仅在准备配置时签发证书。后台连接不能静默更换已登记的身份。
func (s *Studio) controllerIdentity(id string, provision bool) (string, tls.Certificate, error) {
	var identity tls.Certificate
	var certificate string
	if !p.ValidID(id) {
		return "", identity, errors.New("请输入 32 位小写十六进制节点 ID")
	}
	keyID := "agent-client:" + id
	err := s.db.Transaction(context.Background(), func(_ context.Context, tx gdb.TX) error {
		row, err := tx.Model("agent_controller_identity").Where("agent_id", id).One()
		if err != nil {
			return err
		}
		if !row.IsEmpty() {
			certificate = row["certificate"].String()
			sealed, err := base64.StdEncoding.DecodeString(row["secret"].String())
			if err != nil {
				return err
			}
			key, err := s.openSecret(keyID, sealed)
			if err != nil {
				return fmt.Errorf("无法解密控制端私钥: %w", err)
			}
			defer clear(key)
			identity, err = tls.X509KeyPair([]byte(certificate), key)
			if err != nil {
				return err
			}
			identity.Leaf, err = agentwire.ParseControllerCertificate(id, certificate)
			if err == nil {
				return nil
			}
			if !provision || !errors.Is(err, agentwire.ErrControllerCertificateExpired) {
				return fmt.Errorf("请在编辑节点中复制客户端证书并更新 Agent 配置: %w", err)
			}
		}
		if !provision {
			return errors.New("请在编辑节点中复制客户端证书，更新 Agent 的 controllerCertificates 并保存节点")
		}
		public, private, err := agentwire.GenerateControllerCertificate(id)
		if err != nil {
			return err
		}
		defer clear(private)
		identity, err = tls.X509KeyPair([]byte(public), private)
		if err != nil {
			return err
		}
		sealed, err := s.sealSecret(keyID, private)
		if err != nil {
			return err
		}
		certificate = public
		_, err = tx.Model("agent_controller_identity").Data(gdb.Map{
			"agent_id": id, "certificate": public, "secret": base64.StdEncoding.EncodeToString(sealed),
		}).Save()
		return err
	})
	return certificate, identity, err
}
