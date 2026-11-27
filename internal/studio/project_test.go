package studio

import (
	"os"
	"path/filepath"
	"testing"
)

func TestImportSelectsTaskPipeline(t *testing.T) {
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	const module = "module example.com/app\n"
	const taskfile = "version: '3'\ntasks:\n  build:\n    cmds: [echo build]\n"
	for _, tc := range []struct {
		name, kind string
		files      map[string]string
	}{
		{"Taskfile only", "task", map[string]string{"Taskfile.yml": taskfile}},
		{"Go library with Taskfile", "task", map[string]string{
			"Taskfile.yaml": taskfile, "go.mod": module, "library.go": "package library\n// package main",
			"vendor/example/app.go": "package main", "library_test.go": "package main",
			"testdata/app/main.go": "package main", "example/go.mod": module, "example/main.go": "package main",
		}},
		{"Go app with Taskfile", "go", map[string]string{"Taskfile.yml": taskfile, "go.mod": module, "main.go": "package main"}},
		{"Go app in cmd", "go", map[string]string{"Taskfile.yml": taskfile, "go.mod": module, "cmd/app/start.go": "package main"}},
		{"Go library without Taskfile", "go", map[string]string{"go.mod": module, "library.go": "package library"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := filepath.Join(t.TempDir(), "[project]")
			for name, value := range tc.files {
				file := filepath.Join(root, filepath.FromSlash(name))
				if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte(value), 0600); err != nil {
					t.Fatal(err)
				}
			}
			p, err := s.Import(t.Context(), ImportRequest{Source: "local", Value: root, Name: tc.name})
			if err != nil || p.Kind != tc.kind || p.PipelineID != tc.kind {
				t.Fatalf("want kind and pipeline %q, got %q and %q (%v)", tc.kind, p.Kind, p.PipelineID, err)
			}
		})
	}
}
