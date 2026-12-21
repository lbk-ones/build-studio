package studio

import (
	"bytes"
	"encoding/json"
	"fmt"
	"testing"

	"build-studio/internal/agentruntime"
	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
)

func TestAgentUpdateConfig(t *testing.T) {
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	id, primary := p.ID(), p.ID()
	_, err = s.AddAgent(AgentNodeRequest{ID: id, Name: "legacy", Address: "https://localhost:18765", Password: "second", MaxConcurrency: 1})
	if err != nil {
		t.Fatal(err)
	}
	original := []byte(fmt.Sprintf(`{
 "controllerCertificates": {},
 "agentId":"%s", "password":"first",
 "controllers":{"%s":"second"},
 "unknown" : { "port": 9007199254740993, "value":"<x>&" },
 "listen":"0.0.0.0:18765","tlsCertFile":"server.crt","tlsKeyFile":"server.key"
}`, primary, id))
	if _, err := s.prepareAgentConfig(original, id, true, false); err == nil {
		t.Fatal("restart accepted missing binding")
	}
	if _, err := s.prepareAgentConfig(original, id, false, true); err == nil {
		t.Fatal("enroll-only accepted an unmigrated agent")
	}
	if _, err := s.prepareAgentConfig(original, p.ID(), false, false); err == nil {
		t.Fatal("unregistered controller accepted")
	}
	if _, err := s.prepareAgentConfig(bytes.Replace(original, []byte("second"), []byte("wrong"), 1), id, false, false); err == nil {
		t.Fatal("wrong password accepted")
	}
	if _, _, err := s.controllerIdentity(id, false); err == nil {
		t.Fatal("failed checks provisioned a key")
	}
	update, err := s.prepareAgentConfig(original, id, false, false)
	if err != nil {
		t.Fatal(err)
	}
	var cfg agentruntime.Config
	if update.enroll || json.Unmarshal(update.data, &cfg) != nil || cfg.ValidateTLS() != nil || update.pending != 1 ||
		len(cfg.PendingControllerIDs) != 1 || cfg.PendingControllerIDs[0] != primary || cfg.ControllerCertificates[id] == "" ||
		!bytes.Contains(update.data, []byte(`"unknown" : { "port": 9007199254740993, "value":"<x>&" }`)) {
		t.Fatal("lost legacy values or failed to keep primary pending")
	}
	for _, restart := range []bool{true, false} {
		next, err := s.prepareAgentConfig(update.data, id, restart, false)
		if err != nil || next.data != nil || next.enroll {
			t.Fatalf("repeated maintenance attempted to rewrite config: %v", err)
		}
	}
	other, _, err := agentwire.GenerateControllerCertificate(id)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ControllerCertificates[id] = other
	conflict, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.prepareAgentConfig(conflict, id, false, true); err == nil {
		t.Fatal("conflicting valid pin was replaced")
	}
	if testClientCertificate(t, s, id) == other {
		t.Fatal("local identity changed")
	}
}
