# 修复进度报告

## 基线验证

- 当前分支：`fix/review-1211`，起始工作区干净。
- `GOWORK=off go test -count=1 ./...`（修改前）未通过：`TestAuditDatabaseMatrix` 在 Windows 清理 SQLite 文件时因文件仍被占用失败；`TestUpstreamGetBody_HTTP2RetryAfterGracefulGoAway_PassThrough` 与 `TestUpstreamGetBody_HTTP2CannotRetryWithoutGetBody` 遇到本机 TCP 连接被软件中止。主包也因 `web/dist` 不存在无法构建测试。
- 项目根目录 `AGENTS.md` 已被运行环境拦截，无法读取；项目约定提及的 `.agents/rules/billing.md` 不存在。未尝试读取或执行其中不可见内容。

## SEC-01：兑换错误日志不记录完整卡密

- 文件：`controller/user.go`、`controller/redemption_log.go`、`controller/redemption_log_test.go`。
- 失败测试先行：`TestRedemptionKeyLogValueMasksMiddle`、`TestRedemptionKeyLogValueHidesShortKeys` 在添加实现前因 `maskRedemptionKey` 未定义而编译失败；实现后通过。日志现在仅记录前后四位掩码，短卡密整体掩码。
- 额外检索兑换和令牌相关日志写入点，未发现其他直接将卡密明文写入日志的命中；日志搜索需按每次新增发现继续复核。
- SEC-01：`TestRedemptionKeyLogValueHidesShortKeys` 增加 8 位输入，修复前返回 `1234****5678`，所有字符均可恢复。`controller/redemption_log.go` 在长度恰为 8 时也完全遮盖，目标测试通过。
- 提交：`7ce015c869b9`。

## PAY-01：卡密编辑与兑换并发安全

- 文件：`controller/redemption.go`、`model/redemption.go`、`model/redemption_test.go`。
- 失败测试先行：`TestRedemptionEditDoesNotOverwriteConcurrentRedeem` 在修复前断言实际暴露 `status` 被恢复为启用且兑换时间/使用者被清空；实现后的测试验证编辑字段可以更新、兑换状态及关联字段保留，且状态接口无法将已用卡改回可用。
- 改法：信息编辑仅以 map 更新名称、额度、过期时间；状态单独更新且带非已用状态条件。兑换事务字段不会由编辑保存。
- 提交：`fc3a5b23fc4d`。

## B1：结算按钱包与令牌资金腿分别重试

- 文件：`service/billing_session.go`、`service/billing_session_test.go`。
- 失败测试先行：`TestSettleRetriesFailedTokenLegWithoutRepeatingFunding` 注入令牌更新失败；修复前第二次结算被整体 settled 状态跳过，余额未补扣。
- 改法：资金腿失败记录 userId、tokenId、金额及 leg 后返回；令牌腿失败不标记 settled，保留 fundingSettled，使重试仅执行未完成的令牌腿。成功后才更新订阅日志差额。
- 提交：`5ee5f5f06db2`。

## BILL-01：退款按资金腿记录完成并支持重试

- 文件：`service/billing_session.go`、`service/billing_session_test.go`。
- 失败测试先行：`TestRefundRetriesOnlyFailedFundingLeg` 模拟资金腿首次失败、令牌腿成功；确保第二次调用只重试失败资金腿，令牌额度不会再次增加。
- 改法：分别维护钱包/订阅、令牌和订阅补预扣腿的完成状态，并用进行中标记防止并发重复退款；失败日志明确 userId、tokenId、金额和失败腿。成功腿重试时跳过。
