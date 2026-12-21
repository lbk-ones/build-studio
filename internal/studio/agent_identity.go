package studio

import (
	"context"
	"crypto/tls"
	"crypto/x509"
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
	return s.loadControllerIdentity(id, provision, false)
}

func (s *Studio) loadControllerIdentity(id string, provision, recoverPending bool) (string, tls.Certificate, error) {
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
			leaf, err := agentwire.ParseControllerCertificate(id, certificate)
			if err == nil {
				identity.Leaf = leaf
				return nil
			}
			if recoverPending && errors.Is(err, agentwire.ErrControllerCertificateExpired) {
				identity.Leaf, err = agentwire.ControllerBinding(id, certificate)
				return err
			}
			if !provision || !errors.Is(err, agentwire.ErrControllerCertificateExpired) {
				return fmt.Errorf("请在编辑节点中复制客户端证书并更新 Agent 配置: %w", err)
			}
			// 手动导出已过期的本机身份也沿用原密钥，保留 SSH 在线恢复能力。
			identity, err = agentwire.RenewCertificate(identity, x509.ExtKeyUsageClientAuth)
			if err != nil {
				return err
			}
			certificate = agentwire.CertificatePEM(identity.Leaf)
			if _, err = tx.Exec("UPDATE agent_controller_identity SET certificate=? WHERE agent_id=?", certificate, id); err != nil {
				return err
			}
			_, err = tx.Exec("DELETE FROM agent_controller_renewal WHERE agent_id=?", id)
			return err
		}
		if !provision {
			return errors.New("本机尚未登记客户端证书，请通过 SSH 一键更新 Agent 自动登记，或在编辑节点中复制证书配置")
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
