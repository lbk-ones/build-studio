package studio

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"

	p "build-studio/pkg/agentprotocol"
	"golang.org/x/crypto/ssh"
)

// 部署命令仅包含校验过的路径和数字端口，密钥与口令始终走 SFTP。
type deployHost struct {
	arch    string
	root    bool
	dir     string
	service string
}

const deployInspect = `uname -s && uname -m && id -u && printf '%s\n' "$HOME"`

var deployHome = regexp.MustCompile(`^/[A-Za-z0-9_./+-]+$`)

func inspectDeployHost(conn *ssh.Client, port string, autostart bool) (deployHost, error) {
	var target deployHost
	session, err := conn.NewSession()
	if err != nil {
		return target, err
	}
	defer session.Close()
	output, err := session.Output(deployInspect)
	if err != nil {
		return target, fmt.Errorf("无法获取服务器平台：%w", err)
	}
	return parseDeployHost(string(output), port, autostart)
}

func parseDeployHost(output, port string, autostart bool) (deployHost, error) {
	var target deployHost
	lines := strings.Split(strings.TrimSuffix(output, "\n"), "\n")
	if len(lines) != 4 || lines[0] != "Linux" {
		return target, errors.New("自动部署仅支持 Linux x64 和 ARM64，请检查 SSH 登录环境")
	}
	switch lines[1] {
	case "x86_64", "amd64":
		target.arch = "amd64"
	case "aarch64", "arm64":
		target.arch = "arm64"
	default:
		return target, errors.New("自动部署仅支持 Linux x64 和 ARM64")
	}
	uid, err := strconv.ParseUint(lines[2], 10, 32)
	if err != nil || !deployHome.MatchString(lines[3]) || path.Clean(lines[3]) != lines[3] {
		return target, errors.New("无法识别 SSH 用户或其主目录，请使用标准 Linux 主目录")
	}
	p, err := strconv.ParseUint(port, 10, 16)
	if err != nil || p == 0 || strconv.Itoa(int(p)) != port {
		return target, errors.New("Agent 端口无效")
	}
	target.root = uid == 0
	name := "buildstudio-agent-" + port
	target.dir = path.Join(lines[3], name)
	if autostart {
		target.service = name + ".service"
	}
	return target, nil
}

func (target deployHost) systemctl() string {
	if target.root {
		return "systemctl --no-ask-password"
	}
	return "systemctl --user --no-ask-password"
}

func (target deployHost) check(conn *ssh.Client, port string) error {
	script := fmt.Sprintf(`command -v sha256sum >/dev/null || exit 40
if [ -e %[1]s ] || [ -L %[1]s ]; then exit 41; fi
if command -v ss >/dev/null && ss -H -ltn 'sport = :%[2]s' | grep -q .; then exit 42; fi
`, target.dir, port)
	if target.service == "" {
		script += "command -v nohup >/dev/null || exit 43\n"
	} else {
		script += fmt.Sprintf(`state=$(%s show --property=LoadState --value %s)
case "$state" in
  not-found) ;;
  "") exit 44 ;;
  *) exit 45 ;;
esac
`, target.systemctl(), target.service)
		if !target.root {
			script += "command -v loginctl >/dev/null || exit 44\n"
		}
	}
	session, err := conn.NewSession()
	if err != nil {
		return err
	}
	defer session.Close()
	err = session.Run(script)
	if exit, ok := errors.AsType[*ssh.ExitError](err); ok {
		switch exit.ExitStatus() {
		case 40:
			return errors.New("服务器缺少 sha256sum，无法校验上传文件")
		case 41:
			return fmt.Errorf("%s 已存在，为避免覆盖已停止部署", target.dir)
		case 42:
			return fmt.Errorf("Agent 端口 %s 已被占用", port)
		case 43:
			return errors.New("服务器缺少 nohup，无法后台启动")
		case 44:
			return errors.New("无法访问 systemd，请检查 SSH 用户的服务管理权限，或关闭开机自启")
		case 45:
			return fmt.Errorf("已有同名服务 %s，未覆盖", target.service)
		}
	}
	if err != nil {
		return fmt.Errorf("检查部署环境失败：%w", err)
	}
	return nil
}

// 先完成文件校验，再改变用户的登录设置。无权启用时仍可清理文件并重试。
func enableDeployLinger(conn *ssh.Client) error {
	session, err := conn.NewSession()
	if err != nil {
		return err
	}
	defer session.Close()
	if err := session.Run(`[ "$(loginctl show-user "$(id -u)" -p Linger --value)" = yes ] ||
loginctl --no-ask-password enable-linger "$(id -un)"`); err != nil {
		return fmt.Errorf("无法启用用户开机自启，请管理员为该 SSH 用户启用 linger，或关闭开机自启：%w", err)
	}
	return nil
}

