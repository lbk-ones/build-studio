package dbworker

import (
	"archive/zip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A future class-file header must trigger a useful diagnostic before Java
// attempts to link a Hive driver. No Hive installation or network is needed.
func TestHiveDriverRuntime(t *testing.T) {
	if _, err := exec.LookPath("javac"); err != nil {
		t.Skip("JDK 17+ not installed")
	}
	dir := t.TempDir()
	jar := filepath.Join(dir, "test-hive-runtime.jar")
	file, err := os.Create(jar)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	z := zip.NewWriter(file)
	class, err := z.Create("org/apache/hive/jdbc/HiveDriver.class")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = class.Write([]byte{0xca, 0xfe, 0xba, 0xbe, 0, 0, 0, 100}); err != nil {
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	if err = file.Close(); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Engine: "hive", Class: "org.apache.hive.jdbc.HiveDriver", Jars: []string{jar}, CacheDir: dir, URL: "jdbc:hive2://invalid.invalid:10000/default"}
	session, _, err := Open(t.Context(), cfg)
	if session != nil {
		session.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "JDK 56") || !strings.Contains(err.Error(), "Hive JDBC 4.1.0") {
		t.Fatalf("expected a class-version warning with a compatible alternative, got %v", err)
	}
}
