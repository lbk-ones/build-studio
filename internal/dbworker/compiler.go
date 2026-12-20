package dbworker

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"embed"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"build-studio/internal/process"
)

//go:embed java/*.java
var sources embed.FS

// Simultaneous first connections should not start one javac per driver.
var compilerSlot = make(chan struct{}, 1)

var javaEnv = JDBCEnvironment()

// JDBCEnvironment returns overrides for javac and JDBC child processes.
// The JVM encodes file paths using the native locale even with file.encoding
// set to UTF-8. A service started with the C locale would lose non-ASCII names.
func JDBCEnvironment() []string {
	env := []string{
		"_JAVA_OPTIONS=", "JAVA_TOOL_OPTIONS=", "JDK_JAVA_OPTIONS=", "JDK_JAVAC_OPTIONS=",
		"CLASSPATH=", "BUILD_STUDIO_AGENT_PASSWORD=",
	}
	if runtime.GOOS == "linux" {
		locale := cmp.Or(os.Getenv("LC_ALL"), os.Getenv("LC_CTYPE"), os.Getenv("LANG"))
		if !strings.Contains(strings.ToLower(strings.ReplaceAll(locale, "-", "")), "utf8") {
			env = append(env, "LC_ALL=C.UTF-8")
		}
	}
	return env
}

func invalidClasspath(s string) bool {
	return strings.ContainsAny(s, "*\r\n"+string(os.PathListSeparator))
}

// Compile with the Agent JDK, with no drivers on javac's class path. Publishing
// atomically means workers in other Agent processes never see partial classes.
func prepare(ctx context.Context, java, root string) (string, string, error) {
	if java == "" {
		java = "java"
	}
	exe, err := exec.LookPath(java)
	if err != nil {
		return "", "", errors.New("Agent 需要 JDK 17 或更高版本")
	}
	exe, err = filepath.Abs(exe)
	if err != nil {
		return "", "", err
	}
	entries, err := sources.ReadDir("java")
	if err != nil {
		return "", "", err
	}
	digest := sha256.New()
	content := make(map[string][]byte)
	for _, e := range entries {
		data, err := sources.ReadFile("java/" + e.Name())
		if err != nil {
			return "", "", err
		}
		content[e.Name()] = data
		digest.Write([]byte(e.Name()))
		digest.Write(data)
	}
	classes := filepath.Join(root, fmt.Sprintf("jdbc17-%x", digest.Sum(nil)[:16]))
	marker := filepath.Join(classes, "AgentJdbc.class")
	if _, err := os.Stat(marker); err == nil {
		return exe, classes, nil
	}
	select {
	case compilerSlot <- struct{}{}:
		defer func() { <-compilerSlot }()
	case <-ctx.Done():
		return "", "", ctx.Err()
	}
	if _, err := os.Stat(marker); err == nil {
		return exe, classes, nil
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		return "", "", err
	}
	stage, err := os.MkdirTemp(root, "javac-")
	if err != nil {
		return "", "", err
	}
	defer os.RemoveAll(stage)
	out := filepath.Join(stage, "out")
	if err := os.Mkdir(out, 0700); err != nil {
		return "", "", err
	}
	javac := filepath.Join(filepath.Dir(exe), "javac"+filepath.Ext(exe))
	if _, err := os.Stat(javac); err != nil {
		javac, err = exec.LookPath("javac")
		if err != nil {
			return "", "", errors.New("Agent 需要 JDK 17+ 的 javac 编译器")
		}
	}
	args := []string{"-J-Xmx128m", "--release", "17", "-encoding", "UTF-8", "-proc:none", "-classpath", out, "-d", out}
	for _, e := range entries {
		if err := os.WriteFile(filepath.Join(stage, e.Name()), content[e.Name()], 0600); err != nil {
			return "", "", err
		}
		args = append(args, e.Name())
	}
	var log bytes.Buffer
	if err := process.Run(ctx, javac, stage, args, javaEnv, nil, &log); err != nil {
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		return "", "", fmt.Errorf("Agent 需要 JDK 17+，编译 JDBC 工作进程失败: %w (%.1600s)", err, log.String())
	}
	if err := os.Rename(out, classes); err != nil {
		if _, check := os.Stat(marker); check != nil {
			return "", "", err
		}
	}
	return exe, classes, nil
}
