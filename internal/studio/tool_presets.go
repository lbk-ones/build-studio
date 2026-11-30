package studio

import (
	"fmt"
	"net/url"
	"runtime"
	"slices"
	"strings"
)

const java8Version = "8u512-b09"

// Flutter framework revisions published in the official stable SDK archive.
var flutterStable = []struct{ version, revision string }{
	{"3.50.1", "ae9b586f34a8443573f82ef57c3bf914a908cbf7"},
	{"3.47.9", "c197ca5199e9ee5661e865596c9c07294dfab51c"},
	{"3.44.9", "6b182d2c7585eba26d4edce0f97630effd256c33"},
}

var commonToolVersions = map[string][]string{
	"act":    {"0.2.99", "0.2.89"},
	"go":     {"1.26.11", "1.25.13", "1.24.13"},
	"node":   {"26.13.1", "24.22.3", "22.23.5"},
	"python": {"3.14.10", "3.13.18", "3.12.16"},
	"java":   {"25.0.5.1+2", "21.0.13.1+2", "17.0.21.1+2", java8Version},
	"groovy": {"5.1.3", "4.0.33", "3.0.25"},
	"mvn":    {"3.9.16", "3.8.8"},
	"gradle": {"9.9.2", "8.14.5"},
	"task":   {"3.54.0", "3.52.0", "3.49.1"},
	"wails3": {"3.1.0", "3.0.0"},
	"wails":  {"2.17.1", "2.12.0"},
}

type toolRelease struct {
	url        string
	checksum   string
	executable string
	goPackage  string
}

func presetVersions(name string) []string {
	if runtime.GOOS != "windows" && runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		return []string{}
	}
	if runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
		return []string{}
	}
	if name == "flutter" {
		versions := []string{}
		if runtime.GOARCH == "amd64" || runtime.GOOS == "darwin" {
			for _, release := range flutterStable {
				versions = append(versions, release.version)
			}
		}
		return versions
	}
	if name == "java" && runtime.GOOS == "windows" && runtime.GOARCH == "arm64" {
		return []string{"21.0.12.1+1"}
	}
	versions := append([]string{}, commonToolVersions[name]...)
	if name == "java" && runtime.GOOS == "darwin" && runtime.GOARCH == "arm64" {
		versions = slices.DeleteFunc(versions, func(version string) bool { return version == java8Version })
	}
	return versions
}

func presetRelease(name, version string) toolRelease {
	osName, arch := runtime.GOOS, runtime.GOARCH
	ext, exe := ".tar.gz", ""
	if osName == "windows" {
		ext, exe = ".zip", ".exe"
	}
	switch name {
	case "act":
		if arch == "amd64" {
			arch = "x86_64"
		}
		releaseOS := map[string]string{"windows": "Windows", "darwin": "Darwin", "linux": "Linux"}
		base := "https://github.com/nektos/act/releases/download/v" + version + "/"
		return toolRelease{url: base + "act_" + releaseOS[osName] + "_" + arch + ext, checksum: base + "checksums.txt", executable: "act" + exe}
	case "flutter":
		executable := "flutter/bin/flutter"
		if osName == "windows" {
			executable += ".bat"
		}
		return toolRelease{executable: executable}
	case "go":
		download := fmt.Sprintf("https://dl.google.com/go/go%s.%s-%s%s", version, osName, arch, ext)
		return toolRelease{
			url:        download,
			checksum:   download + ".sha256",
			executable: "go/bin/go" + exe,
		}
	case "node":
		if arch == "amd64" {
			arch = "x64"
		}
		bin := "/bin/"
		if osName == "windows" {
			osName, bin = "win", "/"
		}
		dir := fmt.Sprintf("node-v%s-%s-%s", version, osName, arch)
		base := "https://nodejs.org/dist/v" + version + "/"
		return toolRelease{
			url:        base + dir + ext,
			checksum:   base + "SHASUMS256.txt",
			executable: dir + bin + "node" + exe,
		}
	case "python":
		const release = "20261124"
		architecture := "x86_64"
		if arch == "arm64" {
			architecture = "aarch64"
		}
		target, executable := "unknown-linux-gnu", "python/bin/python3"
		switch osName {
		case "windows":
			target, executable = "pc-windows-msvc", "python/python.exe"
		case "darwin":
			target = "apple-darwin"
		}
		base := "https://github.com/astral-sh/python-build-standalone/releases/download/" + release + "/"
		file := fmt.Sprintf("cpython-%s+%s-%s-%s-install_only.tar.gz", version, release, architecture, target)
		return toolRelease{url: base + file, checksum: base + "SHA256SUMS", executable: executable}
	case "java":
		if arch == "amd64" {
			arch = "x64"
		} else {
			arch = "aarch64"
		}
		inner := "/"
		if osName == "darwin" {
			osName, inner = "mac", "/Contents/Home/"
		}
		major, _, _ := strings.Cut(version, ".")
		fileVersion := strings.ReplaceAll(version, "+", "_")
		root := "jdk-" + version
		if strings.HasPrefix(version, "8u") {
			major = "8"
			fileVersion = strings.ReplaceAll(version, "-", "")
			root = "jdk" + version
		}
		file := fmt.Sprintf("OpenJDK%sU-jdk_%s_%s_hotspot_%s%s", major, arch, osName, fileVersion, ext)
		download := fmt.Sprintf("https://github.com/adoptium/temurin%s-binaries/releases/download/%s/%s", major, url.PathEscape(root), file)
		return toolRelease{
			url:        download,
			checksum:   download + ".sha256.txt",
			executable: root + inner + "bin/java" + exe,
		}
	case "mvn":
		bin := "mvn"
		if osName == "windows" {
			bin += ".cmd"
		}
		dir := "apache-maven-" + version
		download := "https://archive.apache.org/dist/maven/maven-3/" + version + "/binaries/" + dir + "-bin" + ext
		return toolRelease{
			url:        download,
			checksum:   download + ".sha512",
			executable: dir + "/bin/" + bin,
		}
	case "gradle":
		bin := "gradle"
		if osName == "windows" {
			bin += ".bat"
		}
		dir := "gradle-" + version
		download := "https://services.gradle.org/distributions/" + dir + "-bin.zip"
		return toolRelease{
			url:        download,
			checksum:   download + ".sha256",
			executable: dir + "/bin/" + bin,
		}
	case "groovy":
		bin := "groovy"
		if osName == "windows" {
			bin += ".bat"
		}
		download := fmt.Sprintf("https://archive.apache.org/dist/groovy/%s/distribution/apache-groovy-binary-%s.zip", version, version)
		return toolRelease{
			url:        download,
			checksum:   download + ".sha256",
			executable: "groovy-" + version + "/bin/" + bin,
		}
	case "task":
		base := "https://github.com/go-task/task/releases/download/v" + version + "/"
		file := fmt.Sprintf("task_%s_%s%s", osName, arch, ext)
		return toolRelease{
			url:        base + file,
			checksum:   base + "task_checksums.txt",
			executable: "task" + exe,
		}
	case "wails3":
		return toolRelease{
			goPackage:  "github.com/wailsapp/wails/v3/cmd/wails3@v" + version,
			executable: "wails3" + exe,
		}
	case "wails":
		return toolRelease{
			goPackage:  "github.com/wailsapp/wails/v2/cmd/wails@v" + version,
			executable: "wails" + exe,
		}
	}
	return toolRelease{}
}
