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
- 提交：`b309eeb12ad3`。

## T1：上游接单后不退款并独立持久化任务

- 文件：`controller/relay.go`、`controller/relay_task_plugin_test.go`。
- 失败测试先行：`TestExecuteTaskSubmissionDoesNotRefundAcceptedTaskWhenInsertFails` 先将原有断言改为上游任务号已返回时不退款，修复前观察到仍调用退款。另有 `TestExecuteTaskSubmissionPersistsAcceptedTaskAfterClientCancellation` 与 `TestExecuteTaskSubmissionKeepsPrechargeWhenAcceptedTaskReserveFails` 覆盖断连及补预扣失败场景。
- 改法：以非空上游任务号作为已受理屏障；已受理后忽略客户端取消对登记路径的中止，使用脱离客户端取消且有 15 秒超时的 context 写任务；补预扣或登记失败时保留预扣并记上游任务号、渠道、用户、金额。无上游任务号时保留既有失败退款行为。
- 验证：`GOWORK=off go test -count=1 ./controller -run '^TestExecuteTaskSubmission'` 通过。
- T1：`TestExecuteTaskSubmissionKeepsPrechargeWhenAcceptedTaskReserveFails` 增加实际预扣 100、目标金额 600 的数据库断言；修复前任务行错误地登记了 600。`controller/relay.go` 在补预扣失败时登记会话实际预扣额，防止后续轮询按 600 退款。全部任务提交目标测试通过。
- 提交：`aae6e5db851b`。

## TASK-01：失败任务补退

- `service/task_polling.go` 在终态条件更新时一并登记待退款，调度器重启后可从任务行恢复。`model/task.go` 新列默认 false，历史失败任务不参与补退。
- `service/task_billing.go`、`model/task_refund.go` 将清除预扣、钱包或订阅退款、令牌退款、回减用量放在同一事务，复用 `model/user.go`、`model/token.go`、`model/subscription.go` 中的额度更新。成功后刷新缓存并记日志。
- `service/task_polling_test.go` 的 `TestPollingRetriesFailedRefundOnce` 先确认钱包达上限时退款失败，调度器错误地返回无待办。修复后恢复钱包额度，再轮询两次只退款一次。`GOWORK=off go test -count=1 ./service/...` 通过。数据库实测使用 SQLite。
- 提交：`02e34548116f`。

## LEAK-01：客户响应中的模型名

- `relay/helper/response_model.go`、OpenAI 和 Claude 响应处理器以及 Responses WebSocket 出口在生成客户响应时使用请求模型名。上游模型仍供管理员审计与计费使用。
- `relay/response_model_test.go` 的 `TestResponseModelHandlersCaptureBeforeConversion` 在 Chat、Responses、Claude 的普通响应和流式响应中均先观察到内部名称；修复后六条路径与原有用量、模型审计断言均通过。
- 提交：`126a00aaf142`。

## LEAK-02：供应商及成本字段

- `relay/channel/openai/` 中的 Chat、Embeddings、图片、JSON 转录和 Realtime 出口通过 `public_response.go` 删除已知供应商、用量和成本扩展字段。只清理响应根对象，保留客户内容和原始计费用量。
- `public_response_test.go` 的 `TestSuccessHandlersRemoveProviderFields` 先在 Chat、图片、转录三个处理器读到 `provider`，修复后同时断言三个私有字段消失且业务内容保留。`GOWORK=off go test -count=1 ./relay/channel/openai/...` 通过。
- 提交：`e385ec39aff6`。

## LEAK-03：流内错误脱敏

- `relay/channel/openai/stream_error.go` 复用 `service/upstream_error_mask.go` 生成中性错误。Chat、图片、Realtime 和 Responses（含 WebSocket）在写客户帧前清理错误详情。原始诊断留在流状态。
- `TestResponsesEventsMaskPrivateErrors` 及 `TestOpenaiImageStreamHandlerRecordsUpstreamErrorEvent` 修复前分别暴露内部路由和连接 ID。修复后另验证 `TestResponsesWSRejectionDropsUpstreamMetadata`、严格字段投影和普通流帧零分配。`GOWORK=off go test -count=1 ./relay/channel/openai ./relay` 通过。
- LEAK-03：跨包全量回归发现 Responses WebSocket 400 事件错误分类为 5xx，旧集成断言还要求原样回显上游错误。流式错误沿用 HTTP 公开状态分类，缺少错误对象时也沿用公开类型；`controller/responses_websocket_test.go` 验证脱敏消息、调用计费、退款与连接行为。`GOWORK=off go test -count=1 ./relay ./relay/channel/openai ./controller -run 'TestResponses(WebSocket|StreamOutcomes|WSRejection|EventsMask)'` 通过。
- 提交：`c5e4509694a1`。

## LEAK-04：HTTP 客户端错误中的短内部名称

- `service/upstream_error_mask.go` 对自由格式的上游参数错误整体掩码，仅放行固定的公开协议诊断、已知公开参数和数值限制。
- `service/upstream_error_mask_test.go` 的 `TestPublicBadRequestMasksShortInternalNames` 修复前原样输出 `r7`，修复后还验证短渠道名、未配置的上游名和原始诊断。`GOWORK=off go test -count=1 ./service/...` 通过。
- 提交：`588510e87416`。

## 全量验证

- 本地离线执行，使用 Go overlay 从工作区外提供 `web/dist/index.html` 占位。`GOWORK=off go build ./...` 和 `GOWORK=off go vet ./...` 均通过。
- `GOWORK=off go test -count=1 ./...` 退出码为 1。`TestAuditDatabaseMatrix` 和 `TestAccessAndPanicLogsFollowLogRotation` 在 Windows 删除仍打开的 SQLite 或日志文件时失败。`TestUpstreamGetBody_HTTP2RetryAfterGracefulGoAway_PassThrough` 和 `TestUpstreamGetBody_HTTP2CannotRetryWithoutGetBody` 遇到本机 TCP 连接中止。前三项基线记录见上文（数据库与两项 HTTP/2）；日志轮转另在 `d80424bb` 的独立工作树重现同一文件占用错误。最终运行未观察到其他失败用例。
- 10 项修复各占一个提交。数据库退款事务在 SQLite 验证，MySQL、PostgreSQL 未实测。详细运行日志保存在本机临时目录的 `review1211-verified.log`。
