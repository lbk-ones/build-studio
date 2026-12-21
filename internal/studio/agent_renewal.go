package studio

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"log"
	"time"

	"build-studio/internal/agentwire"
	"github.com/gogf/gf/v2/database/gdb"
)

// 只在原身份有效且确实需要续期时签发。先持久化公钥证书，避免 Agent 已经提交、
// 桌面端在响应到达前退出后无法再次握手。原私钥一直留在本机密钥库中。
func (s *Studio) stagedRenewal(ctx context.Context, id string, old tls.Certificate, create bool) (tls.Certificate, error) {
	var next tls.Certificate
	err := s.db.Transaction(ctx, func(_ context.Context, tx gdb.TX) error {
		current, err := tx.Model("agent_controller_identity").Where("agent_id", id).Value("certificate")
		if err != nil {
			return err
		}
		if current.String() != agentwire.CertificatePEM(old.Leaf) {
			return errors.New("本机控制端身份已改变")
		}
		row, err := tx.Model("agent_controller_renewal").Where("agent_id", id).One()
		if err != nil {
			return err
		}
		if !row.IsEmpty() {
			leaf, err := agentwire.ParseControllerCertificate(id, row["certificate"].String())
			if err != nil || !agentwire.ValidRenewal(old.Leaf, leaf, x509.ExtKeyUsageClientAuth) {
				return errors.New("待确认的客户端续期证书无效")
			}
			next = tls.Certificate{Certificate: [][]byte{leaf.Raw}, Leaf: leaf, PrivateKey: old.PrivateKey}
			return nil
		}
		if !create {
			return nil
		}
		next, err = agentwire.RenewCertificate(old, x509.ExtKeyUsageClientAuth)
		if err != nil {
			return err
		}
		_, err = tx.Exec("INSERT INTO agent_controller_renewal(agent_id,certificate) VALUES(?,?)", id, agentwire.CertificatePEM(next.Leaf))
		return err
	})
	return next, err
}

func (s *Studio) commitRenewal(ctx context.Context, id string, c *agentwire.Client, next tls.Certificate) error {
	old := c.Identity()
	public := agentwire.CertificatePEM(next.Leaf)
	err := s.db.Transaction(ctx, func(_ context.Context, tx gdb.TX) error {
		result, err := tx.Exec("UPDATE agent_controller_identity SET certificate=? WHERE agent_id=? AND certificate=? AND EXISTS (SELECT 1 FROM agent_controller_renewal WHERE agent_id=? AND certificate=?)",
			public, id, agentwire.CertificatePEM(old.Leaf), id, public)
		if err != nil {
			return err
		}
		if n, err := result.RowsAffected(); err != nil || n != 1 {
			return errors.New("本机控制端身份已改变，停止续期")
		}
		_, err = tx.Exec("DELETE FROM agent_controller_renewal WHERE agent_id=?", id)
		return err
	})
	if err == nil {
		c.UseIdentity(next)
	}
	return err
}

func clientDue(c *agentwire.Client) bool {
	leaf := c.Identity().Leaf
	return leaf != nil && time.Until(leaf.NotAfter) <= agentwire.RenewalWindow && agentwire.Renewable(leaf, x509.ExtKeyUsageClientAuth)
}

func (g *agentConnections) recoverRenewal(parent context.Context, id string, c *agentwire.Client) {
	if !clientDue(c) {
		return
	}
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	next, err := g.studio.stagedRenewal(ctx, id, c.Identity(), false)
	if err != nil || next.Leaf == nil {
		return
	}
	// 已收到新证书的 Agent 只信任新绑定。若探测失败，仍尝试原身份。
	if c.ProbeIdentity(ctx, next) == nil {
		if err := g.studio.commitRenewal(ctx, id, c, next); err != nil {
			log.Printf("Agent %s 恢复证书续期失败: %v", id, err)
		}
	}
}

