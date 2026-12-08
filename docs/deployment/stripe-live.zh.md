# Stripe 测试与正式收费切换

## 边界

安装默认 `test`，不自动开启真实收费。149继续使用沙箱。正式切换必须由管理员明确确认；不要在聊天、命令参数、截图、日志或 Git 中提供密钥。

数据库迁移将已有记录标记为 test。客户绑定、Checkout、Webhook 收件箱、门户配置、订阅和修订历史按模式隔离。切到 live 后，测试付费权益不生效；没有已验证正式订阅的用户按 Free（最多2个节点）处理，原有节点超限缓冲状态保留。不会删除历史恢复点。人工许可证不因模式切换失效。

切换不是取消订阅：Stripe 中原模式的订阅仍存在。尤其从 live 回滚到 test，**不会停止真实自动扣款**，必须单独在 Stripe 正式后台处理客户订阅和通知，不能把切换模式当作退款或取消工具。

## 正式配置准备

1. 在 Stripe 正式账户完成激活，创建 Flex USD 月付价格 `$49/节点/月`、年付价格 `$490/节点/年`。必须是 recurring、per-unit、licensed，不能启用数量转换。测试 Price ID 不能用于正式账户。
2. 创建正式受限密钥：客户、Checkout、订阅、订阅计划及 Billing Portal 所需读写权限，产品/价格、发票/Invoice Payments、PaymentIntent、Charge 的读取权限。不授予无关账户管理权限。可用支付方式在 Stripe 中配置。
3. 新建正式 Webhook，URL 为 `https://你的平台域名/api/v1/saas/subscription/webhook`，从该正式接收端复制签名密钥。不要使用 Stripe CLI 本地转发作为生产接收端。
4. 事件：`checkout.session.completed/expired`；`customer.subscription.created/updated/deleted`；`invoice.paid/payment_failed/voided`；`charge.refunded`；`charge.dispute.created/closed`；`subscription_schedule.created/updated/released/completed/canceled/aborted`。
5. 安排短暂维护窗口，预先处理沙箱客户、待支付链接和超限用户的上线沟通。推荐脚本会自动备份数据库及原支付配置，无需先手动导出；备份文件同样按敏感文件保护。

正式配置先填写到 `/var/lib/hypercdr/secrets/stripe-live.env` 准备文件，权限0600、父目录0700。下面仅为格式示例，不要提前覆盖正在使用的 `stripe.env`：

```dotenv
HCDR_STRIPE_MODE=live
HCDR_STRIPE_SECRET_KEY=rk_live_REPLACE_LOCALLY
HCDR_STRIPE_WEBHOOK_SECRET=whsec_REPLACE_LOCALLY
HCDR_STRIPE_FLEX_MONTHLY_PRICE_ID=price_LIVE_MONTHLY
HCDR_STRIPE_FLEX_ANNUAL_PRICE_ID=price_LIVE_ANNUAL
```

## Docker 部署操作步骤（推荐）

升级到包含本功能的版本后，安装目录会自动提供 `switch-stripe-mode.sh`。安装包首次安装、本地升级以及蓝绿镜像升级都会交付或更新该脚本。仅支持单主机、内置 PostgreSQL 的标准蓝绿 Docker 部署；外部数据库或跨主机 API 副本应按专门维护方案处理。

### 第一步：生成正式配置模板

管理员在安装主机执行（自定义安装目录需对应调整）：

```bash
cd /var/lib/hypercdr
sudo bash ./switch-stripe-mode.sh prepare --to live
```

`prepare` 只生成权限0600的 `secrets/stripe-live.env` 准备文件，已有文件保持原样，不调用 Docker、Stripe 或数据库。

### 第二步：填写正式配置

```bash
sudo nano secrets/stripe-live.env
```

按前面的格式填写 `HCDR_STRIPE_MODE=live`、正式受限密钥、正式 Webhook 签名密钥、正式月付及年付价格 ID，保存退出。不要混用沙箱密钥或价格，也不要修改正在使用的 `secrets/stripe.env`。

### 第三步：检查配置和价格

```bash
sudo bash ./switch-stripe-mode.sh check --to live
```

检查通过后再继续。此操作不会停止服务、创建配置或备份文件、切换数据库模式或发起付款。它会读取 Stripe 价格校验模式、币种、金额、账期及计价方式，但不能验证 Webhook 实际投递是否成功。

### 第四步：确认并执行切换

```bash
sudo bash ./switch-stripe-mode.sh switch --to live
```

按提示输入 `SWITCH TO LIVE`。此步骤会短暂停止 API 服务；无需手动备份、停止服务或修改数据库。切换成功后，准备文件内容会被写入活动配置 `secrets/stripe.env`。

### 第五步：验收正式支付

- 确认脚本报告切换成功，平台可以正常打开，支付页面不再显示沙箱提示。
- 在 Stripe 正式后台检查 Webhook 地址、事件选择和投递结果；以47的 `app.hypercdr.com` 部署为例，地址为 `https://app.hypercdr.com/api/v1/saas/subscription/webhook`。其他部署应使用自己的平台域名。
- 经明确授权后进行真实支付验收，核对订单金额、付款回调、Flex 套餐及节点容量生效；未经授权不要发起真实付款。
- 核对节点增加补差价、节点减少下周期生效，以及取消和恢复续费的行为。
- 沙箱订阅不会自动转成正式订阅；没有正式付费订阅或人工许可证的用户按 Free 处理。已有恢复点和历史记录不删除。