func (target deployHost) unit() string {
	wantedBy := "default.target"
	if target.root {
		wantedBy = "multi-user.target"
	}
	return fmt.Sprintf(`[Unit]
Description=Build Studio Agent
After=network.target

[Service]
Type=simple
WorkingDirectory=%[1]s
ExecStart=%[1]s/buildstudio-agent --home %[1]s
UMask=0077
Restart=on-failure
RestartSec=5

[Install]
WantedBy=%[2]s
`, target.dir, wantedBy)
}

func (target deployHost) start(conn *ssh.Client) error {
	session, err := conn.NewSession()
	if err != nil {
		return err
	}
	defer session.Close()
	// 校验启动后的状态，避免仅凭后台命令提交成功就判定服务可用。
	script := "cd " + target.dir + " || exit 1\numask 077\n"
	log := target.dir + "/agent.log"
	if target.service == "" {
		script += `nohup ./buildstudio-agent --home "$PWD" </dev/null >agent.log 2>&1 &
pid=$!
sleep 1
kill -0 "$pid"
`
	} else {
		ctl := target.systemctl()
		script += fmt.Sprintf(`%[1]s enable %[2]s/%[3]s &&
%[1]s start %[3]s &&
%[1]s is-enabled --quiet %[3]s || exit 1
`, ctl, target.dir, target.service) + target.waitForService()
		log = "journalctl -u " + target.service
		if !target.root {
			log = "journalctl --user -u " + target.service
		}
	}
	if err := session.Run(script); err != nil {
		return fmt.Errorf("未能确认 Agent 启动，文件保留在 %s，请检查 %s：%w", target.dir, log, err)
	}
	return nil
}

func (target deployHost) runInDirectory(conn *ssh.Client, script string) error {
	session, err := conn.NewSession()
	if err != nil {
		return err
	}
	defer session.Close()
	return session.Run("cd " + target.dir + " || exit 1\numask 077\n" + script)
}

// 仅管理一键部署的服务或以原参数、原目录运行的独立进程。
func (target deployHost) checkRestart(conn *ssh.Client) error {
	script := `[ -f agent.log ] && [ ! -L agent.log ] && [ -d /proc/self ] && command -v nohup >/dev/null`
	if target.service != "" {
		script = fmt.Sprintf(`unit=$(%[1]s show --property=FragmentPath --value %[2]s) &&
[ "$unit" -ef "$PWD/%[2]s" ] &&
pid=$(%[1]s show --property=MainPID --value %[2]s) &&
{ [ "$pid" = 0 ] || [ "/proc/$pid/exe" -ef buildstudio-agent ]; }
`, target.systemctl(), target.service)
	}
	if err := target.runInDirectory(conn, script); err != nil {
		return fmt.Errorf("无法核对 %s 的原启动方式或服务归属，已停止操作：%w", target.dir, err)
	}
	return nil
}

// Type=simple 可能在 exec 完成前就返回 active。只轮询状态和目标程序的 inode，
// 不重复发送启动命令。真正的可用性还需通过新的 WebSocket 握手和 Ping 验证。
func (target deployHost) waitForService() string {
	return fmt.Sprintf(`i=0
while [ "$i" -lt 50 ]; do
  if %[1]s is-active --quiet %[2]s &&
     pid=$(%[1]s show --property=MainPID --value %[2]s) &&
     [ "$pid" -gt 0 ] && [ "/proc/$pid/exe" -ef buildstudio-agent ]; then
    exit 0
  fi
  i=$((i+1))
  sleep 0.1
done
exit 1
`, target.systemctl(), target.service)
}

func (target deployHost) restart(conn *ssh.Client, old string) error {
	if target.service != "" {
		return target.runInDirectory(conn, target.systemctl()+" restart "+target.service+" || exit 1\n"+target.waitForService())
	}
	// 历史版本的 nohup 安装没有 PID 文件。原地重启用当前程序，更新或回退用备份的 inode 核对进程，
	// 不以进程名或端口批量停止，也不影响同一程序的构建辅助进程。
	exe := "./buildstudio-agent"
	if old != "" {
		exe = updateDir + "/" + old
	}
	return target.runInDirectory(conn, "old="+exe+"\n"+restartBackground)
}

const stopBackground = `pid=
for exe in /proc/[0-9]*/exe; do
  [ "$exe" -ef "$old" ] || continue
  proc=${exe%/exe}
  [ "$proc/cwd" -ef "$PWD" ] || continue
  args=$(tr '\000' '\n' <"$proc/cmdline") || exit 1
  [ "$args" = "./buildstudio-agent
--home
$PWD" ] || continue
  [ -z "$pid" ] || exit 1
  pid=${proc##*/}
done
if [ -n "$pid" ] && [ "/proc/$pid/exe" -ef "$old" ]; then
  kill -TERM "$pid" || exit 1
  i=0
  while [ "/proc/$pid/exe" -ef "$old" ]; do
    [ "$i" -lt 100 ] || exit 1
    sleep 0.1
    i=$((i+1))
  done
fi
`

