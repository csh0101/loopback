# 回环（Loopback）安装与使用

本文对应 `impl/v1` 的现行 macOS App、`loopbackd` 后台服务和 `loopbackctl`，不是仓库根目录 README 中的早期 HTML 原型。

核对基线：`e87bfb5cc4cfeacdd86c5472b0faf98ffa6f1065`。旧 `main` 分支可能仍只有原型，不能用来代替本文所述版本。

## 1. 环境要求

- Apple Silicon Mac，macOS 14.0 或更高版本。
- Command Line Tools 即可，不要求安装完整 Xcode。
- Go 1.23 或更高版本；`server/go.mod` 的最低版本是 1.23。
- Swift 6.4 或兼容更新版本的编译工具链。MBP 上用 swift.org 的 Swift 6.4.3 验收，Mac mini 上用 Command Line Tools 自带的 Swift 6.4（swiftlang-6.4.0.34.1）也能完整构建；MBP 上旧 Swift 6.0.3 构建失败，其他旧版本未验证。
- `git`、`curl`、`unzip`、`codesign`、`launchctl` 等 macOS 常用工具。

构建脚本固定 `GOOS=darwin GOARCH=arm64 CGO_ENABLED=0`、`GOTOOLCHAIN=local`，不会自动下载另一套 Go 工具链。Go 模块按 `server/go.mod` 获取；Swift 代码没有第三方 Package 依赖。

如果只从 swift.org 下载并解压官方工具链，不必替换 Xcode，可在构建前执行：

```sh
export PATH=/path/to/swift-6.4.3/usr/bin:$PATH
swift --version  # 确认使用 Swift 6.4.x
```

检查环境：

```sh
uname -m                 # 应为 arm64
sw_vers                  # macOS 应 >= 14.0
xcode-select -p
go version               # 应 >= 1.23
swift --version
```

## 2. 获取并核对代码

应从可信的 `impl/v1` 仓库或 Git bundle 获取，不要直接假设公开 `main` 就是当前实现。

```sh
# 从受控渠道取得 bundle 后，先核对其 SHA-256 和 Git 历史
shasum -a 256 -c loopback-impl-v1-e87bfb5.gitbundle.sha256

# 在一个 Git 仓库中验证 bundle
git bundle verify loopback-impl-v1-e87bfb5.gitbundle

# 克隆并核对精确提交
git clone --branch impl/v1 loopback-impl-v1-e87bfb5.gitbundle loopback
cd loopback
git rev-parse HEAD
# 必须输出：e87bfb5cc4cfeacdd86c5472b0faf98ffa6f1065
git status --short --branch
```

如果 HEAD 不一致，停止构建，先核对代码来源。不要把早期 `index.html` 原型当成现行 App 安装。

## 3. 检查、构建和安装

### 3.1 完整检查

```sh
# 默认写 /tmp/loopback-check.log，也可以显式指定
LOOPBACK_CHECK_LOG=/tmp/loopback-check.log scripts/check.sh
```

检查包括：Go 格式、vet、竞态测试、分层约束、Swift build/test 和协议金样例。命令行测试可能因屏幕休眠影响 Popover 测试，先保持显示器唤醒；只有 TestingMacros 的已知工具链错误会按脚本限定重试，其他失败不应靠反复重跑掩盖。

### 3.2 只构建，不安装

```sh
scripts/build-app.sh --no-install
```

产物是 `dist/Loopback.app`，其中包含 Swift App、Go 版 `loopbackd` 和 `loopbackctl`，并做 ad-hoc 签名与 `codesign --verify --deep --strict` 校验。

如需在版本字符串里标记代码来源，可使用脚本已有变量：

```sh
LOOPBACK_VERSION=0.1.0+e87bfb5 scripts/build-app.sh --no-install
```

`LOOPBACK_BUILD` 可另行覆盖构建号；默认是当前 Git 提交数。

### 3.3 开发安装

```sh
# 如使用了来源版本标记，安装时保持一致
LOOPBACK_VERSION=0.1.0+e87bfb5 scripts/install-dev.sh
```

这个脚本会：

1. 构建并安装到 `~/Applications/Loopback.app`，在 LaunchServices 登记；
2. 停止旧的 `dev.loopback.loopbackd` 服务；
3. 启动 App，由 App 安装/更新数据目录中的二进制、写 LaunchAgent 并启动后台服务；
4. 创建 `~/.local/bin/loopbackctl` 符号链接，并注册 App 的登录项。

主要路径：

| 内容 | 路径 |
|---|---|
| App | `~/Applications/Loopback.app` |
| CLI | `~/.local/bin/loopbackctl` |
| LaunchAgent | `~/Library/LaunchAgents/dev.loopback.loopbackd.plist` |
| 后台服务标签 | `dev.loopback.loopbackd` |
| 默认数据目录 | `~/Library/Application Support/Loopback` |
| 数据目录中的二进制 | `<data_dir>/bin/loopbackd`、`<data_dir>/bin/loopbackctl` |
| 智能体凭据 | `~/.config/loopback/credentials.json` |

