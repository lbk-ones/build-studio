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

func TestCapabilitiesDetectKubernetesToolsOnPath(t *testing.T) {
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	names := []string{"kubectl", "helm", "kustomize", "kind"}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(bin, name+suffix), nil, 0700); err != nil {
			t.Fatal(err)
		}
	}
	agent := &Runtime{root: t.TempDir()}
	reported := agent.capabilities().Toolchains
	for _, name := range names {
		if !slices.Contains(reported, p.ToolRef{Name: name}) {
			t.Errorf("Agent did not detect %s: %+v", name, reported)
		}
	}
	if err := os.Remove(filepath.Join(bin, "helm"+suffix)); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(agent.capabilities().Toolchains, p.ToolRef{Name: "helm"}) {
		t.Fatal("Agent reported Helm after removing it from PATH")
	}
}

func TestGitFallbackForCommandsAndBuildScripts(t *testing.T) {
	systemBin := t.TempDir()
	t.Setenv("PATH", systemBin)
	agent := &Runtime{root: t.TempDir()}
	ref := p.ToolRef{Name: "git", Version: "2.56.1"}
	managed := filepath.Join(agent.root, "toolchains", ref.Name, ref.Version)
	if err := os.MkdirAll(managed, 0700); err != nil {
		t.Fatal(err)
	}
	git, builder := "git", "builder"
	if runtime.GOOS == "windows" {
		git, builder = "git.exe", "builder.exe"
	}
	for _, path := range []string{filepath.Join(managed, git), filepath.Join(systemBin, builder)} {
		if err := os.WriteFile(path, nil, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := agentwire.WriteJSON(filepath.Join(managed, ".buildstudio-tool.json"), installedTool{ToolRef: ref, Executable: git}); err != nil {
		t.Fatal(err)
	}
	wantEnv := "PATH=" + managed + string(os.PathListSeparator) + systemBin
	for _, name := range []string{"git", "builder"} {
		if _, env, err := agent.resolveTool(name, "", "", nil); err != nil || !slices.Contains(env, wantEnv) {
			t.Fatalf("missing managed Git for %s: %v, %v", name, env, err)
		}
	}
	systemGit := filepath.Join(systemBin, git)
	if err := os.WriteFile(systemGit, nil, 0700); err != nil {
		t.Fatal(err)
	}
	if path, env, err := agent.resolveTool("git", "", "", nil); err != nil || path != systemGit || len(env) != 0 {
		t.Fatalf("did not prefer system Git: %s, %v, %v", path, env, err)
	}
	if _, env, err := agent.resolveTool("builder", "", "", []p.ToolRef{ref}); err != nil || !slices.Contains(env, wantEnv) {
		t.Fatalf("missing pinned Git: %v, %v", env, err)
	}
}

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
	for _, name := range []string{"pnpm", "yarn"} {
		manager := p.ToolRef{Name: name, Version: "1.2.3"}
		root := filepath.Join(agent.root, "toolchains", name, manager.Version)
		if err := os.MkdirAll(root, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, name), []byte("fixture"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := agentwire.WriteJSON(filepath.Join(root, ".buildstudio-tool.json"), installedTool{ToolRef: manager, Executable: name}); err != nil {
			t.Fatal(err)
		}
		for _, requirements := range [][]p.ToolRef{{manager}, {manager, ref}} {
			_, env, err := agent.resolveTool(name, manager.Version, "", requirements)
			sep := string(os.PathListSeparator)
			want := "PATH=" + root + sep + filepath.Join(dir, "bin") + sep + os.Getenv("PATH")
			if err != nil || !slices.Contains(env, want) {
				t.Fatalf("managed Node missing or duplicated for %s: %v, %v", name, env, err)
			}
		}
	}
}