func (g *agentConnections) renewClient(ctx context.Context, id string, c *agentwire.Client) error {
	next, err := g.studio.stagedRenewal(ctx, id, c.Identity(), true)
	if err != nil {
		return err
	}
	if err := c.SyncCertificate(ctx, agentwire.CertificatePEM(next.Leaf)); err != nil {
		// POST 的响应丢失时，必须通过新证书独立验证后才能完成本地切换。
		if c.ProbeIdentity(ctx, next) != nil {
			return err
		}
	}
	return g.studio.commitRenewal(ctx, id, c, next)
}

// WebSocket 可以持续数月。到期窗口内主动进行短 HTTPS 握手，不打断长连接。
func (g *agentConnections) maintainCertificates(parent context.Context, node AgentNode, session *agentSession) {
	c := session.client
	ticker := time.NewTicker(agentwire.RenewalInterval)
	defer ticker.Stop()
	for {
		ctx, cancel := context.WithTimeout(parent, 30*time.Second)
		if clientDue(c) {
			if err := g.renewClient(ctx, node.ID, c); err != nil && parent.Err() == nil {
				log.Printf("Agent %s 客户端证书续期失败，将重试: %v", node.ID, err)
			}
		} else if pin := c.ServerCertificate(); pin != nil && time.Until(pin.NotAfter) <= agentwire.RenewalWindow && agentwire.Renewable(pin, x509.ExtKeyUsageServerAuth) {
			if err := c.SyncCertificate(ctx, ""); err != nil && parent.Err() == nil {
				log.Printf("Agent %s 服务端证书同步失败: %v", node.ID, err)
			}
		}
		if pin := c.ServerCertificate(); pin != nil && node.TLSCertificate != nil && agentwire.CertificatePEM(pin) != node.TLSCertificate.PEM {
			if err := g.saveServerPin(ctx, &node, session, pin); err != nil && parent.Err() == nil {
				log.Printf("Agent %s 保存续期证书失败: %v", node.ID, err)
			}
		}
		cancel()
		select {
		case <-parent.Done():
			return
		case <-ticker.C:
		}
	}
}

func (g *agentConnections) saveServerPin(ctx context.Context, node *AgentNode, session *agentSession, next *x509.Certificate) error {
	original, err := node.TLSCertificate.endpointPin(node.Address, true)
	if err != nil || !agentwire.ValidRenewal(original, next, x509.ExtKeyUsageServerAuth) {
		return errors.New("服务端续期身份不匹配")
	}
	info := agentCertificateInfo(next)
	var binding string
	err = g.studio.db.Transaction(ctx, func(_ context.Context, tx gdb.TX) error {
		current, err := readJSON[AgentNode](tx.Model("agent_node").Where("id", node.ID), "record")
		if err != nil {
			return err
		}
		if current.Management != agentEnabled || current.Address != node.Address || current.TLSCertificate == nil || current.TLSCertificate.PEM != node.TLSCertificate.PEM {
			return errors.New("本机节点绑定已改变")
		}
		before := databaseBinding(current)
		current.TLSCertificate = info
		binding = databaseBinding(current)
		// 数据库密码的加密上下文含完整 PEM。只迁移能用原绑定成功解密的记录。
		rows, err := tx.Model(databaseProfiles).Where("agent_id", node.ID).Where("secret <> ''").All()
		if err != nil {
			return err
		}
		for _, row := range rows {
			var profile DatabaseProfile
			if err := json.Unmarshal(row["record"].Bytes(), &profile); err != nil {
				return err
			}
			password, err := g.studio.decodeDatabaseSecret(profile.passwordKey(before), row["secret"].String())
			if err != nil {
				continue
			}
			secret, err := g.studio.encodeDatabaseSecret(profile.passwordKey(binding), password)
			if err != nil {
				return err
			}
			if _, err := tx.Exec("UPDATE agent_database_profile SET secret=? WHERE id=? AND agent_id=?", secret, row["id"].String(), node.ID); err != nil {
				return err
			}
		}
		return writeAgentNode(tx, current)
	})
	if err == nil {
		node.TLSCertificate = info
		g.mu.Lock()
		session.dbBinding = binding
		g.mu.Unlock()
		g.studio.changed()
	}
	return err
}
