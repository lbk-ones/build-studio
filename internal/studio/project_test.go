package studio

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestProjectOrderPersistsAndNewImportsGoFirst(t *testing.T) {
	root, source := t.TempDir(), t.TempDir()
	s, err := Open(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if s != nil {
			s.Close()
		}
	})
	add := func(name string) Project {
		p, err := s.Import(t.Context(), ImportRequest{Source: "local", Value: source, Name: name})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	checkOrder := func(want ...string) {
		t.Helper()
		list, err := s.Projects()
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, project := range list {
			got = append(got, project.Name)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("project order = %v, want %v", got, want)
		}
	}
	a := add("Alpha")
	b := add("Beta")
	add("Gamma")
	checkOrder("Gamma", "Beta", "Alpha")
	if err := s.MoveProject(t.Context(), a.ID, b.ID, false); err != nil {
		t.Fatal(err)
	}
	checkOrder("Gamma", "Alpha", "Beta")
	a.Name = "Renamed"
	if _, err := s.SaveProject(a); err != nil {
		t.Fatal(err)
	}
	add("New")
	s.Close()
	s, err = Open(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	checkOrder("New", "Gamma", "Renamed", "Beta")
}

func TestImportHTTPGitRepository(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("Git is required for HTTP import")
	}
	repo := t.TempDir()
	const readme = "HTTP Git import\n"
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte(readme), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "--template=", "--initial-branch=main"},
		{"-c", "core.autocrlf=false", "add", "--force", "README.md"},
		{"-c", "user.name=Build Studio Test", "-c", "user.email=build-studio@example.invalid", "commit", "--no-gpg-sign", "-m", "Initial commit"},
		{"update-server-info"},
	} {
		cmd := exec.CommandContext(t.Context(), git, args...)
		cmd.Dir = repo
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", args[0], err, output)
		}
	}

	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, name := range []string{"anonymous", "authenticated"} {
		t.Run(name, func(t *testing.T) {
			const username, password = "test-user", "test-token"
			prefix := "/" + name + ".git/"
			files := http.StripPrefix(prefix, http.FileServer(http.Dir(filepath.Join(repo, ".git"))))
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if name == "authenticated" {
					user, pass, ok := r.BasicAuth()
					if !ok || user != username || pass != password {
						w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
						http.Error(w, "Authentication required", http.StatusUnauthorized)
						return
					}
				}
				files.ServeHTTP(w, r)
			}))
			defer server.Close()

			address := server.URL + strings.TrimSuffix(prefix, "/")
			request := ImportRequest{
				Source: "git",
				Value:  address,
			}
			if name == "authenticated" {
				u, err := url.Parse(address)
				if err != nil {
					t.Fatal(err)
				}
				saveCredential := func(host string) string {
					t.Helper()
					credential, err := s.SaveCredential(CredentialRequest{
						Credential: Credential{
							Name:     "HTTP Git",
							Kind:     "git",
							Host:     host,
							Username: username,
						},
						Secret: password,
					})
					if err != nil {
						t.Fatal(err)
					}
					return credential.ID
				}
				request.CredentialID = saveCredential(u.Hostname())
				if _, err := s.Import(t.Context(), request); err == nil || !strings.Contains(err.Error(), "主机不匹配") {
					t.Fatalf("want a credential port mismatch, got %v", err)
				}
				request.CredentialID = saveCredential(u.Host)
			}

			project, err := s.Import(t.Context(), request)
			if err != nil {
				t.Fatal(err)
			}
			if project.Name != name || project.Remote != address || project.Branch != "main" || project.Commit == "" {
				t.Fatalf("unexpected imported project: %+v", project)
			}
			if _, err := os.Stat(filepath.Join(project.Path, "README.md")); err != nil {
				t.Fatal(err)
			}
			if name == "anonymous" {
				second, err := s.Import(t.Context(), request)
				if err != nil || second.Name != name+"（2）" || second.Remote != address || second.Path == project.Path {
					t.Fatalf("want a numbered project and separate checkout for the same remote, got %+v (%v)", second, err)
				}
			}
			history, err := s.ProjectImportHistory(t.Context())
			want := ProjectImportSource{Source: "git", Value: address}
			wantCount := 1
			if name == "authenticated" {
				wantCount = 2
			}
			if err != nil || len(history) != wantCount || history[0] != want {
				t.Fatalf("want one history entry for %s at the top, got %+v (%v)", address, history, err)
			}
		})
	}
}

func TestValidGitRejectsHTTPUserInfo(t *testing.T) {
	for _, address := range []string{
		"http://user@git.example.com/project.git",
		"http://user:password@git.example.com/project.git",
	} {
		if validGit(address) {
			t.Errorf("accepted an HTTP URL with user info: %s", address)
		}
	}
}

