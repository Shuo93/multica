# CLI 的发布、安装和升级

本文说明 CLI 的来源、配置项、安装和连接步骤、下载页、升级、发布流程和验证方法。

## 1. 规则

- 客户端源是本仓库在 GitHub 上的 Release。安装脚本和安装包都来自本仓库的 Release。
- 沿用上游的机制，只换仓库位置。上游的安装命令、安装脚本、下载页、升级提示和 CLI 升级读取的都是 GitHub 上某个仓库的 Release。本仓库把它们读取的仓库换成本仓库，换成哪个仓库由配置项 `MULTICA_RELEASE_REPO` 决定（见第 2 节）。
- 不指向官方的 Release。官方的 CLI 没有 JiuwenSwarm 运行时，与本仓库的 CLI 不是同一个程序。
- 服务端镜像里不带客户端文件，部署目录里没有 `dl/` 目录。

## 2. 配置项

| 配置项 | 含义 | 默认值 |
|---|---|---|
| `MULTICA_RELEASE_REPO` | CLI 从哪个 GitHub 仓库的 Release 获取，格式是"账号/仓库" | 本仓库所在的 GitHub 仓库 |

默认值写在 `docker-compose.selfhost.yml` 和 `.env.example` 里，各环境的 `.env` 不填写时使用默认值。

服务端读取这个值，通过 `/api/config` 的 `release_repo` 提供给网页和 CLI：

| 用到仓库的地方 | 取值方式 |
|---|---|
| 网页上的安装命令、CLI 页面的安装命令 | 连接的服务端的 `/api/config` |
| 下载页的版本号和下载链接 | 连接的服务端的 `/api/config` |
| `multica update` | 连接的服务端的 `/api/config` |
| daemon 的升级 | 连接的服务端的 `/api/config` |

网页和 CLI 的代码里不写仓库地址。以后改用别的仓库提供 CLI 时，把 `.env` 里的这一项改成那个仓库，代码不用改：

```dotenv
MULTICA_RELEASE_REPO=<账号/仓库>
```

## 3. 安装和连接

### 3.1 安装

执行网页上给出的安装命令。命令的形式与上游相同，多一个告诉安装脚本去哪个仓库取安装包的环境变量：

```bash
curl -fsSL https://raw.githubusercontent.com/<账号/仓库>/main/scripts/install.sh | MULTICA_RELEASE_REPO=<账号/仓库> bash
```

```powershell
$env:MULTICA_RELEASE_REPO='<账号/仓库>'; irm https://raw.githubusercontent.com/<账号/仓库>/main/scripts/install.ps1 | iex
```

安装脚本从该仓库的 main 分支取，版本号和安装包从该仓库的 Release 取。没有设置 `MULTICA_RELEASE_REPO` 时，安装脚本打印用法并以非零状态退出。

### 3.2 连接本部署

执行运行时页面给出的连接命令。命令里的两个地址是本部署的地址，由页面生成：

```bash
multica setup self-host --server-url <接口地址> --app-url <网页地址>
```

这条命令会打开浏览器登录，登录后自动启动 daemon，本机作为运行时注册到本部署。执行后 `multica runtime list` 里本机的运行时在线。

### 3.3 没有浏览器的服务器

运行时页面的"添加机器"对话框里有一节"那台机器打不开浏览器？"，展开后给出四条命令，用个人访问令牌登录，全程不需要浏览器：

```bash
multica config set server_url <接口地址>
multica config set app_url <网页地址>
multica login --token <个人访问令牌>
multica daemon start
```

个人访问令牌在网页的工作区"设置 → API 令牌"里创建。命令里的两个地址由页面按本部署的地址生成。

## 4. 下载页

下载页只提供 CLI：本仓库 Release 的版本号、6 个平台的安装包和安装命令。

| 项 | 内容 |
|---|---|
| 版本号 | Release 的版本号 |
| 安装包 | 6 个：macOS、Linux、Windows 各有 amd64 和 arm64 两种架构，文件名是 `multica-cli-<版本>-<系统>-<架构>` |
| 安装命令 | 与第 3.1 节相同 |
| "全部版本"链接 | 本仓库的 Release 页面 |

页面上没有桌面客户端、移动客户端的下载链接。

## 5. 升级

本仓库发布新版本的 Release 后，在安装了 CLI 的机器上执行：

```bash
multica update
```

`multica update` 向连接的服务端取仓库名，从该仓库的 Release 取最新版本。最新版本与当前版本相同时提示已是最新，不同时下载安装包并替换当前的 CLI。

