package studio

import "runtime"

var tools = []Tool{
	{Name: "act", Label: "Act · GitHub Actions", VersionArg: []string{"--version"}},
	{
		Name:       "git",
		Label:      "Git",
		VersionArg: []string{"--version"},
	},
	{
		Name:       "go",
		Label:      "Go",
		VersionArg: []string{"version"},
	},
	{
		Name:       "task",
		Label:      "Task",
		VersionArg: []string{"--version"},
	},
	{
		Name:       "wails3",
		Label:      "Wails 3",
		VersionArg: []string{"version"},
	},
	{
		Name:       "wails",
		Label:      "Wails (v2)",
		VersionArg: []string{"version"},
	},
	{
		Name:       "node",
		Label:      "Node.js",
		VersionArg: []string{"--version"},
	},
	{
		Name:       "npm",
		Label:      "npm",
		VersionArg: []string{"--version"},
	},
	{
		Name:       "pnpm",
		Label:      "pnpm",
		VersionArg: []string{"--version"},
	},
	{
		Name:       "yarn",
		Label:      "Yarn",
		VersionArg: []string{"--version"},
	},
	{
		Name:       "java",
		Label:      "JDK",
		VersionArg: []string{"-version"},
	},
	{
		Name:       "groovy",
		Label:      "Groovy",
		VersionArg: []string{"--version"},
	},
	{
		Name:       "mvn",
		Label:      "Maven",
		VersionArg: []string{"--version"},
	},
	{
		Name:       "gradle",
		Label:      "Gradle",
		VersionArg: []string{"--version"},
	},
	{
		Name:       "flutter",
		Label:      "Flutter",
		VersionArg: []string{"--version"},
	},
	{
		Name:       "cargo",
		Label:      "Cargo",
		VersionArg: []string{"--version"},
	},
	{
		Name:       "dotnet",
		Label:      ".NET",
		VersionArg: []string{"--version"},
	},
	{
		Name:       "cmake",
		Label:      "CMake",
		VersionArg: []string{"--version"},
	},
	{
		Name:       "python",
		Label:      "Python",
		VersionArg: []string{"--version"},
	},
	{
		Name:       "bash",
		Label:      "Bash",
		VersionArg: []string{"--version"},
	},
	{
		Name:       "powershell",
		Label:      "PowerShell",
		VersionArg: []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-Command", "[string]$PSVersionTable.PSVersion"},
	},
	{
		Name:       "make",
		Label:      "Make",
		VersionArg: []string{"--version"},
	},
	{
		Name:       "docker",
		Label:      "Docker",
		VersionArg: []string{"--version"},
	},
	{Name: "kubectl", Label: "kubectl", VersionArg: []string{"version", "--client"}},
	{Name: "helm", Label: "Helm", VersionArg: []string{"version", "--short"}},
	{Name: "kustomize", Label: "Kustomize", VersionArg: []string{"version"}},
	{Name: "kind", Label: "kind", VersionArg: []string{"version"}},
}

var templates = makeTemplates()

func commandStep(name, command string, args ...string) Step {
	return Step{
		Name:      name,
		Component: processComponent,
		Command:   command,
		Args:      args,
	}
}

func archiveStage(pattern string) Stage {
	return Stage{
		Name: "归档",
		Steps: []Step{{
			Name:      "收集制品",
			Component: archiveComponent,
			Pattern:   pattern,
		}},
	}
}