func TestOpenAllowsNamedProjectsInSameDirectory(t *testing.T) {
	root, workspace := t.TempDir(), t.TempDir()
	old, err := Open(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	request := ImportRequest{
		Source: "local",
		Value:  workspace,
		Name:   "First project",
	}
	original, importErr := old.Import(t.Context(), request)
	_, schemaErr := old.db.Exec(t.Context(), `
		DROP TABLE project_import_history;
		DROP TABLE project_pipeline;
		CREATE TABLE project_v4 (id TEXT PRIMARY KEY, path_key TEXT NOT NULL UNIQUE, definition TEXT NOT NULL);
		INSERT INTO project_v4 SELECT id, path_key, definition FROM project;
		DROP TABLE project;
		ALTER TABLE project_v4 RENAME TO project;
		PRAGMA user_version = 4;
	`)
	old.Close()
	if importErr != nil || schemaErr != nil {
		t.Fatalf("seed version 4 database: %v, %v", importErr, schemaErr)
	}
	s, err := Open(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	loaded, err := s.project(original.ID)
	if err != nil || loaded.Name != original.Name || loaded.Path != original.Path {
		t.Fatalf("legacy project was not preserved: %+v (%v)", loaded, err)
	}
	history, err := s.ProjectImportHistory(t.Context())
	if want := []ProjectImportSource{{Source: "local", Value: original.Path}}; err != nil || !slices.Equal(history, want) {
		t.Fatalf("want history seeded from legacy projects, got %+v (%v)", history, err)
	}
	request.Name = "Second project"
	second, err := s.Import(t.Context(), request)
	if err != nil || second.ID == original.ID || second.Path != original.Path {
		t.Fatalf("want another named project in the same directory, got %+v (%v)", second, err)
	}
	numbered, err := s.Import(t.Context(), request)
	if err != nil || numbered.Name != "Second project（2）" || numbered.Path != second.Path {
		t.Fatalf("want a numbered project in the same directory, got %+v (%v)", numbered, err)
	}
	request.Value = t.TempDir()
	next, err := s.Import(t.Context(), request)
	if err != nil || next.Name != "Second project（3）" || next.Path == second.Path {
		t.Fatalf("want the next available project name in a different directory, got %+v (%v)", next, err)
	}
	second.Name = original.Name
	if _, err := s.SaveProject(second); err == nil || !strings.Contains(err.Error(), "此目录下已有同名项目") {
		t.Fatalf("want a duplicate error when renaming a project, got %v", err)
	}
}

func TestImportNumbersLongDuplicateNames(t *testing.T) {
	s, err := Open(t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	request := ImportRequest{Source: "local", Value: t.TempDir(), Name: strings.Repeat("项目", 25)}
	for _, want := range []string{request.Name, strings.Repeat("项目", 23) + "项（2）"} {
		project, err := s.Import(t.Context(), request)
		if err != nil || project.Name != want {
			t.Fatalf("want %q, got %q (%v)", want, project.Name, err)
		}
	}
}

func TestProjectImportHistoryPersistsRecentSources(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	s, err := Open(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { s.Close() }()

	add := func(dir, name string) Project {
		t.Helper()
		project, err := s.Import(ctx, ImportRequest{Source: "local", Value: dir, Name: name})
		if err != nil {
			t.Fatal(err)
		}
		return project
	}
	first := add(t.TempDir(), "First")
	second := add(t.TempDir(), "Second")
	add(first.Path, "Same source")
	if _, err := s.Import(ctx, ImportRequest{Source: "local", Value: filepath.Join(first.Path, "missing")}); err == nil {
		t.Fatal("expected import of a missing directory to fail")
	}
	if err := s.DeleteProject(second.ID); err != nil {
		t.Fatal(err)
	}
	s.Close()
	reopened, err := Open(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	s = reopened
	history, err := s.ProjectImportHistory(ctx)
	want := []ProjectImportSource{{Source: "local", Value: first.Path}, {Source: "local", Value: second.Path}}
	if err != nil || !slices.Equal(history, want) {
		t.Fatalf("want persisted, deduplicated history in reverse import order, got %+v (%v)", history, err)
	}
	add(history[1].Value, "Reimported")
}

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
		{
			"Taskfile only",
			"task",
			map[string]string{"Taskfile.yml": taskfile},
		},
		{
			"Go library with Taskfile",
			"task",
			map[string]string{
				"Taskfile.yaml": taskfile, "go.mod": module, "library.go": "package library\n// package main",
				"vendor/example/app.go": "package main", "library_test.go": "package main",
				"testdata/app/main.go": "package main", "example/go.mod": module, "example/main.go": "package main",
			},
		},
		{
			"Go app with Taskfile",
			"go",
			map[string]string{"Taskfile.yml": taskfile, "go.mod": module, "main.go": "package main"},
		},
		{
			"Go app in cmd",
			"go",
			map[string]string{"Taskfile.yml": taskfile, "go.mod": module, "cmd/app/start.go": "package main"},
		},
		{
			"Go library without Taskfile",
			"go",
			map[string]string{"go.mod": module, "library.go": "package library"},
		},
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
			p, err := s.Import(t.Context(), ImportRequest{
				Source: "local",
				Value:  root,
				Name:   tc.name,
			})
			if err != nil || p.Kind != tc.kind || p.PipelineID != tc.kind {
				t.Fatalf("want kind and pipeline %q, got %q and %q (%v)", tc.kind, p.Kind, p.PipelineID, err)
			}
		})
	}
}
