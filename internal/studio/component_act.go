package studio

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"build-studio/internal/process"
	"gopkg.in/yaml.v3"
)

const actComponent = "act"
const actCompatibility = "Act 只能模拟部分 GitHub Actions 行为。依赖 GitHub 托管服务、专用镜像或 runner 特性的工作流可能需要单独定制。Docker 仅运行 Linux 容器，darwin-universal 需在 macOS 主机或 macOS SSH 远程主机运行。"

type component_act struct{}

func init() {
	stepComponents.register(componentRegistration{
		definition: Component{
			ID: actComponent, Name: "Act · GitHub Actions", Category: "执行", Version: "1.0.0",
			Description: "通过 Host、Docker 或 SSH Remote 运行 GitHub Actions 工作流并归档本地制品。" + actCompatibility,
		},
		handler: component_act{}, order: 17, reportsExitCode: true,
	})
}

func (component_act) toolName(Step) string { return "act" }

var actFields = []string{
	"mode", "config", "workflow", "event", "job", "eventPath", "inputs", "matrix", "platforms",
	"architecture", "artifacts", "artifactAddress", "artifactPort", "remoteDataDir", "remoteExecutable",
}

func (component_act) normalize(s *Studio, step *Step) error {
	settings := make(map[string]string, len(actFields))
	for _, field := range actFields {
		settings[field] = strings.TrimSpace(step.Settings[field])
	}
	settings["mode"] = cmp.Or(settings["mode"], "docker")
	switch settings["mode"] {
	case "host", "docker":
		step.CredentialID = ""
	case "remote":
		cred, err := s.credential(step.CredentialID)
		if err != nil || cred.Kind != "ssh" {
			return fmt.Errorf("Act Remote 需要选择 SSH 凭证")
		}
		step.ToolVersion = ""
	default:
		return fmt.Errorf("请选择 Act 运行方式")
	}
	if step.ToolVersion != "" && !versionLabel.MatchString(step.ToolVersion) {
		return fmt.Errorf("Act 工具版本无效")
	}
	step.Settings, step.Command, step.Args, step.Pattern = settings, "", nil, ""
	return nil
}

func (component_act) plan(p componentPlan, step Step, result *PlannedStep) error {
	result.Settings = make(map[string]string, len(actFields))
	for _, field := range actFields {
		value, err := p.resolve(step.Settings[field])
		if err != nil {
			return err
		}
		if strings.ContainsRune(value, 0) {
			return fmt.Errorf("Act 参数包含无效字符")
		}
		result.Settings[field] = value
	}
	mode := cmp.Or(result.Settings["mode"], "docker")
	result.Detail = "Act · " + map[string]string{"host": "Host", "docker": "Docker", "remote": "Remote"}[mode]
	if mode != "remote" {
		if mode != "host" && mode != "docker" {
			return fmt.Errorf("Act 运行方式无效")
		}
		return p.planCommand(step, "act", result)
	}
	item, err := p.studio.credential(step.CredentialID)
	if err != nil || item.Kind != "ssh" {
		return fmt.Errorf("Act Remote 需要选择 SSH 凭证")
	}
	result.CredentialID, result.CredentialName, result.CredentialRevision = item.ID, item.Name, item.Revision
	result.Detail += " · " + item.Host
	return nil
}

type actConfiguration struct {
	Workflow        string            `yaml:"workflow"`
	Event           string            `yaml:"event"`
	Job             string            `yaml:"job"`
	EventPath       string            `yaml:"eventPath"`
	Inputs          map[string]string `yaml:"inputs"`
	Matrix          map[string]string `yaml:"matrix"`
	Platforms       map[string]string `yaml:"platforms"`
	Architecture    string            `yaml:"architecture"`
	Artifacts       bool              `yaml:"artifacts"`
	ArtifactAddress string            `yaml:"artifactAddress"`
	ArtifactPort    string            `yaml:"artifactPort"`
}

type actRun struct {
	actConfiguration
	source, dir, mode string
	platforms         map[string]string
	requiresMac       bool
}

