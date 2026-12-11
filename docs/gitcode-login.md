# GitCode 登录

本文说明 GitCode 登录的流程、配置、账号规则和验证方法。

## 1. 登录页的显示

登录页从 `/api/config` 读取 `gitcode_client_id`，有值时显示"使用 GitCode 登录"按钮。

| 配置 | 登录页的显示 |
|---|---|
| 配置了 `GITCODE_CLIENT_ID` | 显示"使用 GitCode 登录"按钮 |
| 没有配置 Google 登录 | 不显示 Google 按钮 |
| 邮箱验证码 | 页面原有的一栏 |

各环境都不配置 Google 登录。

## 2. 登录流程

| 步骤 | 发生什么 |
|---|---|
| 1 | 同事打开登录页，点击"使用 GitCode 登录" |
| 2 | 浏览器跳到 GitCode 的授权页 `https://gitcode.com/oauth/authorize`，带四个参数：应用编号（`client_id`）、回调地址（`redirect_uri`，当前网页地址加 `/auth/callback`）、授权范围 `user_info`（`scope`）、一段标记数据（`state`） |
| 3 | 同事在 GitCode 上同意授权，GitCode 带着授权码跳回回调页 `/auth/callback` |
| 4 | 回调页从标记数据里认出这次登录来自 GitCode，调用 `POST /api/auth/gitcode`，请求体里带授权码（`code`）和回调地址（`redirect_uri`） |
| 5 | 后端用授权码向 GitCode 换取令牌（`https://gitcode.com/oauth/token`），再用令牌读取 GitCode 上的用户资料（`https://api.gitcode.com/api/v5/user`） |
| 6 | 后端按资料里的邮箱找到或新建账号，签发登录凭证 |

回调页由 GitCode 登录和 Google 登录共用，按标记数据里的 `provider:gitcode` 区分是哪一种登录。`multica login` 打开的浏览器登录页走同一个流程，登录后命令行收到登录凭证。

## 3. 配置

两个配置值放在每套环境自己的 `.env` 里，由 `docker-compose.selfhost.yml` 传给后端容器。两个值不进仓库。

```dotenv
GITCODE_CLIENT_ID=<GitCode 应用的 Client ID>
GITCODE_CLIENT_SECRET=<GitCode 应用的 Client Secret>
```

| 配置项 | 取值 |
|---|---|
| `GITCODE_CLIENT_ID` | GitCode 应用的 Client ID |
| `GITCODE_CLIENT_SECRET` | GitCode 应用的 Client Secret |

| 情况 | 行为 |
|---|---|
| `GITCODE_CLIENT_ID` 有值 | 登录页显示"使用 GitCode 登录"按钮 |
| 两个配置项没有配置齐全 | 登录接口返回错误，提示 GitCode 登录未配置 |
| 登录请求没有带回调地址 | 登录接口返回 400 |

回调地址由网页随每次登录请求带上，取值是当前网页地址加 `/auth/callback`。后端只使用请求里的这个地址。

## 4. 回调地址的登记

回调地址是"网页地址 + `/auth/callback`"。每个环境的网页地址不同时，回调地址也不同，在 GitCode 应用里逐个登记。

| 环境 | 网页地址 | 回调地址 |
|---|---|---|
| 80 端口的部署 | `http://<网页地址>` | `http://<网页地址>/auth/callback` |
| 带端口的部署 | `http://<网页地址>:<端口>` | `http://<网页地址>:<端口>/auth/callback` |

例如网页地址是 `http://multica.example.com:3001` 时，登记的回调地址是 `http://multica.example.com:3001/auth/callback`。

## 5. 账号规则

| 情况 | 结果 |
|---|---|
| 第一次用某个 GitCode 账号登录 | 新建账号，邮箱是 GitCode 资料里的邮箱。能否新建账号由 `ALLOW_SIGNUP`、`ALLOWED_EMAIL_DOMAINS` 决定，与邮箱验证码登录相同 |
| 资料里的邮箱与已有账号的邮箱相同 | 进入已有账号 |
| GitCode 资料里没有邮箱 | 拒绝登录，页面提示先到 GitCode 设置邮箱 |
| 邮箱属于被临时停用的账号 | 拒绝登录 |
| 账号的姓名还是默认值（邮箱 @ 前面的部分） | 改为 GitCode 资料里的姓名；资料里没有姓名时用登录名 |
| 账号还没有头像 | 使用 GitCode 资料里的头像 |

## 6. 代码位置

| 层 | 文件 | 职责 |
|---|---|---|
| 后端 | `server/internal/handler/auth.go` | `GitcodeLogin`：换令牌、读用户资料、按邮箱找到或新建账号、签发登录凭证 |
| 后端 | `server/internal/handler/config.go` | `/api/config` 的返回里带 `gitcode_client_id` |
| 后端 | `server/cmd/server/router.go` | 路由 `POST /api/auth/gitcode`，与 Google 登录共用访问频率限制 |
| 网页 | `apps/web/app/(auth)/login/page.tsx`、`packages/views/auth/login-page.tsx` | 登录页的 GitCode 按钮和跳转到授权页 |
| 网页 | `apps/web/app/auth/callback/page.tsx`、`apps/web/app/auth/callback/callback-error.ts` | 回调页按标记数据选择 GitCode 或 Google 的登录接口；"GitCode 账号没有邮箱"的错误提示 |
| 网页 | `packages/core/api/client.ts`、`packages/core/api/schemas.ts`、`packages/core/auth/store.ts`、`packages/core/config/index.ts`、`packages/core/platform/auth-initializer.tsx` | 调用登录接口、保存登录状态、读取配置 |
| 文案 | `packages/views/locales/*/auth.json` | 按钮文字和错误提示 |
| 部署 | `docker-compose.selfhost.yml`、`.env.example` | 把两个配置项传给后端容器 |

## 7. 验证

| 验证项 | 通过标准 |
|---|---|
| 登录页 | 配置了 `GITCODE_CLIENT_ID` 时显示"使用 GitCode 登录"按钮；没有配置 Google 登录时，页面上没有 Google 按钮 |
| 新账号 | 第一次用 GitCode 账号登录后进入工作区；账号的邮箱、姓名、头像与 GitCode 上的一致 |
| 已有账号 | 用与已有账号相同的邮箱登录，进入原账号，看到原来的工作区 |
| 没有邮箱的 GitCode 账号 | 页面提示先到 GitCode 设置邮箱 |
| 命令行登录 | 执行 `multica login` 后弹出的浏览器登录页可以用 GitCode 完成，命令行收到登录凭证 |
