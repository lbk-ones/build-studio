package studio

import (
	"testing"
	"testing/fstest"

	p "build-studio/pkg/agentprotocol"
	"github.com/klauspost/compress/zstd"
)

func compressedAgent(t *testing.T, data []byte) []byte {
	t.Helper()
	encoder, err := zstd.NewWriter(nil, zstd.WithEncoderConcurrency(1))
	if err != nil {
		t.Fatal(err)
	}
	defer encoder.Close()
	return encoder.EncodeAll(data, nil)
}

func TestBundledAgentCompression(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		target := deployHost{arch: arch}
		data := compressedAgent(t, []byte(arch))
		bundle := fstest.MapFS{"agentbin/buildstudio-agent-linux-" + arch + ".zst": {Data: data}}
		raw, err := target.program(bundle)
		if err != nil || string(raw) != arch {
			t.Fatalf("unpack %s: %v", arch, err)
		}
		data[len(data)-1] ^= 1
		if _, err := target.program(bundle); err == nil {
			t.Fatal("accepted corrupt agent")
		}
	}
}

func TestAgentVersionStatus(t *testing.T) {
	for _, tc := range []struct{ remote, bundle, want string }{
		{"v1.9.12", "1.10.0", "available"},
		{"1.0.0-rc.2", "1.0.0-rc.10", "available"},
		{"1.0.0-rc.10", "v1.0.0", "available"},
		{"v1.0.0+dev", "1.0.0+release", "current"},
		{"0.1.0", "v0.1.0", "current"},
		{"1.0.0", "1.0.0-rc.1", "ahead"},
		{"2.0.0", "1.9.99", "ahead"},
		{"dev", "1.0.1", "unknown"},
		{"", "1.0.1", "unknown"},
		{"1.0.0", "dev", "unknown"},
		{"1.0.0", "", "unbundled"},
	} {
		node := AgentNode{Version: tc.remote, Capabilities: p.Capabilities{Platform: p.Platform{OS: "linux", Arch: "arm64"}}}
		if got := agentVersionStatus(node, tc.bundle); got != tc.want {
			t.Errorf("remote=%q bundle=%q: got %s want %s", tc.remote, tc.bundle, got, tc.want)
		}
	}
}

func TestAgentVersionListAndBatchGuard(t *testing.T) {
	programs := fstest.MapFS{
		"agentbin/buildstudio-agent-linux-amd64.zst":   {Data: compressedAgent(t, []byte("amd64"))},
		"agentbin/buildstudio-agent-linux-arm64.zst":   {Data: compressedAgent(t, []byte("arm64"))},
		"agentbin/buildstudio-agent-linux-version.txt": {Data: []byte("1.2.3\r\n")},
	}
	var nodes []AgentNode
	for _, platform := range []p.Platform{{OS: "linux", Arch: "amd64"}, {OS: "linux", Arch: "arm64"}, {OS: "linux", Arch: "386"}, {OS: "windows", Arch: "amd64"}, {}} {
		nodes = append(nodes, AgentNode{ID: p.ID(), Management: agentEnabled, Address: "https://builder.example.com:18765", Version: "1.0.0", Capabilities: p.Capabilities{Platform: platform}})
	}
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := writeAgentNode(s.db, nodes[0]); err != nil {
		t.Fatal(err)
	}
	DescribeAgentVersions(nodes, programs)
	for i, want := range []string{"available", "available", "unsupported", "unsupported", "unknown"} {
		if nodes[i].BundledVersion != "1.2.3" || nodes[i].VersionStatus != want {
			t.Errorf("agent %d: %+v", i, nodes[i])
		}
	}
	node := nodes[0]
	if err := s.checkAgentIdle(node, "1.0.0", "1.2.3"); err != nil {
		t.Fatal(err)
	}
	if err := s.checkAgentIdle(node, "1.0.0", "1.0.0"); err != nil {
		t.Fatal("explicit reinstall", err)
	}
	for _, pair := range [][2]string{{"0.1.0", "1.2.3"}, {"1.0.0", "0.9.9"}, {"1.0.0", "dev"}, {"1.0.0", ""}} {
		if err := s.checkAgentIdle(node, pair[0], pair[1]); err == nil {
			t.Fatalf("accepted changed or unsafe versions %v", pair)
		}
	}
	delete(programs, "agentbin/buildstudio-agent-linux-arm64.zst")
	DescribeAgentVersions(nodes, programs)
	if nodes[0].BundledVersion != "" || nodes[0].VersionStatus != "unbundled" {
		t.Fatal("incomplete bundle still shown as available")
	}
}