运行时页面的升级提示和 daemon 的自动升级按三段数字的版本号（例如 `0.11.1`）比较版本。本仓库的版本号带 `-fork.<日期>` 后缀（例如 `0.11.1-fork.20261211`），这两项对带后缀的版本不生效，升级时使用 `multica update`。

## 6. 发布流程

### 6.1 步骤

推送形如 `v0.11.1-fork.20261211` 的版本标签后，`.github/workflows/release.yml` 自动运行，只做三步：

| 步骤 | 做什么 | 产物 |
|---|---|---|
| 1 检查 | 运行服务端的测试，扫描依赖的已知漏洞 | 无 |
| 2 发布 CLI | 构建 macOS、Linux、Windows 各两种架构的 CLI，每个平台打成一个安装包，生成 `checksums.txt`，发布到本仓库的 Release 页面 | 6 个安装包和校验和 |
| 3 构建镜像 | 构建服务端和网页两个镜像，每个含 x86_64 和 arm64，推送到 `ghcr.io/<账号>/` | `multica-backend`、`multica-web` |

发布标签的操作步骤见 `.github/RELEASING.md`。

### 6.2 镜像

| 镜像 | 用途 | 运行在哪里 |
|---|---|---|
| `multica-backend` | 服务端：接口 | 每套环境一个容器 |
| `multica-web` | 网页：页面，并把 `/api/` 下的请求转给服务端 | 每套环境一个容器 |

每套环境都运行这两个容器。两个镜像供各套环境共用，每个镜像里含两种架构：ARM 取其中的 arm64 版本，公网主机取 x86_64 版本。

### 6.3 版本标签

| 项 | 规则 |
|---|---|
| 格式 | `v<上游三段>-fork.<日期>`，例如 `v0.11.1-fork.20261211` |
| 上游三段 | 代码里包含的最后一个官方版本的编号 |
| 同一天再发一版 | 上游三段的最后一段加一，例如 `v0.11.2-fork.20261211` |
| 用到的三个地方 | 版本标签、CLI 的版本号、镜像的标签。三处由发布流程从同一个标签生成 |

CLI 的版本号写在安装包的文件名里，例如 `multica-cli-0.11.1-fork.20261211-linux-amd64.tar.gz`。

### 6.4 与上游发布流程的差别

上游的发布流程只在官方仓库里发布 CLI。本仓库的发布流程在自己的仓库里发布 CLI，并且只保留 6.1 的三步：

| 上游有、本仓库不做的 | 原因 |
|---|---|
| 把 CLI 发布到官方的 Homebrew 仓库 | 官方仓库专用 |
| 旧文件名的安装包（`multica_<系统>_<架构>`） | 为已经发布的旧版 CLI 保留的兼容名称，本仓库没有这类旧版本 |
| Helm Charts、桌面客户端安装包、正式版的发布提升 | 官方仓库专用 |

## 7. 代码位置

| 环节 | 代码位置 |
|---|---|
| 服务端提供配置项 | `server/internal/handler/config.go` |
| 网页上的安装命令 | `packages/views/common/cli-install-command.tsx` |
| CLI 页面的安装命令 | `apps/web/features/landing/site/cli-page.tsx` |
| 下载页的版本号和下载链接 | `apps/web/features/landing/utils/github-release.ts`、`apps/web/features/landing/components/download/` |
| 安装脚本 | `scripts/install.sh`、`scripts/install.ps1` |
| 运行时页面的升级提示 | `packages/views/runtimes/components/update-section.tsx` |
| `multica update`、daemon 的升级 | `server/internal/cli/update.go`、`server/cmd/multica/cmd_update.go`、`server/internal/daemon/` |
| 连接本部署的命令 | `packages/core/runtimes/use-daemon-setup-commands.ts` |
| 发布流程 | `.github/workflows/release.yml`、`.goreleaser.yml` |

## 8. 验证

| 验证项 | 通过标准 |
|---|---|
| 安装命令 | 页面上的安装命令取到的是本仓库的安装脚本；执行后 `multica version` 显示本仓库的版本 |
| 连接本部署 | 执行运行时页面给出的连接命令并登录后，`multica runtime list` 里本机的运行时在线 |
| 没有浏览器的服务器 | 运行时页面的"添加机器"对话框里有"那台机器打不开浏览器？"这一节，其中的命令用的是本部署的地址 |
| 命令行升级 | `multica update` 从配置项指定的仓库的 Release 取到新版本 |
| 下载页 | 显示本仓库 Release 的版本号和 6 个安装包；页面上没有桌面客户端、移动客户端的链接；下载后的文件与 `checksums.txt` 一致 |
| 不指向官方 Release | 在网页、安装脚本和 CLI 升级的代码里搜索官方仓的地址 `multica-ai/multica`，与客户端下载有关的命中为零 |
