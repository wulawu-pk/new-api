# 注册与绑邮箱拒绝临时邮箱后端报告

## 实现与提交

工作目录为 `C:/Users/Administrator/ai-relay/wt-disposable`，分支为 `feat/block-disposable-signup`，起点为 `8f32e294`。业务改动已按类别本地提交。

| 提交 | 类别 | 文件 |
| --- | --- | --- |
| `83f1bf43` | 校验服务与服务测试 | `service/email_binding.go`、`service/disposable_email.go`、`service/disposable_email_test.go` |
| `5e4559d9` | 注册、OAuth 接入与控制器测试 | `controller/user.go`、`controller/oauth.go`、`controller/secure_verification.go`、`controller/disposable_email_test.go` |
| `4b5069ae` | 后端翻译与翻译测试 | `i18n/keys.go`、`i18n/locales/en.yaml`、`i18n/locales/zh-CN.yaml`、`i18n/locales/zh-TW.yaml`、`i18n/disposable_email_test.go` |

本报告单独作为文档提交，提交记录可用 `git log --oneline -- DISPOSABLE-REPORT.md` 查看。

### 校验服务

- 在 `ValidateAccountEmail` 的格式、白名单、别名检查之后增加临时邮箱检查。既有校验顺序有测试覆盖。
- 新增可替换的函数变量 `disposableEmailChecker`，默认调用 `checkDisposableEmail`。
- 主库类型为 PostgreSQL 时执行参数化查询 `select pero_gift_guard.is_disposable(?)`，查询使用独立的 2 秒上下文超时。SQLite 和 MySQL 直接返回通过。
- 查询报错时放行。`SysLog` 只记录域名和放行情况，查询会话关闭 GORM SQL 日志，避免驱动错误或插值 SQL 带出完整邮箱。
- 新增 `service.ErrAccountEmailDisposable`。固定英文文案为 `Temporary email addresses are not supported. Please use a regular email address.`。

### 接口行为

- 注册发验证码和邮箱绑定入口通过原有 `ValidateAccountEmail` 调用接入检查。
- `Register` 开启邮箱验证时，在验证码校验之前重新检查邮箱，拒绝名单更新前取得验证码的临时邮箱。错误沿用 `common.ApiErrorT` 响应机制。
- OAuth 在新用户邮箱写入前调用同一校验，覆盖内置与自定义提供方共用的建号逻辑。
- `writeSecurityOperationError` 为新错误返回 HTTP 200、`success=false`、`code=EMAIL_DISPOSABLE_REJECTED`，`message` 和 `message_key` 使用固定英文原句。注册接口沿用其既有响应结构。
- 后端新增词条 `account.email_disposable`，简体中文为「暂不支持临时邮箱，请换用常用邮箱。」，同时补充英文和繁体中文。控制台接口继续使用英文原句作为 `message_key`，符合项目现有翻译机制。

## 已核查的建号与邮箱写入路径

| 路径 | 核查结果 |
| --- | --- |
| `controller/misc.go` 的 `SendEmailVerification` | 在登记验证码、发送邮件前调用 `ValidateAccountEmail`。新增控制器测试验证拒绝时邮件调用次数为零，并保留已有验证码。 |
| `controller/user.go` 的 `Register` | 邮箱验证开启时，在 `VerifyCodeWithKey` 前调用校验。有效和无效验证码两种情况均返回临时邮箱错误，用户表计数为零。邮箱验证关闭时，注册构造的用户对象只写入无邮箱账号。 |
| `controller/email_binding.go` 的 `EmailBindStart` | 在申请安全凭据和启动绑定流程前调用 `ValidateAccountEmail`。 |
| `service/email_binding.go` 的 `StartEmailBinding` | 服务入口首先校验目标邮箱，再继续处理绑定授权、流程和邮件发送。 |
| `service/email_binding.go` 的 `FinishEmailBinding` | 完成绑定前重新校验流程保存的目标邮箱，之后才调用 `model.CompleteEmailBinding`。 |
| `ResendAccountEmailBinding` | 为已有绑定流程重发验证码。最终写入仍经过 `FinishEmailBinding` 复核。 |
| `controller/oauth.go` 的 `findOrCreateOAuthUser` | 新用户带有邮箱时先校验，再检查占用，最后进入内置或自定义提供方的 `InsertWithTx` 分支。已有 OAuth 用户在建号分支之前返回。 |
| `oauth/generic.go` | 从自定义 OAuth 提供方返回的数据提取邮箱，再交由上述公共建号逻辑处理。 |
| Telegram 登录、绑定及兼容入口 | 当前逻辑要求已绑定账号，通过提供方标识读取已有用户。兼容文件提供兼容桩。 |
| 微信相关路径 | 搜索控制器和 OAuth 实现，当前源码中的提供方实现与建号入口中未发现独立微信邮箱建号逻辑。 |
| `controller/user.go` 的 `CreateUser` | 管理员创建时构造的 `cleanUser` 包含用户名、密码、显示名和角色，邮箱采用零值。 |
| `controller/user.go` 的 `UpdateUser` 与 `model.User.EditWithTx` | 管理员更新可写入邮箱，直接使用管理员更新逻辑，符合规范规定的豁免范围。 |
| `controller/user.go` 的 `UpdateSelf` | 自助资料更新构造的对象包含用户名、显示名和密码等允许字段。邮箱绑定由专用流程处理。 |
| `controller/setup.go` 的 `PostSetup`、`model/main.go` 的初始用户创建 | 初始 root 用户采用无邮箱建号方式。 |
| `SendPasswordResetEmail` | 对已有账号发起找回密码流程，后续执行密码更新。 |

