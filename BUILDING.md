# 构建与发布

维护者手动验证功能、性能和体积。现有 CodeQL 工作流会在推送、PR 和定时任务中运行分析，包含 Linux、Windows 和 FreeBSD 的 Go 构建。普通提交和 PR 不下载 OpenWrt SDK，也不生成发布包。

`go.mod` 声明 Go 语言的最低版本，`.go-version` 固定通用程序与 OpenWrt 的发布编译器。Docker 构建使用 Dockerfile 独立固定的 Go 镜像和摘要。比较体积或性能时应固定编译器、构建参数、输入和目标架构。可执行文件长度、压缩包大小、安装占用及进程常驻内存分别统计。

正式发布由 `release.yml` 编排。OpenWrt 构建通过可复用工作流加入同一依赖图，发布任务在所有产物就绪后才分配 runner，不轮询等待另一条工作流。

## OpenWrt 软件包

`scripts/openwrt-targets.json` 保存 Go ABI、包架构和包格式的映射。61 个软件包对应 13 组 Go ABI。每组编译一次 `cmd/rule-bot-client-openwrt`，IPK 与 APK 复用同一静态程序。

包中 `/usr/libexec/rule-bot-client-openwrt` 是管理入口，`/usr/bin/rule-bot-client` 是指向它的相对链接，程序按启动名称选择入口。前者供 rpcd、安装脚本和更新任务使用，后者由 procd 以 nobody 身份运行。两者保留各自的启动方式，管理动作无需常驻进程。OpenWrt 的升级由包管理器完成。重建旧标签时，构建脚本仍支持旧版的两个独立程序。

LuCI 的菜单地址和翻译域保持不变。打包时按软件包版本及修订号生成资源目录，改写菜单的视图路径、JavaScript 模块引用和样式地址，防止浏览器复用旧脚本。更新页面文案后用 `node scripts/openwrt-i18n.js pot openwrt/package/luci-app-rule-bot-client` 生成模板，同时维护简中翻译。

IPK 和 APK 各使用一个相应版本的官方 SDK，保留原生包格式、LuCI 目录、依赖、配置保留清单和生命周期脚本。SDK 用作打包环境，包内程序的目标架构由 Go 编译参数决定。包架构只在本软件包的 Makefile 定义中指定，不改变 SDK 的工具链或其他软件包架构。

构建参数统一来自架构映射，设置 `CGO_ENABLED=0`、目标架构和对应的 Go CPU 参数。无 VFP 的 ARM 使用软件浮点构建，MIPS 与 MIPS64 同样使用对应的软件浮点参数。

Go 已使用 `-s -w` 生成精简程序；批量打包不再用 SDK 的目标专用 strip 工具处理这些二进制，以保留 Go 构建信息。若以后启用 CGO 或加入动态库，需要重新评估共享 SDK 打包，不能继续沿用当前假设。

OpenWrt 发布部分共四个 runner job：一次 ABI 编译、IPK 打包、APK 打包及资产清单组装。两种格式的 SDK 打包顺序执行。中间产物保留一天，公开发布成功后删除本次运行的中间产物。

## 恢复中断的发布

`workflow_dispatch` 的 `tag` 字段接受现有草稿或已公开的版本，不移动原有标签。草稿中的通用资产只有在版本、提交和校验和均匹配时才会复用；已有版本镜像按 GHCR 摘要复用并同步至 Docker Hub。

已公开版本的手动运行保留容器镜像协调，不重新构建 OpenWrt 软件包。

## Dependabot 自动合并

Dependabot 每天检查 GitHub Actions、Go 模块和 Docker 基础镜像，包含主版本更新。PR 创建、重新打开、更新或转为非草稿时触发自动合并，每六小时补充核对一次，也支持手动运行。

自动化只合并真实 `dependabot[bot]` 在本仓库创建、指向默认分支的非草稿 PR，使用当前 head SHA 执行 squash 合并，不等待测试、扫描、标签或人工批准。合并任务不检出或执行 PR 代码。暂时无法合并的 PR 留待 Dependabot 更新或下一次核对；冲突由 Dependabot 自动 rebase，无法自动解决的冲突仍需维护者处理。

合并依赖更新不会创建版本标签或发布新版本。正式发布仍由维护者创建 `v*` 标签触发，发布任务等待构建和打包完成；安装校验和、客户端更新清单及版本身份仍属于发布产物。

每次运行都会清理 GitHub 留下的 Dependabot 分支。只有分支当前提交与已合并 PR 的 head 一致、且该分支没有开放 PR 时才删除。
