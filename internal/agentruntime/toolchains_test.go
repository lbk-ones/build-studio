package agentruntime

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"build-studio/internal/agentwire"
	p "build-studio/pkg/agentprotocol"
)

func TestResolveManagedToolAndBundledCommand(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	agent := &Runtime{root: t.TempDir()}
	ref := p.ToolRef{Name: "node", Version: "24.1.0"}
	dir := filepath.Join(agent.root, "toolchains", ref.Name, ref.Version)
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	node, npm := "bin/node", "bin/npm"
	if runtime.GOOS == "windows" {
		node, npm = "bin/node.exe", "bin/npm.cmd"
	}
	for _, filename := range []string{node, npm} {
		if err := os.WriteFile(filepath.Join(dir, filename), []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := agentwire.WriteJSON(filepath.Join(dir, ".buildstudio-tool.json"), installedTool{ToolRef: ref, Executable: node}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, filename string }{{"node", node}, {"npm", npm}} {
		path, env, err := agent.resolveTool(tc.name, "", "", nil)
		wantPath := filepath.Join(dir, tc.filename)
		wantEnv := "PATH=" + filepath.Dir(wantPath) + string(os.PathListSeparator) + os.Getenv("PATH")
		if err != nil || path != wantPath || !slices.Contains(env, wantEnv) {
			t.Fatalf("%s resolved to %q, %v, %v", tc.name, path, env, err)
		}
	}
}
