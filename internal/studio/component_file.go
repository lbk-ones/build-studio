package studio

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const fileComponent = "file-operation"

type fileOperation struct{}

var fileOperationNames = map[string]string{
	"move": "移动", "copy": "复制", "delete": "删除", "list": "列表查询", "tree": "递归列表",
}

func init() {
	stepComponents.register(componentRegistration{
		definition: Component{
			ID: fileComponent, Name: "文件操作", Category: "文件", Version: "1.0.0",
			Description: "移动、复制、删除文件或文件夹，也可将列表或递归目录结构写入日志。支持绝对路径、相对于项目工作目录的路径及变量引用。",
		},
		handler: fileOperation{}, order: 55,
	})
}

func (fileOperation) normalize(_ *Studio, step *Step) error {
	operation := step.Settings["operation"]
	if _, ok := fileOperationNames[operation]; !ok {
		return fmt.Errorf("请选择文件操作")
	}
	if !hasSettings(step.Settings, "source") {
		return fmt.Errorf("请填写文件路径")
	}
	settings := map[string]string{"operation": operation, "source": step.Settings["source"]}
	if operation == "move" || operation == "copy" {
		if !hasSettings(step.Settings, "destination") {
			return fmt.Errorf("请填写目标路径")
		}
		settings["destination"] = step.Settings["destination"]
	}
	step.Settings = settings
	step.Command, step.ToolVersion, step.Pattern, step.CredentialID, step.Args = "", "", "", "", nil
	return nil
}

func (operationHandler fileOperation) plan(p componentPlan, step Step, result *PlannedStep) error {
	if err := operationHandler.normalize(p.studio, &step); err != nil {
		return err
	}
	operation := step.Settings["operation"]
	listing := operation == "list" || operation == "tree"
	cleanupDir := ""
	if operation == "delete" {
		cleanupDir = p.cleanupDir
	}
	source, err := plannedFilePath(p, step.Settings["source"], listing, cleanupDir)
	if err != nil {
		return fmt.Errorf("文件路径 · %w", err)
	}
	result.Settings = map[string]string{"operation": operation, "source": source}
	result.Detail = fileOperationNames[operation] + " " + source
	if operation == "copy" || operation == "move" {
		dest, err := plannedFilePath(p, step.Settings["destination"], false, "")
		if err != nil {
			return fmt.Errorf("目标路径 · %w", err)
		}
		relative, err := filepath.Rel(source, dest)
		if err == nil && filepath.IsLocal(relative) {
			return fmt.Errorf("目标路径不能是源路径或其子路径")
		}
		result.Settings["destination"] = dest
		result.Detail += " → " + dest
	}
	return nil
}

func plannedFilePath(p componentPlan, input string, allowRoot bool, cleanupDir string) (string, error) {
	value, err := p.resolve(input)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(value) == "" || strings.ContainsRune(value, 0) {
		return "", fmt.Errorf("展开后的路径为空或包含无效字符")
	}
	if !filepath.IsAbs(value) {
		if !filepath.IsLocal(value) {
			return "", fmt.Errorf("请输入绝对路径或项目工作目录内的相对路径")
		}
		value = filepath.Join(p.dir, value)
	}
	value = filepath.Clean(value)
	relative, err := filepath.Rel(fileVolumeRoot(value), value)
	if err != nil || !filepath.IsLocal(relative) {
		return "", fmt.Errorf("路径无效：%s", value)
	}
	projectRelative, _ := filepath.Rel(value, p.dir)
	cleanup := sameWorkspacePath(cleanupDir, value)
	if !allowRoot && (relative == "." || filepath.IsLocal(projectRelative) && !cleanup) {
		return "", fmt.Errorf("请选择具体文件或文件夹，卷根目录、项目工作目录及其上级目录仅支持查询")
	}
	return value, nil
}

func sameWorkspacePath(workspace, target string) bool {
	relative, err := filepath.Rel(workspace, target)
	return workspace != "" && err == nil && relative == "."
}

func fileVolumeRoot(name string) string {
	for parent := filepath.Dir(name); parent != name; parent = filepath.Dir(name) {
		name = parent
	}
	return name
}

