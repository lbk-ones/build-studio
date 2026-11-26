package studio

import "runtime"

const processComponent = "process"
const archiveComponent = "archive"

var components = []Component{
	{processComponent, "本地命令", "执行", "在项目工作目录直接运行自定义可执行程序或工具链中的工具。参数每行填写一项，标准输出和错误输出写入构建日志。", "1.0.0"},
	{jsScriptComponent, "JavaScript 脚本", "脚本", "使用 Node.js 运行内联 JavaScript 或项目内的脚本文件。可指定解释器版本，脚本通过 process.argv 读取参数。", "1.0.0"},
	{pythonScriptComponent, "Python 脚本", "脚本", "使用 Python 运行内联代码或项目内的脚本文件。可指定解释器版本，脚本通过 sys.argv 读取参数，输出以无缓冲模式写入日志。", "1.0.0"},
	{shellScriptComponent, "Shell 脚本", "脚本", "使用 Bash 运行内联代码或项目内的脚本文件。可指定解释器版本，脚本通过 $1、$2 或 $@ 读取参数。Windows 可使用 Git Bash。", "1.0.0"},
	{archiveComponent, "制品归档", "制品", "用相对于项目工作目录的 Glob 规则收集构建产物，例如 dist/**。归档保存到本地制品库，并记录 SHA-256 校验值。", "1.0.0"},
	{uploadComponent, "文件上传", "交付", "按 Glob 规则选择项目中的文件，通过 FTP、FTPS 或 SFTP 上传到指定远程目录。选择与协议对应的上传凭证。", "1.0.0"},
	{sshComponent, "SSH 命令", "部署", "使用 SSH 凭证连接远程主机并执行命令，远程输出写入构建日志。适合在上传完成后运行部署脚本或重启服务。", "1.0.0"},
	{notifyComponent, "消息通知", "通知", "填写通知标题和正文，选择本机桌面弹窗或邮件。发送邮件时需选择 SMTP 凭证并填写发件人与收件人。", "1.0.0"},
	{dockerBuildComponent, "Docker 镜像制作", "容器", "使用本机 Docker，根据项目内的构建上下文及 Dockerfile 构建镜像，并打上指定标签。构建时需要启动 Docker。", "1.0.0"},
	{dockerPushComponent, "镜像上传", "容器", "将本机已打标签的 Docker 镜像推送到 Harbor 或其他 Docker 仓库。需要登录时可选择与镜像仓库地址匹配的凭证。", "1.0.0"},
}

var tools = []Tool{
	{Name: "git", Label: "Git", VersionArg: []string{"--version"}},
	{Name: "go", Label: "Go", VersionArg: []string{"version"}},
	{Name: "task", Label: "Task", VersionArg: []string{"--version"}},
	{Name: "wails3", Label: "Wails 3", VersionArg: []string{"version"}},
	{Name: "wails", Label: "Wails (v2)", VersionArg: []string{"version"}},
	{Name: "node", Label: "Node.js", VersionArg: []string{"--version"}},
	{Name: "npm", Label: "npm", VersionArg: []string{"--version"}},
	{Name: "pnpm", Label: "pnpm", VersionArg: []string{"--version"}},
	{Name: "yarn", Label: "Yarn", VersionArg: []string{"--version"}},
	{Name: "java", Label: "JDK", VersionArg: []string{"-version"}},
	{Name: "mvn", Label: "Maven", VersionArg: []string{"--version"}},
	{Name: "gradle", Label: "Gradle", VersionArg: []string{"--version"}},
	{Name: "flutter", Label: "Flutter", VersionArg: []string{"--version"}},
	{Name: "cargo", Label: "Cargo", VersionArg: []string{"--version"}},
	{Name: "dotnet", Label: ".NET", VersionArg: []string{"--version"}},
	{Name: "cmake", Label: "CMake", VersionArg: []string{"--version"}},
	{Name: "python", Label: "Python", VersionArg: []string{"--version"}},
	{Name: "bash", Label: "Bash", VersionArg: []string{"--version"}},
	{Name: "make", Label: "Make", VersionArg: []string{"--version"}},
	{Name: "docker", Label: "Docker", VersionArg: []string{"--version"}},
}

var templates = makeTemplates()

func commandStep(name, command string, args ...string) Step {
	return Step{Name: name, Component: processComponent, Command: command, Args: args}
}

func archiveStage(pattern string) Stage {
	return Stage{Name: "归档", Steps: []Step{{Name: "收集制品", Component: archiveComponent, Pattern: pattern}}}
}

func makeTemplates() []Pipeline {
	binary := "app"
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	build := func(id, name, description string, stages ...Stage) Pipeline {
		return Pipeline{ID: id, Name: name, Description: description, Version: 1, Builtin: true, Stages: stages}
	}
	result := []Pipeline{
		build("go", "Go 应用", "运行单元测试，构建并归档可执行文件。",
			Stage{"测试", []Step{commandStep("Go Test", "go", "test", "./...")}},
			Stage{"构建", []Step{commandStep("Go Build", "go", "build", "-o", ".buildstudio/"+binary, "\x24{params.entry}")}}, archiveStage(".buildstudio/"+binary)),
		build("maven", "Java Maven", "执行 Maven 标准生命周期并归档 JAR / WAR。",
			Stage{"构建", []Step{commandStep("Maven Package", "mvn", "clean", "package")}}, archiveStage("target/*.{jar,war}")),
		build("gradle", "Java Gradle", "执行 Gradle 构建并归档输出。",
			Stage{"构建", []Step{commandStep("Gradle Build", "gradle", "build")}}, archiveStage("build/libs/*.{jar,war}")),
	}
	result[0].Params = map[string]string{"entry": "."}
	for _, name := range []string{"npm", "pnpm", "yarn"} {
		args := []string{"install"}
		switch name {
		case "npm":
			args = []string{"ci"}
		case "pnpm":
			args = append(args, "--frozen-lockfile")
		}
		result = append(result, build(name, "Node.js · "+name, "安装项目依赖、执行 build 并归档 dist 文件。",
			Stage{"依赖", []Step{commandStep("安装依赖", name, args...)}},
			Stage{"构建", []Step{commandStep("前端构建", name, "run", "build")}}, archiveStage("dist/**")))
	}
	result = append(result, build("custom", "通用命令", "自定义可执行程序、参数和归档步骤。",
		Stage{"构建", []Step{commandStep("执行命令", "")}}))
	return result
}
