package agentwire

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestBundleSourceRules(t *testing.T) {
	root := t.TempDir()
	for name, data := range map[string]string{
		".git/config": "credential", ".gitignore": "# rules\n/private\n*.log\ncache/\n**/tmp/*.bin\n",
		"private": "", "src/private": "", "src/.gitignore": "!keep.log\n/secret\n",
		"src/keep.log": "", "src/delete.log": "", "src/secret": "", "src/cache/test": "",
		"src/tmp/a.bin": "", "src/tmp/keep.txt": "", "src/.env": "", "extra.txt": "",
	} {
		file := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var nested bytes.Buffer
	if err := BundleSource(t.Context(), root, filepath.Join(root, "src"), &nested, false, "/private"); err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(nested.Bytes()), int64(nested.Len()))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range z.File {
		if file.Name == "private" || file.Name == "delete.log" || file.Name == "secret" {
			t.Errorf("subdirectory leaked excluded file %s", file.Name)
		}
	}
	if ValidateExcludes("[broken") == nil {
		t.Fatal("invalid exclusion accepted")
	}
	for _, include := range []bool{false, true} {
		var data bytes.Buffer
		if err := BundleSource(t.Context(), root, root, &data, include, ".env\n/extra.txt"); err != nil {
			t.Fatal(err)
		}
		z, err := zip.NewReader(bytes.NewReader(data.Bytes()), int64(data.Len()))
		if err != nil {
			t.Fatal(err)
		}
		files := map[string]bool{}
		for _, file := range z.File {
			files[file.Name] = true
		}
		for name, want := range map[string]bool{
			".git/config": false, "private": include, "src/private": true, "src/keep.log": true,
			"src/delete.log": include, "src/secret": include, "src/cache/test": include,
			"src/tmp/a.bin": include, "src/tmp/keep.txt": true, "src/.env": false, "extra.txt": false,
		} {
			if files[name] != want {
				t.Errorf("includeIgnored=%v, %s present=%v", include, name, files[name])
			}
		}
	}
}