## 测试先行的失败证据

先新增服务、控制器和翻译测试，再增加实现。改前实际运行的失败包括以下内容。

1. 服务测试编译失败，退出码为 1。输出包含 `undefined: disposableEmailChecker`、`undefined: ErrAccountEmailDisposable`、`undefined: checkDisposableEmail`。
2. `TestSendEmailVerificationRejectsDisposableBeforeDeliveryAndCode` 失败。预期临时邮箱拒绝，实际响应为 `{"message":"","success":true}`，邮件发送次数为 1，已有验证码被替换，临时邮箱查询次数为零。
3. `TestRegisterRejectsDisposableBeforeVerificationAndUserCreation/invalid-code` 失败。实际返回 `Verification code is incorrect or has expired`，预期为临时邮箱拒绝文案，证明改前缺少验证码之前的邮箱复核。
4. 注册有效验证码及内置、自定义 OAuth 的改前用例也失败。测试通过 SQLite 的 GORM 回调模拟 PostgreSQL 名单查询，在主库类型设为 PostgreSQL 的测试环境中，改前逻辑继续到写入阶段，触发 SQLite 缺少 `hashtext` 的错误。该错误属于测试环境到达后续 PostgreSQL 写入逻辑的结果，相关用例的主要断言是应当在该阶段之前拒绝邮箱并执行名单查询。

实现过程中，查询最初采用 `Row().Scan`，错误回调场景触发空指针。改用 GORM 的 `Scan(...).Error` 后，权限错误和超时用例均通过。i18n 全量测试也曾发现英文句作为词条键与仓库键集合约定冲突，随后先修改翻译测试，再增加已声明的 `account.email_disposable` 键并修正各语言词条。

## 最终验证

本机工具链为 `go1.27.3 windows/amd64`。

### 新增用例

执行命令为

```sh
go test ./service ./controller ./i18n -run 'Test(ValidateAccountEmailDisposable|CheckDisposableEmail|SendEmailVerificationRejectsDisposable|RegisterRejectsDisposable|OAuthSignupRejectsDisposable|DisposableEmailTranslations)' -count=1 -v
```

退出码为 0，结果为

```text
ok  github.com/QuantumNous/new-api/service     3.162s
ok  github.com/QuantumNous/new-api/controller  1.306s
ok  github.com/QuantumNous/new-api/i18n        0.317s
```

覆盖临时邮箱拒绝、普通邮箱通过、checker 报错放行、错误优先于返回值、格式与白名单及别名校验顺序、SQLite/MySQL 零数据库访问、参数化查询、2 秒超时、缺少 schema、权限不足、日志只含域名、发码无副作用、注册拒绝和两类 OAuth 提供方拒绝。

### 构建、静态检查和翻译全量测试

| 命令 | 实际结果 |
| --- | --- |
| `go build ./...` | 退出码 0。构建依赖的 `web/dist` 按规范取自 `../new-api-fork/web/dist`，由 Git 忽略规则排除。 |
| `go vet ./service/... ./controller/... ./i18n/...` | 退出码 0。 |
| `go test ./i18n/... -count=1` | 退出码 0，`ok github.com/QuantumNous/new-api/i18n 0.553s`，包含全部词条集合和渲染检查。 |
| `git diff --check` | 退出码 0。 |

### 相关包全量回归

执行了 `go test ./service/... ./model/... ./controller/... -count=1`，随后使用 `-json` 再执行一次相同范围并保留完整结果。

```sh
go test ./service/... ./model/... ./controller/... -count=1 -json
```

第二次实际包级结果如下，整条命令退出码为 1。

| 包 | 结果 | 耗时 |
| --- | --- | --- |
| `service` | 通过 | 3.773 秒 |
| `service/authz` | 通过 | 0.118 秒 |
| `model` | 通过 | 12.857 秒 |
| `controller` | 失败，仅出现下述已知失败树 | 116.884 秒 |

失败项为规范已注明的 `TestAuditDatabaseMatrix`，其 `sqlite/upgrade=false` 和 `sqlite/upgrade=true` 子测试均在 `TempDir RemoveAll cleanup` 阶段失败，Windows 提示 `audit.db` 正被其他进程使用。JSON 中的失败记录均属于该测试及其父级、包级结果。

再执行

```sh
go test ./controller/... -skip '^TestAuditDatabaseMatrix$' -count=1
```

退出码为 0，实际输出为 `ok github.com/QuantumNous/new-api/controller 121.246s`。

完整 JSON 日志保存在本机临时证据文件 `C:/Users/Administrator/AppData/Local/hermes/cache/scratch/disposable-regression.jsonl`。该目录会按运行环境的缓存策略清理，上述结果已摘录到本报告。

## 遗留问题与验证边界

- `TestAuditDatabaseMatrix` 的 Windows SQLite 文件占用失败仍存在，已按规范记录。其余 controller 测试在跳过该项后全量通过。
- 本地 PostgreSQL 和 MySQL 审计集成测试因为缺少对应测试 DSN 而跳过。临时邮箱查询的 SQL、参数、返回值和错误处理通过 SQLite 的 GORM 回调验证，线上 PostgreSQL 函数和权限的真实执行结果尚待部署环境验证。
- 提交时遇到本 worktree 的陈旧 `index.lock`。确认本机没有运行中的 Git 进程后，清理该 worktree 的锁文件并完成本地提交。
