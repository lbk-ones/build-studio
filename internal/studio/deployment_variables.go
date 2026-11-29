package studio

var deploymentVariables = []GlobalVariable{
	deploymentVariable("java", "Java", "app.jar", `command -v java >/dev/null || deploy_error '找不到 Java 运行时'`),
	deploymentVariable("go", "Go", "app", `[ -x "$entry" ] || deploy_error "Go 制品没有执行权限：$DEPLOY_ENTRY"`),
	deploymentVariable("python", "Python", "app.py", `python3 -m venv .venv
if [ -f requirements.txt ]; then
    .venv/bin/python -m pip install -r requirements.txt
fi`),
	deploymentVariable("nodejs", "Node.js", "server.js", `command -v node >/dev/null || deploy_error '找不到 Node.js 运行时'
if [ -f package-lock.json ]; then
    npm ci --omit=dev
fi`),
}

func deploymentVariable(name, language, entry, prepare string) GlobalVariable {
	name = "deploy." + name + "_"
	return GlobalVariable{
		ID:        builtinVariableIDPrefix + name,
		Name:      name,
		Builtin:   true,
		ValueType: "ssh",
		Value: "# " + language + " · Linux/systemd 部署脚本\n" +
			"# 在 DEPLOY_ROOT/releases 下的独立发布目录中解包并执行。\n" +
			"# 设置 DEPLOY_ROOT 和已配置的 DEPLOY_SERVICE。\n" +
			"# 可用 DEPLOY_ENTRY 指定制品入口，服务从 DEPLOY_ROOT/current 启动。\n" +
			deploymentSetup + "\n" +
			`if [ -z "$DEPLOY_ENTRY" ]; then DEPLOY_ENTRY=` + entry + "; fi\n" +
			deploymentCheckEntry + "\n" + prepare + "\n\n" + deploymentActivate,
	}
}

const deploymentSetup = `(
set +u
set -e
deploy_error() {
    printf '%s\n' "$*" >&2
    exit 1
}

case "$DEPLOY_ROOT" in
    /*) ;;
    *) deploy_error '请设置 DEPLOY_ROOT 为应用目录的绝对路径' ;;
esac
case "$DEPLOY_SERVICE" in
    -*|*[!a-zA-Z0-9_.@-]*) deploy_error 'DEPLOY_SERVICE 包含无效字符' ;;
    *.service) ;;
    *) deploy_error '请设置 DEPLOY_SERVICE 为已配置的 .service 单元' ;;
esac

root=$(cd -- "$DEPLOY_ROOT" && pwd -P)
release=$(pwd -P)
case "$release/" in
    "$root"/releases/*/) ;;
    *) deploy_error '请在 DEPLOY_ROOT/releases 下的独立发布目录中执行' ;;
esac

exec 9>"$root/.buildstudio-deploy.lock"
flock 9
state=$(systemctl show --property=LoadState --value -- "$DEPLOY_SERVICE")
[ "$state" = loaded ] || deploy_error "服务未加载：$DEPLOY_SERVICE"

current="$root/current"
previous=
if [ -L "$current" ]; then
    previous=$(readlink -- "$current")
elif [ -e "$current" ]; then
    deploy_error "发布链接位置已被占用：$current"
fi
`

const deploymentCheckEntry = `case "$DEPLOY_ENTRY" in
    /*|..|../*|*/..|*/../*) deploy_error 'DEPLOY_ENTRY 必须是发布目录内的相对路径' ;;
esac
entry="./$DEPLOY_ENTRY"
[ -f "$entry" ] || deploy_error "找不到部署入口：$DEPLOY_ENTRY"`

const deploymentActivate = `pending=$(mktemp -d -- "$root/.buildstudio-deploy.XXXXXXXX")
trap 'rm -f -- "$pending/current"; rmdir -- "$pending"' EXIT
ln -s -- "$release" "$pending/current"
mv -Tf -- "$pending/current" "$current"

if systemctl restart -- "$DEPLOY_SERVICE" && systemctl is-active --quiet -- "$DEPLOY_SERVICE"; then
    printf '部署完成：%s\n' "$release"
    exit 0
fi

if [ -n "$previous" ]; then
    ln -s -- "$previous" "$pending/current"
    mv -Tf -- "$pending/current" "$current"
    systemctl restart -- "$DEPLOY_SERVICE" && systemctl is-active --quiet -- "$DEPLOY_SERVICE" ||
        deploy_error '部署失败，已恢复旧发布链接，但旧服务未能启动'
else
    rm -f -- "$current"
fi
deploy_error '部署失败，已恢复原发布链接状态'
)`