安装前无需配置真实飞书，也不要为了验证而读取或填入真实凭据。

## 4. 启动、停止和状态

### 4.1 启动 App 与后台服务

```sh
open ~/Applications/Loopback.app
```

App 应在菜单栏出现「回环」入口。服务未启动时，可在 App 中使用启动服务入口，或执行：

```sh
launchctl bootstrap "gui/$(id -u)" ~/Library/LaunchAgents/dev.loopback.loopbackd.plist
launchctl kickstart -k "gui/$(id -u)/dev.loopback.loopbackd"
```

### 4.2 查看后台状态

```sh
~/.local/bin/loopbackctl status
# 需要结构化输出时
~/.local/bin/loopbackctl status --json
```

正常文本示例为 `回环服务运行中 mode=normal version=...`；JSON 应有 `healthy=true`。匿名调用只显示健康信息，使用已注册身份 `--agent <name>` 时可看到更多状态。

同时核对 launchd：

```sh
launchctl print "gui/$(id -u)/dev.loopback.loopbackd"
```

`status` 正常但 launchd 中不存在服务，或服务存在但 CLI 报 `CLI_UNAVAILABLE`，都不是正常状态，应分别检查服务注册和 socket。

### 4.3 App 与后台服务的关系

- App 负责菜单栏界面、通知、设置和用户验收；`loopbackd` 负责事项、数据库、来源和 CLI 通信。
- App 退出后，后台服务仍由 launchd 常驻，事项不会因此消失。
- 后台服务崩溃时，`KeepAlive.SuccessfulExit=false` 会让 launchd 按 `ThrottleInterval=10` 拉起。
- App 没有单独的「退出」菜单；关闭 Popover 不等于停止后台服务。
- 在「系统设置 › 通用 › 登录项」里禁用服务后，App 会提示服务被禁用，不会无限重连。

### 4.4 停止与恢复

只停止后台服务：

```sh
launchctl bootout "gui/$(id -u)/dev.loopback.loopbackd"
```

恢复：

```sh
launchctl enable "gui/$(id -u)/dev.loopback.loopbackd" 2>/dev/null || true
launchctl bootstrap "gui/$(id -u)" ~/Library/LaunchAgents/dev.loopback.loopbackd.plist
launchctl kickstart -k "gui/$(id -u)/dev.loopback.loopbackd"
~/.local/bin/loopbackctl status
```

如果 `print-disabled` 显示服务被禁用，先 `enable` 再 `bootstrap`；不要反复执行同一失败命令。

仅关闭 App 进程而不动后台服务，可用 `pkill -x Loopback`。这不是停止 `loopbackd` 的方法。

## 5. 基本操作

### 5.1 在 App 中处理事项

1. 点击菜单栏「回环」，再点「快速记录」。
2. 输入事项标题，选择「我自己」或「待领取」，然后记录。
3. 在列表中打开事项，可查看来源、执行者、进度、成果和时间线。
4. 「稍后」会搁置；「标记完成」由用户确认后才会闭环并移入「已闭环事项」。

核心原则是：**智能体提交成果不等于事项完成，只有用户可以验收、闭环。**

### 5.2 智能体通过 CLI 处理事项

首次接入时，让智能体执行：

```sh
~/.local/bin/loopbackctl register --agent <name> --wait 300
```

同时在 App 的「设置 › 智能体接入」中同意接入。凭据写入 `~/.config/loopback/credentials.json`，不要打印或转发该文件。名称已被占用时，需要在 App 中重新发放凭据，再使用 `register --code <6位码>`。

让智能体先读现行 Skill：

```sh
~/.local/bin/loopbackctl skill print
```

其源文件是仓库中的 `skill/loopback-tasks/SKILL.md`。典型流程：

```sh
# 领取事项；记录输出中的 TASK、LEASE 和 CURSOR
~/.local/bin/loopbackctl --agent <name> tasks next --wait 300

# 查看事项、报计划和进度
~/.local/bin/loopbackctl --agent <name> tasks get <TASK>
~/.local/bin/loopbackctl --agent <name> tasks plan <TASK> --lease=<LEASE> \
  --step "理解需求" --step "执行" --step "验证"
~/.local/bin/loopbackctl --agent <name> tasks progress <TASK> --lease=<LEASE> --step 0
~/.local/bin/loopbackctl --agent <name> tasks progress <TASK> --lease=<LEASE> --done

# 提交后进入等待验收，不会自动完成
~/.local/bin/loopbackctl --agent <name> tasks submit <TASK> \
  --lease=<LEASE> --summary "改动、验证和残余风险"
```

