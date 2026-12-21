package studio

import (
	"context"
	"crypto/subtle"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"path"
	"slices"
	"time"

	"build-studio/internal/agentruntime"
	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
)

type agentConfigUpdate struct {
	data    []byte // nil 表示远端无需改写
	pending int
	enroll  bool // 远端已完成首次迁移，本机只需登记证书
}

// SSH 已验证主机及安装归属。只有远端已有的身份才能补登本机证书。
// 已绑定的证书不可由另一台持有同一 ID 的控制端自动替换。
func (s *Studio) prepareAgentConfig(data []byte, id string, restartOnly, enrollOnly bool) (agentConfigUpdate, error) {
	var update agentConfigUpdate
	var cfg agentruntime.Config
	if !p.ValidID(id) || json.Unmarshal(data, &cfg) != nil {
		return update, errors.New("远端 agent.json 无效或节点 ID 不匹配，已停止操作")
	}
	password, extra := cfg.Controllers[id]
	if (cfg.AgentID != id && !extra) || (cfg.AgentID == id && extra) {
		return update, errors.New("远端 agent.json 中的节点 ID 不匹配或重复，已停止操作")
	}
	if cfg.TLSCertFile == "" || cfg.TLSKeyFile == "" {
		return update, errors.New("请先在远端 agent.json 配置 HTTPS 服务器证书和私钥，已停止操作")
	}
	if _, _, err := net.SplitHostPort(cfg.Listen); err != nil || cfg.MaxConcurrency < 0 || cfg.MaxConcurrency > 64 {
		return update, errors.New("请检查 agent.json 的 listen 和 maxConcurrency，已停止操作")
	}
	if cfg.Shell.Enabled && !cfg.Shell.AllowlistEnabled && cfg.Shell.Directory != "" && !path.IsAbs(cfg.Shell.Directory) {
		return update, errors.New("请将 agent.json 中的 shell.directory 设为绝对路径，已停止操作")
	}

	registered, bound := cfg.ControllerCertificates[id]
	var expired *x509.Certificate
	if bound && !restartOnly {
		if old, err := agentwire.ControllerBinding(id, registered); err == nil && time.Now().After(old.NotAfter) {
			expired = old
			bound = false
			update.enroll = true
		}
	}
	if !bound && slices.Contains(cfg.PendingControllerIDs, id) {
		// 依据服务器上的实际待登记状态判断，离线控制端缓存的版本可能早已过时。
		if err := cfg.ValidateTLS(); err != nil {
			return update, fmt.Errorf("远端 agent.json 待登记配置无效，已停止操作: %w", err)
		}
		update.enroll = true
	}
	if enrollOnly && !bound && !update.enroll {
		return update, errors.New("该 ID 不在运行中 Agent 的待登记列表，请先由一个控制端完成首次一键更新")
	}
	if restartOnly && !bound {
		return update, errors.New("远端 agent.json 尚未登记本机证书，请使用一键更新自动登记")
	}
	if !bound {
		secret, err := s.agentPassword(id)
		if err != nil {
			return update, err
		}
		defer clear(secret)
		if !extra {
			password = cfg.Password // 顶层口令也可完全由服务环境变量提供。
		}
		if (extra || password != "") && subtle.ConstantTimeCompare(secret, []byte(password)) != 1 {
			return update, errors.New("远端 agent.json 的连接口令与本机不符，未登记证书")
		}
		var public string
		if expired != nil {
			// 超过整个续期窗口后，只有 SSH 维护可恢复，过期证书不能直接登录。
			_, local, err := s.loadControllerIdentity(id, false, true)
			if err != nil {
				return update, err
			}
			if local.Leaf.Equal(expired) {
				local, err = s.stagedRenewal(context.Background(), id, local, true)
				if err != nil {
					return update, err
				}
			}
			if !agentwire.ValidRenewal(expired, local.Leaf, x509.ExtKeyUsageClientAuth) {
				return update, errors.New("原控制端私钥与过期证书不一致，已停止操作")
			}
			public = agentwire.CertificatePEM(local.Leaf)
		} else {
			public, err = s.AgentControllerCertificate(id)
			if err != nil {
				return update, err
			}
		}
		if cfg.ControllerCertificates == nil {
			cfg.ControllerCertificates = make(map[string]string)
		}
		cfg.ControllerCertificates[id] = public
	} else {
		_, local, err := s.controllerIdentity(id, false)
		remote, parseErr := agentwire.ParseControllerCertificate(id, registered)
		if err != nil || parseErr != nil || !remote.Equal(local.Leaf) {
			return update, errors.New("远端 agent.json 已为该 ID 绑定其他证书或证书不可用，已停止操作，请核对身份后手动换证")
		}
	}

	// 各控制端仅持有自己的私钥。保留其他身份和口令，明确列出尚不能接入的 ID。
	var pending []string
	if cfg.AgentID != "" {
		if _, ok := cfg.ControllerCertificates[cfg.AgentID]; !ok {
			pending = append(pending, cfg.AgentID)
		}
	}
	for other := range cfg.Controllers {
		if _, ok := cfg.ControllerCertificates[other]; !ok {
			pending = append(pending, other)
		}
	}
	slices.Sort(pending)
	changed := !bound || !slices.Equal(pending, cfg.PendingControllerIDs)
	if !restartOnly && !(enrollOnly && bound) {
		cfg.PendingControllerIDs = pending
	}
	if err := cfg.ValidateTLS(); err != nil {
		return update, fmt.Errorf("远端 agent.json 的双向 TLS 配置无效，已停止操作: %w", err)
	}
	update.pending = len(pending)
	if restartOnly || (enrollOnly && bound) || !changed {
		return update, nil
	}
	updated, err := cfg.MergeCertificates(data)
	if err != nil {
		return update, err
	}
	update.data = updated
	return update, nil
}