func readActRun(source, dir string, settings map[string]string) (actRun, error) {
	run := actRun{source: source, dir: dir, mode: cmp.Or(settings["mode"], "docker")}
	config := cmp.Or(settings["config"], "Act.yml")
	content, err := readActFile(source, config)
	if errors.Is(err, os.ErrNotExist) && settings["config"] == "" && dir != source {
		content, err = readActFile(dir, config)
		if err == nil {
			config, err = filepath.Rel(source, filepath.Join(dir, config))
		}
	}
	if err == nil {
		var keys map[string]yaml.Node
		if err := yaml.Unmarshal(content, &keys); err != nil {
			return run, fmt.Errorf("解析 Act 配置 %s · %w", config, err)
		}
		if _, workflow := keys["jobs"]; workflow {
			run.Workflow = config
		} else {
			decoder := yaml.NewDecoder(strings.NewReader(string(content)))
			decoder.KnownFields(true)
			if err := decoder.Decode(&run.actConfiguration); err != nil {
				return run, fmt.Errorf("解析 Act 配置 %s · %w", config, err)
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) || settings["config"] != "" {
		return run, fmt.Errorf("读取 Act 配置 %s · %w", config, err)
	}
	run.Workflow = cmp.Or(settings["workflow"], run.Workflow, ".github/workflows")
	if settings["workflow"] == "" && run.Workflow == ".github/workflows" && dir != source {
		if _, err := os.Stat(filepath.Join(source, run.Workflow)); os.IsNotExist(err) {
			run.Workflow, err = filepath.Rel(source, filepath.Join(dir, run.Workflow))
			if err != nil {
				return run, err
			}
		}
	}
	run.Event = cmp.Or(settings["event"], run.Event)
	run.Job = cmp.Or(settings["job"], run.Job)
	run.EventPath = cmp.Or(settings["eventPath"], run.EventPath)
	run.Architecture = cmp.Or(settings["architecture"], run.Architecture)
	run.ArtifactAddress = cmp.Or(settings["artifactAddress"], run.ArtifactAddress)
	run.ArtifactPort = cmp.Or(settings["artifactPort"], run.ArtifactPort)
	if settings["artifacts"] != "" {
		run.Artifacts, err = strconv.ParseBool(settings["artifacts"])
		if err != nil {
			return run, fmt.Errorf("Act 制品上传选项无效")
		}
	}
	for _, field := range []struct {
		name string
		data *map[string]string
	}{{"inputs", &run.Inputs}, {"matrix", &run.Matrix}, {"platforms", &run.Platforms}} {
		if *field.data == nil {
			*field.data = make(map[string]string)
		}
		for line := range strings.SplitSeq(settings[field.name], "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			key, value, ok := strings.Cut(line, "=")
			if !ok || strings.TrimSpace(key) == "" {
				return run, fmt.Errorf("Act %s 请每行填写一项 名称=值", field.name)
			}
			(*field.data)[strings.TrimSpace(key)] = strings.TrimSpace(value)
		}
	}
	if run.EventPath != "" {
		if _, err := readActFile(source, run.EventPath); err != nil {
			return run, fmt.Errorf("读取 Act 事件文件 · %w", err)
		}
	}
	if err := run.preparePlatforms(); err != nil {
		return run, err
	}
	if run.ArtifactPort != "" {
		port, err := strconv.Atoi(run.ArtifactPort)
		if err != nil || port < 1 || port > 65535 {
			return run, fmt.Errorf("Act 制品端口范围为 1–65535")
		}
	}
	if run.ArtifactAddress != "" && !hostnamePattern.MatchString(run.ArtifactAddress) {
		return run, fmt.Errorf("Act 制品地址必须是主机名或 IPv4 地址")
	}
	if run.Event != "" && (!hostnamePattern.MatchString(run.Event) || strings.HasPrefix(run.Event, "-")) {
		return run, fmt.Errorf("Act 事件名称无效")
	}
	return run, nil
}

func readActFile(root, relative string) ([]byte, error) {
	if !filepath.IsLocal(relative) {
		return nil, fmt.Errorf("文件路径必须相对于项目根目录")
	}
	fs, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer fs.Close()
	info, err := fs.Stat(relative)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > 4<<20 {
		return nil, fmt.Errorf("Act 配置须为 4 MiB 以内的普通文件")
	}
	file, err := fs.Open(relative)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return io.ReadAll(io.LimitReader(file, 4<<20))
}

var actMatrixLabel = regexp.MustCompile(`^\s*\$\{\{\s*matrix\.([\w-]+)\s*\}\}\s*$`)

type actWorkflow struct {
	Jobs map[string]struct {
		RunsOn    yaml.Node `yaml:"runs-on"`
		Container yaml.Node `yaml:"container"`
		Strategy  struct {
			Matrix yaml.Node `yaml:"matrix"`
		} `yaml:"strategy"`
	} `yaml:"jobs"`
}

func (run *actRun) preparePlatforms() error {
	if !filepath.IsLocal(run.Workflow) {
		return fmt.Errorf("Act 工作流路径必须相对于项目根目录")
	}
	root, err := os.OpenRoot(run.source)
	if err != nil {
		return err
	}
	defer root.Close()
	info, err := root.Stat(run.Workflow)
	if err != nil {
		return fmt.Errorf("找不到 Act 工作流 %s · %w", run.Workflow, err)
	}
	files := []string{run.Workflow}
	if info.IsDir() {
		files = nil
		err := filepath.WalkDir(filepath.Join(run.source, run.Workflow), func(path string, entry os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			ext := strings.ToLower(filepath.Ext(path))
			if !entry.IsDir() && (ext == ".yaml" || ext == ".yml") {
				relative, err := filepath.Rel(run.source, path)
				if err != nil {
					return err
				}
				files = append(files, relative)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	if len(files) == 0 {
		return fmt.Errorf("Act 工作流目录没有 YAML 文件")
	}
	labels := make(map[string]bool)
	jobFound := run.Job == ""
	for _, name := range files {
		content, err := readActFile(run.source, name)
		if err != nil {
			return err
		}
		var workflow actWorkflow
		if err := yaml.Unmarshal(content, &workflow); err != nil {
			return fmt.Errorf("解析工作流 %s · %w", name, err)
		}
		for name, job := range workflow.Jobs {
			if run.Job != "" && name != run.Job {
				continue
			}
			jobFound = true
			if run.mode != "docker" && job.Container.Kind != 0 && run.Job != "" {
				return fmt.Errorf("Act Host / Remote 的选定作业声明了容器，请使用 Docker 模式")
			}
			var runners []string
			switch job.RunsOn.Kind {
			case yaml.ScalarNode:
				runners = []string{job.RunsOn.Value}
			case yaml.SequenceNode:
				_ = job.RunsOn.Decode(&runners)
			}
			var matrixValues map[string]yaml.Node
			if job.Strategy.Matrix.Kind == yaml.MappingNode {
				_ = job.Strategy.Matrix.Decode(&matrixValues)
			}
			for _, runner := range runners {
				if matrix := actMatrixLabel.FindStringSubmatch(runner); matrix != nil {
					if selected := run.Matrix[matrix[1]]; selected != "" {
						labels[selected] = true
					} else if values := matrixValues[matrix[1]]; values.Kind == yaml.SequenceNode {
						for _, value := range values.Content {
							if value.Kind == yaml.ScalarNode {
								labels[value.Value] = true
							}
						}
					}
				} else if runner != "" && !strings.Contains(runner, "${{") {
					labels[runner] = true
				}
			}
		}
	}
	if !jobFound {
		return fmt.Errorf("Act 工作流没有找到作业 %s", run.Job)
	}
	run.platforms = make(map[string]string)
	if run.mode == "docker" {
		run.platforms["ubuntu-latest"] = "node:22-bookworm-slim"
		run.platforms["ubuntu-24.04"] = "node:22-bookworm-slim"
		run.platforms["ubuntu-22.04"] = "node:22-bookworm-slim"
		if run.Architecture != "" && run.Architecture != "linux/amd64" && run.Architecture != "linux/arm64" {
			return fmt.Errorf("Act Docker 仅支持 Linux 容器架构，darwin-universal 请使用 macOS 主机")
		}
	} else {
		run.platforms["self-hosted"] = "-self-hosted"
		for label := range labels {
			run.platforms[label] = "-self-hosted"
		}
	}
	for label, image := range run.Platforms {
		if run.mode != "docker" {
			image = "-self-hosted"
		} else if image == "" || image == "-self-hosted" || nonLinuxActLabel(label) {
			return fmt.Errorf("Act Docker 的 %s 需要有效的 Linux runner 镜像", label)
		}
		run.platforms[label] = image
	}
	for _, value := range run.Matrix {
		if strings.Contains(strings.ToLower(value), "darwin-universal") {
			run.requiresMac = true
		}
	}
	for label := range labels {
		if nonLinuxActLabel(label) && run.mode == "docker" && (run.Job != "" || len(files) == 1) {
			return fmt.Errorf("Docker 无法运行 %s，请选择 Linux 矩阵或使用对应系统的 Host / Remote", label)
		}
		if strings.Contains(strings.ToLower(label), "darwin-universal") {
			run.requiresMac = true
		}
	}
	if run.requiresMac && (run.mode == "docker" || run.mode == "host" && runtime.GOOS != "darwin") {
		return fmt.Errorf("darwin-universal 需要 macOS 主机")
	}
	return nil
}

func nonLinuxActLabel(label string) bool {
	label = strings.ToLower(label)
	return strings.HasPrefix(label, "macos") || strings.HasPrefix(label, "darwin") || strings.HasPrefix(label, "windows")
}

// args takes platform-specific paths so the same configuration drives local and SSH runs.
func (run actRun) args(dir, workflow, event, cache, artifacts string) []string {
	args := []string{"--directory", dir, "--workflows", workflow,
		"--action-cache-path", cache + "/actions", "--cache-server-path", cache + "/cache-server"}
	if run.mode != "docker" {
		args = append(args, "--container-daemon-socket", "-", "--cache-server-addr", "127.0.0.1")
	}
	if run.mode == "docker" && run.Architecture != "" {
		args = append(args, "--container-architecture", run.Architecture)
	}
	if run.Job != "" {
		args = append(args, "--job", run.Job)
	}
	if event != "" {
		args = append(args, "--eventpath", event)
	}
	for _, pair := range []struct {
		flag, separator string
		values          map[string]string
	}{{"--input", "=", run.Inputs}, {"--matrix", ":", run.Matrix}, {"--platform", "=", run.platforms}} {
		for _, key := range slices.Sorted(maps.Keys(pair.values)) {
			args = append(args, pair.flag, key+pair.separator+pair.values[key])
		}
	}
	if run.Artifacts {
		args = append(args, "--artifact-server-path", artifacts, "--artifact-server-port", run.ArtifactPort)
		address := run.ArtifactAddress
		if address == "" && run.mode != "docker" {
			address = "127.0.0.1"
		}
		if address != "" {
			args = append(args, "--artifact-server-addr", address)
		}
	}
	if run.Event != "" {
		args = append(args, "--", run.Event)
	}
	return args
}

func (component_act) execute(ctx context.Context, input stepExecution) error {
	root := cmp.Or(input.plan.Project.Path, input.plan.Dir)
	run, err := readActRun(root, input.plan.Dir, input.step.Settings)
	if err != nil {
		return err
	}
	var staged string
	if run.Artifacts {
		staged, err = os.MkdirTemp("", "build-studio-act-artifacts-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(staged)
	}
	input.output.Note("%s", actCompatibility)
	if run.mode == "remote" {
		err = runActRemote(ctx, input, run, staged)
	} else {
		err = runActLocal(ctx, input, run, staged)
	}
	if !run.Artifacts || ctx.Err() != nil {
		return err
	}
	entries, listErr := os.ReadDir(staged)
	if listErr != nil || len(entries) == 0 {
		if listErr == nil {
			input.output.Note("本次 Act 没有上传制品")
		}
		return errors.Join(err, listErr)
	}
	plan := input.plan
	plan.Dir = staged
	step := input.step
	step.Pattern = "**"
	return errors.Join(err, input.studio.archive(ctx, plan, input.run, input.index, step, input.output))
}

func runActLocal(ctx context.Context, input stepExecution, run actRun, staged string) error {
	cache := filepath.Join(input.studio.root, "cache", "act")
	if err := os.MkdirAll(cache, 0700); err != nil {
		return err
	}
	if run.Artifacts && run.ArtifactPort == "" {
		listener, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return err
		}
		run.ArtifactPort = strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
		_ = listener.Close()
	}
	var event string
	if run.EventPath != "" {
		event = filepath.Join(run.source, run.EventPath)
	}
	args := run.args(run.dir, filepath.Join(run.source, run.Workflow), event, filepath.ToSlash(cache), staged)
	return process.Run(ctx, input.step.Path, run.dir, args, environmentPairs(input.step.Env), input.output, input.output)
}
