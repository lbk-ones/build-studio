package agentwire

import (
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

type sourceFilter struct {
	git    bool
	prefix string
	rules  map[string][]ignoreRule
	extra  []ignoreRule
}

type ignoreRule struct {
	pattern                    string
	dirOnly, include, relative bool
}

func parseRules(text string) []ignoreRule {
	var rules []ignoreRule
	for _, line := range strings.Split(strings.TrimPrefix(text, "\ufeff"), "\n") {
		line = strings.TrimSuffix(line, "\r")
		for strings.HasSuffix(line, " ") && !strings.HasSuffix(line, "\\ ") {
			line = strings.TrimSuffix(line, " ")
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		rule := ignoreRule{include: strings.HasPrefix(line, "!"), dirOnly: strings.HasSuffix(line, "/")}
		line = strings.TrimSuffix(strings.TrimPrefix(line, "!"), "/")
		rule.relative = strings.Contains(line, "/")
		rule.pattern = strings.TrimPrefix(line, "/")
		if rule.pattern != "" {
			rules = append(rules, rule)
		}
	}
	return rules
}

func ValidateExcludes(text string) error {
	for _, rule := range parseRules(text) {
		if !doublestar.ValidatePattern(rule.pattern) {
			return fmt.Errorf("源码包排除规则无效 %q", rule.pattern)
		}
	}
	return nil
}

// When the project's working directory is a subdirectory, parent .gitignore
// rules still apply. Custom patterns remain relative to the uploaded directory.
func (f *sourceFilter) loadParents(project, source string) error {
	rel, err := filepath.Rel(project, source)
	if err != nil || !filepath.IsLocal(rel) {
		return fmt.Errorf("源码工作目录必须位于项目内")
	}
	root, err := os.OpenRoot(project)
	if err != nil {
		return err
	}
	defer root.Close()
	dir := "."
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		if err := f.load(root, dir); err != nil {
			return err
		}
		dir = path.Join(dir, part)
		if f.gitIgnored(dir, true) {
			return fmt.Errorf("工作目录 %s 已被 .gitignore 排除，请确认源码包过滤设置", dir)
		}
	}
	f.prefix = dir
	return nil
}

func (f *sourceFilter) load(root *os.Root, dir string) error {
	file := filepath.FromSlash(path.Join(dir, ".gitignore"))
	info, err := root.Lstat(file)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > 16<<20 {
		return fmt.Errorf("无法读取忽略规则 %s", file)
	}
	data, err := root.ReadFile(file)
	if err != nil {
		return err
	}
	f.rules[path.Join(f.prefix, dir)] = parseRules(string(data))
	return nil
}

func matchRules(rules []ignoreRule, name string, dir, ignored bool) bool {
	for _, rule := range rules {
		if rule.dirOnly && !dir {
			continue
		}
		value := name
		if !rule.relative {
			value = path.Base(name)
		}
		if ok, _ := doublestar.Match(rule.pattern, value); ok {
			ignored = !rule.include
		}
	}
	return ignored
}

// Apply parent rules before nested ones. WalkDir prunes excluded directories.
func (f *sourceFilter) excluded(name string, dir bool) bool {
	if name == "." {
		return false
	}
	ignored := f.git && f.gitIgnored(path.Join(f.prefix, name), dir)
	return matchRules(f.extra, name, dir, ignored)
}

func (f *sourceFilter) gitIgnored(name string, dir bool) bool {
	ignored := false
	base, relative := ".", name
	for {
		ignored = matchRules(f.rules[base], relative, dir, ignored)
		part, rest, more := strings.Cut(relative, "/")
		if !more {
			break
		}
		base, relative = path.Join(base, part), rest
	}
	return ignored
}