const restartBackground = stopBackground + `nohup ./buildstudio-agent --home "$PWD" </dev/null >>agent.log 2>&1 &
pid=$!
sleep 1
[ "/proc/$pid/exe" -ef buildstudio-agent ]
`

// 工作区可能含单独挂载或 bind mount。检查实际路径并拒绝跨挂载点清理。
const checkOverwriteDirectory = `[ "$(pwd -P)" = "$PWD" ] && [ ! -L "$PWD" ] &&
awk -v dir="$PWD" '$5 == dir || index($5, dir "/") == 1 { exit 1 }' /proc/self/mountinfo || exit 1
`

// 手动移走安装目录后，systemd 可能仍缓存旧 unit，且 disable 无法解析失效的链接。
// 只处理一键部署创建、仍精确指向原 unit 的悬空链接，不接管其他同名服务。
func (target deployHost) clearOrphanedUnit(conn *ssh.Client) error {
	unit := path.Base(target.dir) + ".service"
	base, wanted := "/etc/systemd/system", "multi-user.target.wants"
	if !target.root {
		base, wanted = path.Join(path.Dir(target.dir), ".config/systemd/user"), "default.target.wants"
	}
	session, err := conn.NewSession()
	if err != nil {
		return err
	}
	defer session.Close()
	script := fmt.Sprintf(`dir=%[1]s
unit=%[2]s
link=%[3]s/$unit
wants=%[3]s/%[4]s/$unit
[ ! -e "$dir" ] && [ ! -L "$dir" ] || exit 1
[ -L "$link" ] || [ -L "$wants" ] || exit 0
for file in "$link" "$wants"; do
  [ ! -e "$file" ] || exit 1
  [ ! -L "$file" ] || [ "$(readlink "$file")" = "$dir/$unit" ] || exit 1
done
fragment=$(%[5]s show --property=FragmentPath --value "$unit")
case "$fragment" in ""|"$link"|"$dir/$unit") ;; *) exit 1 ;; esac
state=$(%[5]s show --property=ActiveState --value "$unit")
case "$state" in
  inactive) ;;
  failed) %[5]s reset-failed "$unit" || exit 1 ;;
  *) exit 1 ;;
esac
for file in "$wants" "$link"; do
  [ -L "$file" ] || continue
  [ ! -e "$file" ] && [ "$(readlink "$file")" = "$dir/$unit" ] && unlink "$file" || exit 1
done
%[5]s daemon-reload && [ "$(%[5]s show --property=LoadState --value "$unit")" = not-found ]
`, target.dir, unit, base, wanted, target.systemctl())
	if err := session.Run(script); err != nil {
		return fmt.Errorf("无法确认或清理 %s 残留的 systemd 链接，请核对原服务状态和归属：%w", unit, err)
	}
	return nil
}

func (target deployHost) stopForOverwrite(conn *ssh.Client) error {
	script := checkOverwriteDirectory + `command -v flock >/dev/null && [ -f agent.lock ] && [ ! -L agent.lock ] || exit 1
`
	// Agent 在运行期间独占 agent.lock，停服后再次确认没有进程使用旧目录。
	const stopped = "flock -n agent.lock true || exit 1\n"
	if target.service == "" {
		script += "old=./buildstudio-agent\n" + stopBackground + stopped
	} else {
		// enable 使用目录内的 unit 绝对路径。disable 同时移除自启和 unit 链接，
		// 即使本次改为 nohup，也必须确认旧服务已从 systemd 卸载。
		script += fmt.Sprintf(`%[1]s stop %[2]s || exit 1
%[3]sif %[1]s is-failed --quiet %[2]s; then
  %[1]s reset-failed %[2]s || exit 1
fi
%[1]s disable %[2]s &&
%[1]s daemon-reload &&
[ "$(%[1]s show --property=LoadState --value %[2]s)" = not-found ]
`, target.systemctl(), target.service, stopped)
	}
	if err := target.runInDirectory(conn, script); err != nil {
		return fmt.Errorf("无法安全停止并清除原服务，请检查安装目录的挂载点、agent.lock 和服务状态；未清空 %s：%w", target.dir, err)
	}
	return nil
}

// 只清理本次移走、带维护锁的旧安装。禁止清理当前安装、符号链接或其他路径。
func (target deployHost) removePrevious(conn *ssh.Client, previous string) error {
	suffix, ok := strings.CutPrefix(previous, target.dir+".previous-")
	if !ok || !p.ValidID(suffix) {
		return errors.New("旧安装路径无效")
	}
	target.dir = previous
	return target.runInDirectory(conn, checkOverwriteDirectory+`
[ -d .buildstudio-update ] && [ ! -L .buildstudio-update ] &&
[ -f buildstudio-agent ] && [ -f agent.json ] &&
[ "$PWD" = `+previous+` ] && cd .. &&
rm -rf --one-file-system -- `+previous)
}