func openFileVolume(name string) (*os.Root, string, error) {
	volume := fileVolumeRoot(name)
	relative, err := filepath.Rel(volume, name)
	if err != nil {
		return nil, "", err
	}
	root, err := os.OpenRoot(volume)
	return root, relative, err
}

func (fileOperation) execute(ctx context.Context, input stepExecution) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	settings := input.step.Settings
	sourcePath, destPath := settings["source"], settings["destination"]
	root, source, err := openFileVolume(sourcePath)
	if err != nil {
		return err
	}
	defer root.Close()
	input.output.Note("%s", input.step.Detail)
	switch settings["operation"] {
	case "delete":
		if err := checkFileParents(root, source); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		// RemoveAll 对缺失的路径成功返回，重复执行删除时无需特殊处理。
		return root.RemoveAll(source)
	case "list", "tree":
		if err := checkFileParents(root, source); err != nil {
			return err
		}
		info, err := root.Lstat(source)
		if err != nil {
			return err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			input.output.Note("%s", info.Name())
			return input.output.Err()
		}
		return logFileListing(ctx, root.FS(), source, settings["operation"] == "tree", input.output)
	case "move", "copy":
		if err := checkFileParents(root, source); err != nil {
			return err
		}
		destRoot, dest, err := openFileVolume(destPath)
		if err != nil {
			return err
		}
		defer destRoot.Close()
		if err := checkFileParents(destRoot, dest); err != nil {
			return err
		}
		if err := ensureFileDestinationEmpty(destRoot, dest); err != nil {
			return err
		}
		if settings["operation"] == "move" {
			destFromSourceVolume, err := filepath.Rel(fileVolumeRoot(sourcePath), destPath)
			if err != nil {
				return fmt.Errorf("不能跨卷移动，请使用复制和删除步骤")
			}
			return root.Rename(source, destFromSourceVolume)
		}
		staging := filepath.Join(filepath.Dir(dest), ".buildstudio-copy-"+id())
		if err := destRoot.Mkdir(staging, 0700); err != nil {
			return err
		}
		defer destRoot.RemoveAll(staging)
		copyPath := filepath.Join(staging, "entry")
		if err := copyFileEntry(ctx, root, source, destRoot, copyPath); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := ensureFileDestinationEmpty(destRoot, dest); err != nil {
			return err
		}
		return destRoot.Rename(copyPath, dest)
	default:
		return fmt.Errorf("未知文件操作")
	}
}

func checkFileParents(root *os.Root, name string) error {
	for parent := filepath.Dir(name); parent != "."; parent = filepath.Dir(parent) {
		info, err := root.Lstat(parent)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("上级路径须为普通目录：%s", parent)
		}
	}
	return nil
}

func ensureFileDestinationEmpty(root *os.Root, dest string) error {
	_, err := root.Lstat(dest)
	if err == nil {
		return fmt.Errorf("目标路径已存在：%s", dest)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func copyFileEntry(ctx context.Context, root *os.Root, source string, destRoot *os.Root, dest string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	info, err := root.Lstat(source)
	if err != nil {
		return err
	}
	if info.IsDir() {
		if err := destRoot.Mkdir(dest, 0700); err != nil {
			return err
		}
		entries, err := fs.ReadDir(root.FS(), filepath.ToSlash(source))
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if err := copyFileEntry(ctx, root, filepath.Join(source, entry.Name()), destRoot, filepath.Join(dest, entry.Name())); err != nil {
				return err
			}
		}
		return destRoot.Chmod(dest, info.Mode().Perm())
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("仅支持复制普通文件和文件夹：%s", source)
	}
	in, err := root.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := destRoot.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, &contextReader{ctx: ctx, reader: in})
	return errors.Join(copyErr, out.Close())
}

func logFileListing(ctx context.Context, root fs.FS, source string, tree bool, output *logWriter) error {
	source = filepath.ToSlash(source)
	return fs.WalkDir(root, source, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		label := path.Base(name)
		if entry.IsDir() {
			label += "/"
		}
		if name == source {
			output.Note("%s", label)
			return output.Err()
		}
		relative := strings.TrimPrefix(name, source+"/")
		if source == "." {
			relative = name
		}
		output.Note("%s%s", strings.Repeat("  ", 1+strings.Count(relative, "/")), label)
		if entry.IsDir() && !tree {
			return fs.SkipDir
		}
		return output.Err()
	})
}