func makeTemplates() []Pipeline {
	binary := "app"
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	build := func(id, name, description string, stages ...Stage) Pipeline {
		stages = append(stages, Stage{
			Name: "消息通知",
			Steps: []Step{{
				Name:      "桌面通知",
				Component: notifyComponent,
				Settings: map[string]string{
					"channel": "desktop",
					"title":   "构建成功",
					"message": "${project.name} -${project.tag} 构建成功",
				},
			}},
		})
		return Pipeline{
			ID:          id,
			Name:        name,
			Description: description,
			Version:     1,
			Builtin:     true,
			TagID:       defaultTagID,
			Stages:      stages,
		}
	}
	result := []Pipeline{
		build("go", "Go 应用", "运行单元测试，构建并归档可执行文件。",
			Stage{
				"测试",
				[]Step{commandStep("Go Test", "go", "test", "./...")},
			},
			Stage{
				"构建",
				[]Step{commandStep("Go Build", "go", "build", "-o", ".buildstudio/"+binary, "\x24{params.entry}")},
			}, archiveStage(".buildstudio/"+binary)),
		build("maven", "Java Maven", "执行 Maven 标准生命周期并归档 JAR / WAR。",
			Stage{
				"构建",
				[]Step{commandStep("Maven Package", "mvn", "clean", "package")},
			}, archiveStage("target/*.{jar,war}")),
		build("gradle", "Java Gradle", "执行 Gradle 构建并归档输出。",
			Stage{
				"构建",
				[]Step{commandStep("Gradle Build", "gradle", "build")},
			}, archiveStage("build/libs/*.{jar,war}")),
	}
	result[0].Params = map[string]string{"entry": "."}
	result[0].ParamComments = map[string]string{"entry": "要编译的 Go 入口包，例如 ./cmd/app。"}
	for _, name := range []string{"npm", "pnpm", "yarn"} {
		args := []string{"install"}
		switch name {
		case "npm":
			args = []string{"ci"}
		case "pnpm":
			args = append(args, "--frozen-lockfile")
		}
		result = append(result, build(name, "Node.js · "+name, "安装项目依赖、执行 build 并归档 dist 文件。",
			Stage{
				"依赖",
				[]Step{commandStep("安装依赖", name, args...)},
			},
			Stage{
				"构建",
				[]Step{commandStep("前端构建", name, "run", "build")},
			}, archiveStage("dist/**")))
	}
	flutterTarget, flutterArtifacts := "web", "build/web/**"
	switch runtime.GOOS {
	case "windows":
		flutterTarget, flutterArtifacts = "windows", "build/windows/**/runner/Release/**"
	case "darwin":
		flutterTarget, flutterArtifacts = "macos", "build/macos/Build/Products/Release/*.app/**"
	case "linux":
		flutterTarget, flutterArtifacts = "linux", "build/linux/*/release/bundle/**"
	}
	task := build("task", "Task", "执行 Taskfile 中的 build 任务。可通过 task 参数指定其他任务。",
		Stage{
			"构建",
			[]Step{commandStep("运行 Task", "task", "${params.task}")},
		})
	task.Params = map[string]string{"task": "build"}
	task.ParamComments = map[string]string{"task": "要执行的 Taskfile 任务名称。"}
	electron := build("electron", "Electron", "安装 npm 依赖，通过 Electron Forge 的 make 脚本打包。可修改 script 和 artifacts 参数以适配项目。",
		Stage{
			"依赖",
			[]Step{commandStep("安装依赖", "npm", "install")},
		},
		Stage{
			"构建",
			[]Step{commandStep("Electron 打包", "npm", "run", "${params.script}")},
		}, archiveStage("${params.artifacts}"))
	electron.Params = map[string]string{"script": "make", "artifacts": "out/make/**"}
	electron.ParamComments = map[string]string{
		"script":    "用于打包 Electron 应用的 npm 脚本名称。",
		"artifacts": "要归档的 Electron 打包产物，使用相对于项目工作目录的 Glob。",
	}
	tauri := build("tauri", "Tauri", "安装 npm 依赖，通过项目的 tauri 脚本构建安装包。可修改 artifacts 参数以匹配自定义输出目录。",
		Stage{
			"依赖",
			[]Step{commandStep("安装依赖", "npm", "install")},
		},
		Stage{
			"构建",
			[]Step{commandStep("Tauri Build", "npm", "run", "tauri", "--", "build")},
		}, archiveStage("${params.artifacts}"))
	tauri.Params = map[string]string{"artifacts": "src-tauri/target/release/bundle/**"}
	tauri.ParamComments = map[string]string{"artifacts": "要归档的 Tauri 安装包，使用相对于项目工作目录的 Glob。"}
	flutter := build("flutter", "Flutter", "获取依赖，默认构建本机桌面应用。可修改 target 和 artifacts 参数以构建其他目标。",
		Stage{
			"依赖",
			[]Step{commandStep("Flutter Pub Get", "flutter", "pub", "get")},
		},
		Stage{
			"构建",
			[]Step{commandStep("Flutter Build", "flutter", "build", "${params.target}", "--release")},
		}, archiveStage("${params.artifacts}"))
	flutter.Params = map[string]string{"target": flutterTarget, "artifacts": flutterArtifacts}
	flutter.ParamComments = map[string]string{
		"target":    "Flutter 构建目标，例如 windows、macos、linux 或 web。",
		"artifacts": "要归档的 Flutter 产物。修改构建目标时，请使用对应的输出路径或 Glob。",
	}
	result = append(result,
		build("wails3", "Wails 3", "执行 wails3 build 并归档 bin 目录中的应用。",
			Stage{
				"构建",
				[]Step{commandStep("Wails 3 Build", "wails3", "build")},
			}, archiveStage("bin/**")),
		build("wails2", "Wails 2", "执行 wails build 并归档 build/bin 目录中的应用。",
			Stage{
				"构建",
				[]Step{commandStep("Wails 2 Build", "wails", "build")},
			}, archiveStage("build/bin/**")),
		task, electron, tauri, flutter,
	)
	result = append(result, build("custom", "通用命令", "自定义可执行程序、参数和归档步骤。",
		Stage{
			"构建",
			[]Step{commandStep("执行命令", "")},
		}))
	return append(result, deploymentTemplate(false), deploymentTemplate(true))
}