租约只用于当前执行轮次，提交后由用户在 App 中验收。`tasks release` 只释放执行权，也不等于完成。

### 5.3 沙箱中的智能体

CLI 默认连接：

```text
~/Library/Application Support/Loopback/run/loopbackd.sock
```

首次注册还需要写 `~/.config/loopback`。沙箱环境必须允许访问实际 socket 和该凭据目录；否则会出现 `CLI_SOCKET_DENIED` 或 `CLI_CREDENTIALS_WRITE`，不应反复重试。具体放行键名以所用智能体工具的当前文档为准。

## 6. 日志与排障

| 内容 | 位置 |
|---|---|
| 服务主日志，JSON Lines | `~/Library/Application Support/Loopback/logs/loopbackd.log` |
| launchd 标准错误 | `~/Library/Application Support/Loopback/logs/loopbackd.stderr.log` |
| 完整检查日志 | 默认 `/tmp/loopback-check.log`，可用 `LOOPBACK_CHECK_LOG` 修改 |
| 构建日志 | 用 shell 重定向自行保存，例如 `/tmp/loopback-build.log` |

示例：

```sh
tail -n 100 ~/Library/Application\ Support/Loopback/logs/loopbackd.log
tail -n 100 ~/Library/Application\ Support/Loopback/logs/loopbackd.stderr.log
~/.local/bin/loopbackctl status --json
```

服务主日志按大小轮转；第三方 SDK 日志会经过脱敏适配器。仍不要把原始日志、数据库、租约或凭据文件公开转发。

常见处理：

- `CLI_UNAVAILABLE`：先查 App 和 launchd，再查 socket 是否存在、是否被沙箱阻止。
- `CLIENT_PENDING_APPROVAL`：在 App 中同意接入。
- `CLIENT_NAME_TAKEN`：在 App 中重新发放凭据，再 `register --code`。
- 服务被登录项禁用：`launchctl print-disabled "gui/$(id -u)"`，确认后先 `enable`。
- 数据库或配置异常：服务可能进入降级模式，用 `status --json` 查看 `degraded_reason`，不要覆盖原数据文件。

## 7. 升级、回退与卸载

### 7.1 升级

在核对过的新提交上重新执行检查、构建和 `scripts/install-dev.sh`。App 启动时会按内置版本更新数据目录中的二进制并重建 LaunchAgent。构建前保存当前提交号和验收日志，避免无法辨认安装来源。

### 7.2 回退

先记录当前数据目录和版本，再检出已知的旧提交，完整检查后重新安装。可用版本标记区分同一 `0.1.0` 下的不同构建，避免 App 误判二进制已经一致。不要只替换 App 外壳而忘记检查后台服务版本。

### 7.3 卸载

默认保留事项数据和智能体凭据，便于以后恢复：

```sh
# 停后台服务
launchctl bootout "gui/$(id -u)/dev.loopback.loopbackd" 2>/dev/null || true
pkill -x Loopback 2>/dev/null || true

# 在「系统设置 › 通用 › 登录项」中关闭回环的自动启动

# 删除程序入口，不删除数据
rm -f ~/Library/LaunchAgents/dev.loopback.loopbackd.plist
rm -f ~/.local/bin/loopbackctl
rm -rf ~/Applications/Loopback.app
/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister \
  -u ~/Applications/Loopback.app 2>/dev/null || true
```

需要彻底清除时，先自行备份并确认不再需要以下内容，再另行处理：

- `~/Library/Application Support/Loopback`（事项、数据库、成果、日志）
- `~/.config/loopback`（智能体凭据）

不要在卸载说明中直接对数据目录执行 `rm -rf`。

## 8. 当前已知限制

以下是本基线已有的边界，不应把构建成功理解为这些方面全部通过：

1. 飞书群消息存在真实丢失记录；「@我」、关键词和 RI-12 的真机验证未完成。不要用真实工作群消息做基本验收。
2. 断网 5 分钟恢复、休眠 30 分钟、重新登录后自动启动、两个 Claude Code 会话并发仍未验证。
3. lark-bridge 已恢复运行，但事件总线出现需要手动拉起的现象；多连接分发和残留会话仍需排查。
4. 回复面板的智能引号会把直引号改成弯引号。
5. 快速记录与指派选项仍有部分 Accessibility 标签不足。
6. 飞书缺少 contact 权限时，发送者名会回退为 open_id；企业名权限还存在平台生效状态差异。
7. 当前是面向指定 Mac 的开发构建，ad-hoc 签名，不是公证后的正式分发包；构建脚本只生成 Apple Silicon 版本。

规格与验收证据分别见 `SPEC.md`、`docs/IMPLEMENTATION.md`；智能体的具体操作约束以 `skill/loopback-tasks/SKILL.md` 为准。
