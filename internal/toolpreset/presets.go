package toolpreset

import (
	"fmt"
	"net/url"
	"path"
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
	"git":    {"2.56.1"},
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

// SHA-256 values published by GitHub Desktop for dugite-native v2.56.1-1.
// The portable bundles include Git's HTTPS helpers and require no system install.
var gitArchives = map[string]string{
	"windows-x64":   "1f5d4b9bea63233fdf76edd66b5b9555da12e5ca6769fc5bed2937a7d9bd4725",
	"windows-arm64": "81ca7b488dd09fa1a6d034130ed567f9ab59f3bfbf3006a0f383f43d37641a09",
	"ubuntu-x64":    "ec5d29407d0cf0a0cbd00bbd89b79a91a8213c03581893fcc5e3709387c9ca19",
	"ubuntu-arm64":  "6b6ee4dd181bc513d4a5b63be9ddfd11c629c870a6bcd4fa5485ab9348f6e8be",
	"macOS-x64":     "4522e2bdcc52c8f205f5fe561d337a24fa0a16d190ac47eb85fcc09a5fdb9da4",
	"macOS-arm64":   "50d3cc0c2370304a137f52083912607b458fd05b2e1fed323379a8d264b5582a",
}

// Self-contained CLI archives. Pin the npm registry's dist.integrity value so
// installing a preset never needs npm, Corepack or a global package directory.
var nodeCLIs = map[string][]struct{ version, pkg, entry, integrity string }{
	"pnpm": {
		{"11.29.1", "pnpm", "pnpm.mjs", "sha512-wTrf2/a6mt25cUyk3JU4gZ1JwW7T8UL/HVCcJZ34JTePaISqbGc7DGfe1dCOfKXgUjk6TWOPcu85gUcpiYNscw=="},
		{"10.34.10", "pnpm", "pnpm.cjs", "sha512-0/VP2B0ZRYbSINWus5ieYnqjzQrYomFiuuKkpuCkF41emQVtjTP2MDSwYz2pQsf1n4Q7q6Nxapg3qCbJqqAeSg=="},
		{"9.15.9", "pnpm", "pnpm.cjs", "sha512-aARhQYk8ZvrQHAeSMRKOmvuJ74fiaR1p5NQO7iKJiClf1GghgbrlW1hBjDolO95lpQXsfF+UA+zlzDzTfc8lMQ=="},
	},
	"yarn": {
		{"4.19.0", "@yarnpkg/cli-dist", "yarn.js", "sha512-jjv4NIPlz974CUxGIdQDuK7mRb1f26BFIdkCkuFcM/64LT9tTRVj7/UqEv9bcB8DKFvtUw680CVo71bEBsHjuA=="},
		{"3.8.7", "@yarnpkg/cli-dist", "yarn.js", "sha512-YMoAlLR9f+kxXjK72ggBIidi3ulQQrQpMSxzrLUt0OUk9Xdst2v26LBSYFlzOm+7KRNWgYIJpFjA8uRnCgB5xQ=="},
		{"1.22.22", "yarn", "yarn.js", "sha512-prL3kGtyG7o9Z9Sv8IPfBNrWTDmXB4Qbes8A9rEzt6wkJV8mUvoirjU0Mp3GGAU06Y0XQyA3/2/RQFVuK7MTfg=="},
	},
}

type Release struct {
	URL             string
	Checksum        string
	Executable      string
	NodeEntry       string
	GoPackage       string
	FlutterRevision string
	gitLauncher     bool
}

func Versions(name, osName, arch string) []string {
	if osName != "windows" && osName != "darwin" && osName != "linux" {
		return []string{}
	}
	if arch != "amd64" && arch != "arm64" {
		return []string{}
	}
	if releases := nodeCLIs[name]; len(releases) > 0 {
		versions := make([]string, len(releases))
		for i, item := range releases {
			versions[i] = item.version
		}
		return versions
	}
	if name == "flutter" {
		versions := []string{}
		if arch == "amd64" || osName == "darwin" {
			for _, release := range flutterStable {
				versions = append(versions, release.version)
			}
		}
		return versions
	}
	if name == "java" && osName == "windows" && arch == "arm64" {
		return []string{"21.0.12.1+1"}
	}
	versions := append([]string{}, commonToolVersions[name]...)
	if name == "java" && osName == "darwin" && arch == "arm64" {
		versions = slices.DeleteFunc(versions, func(version string) bool { return version == java8Version })
	}
	return versions
}

func Resolve(name, version, osName, arch string) (Release, bool) {
	if !slices.Contains(Versions(name, osName, arch), version) {
		return Release{}, false
	}
	return releaseFor(name, version, osName, arch), true
}

func releaseFor(name, version, osName, arch string) Release {
	ext, exe := ".tar.gz", ""
	if osName == "windows" {
		ext, exe = ".zip", ".exe"
	}
	for _, item := range nodeCLIs[name] {
		if item.version == version {
			executable := name
			if osName == "windows" {
				executable += ".cmd"
			}
			file := path.Base(item.pkg) + "-" + version + ".tgz"
			return Release{URL: "https://registry.npmjs.org/" + item.pkg + "/-/" + file,
				Checksum: item.integrity, Executable: executable, NodeEntry: "package/bin/" + item.entry}
		}
	}
	switch name {
	case "git":
		if arch == "amd64" {
			arch = "x64"
		}
		platform := map[string]string{"windows": "windows", "darwin": "macOS", "linux": "ubuntu"}[osName] + "-" + arch
		executable := "bin/git"
		if osName == "windows" {
			executable = "cmd/git.exe"
		}
		base := "https://github.com/desktop/dugite-native/releases/download/v" + version + "-1/"
		return Release{
			URL:         base + "dugite-native-v" + version + "-43cd244-" + platform + ".tar.gz",
			Checksum:    "sha256:" + gitArchives[platform],
			Executable:  executable,
			gitLauncher: osName != "windows",
		}
	case "act":
		if arch == "amd64" {
			arch = "x86_64"
		}
		releaseOS := map[string]string{"windows": "Windows", "darwin": "Darwin", "linux": "Linux"}
		base := "https://github.com/nektos/act/releases/download/v" + version + "/"
		return Release{URL: base + "act_" + releaseOS[osName] + "_" + arch + ext, Checksum: base + "checksums.txt", Executable: "act" + exe}
	case "flutter":
		executable := "flutter/bin/flutter"
		if osName == "windows" {
			executable += ".bat"
		}
		for _, release := range flutterStable {
			if release.version == version {
				return Release{Executable: executable, FlutterRevision: release.revision}
			}
		}
		return Release{}
	case "go":
		download := fmt.Sprintf("https://dl.google.com/go/go%s.%s-%s%s", version, osName, arch, ext)
		return Release{
			URL:        download,
			Checksum:   download + ".sha256",
			Executable: "go/bin/go" + exe,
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
		return Release{
			URL:        base + dir + ext,
			Checksum:   base + "SHASUMS256.txt",
			Executable: dir + bin + "node" + exe,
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
		return Release{URL: base + file, Checksum: base + "SHA256SUMS", Executable: executable}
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
		return Release{
			URL:        download,
			Checksum:   download + ".sha256.txt",
			Executable: root + inner + "bin/java" + exe,
		}
	case "mvn":
		bin := "mvn"
		if osName == "windows" {
			bin += ".cmd"
		}
		dir := "apache-maven-" + version
		download := "https://archive.apache.org/dist/maven/maven-3/" + version + "/binaries/" + dir + "-bin" + ext
		return Release{
			URL:        download,
			Checksum:   download + ".sha512",
			Executable: dir + "/bin/" + bin,
		}
	case "gradle":
		bin := "gradle"
		if osName == "windows" {
			bin += ".bat"
		}
		dir := "gradle-" + version
		download := "https://services.gradle.org/distributions/" + dir + "-bin.zip"
		return Release{
			URL:        download,
			Checksum:   download + ".sha256",
			Executable: dir + "/bin/" + bin,
		}
	case "groovy":
		bin := "groovy"
		if osName == "windows" {
			bin += ".bat"
		}
		download := fmt.Sprintf("https://archive.apache.org/dist/groovy/%s/distribution/apache-groovy-binary-%s.zip", version, version)
		return Release{
			URL:        download,
			Checksum:   download + ".sha256",
			Executable: "groovy-" + version + "/bin/" + bin,
		}
	case "task":
		base := "https://github.com/go-task/task/releases/download/v" + version + "/"
		file := fmt.Sprintf("task_%s_%s%s", osName, arch, ext)
		return Release{
			URL:        base + file,
			Checksum:   base + "task_checksums.txt",
			Executable: "task" + exe,
		}
	case "wails3":
		return Release{
			GoPackage:  "github.com/wailsapp/wails/v3/cmd/wails3@v" + version,
			Executable: "wails3" + exe,
		}
	case "wails":
		return Release{
			GoPackage:  "github.com/wailsapp/wails/v2/cmd/wails@v" + version,
			Executable: "wails" + exe,
		}
	}
	return Release{}
}