const deploymentArchive = "${params.compressionFileName}.tar"

const packDeployment = `set -e
if [ ! -d "$1" ]; then
    printf '部署源目录不存在：%s\n' "$1" >&2
    exit 1
fi
case "$2" in
    ''|/*|*[!a-zA-Z0-9._/-]*) printf 'compressionFileName 必须是工作目录内的相对路径\n' >&2; exit 1 ;;
esac
case "/$2/" in
    *'/../'*|*'/./'*|*'//'*) printf 'compressionFileName 包含无效的路径段\n' >&2; exit 1 ;;
esac

source_dir=$(cd -- "$1" && pwd -P)
source_prefix="${source_dir%/}/"
staging="$(pwd -P)/.buildstudio/deploy"
excludes=()
if [[ "$staging" == "$source_prefix"* ]]; then
    excludes+=(--exclude="./${staging#"$source_prefix"}")
fi

archive="./$2.tar"
temp=$(mktemp "${TMPDIR:-/tmp}/build-studio-deploy.XXXXXXXX")
trap 'rm -f -- "$temp"' EXIT
tar -cf "$temp" "${excludes[@]}" -C "$source_dir" .
mkdir -p -- "$(dirname -- "$archive")"
mv -f -- "$temp" "$archive"`

func deploymentTemplate(image bool) Pipeline {
	p := Pipeline{
		ID:          "file-deploy",
		Name:        "文件部署",
		Description: "打包目录，通过 SFTP 上传，解包后执行启动命令。",
		Version:     1,
		Builtin:     true,
		TagID:       defaultTagID,
		Params: map[string]string{
			"deploymentSourceDir": "${runtime.artifactDir}",
			"compressionFileName": ".buildstudio/deploy/${global.uuid}",
			"deployCommand":       "bash ./deploy.sh",
		},
		ParamComments: map[string]string{
			"deploymentSourceDir": "要打包的本地目录，默认使用执行记录的制品目录。",
			"compressionFileName": "部署包在项目工作目录内的相对路径和文件名，无需填写 .tar 后缀。",
			"deployCommand":       "远程解包成功后执行的启动命令。",
		},
	}
	steps := []Step{{
		Name:      "打包部署目录",
		Component: shellScriptComponent,
		Args:      []string{"${params.deploymentSourceDir}", "${params.compressionFileName}"},
		Settings:  map[string]string{"source": "inline", "script": packDeployment},
	}}
	remoteDir := "/root/build-stuido"
	if image {
		p.ID, p.Name = "image-deploy", "镜像部署"
		p.Description = "打包部署文件，构建并推送 Docker 镜像，上传部署包并解包启动。"
		p.Params["image"] = ""
		p.RequiredParams = []string{"image"}
		p.ParamComments["image"] = "要构建和推送的完整 Docker 镜像名称，含仓库和标签。"
		p.Params["deployCommand"] = "docker compose up -d --pull always"
		steps = append(steps,
			Step{
				Name:      "构建镜像",
				Component: dockerBuildComponent,
				Settings:  map[string]string{"image": "${params.image}", "context": "."},
			},
			Step{
				Name:      "推送镜像",
				Component: dockerPushComponent,
				Settings:  map[string]string{"image": "${params.image}"},
			},
		)
	} else {
		p.Params["remoteDir"] = "/root/.buildStudio/${runtime.artifactId}"
		p.ParamComments["remoteDir"] = "远程上传、解包和启动命令共用的目录，默认按制品目录 ID 分开。"
		p.ParamComments["deployCommand"] = "解包后执行的命令。可引用 ${vars.deploy.java_} 等预置脚本，并设置 DEPLOY_ROOT 和 DEPLOY_SERVICE。"
		remoteDir = "${params.remoteDir}"
	}
	steps = append(steps,
		Step{
			Name:      "上传部署包",
			Component: uploadComponent,
			Settings: map[string]string{
				"protocol": "sftp", "source": deploymentArchive, "directory": remoteDir,
			},
		},
		Step{
			Name:      "解包并执行部署命令",
			Component: sshComponent,
			Settings: map[string]string{
				"script": "set -e\ncd '" + remoteDir + "'\ntar -xf '" + deploymentArchive + "'\n${params.deployCommand}",
			},
		},
		Step{
			Name:      "部署完成通知",
			Component: notifyComponent,
			Settings: map[string]string{
				"channel": "desktop", "title": "部署完成", "message": "${project.name} 已完成部署",
			},
		},
	)
	p.Stages = []Stage{{
		Name:  p.Name,
		Steps: steps,
	}}
	return p
}
