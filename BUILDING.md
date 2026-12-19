# 构建与发布

维护者手动验证功能、性能和体积。现有 CodeQL 工作流会在推送、PR 和定时任务中运行分析，包含 Linux、Windows 和 FreeBSD 的 Go 构建。普通提交和 PR 不下载 OpenWrt SDK，也不生成发布包。

`go.mod` 声明 Go 语言的最低版本，`.go-version` 固定通用程序与 OpenWrt 的发布编译器。Docker 构建使用 Dockerfile 独立固定的 Go 镜像和摘要。比较体积或性能时应固定编译器、构建参数、输入和目标架构。可执行文件长度、压缩包大小、安装占用及进程常驻内存分别统计。

正式发布由 `release.yml` 编排。预检确定标签、提交和构建时间后，五个 runner 并行编译。每组先构建通用程序，再构建 OpenWrt 程序，使相同平台和 CPU 参数的目标在同一台 runner 上复用 Go 依赖缓存。版本、目标标识和入口仍分别链接。

| 分组 | 通用程序 | OpenWrt |
| --- | --- | --- |
| x86 | Linux amd64、386 | amd64、386 SSE2、386 软浮点 |
| arm | Linux arm64、armv5、armv6、armv7 | 同四组 ABI |
| mips | Linux mips、mipsle 的软浮点和硬浮点版本 | mips、mipsle 软浮点 |
| mips64 | Linux mips64、mips64le | mips64、mips64le 软浮点 |
| other | Linux riscv64，Windows amd64、arm64 | riscv64、loong64 |

`scripts/release-group.sh` 统一分组。不设置 `RELEASE_GROUP` 时，原有本地构建命令仍构建全部目标。Debian 包直接使用归档前的同一可执行文件。工作流合并各组文件后运行 `sh scripts/build-release.sh --assemble`，统一生成通用更新清单和校验和。

## OpenWrt 软件包

`scripts/openwrt-targets.json` 保存 Go ABI、包架构和包格式的映射。61 个软件包对应 13 组 Go ABI。每组编译一次 `cmd/rule-bot-client-openwrt`，IPK 与 APK 复用同一静态程序。

包中 `/usr/libexec/rule-bot-client-openwrt` 是管理入口，`/usr/bin/rule-bot-client` 是指向它的相对链接，程序按启动名称选择入口。前者供 rpcd、安装脚本和更新任务使用，后者由 procd 以 nobody 身份运行。两者保留各自的启动方式，管理动作无需常驻进程。OpenWrt 的升级由包管理器完成。重建旧标签时，构建脚本仍支持旧版的两个独立程序。

LuCI 的菜单地址和翻译域保持不变。打包时按软件包版本及修订号生成资源目录，改写菜单的视图路径、JavaScript 模块引用和样式地址，防止浏览器复用旧脚本。更新页面文案后用 `node scripts/openwrt-i18n.js pot openwrt/package/luci-app-rule-bot-client` 生成模板，同时维护简中翻译。

IPK 和 APK 各使用一个相应版本的官方 SDK，保留原生包格式、LuCI 目录、依赖、配置保留清单和生命周期脚本。SDK 用作打包环境，包内程序的目标架构由 Go 编译参数决定。包架构只在本软件包的 Makefile 定义中指定，不改变 SDK 的工具链或其他软件包架构。

构建参数统一来自架构映射，设置 `CGO_ENABLED=0`、目标架构和对应的 Go CPU 参数。无 VFP 的 ARM 使用软件浮点构建，MIPS 与 MIPS64 同样使用对应的软件浮点参数。

Go 已使用 `-s -w` 生成精简程序；批量打包不再用 SDK 的目标专用 strip 工具处理这些二进制，以保留 Go 构建信息。若以后启用 CGO 或加入动态库，需要重新评估共享 SDK 打包，不能继续沿用当前假设。

通用资产组装和两种格式的 SDK 打包并行执行。每种 SDK 只初始化一次，使用该 SDK 固定的 LuCI 提交编译 `po2lmo`。每个架构在独立目录调用 SDK 原生的 `prepare-package-install` 目标，按可用 CPU 同时运行至多四个打包进程。生成的包保留 SDK 的包来源、安装脚本和配置保留清单。打包目录和输出目录相互隔离，避免不同架构的同名 APK 覆盖。

通用草稿就绪后推送容器镜像。发布任务等待通用资产、容器镜像、IPK 和 APK 全部成功，直接下载两个打包批次并生成 OpenWrt 清单、校验和与安装脚本。公开发布成功后通知软件源刷新。中间产物最多保留一天，组装完成后清理本次运行的中间产物。

## 恢复中断的发布

`workflow_dispatch` 的 `tag` 字段接受现有草稿或已公开的版本，不移动原有标签。草稿中的通用资产只有在版本、提交和校验和均匹配时才会复用；已有版本镜像按 GHCR 摘要复用并同步至 Docker Hub。

已公开版本的手动运行保留容器镜像协调，不重新构建 OpenWrt 软件包。

需要单独编译采用批量打包格式的现有标签（v0.3.11 起）时，在手动运行中勾选 `build_only`。工作流使用所选分支的构建脚本和指定标签的应用源码，重新构建程序、容器和软件包，保留 `release-assets` 与 `openwrt-release-assets` 两份下载文件集一天。该模式不写 Release、不推送镜像、不通知软件源，默认关闭。

## Dependabot 自动合并

Dependabot 每天检查 GitHub Actions、Go 模块和 Docker 基础镜像，包含主版本更新。PR 创建、重新打开、更新或转为非草稿时触发自动合并，每六小时补充核对一次，也支持手动运行。

自动化只合并真实 `dependabot[bot]` 在本仓库创建、指向默认分支的非草稿 PR，使用当前 head SHA 执行 squash 合并，不等待测试、扫描、标签或人工批准。合并任务不检出或执行 PR 代码。暂时无法合并的 PR 留待 Dependabot 更新或下一次核对；冲突由 Dependabot 自动 rebase，无法自动解决的冲突仍需维护者处理。

合并依赖更新不会创建版本标签或发布新版本。正式发布仍由维护者创建 `v*` 标签触发，发布任务等待构建和打包完成；安装校验和、客户端更新清单及版本身份仍属于发布产物。

每次运行都会清理 GitHub 留下的 Dependabot 分支。只有分支当前提交与已合并 PR 的 head 一致、且该分支没有开放 PR 时才删除。