### 帮助与操作边界

```bash
bash ./switch-stripe-mode.sh --help
```

三个操作必须显式指定。`check` 和 `switch` 缺少准备文件时直接报错，不自动生成文件。无参数、`help`、`-h` 或 `--help` 显示完整操作说明和示例，不访问 Docker、Stripe 或数据库。

## 自动备份及失败恢复

脚本自动完成：

1. 获取与蓝绿部署共用的互斥锁，读取数据库当前模式，校验配置、密钥模式及 Stripe 两个 Flex 价格（只读请求，不创建订单或扣款）。
2. 提示权益隔离、真实订阅不会被取消；确认后创建私有备份目录，保存原配置、目标配置、`.env`、Compose 文件及活动颜色。
3. 停止蓝绿两个 API（包括内置计费后台），保持数据库运行；通过 `pg_dump -Fc` 导出数据库，用 `pg_restore --list` 检查备份可被读取。
4. 原子替换支付配置，切换数据库模式，仅启动原活动颜色，检查 API `/readyz` 及数据库模式。
5. 常规命令失败或收到中断信号时，尝试停止 API、恢复原模式和支付配置并启动原活动颜色。不自动恢复数据库全量备份，避免覆盖其他业务数据。恢复失败时报告备份位置并尝试保持 API 停止，交由管理员处理；断电、强制终止等无法保证自动恢复。

备份保存在安装目录 `backups/stripe-switch-时间-随机后缀/`，目录0700、文件0600，包含敏感信息，不得提交 Git 或上传到聊天。成功切换会保留 `secrets/stripe-test.env`，后续可用于切回测试。建议另行加密保存异机备份。备份目录清单检查不等价于完整还原演练。

## 正式环境切回沙箱

先确认正式订阅的扣款、退款和客户通知已妥善处理。**切回沙箱不会取消 Stripe 正式订阅，也不会停止真实自动扣款。** 然后在安装目录执行：

```bash
sudo bash ./switch-stripe-mode.sh prepare --to test
sudo nano secrets/stripe-test.env
sudo bash ./switch-stripe-mode.sh check --to test
sudo bash ./switch-stripe-mode.sh switch --to test
```

原沙箱配置通常已在切入正式时保存在 `secrets/stripe-test.env`；`prepare` 不会覆盖它。检查本地文件中的测试密钥、Webhook 及价格是否仍有效，必要时更新。最终确认文字为 `SWITCH TO TEST`，备份及切换流程与正式切换相同。

`--confirm` 仅适用于 `switch`，可供受控自动化显式跳过交互确认，不应默认使用。`switch` 已在目标模式时只检查当前配置，不重复切换；`check` 始终检查目标准备文件。

脚本不会创建 Stripe 产品、价格或 Webhook，也不能仅凭签名密钥验证回调地址和事件选择是否正确。切换后仍需验收 Webhook 投递和经过明确授权的真实支付。多实例或自定义配置路径遇到不支持时应停止操作，不要绕过检查。

## 底层切换命令（高级运维）

先升级到包含 `platform-stripe-mode` 和迁移000073的版本。安排维护窗口，停止所有 API/支付后台实例，包含蓝绿部署的旧实例。仅模式切换命令不会修改 Stripe，也不会迁移客户或生成付款。

在安装主机执行以下命令（如使用自定义安装目录，相应调整；先核对 Compose 服务名）：

```bash
cd /var/lib/hypercdr
color="$(cat .active_color)"
case "$color" in blue|green) ;; *) exit 1;; esac
docker compose --env-file .env -f docker-compose.yaml --profile blue --profile green stop hypercdr-platform-api-blue hypercdr-platform-api-green
docker compose --env-file .env -f docker-compose.yaml --profile "$color" run --rm --no-deps --entrypoint platform-stripe-mode "hypercdr-platform-api-$color" --from test --to live --confirm
```

在 API 停止期间安全编辑支付文件，填写正式配置，再启动原活动颜色：

```bash
docker compose --env-file .env -f docker-compose.yaml --profile "$color" up -d --no-deps "hypercdr-platform-api-$color"
```

源码环境可使用 `GOWORK=off go run ./cmd/platform-stripe-mode --from test --to live --confirm`（在 backend 目录，预先通过安全环境文件设置 `HCDR_DATABASE_URL`，不得指向149进行正式切换）。命令要求迁移已完成、源模式匹配；支付操作仍在运行时拒绝切换。旧配置的进程在下次操作时会被拒绝，需要以匹配配置重启。

## 验收与回滚

核对页面不再显示沙箱支付提示；配置正确且Webhook已启用后，支付入口才可用。正式 Price ID、币种、金额、账期会在创建 Checkout/更改容量前读取校验。通过用户明确授权的一笔真实支付，核对回调送达、订阅/节点生效、账单、增量补差价、下期减少、取消/恢复续费。模拟测试通过不能替代真实支付验收，未授权时不要替用户下单。

若出现模式错配，禁止通过删库、清除历史或复制测试订阅来修复。停止 API；按相同步骤执行 `platform-stripe-mode --from live --to test --confirm`，恢复原测试配置再启动。测试与正式历史均保留，再切回 live 会读取原正式记录。回滚前确认正式订阅的扣款、退款和通知已妥善处理。

Webhook 的 `whsec_` 前缀本身无法表明 test/live。系统验证签名及事件的 `livemode`，并从 Stripe 读取客户和付款证明；仍必须由管理员在正确账户/模式下创建接收端并检查投递记录。
