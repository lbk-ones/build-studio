package studio

import (
	"fmt"
	"net/url"
	"runtime"
	"slices"
	"strings"
)

const java8Version = "8u512-b09"

var commonToolVersions = map[string][]string{
	"go":     {"1.26.11", "1.25.13", "1.24.13"},
	"node":   {"26.13.1", "24.22.3", "22.23.5"},
	"java":   {"25.0.5.1+2", "21.0.13.1+2", "17.0.21.1+2", java8Version},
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
