package agentruntime

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
)

const ConfigLimit = 1 << 20

// 只替换证书和待登记列表，保留其他字段（包括未识别字段）的原始 JSON 值。
func (cfg Config) MergeCertificates(data []byte) ([]byte, error) {
	seen := make(map[string]bool)
	decoder := json.NewDecoder(bytes.NewReader(data))
	if start, err := decoder.Token(); err != nil || start != json.Delim('{') {
		return nil, errors.New("远端 agent.json 格式无效")
	}
	offset := decoder.InputOffset()
	out := append([]byte(nil), data[:offset]...)
	first := true
	for decoder.More() {
		token, err := decoder.Token()
		name, ok := token.(string)
		if err != nil || !ok || seen[name] ||
			(strings.EqualFold(name, "controllerCertificates") && name != "controllerCertificates") ||
			(strings.EqualFold(name, "pendingControllerIds") && name != "pendingControllerIds") {
			return nil, errors.New("远端 agent.json 存在重复或不规范的配置字段，已停止操作")
		}
		var raw json.RawMessage
		if err := decoder.Decode(&raw); err != nil {
			return nil, errors.New("读取远端 agent.json 字段失败")
		}
		seen[name] = true
		field := data[offset:decoder.InputOffset()]
		offset = decoder.InputOffset()
		if name == "controllerCertificates" || name == "pendingControllerIds" {
			continue
		}
		// 若原来的首项是证书字段，后面首个保留项之前会多一个逗号。
		if first {
			if comma := bytes.IndexByte(field, ','); comma >= 0 && len(bytes.TrimSpace(field[:comma])) == 0 {
				field = field[comma+1:]
			}
			first = false
		}
		out = append(out, field...)
	}
	certs, _ := json.MarshalIndent(cfg.ControllerCertificates, "  ", "  ")
	out = append(out, ",\n  \"controllerCertificates\": "...)
	out = append(out, certs...)
	if len(cfg.PendingControllerIDs) > 0 {
		pending, _ := json.Marshal(cfg.PendingControllerIDs)
		out = append(out, ",\n  \"pendingControllerIds\": "...)
		out = append(out, pending...)
	}
	out = append(out, data[offset:]...)
	if len(out) > ConfigLimit || !json.Valid(out) {
		clear(out)
		return nil, errors.New("合并后的 agent.json 无效或超过 1 MiB，已停止操作")
	}
	return out, nil
}
