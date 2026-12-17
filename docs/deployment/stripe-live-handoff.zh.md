# HyperCDR 正式 Stripe 配置交付清单

请在公司 Stripe 账户的 **Live mode（正式模式）**为 `app.hypercdr.com` 完成以下配置。可以复用已核对符合要求的正式对象。

## 1. 产品与价格

创建一个产品 **HyperCDR Flex**，在该产品下配置两条周期价格。

| 价格 | 币种 | 每节点单价 | 账期 |
| --- | --- | --- | --- |
| Flex Monthly | USD | 49.00 | 每 1 个月 |
| Flex Annual | USD | 490.00 | 每 1 年 |

价格须处于 **Active** 状态，使用按数量计费的周期价格（`per_unit`、`licensed`）。HyperCDR 会把订阅的节点数作为数量传给 Stripe。请使用固定单价，并关闭分档计价和数量转换。

**交付**

提供 Product ID（`prod_...`）、月付 Price ID（`price_...`）和年付 Price ID（`price_...`）。请标明两个 Price ID 分别对应哪个账期。

## 2. API Key

创建一个专供 HyperCDR 公网服务使用的正式 **Restricted API Key**（`rk_live_...`）。建议命名为 **HyperCDR Production**。

| Stripe 资源 | 权限 |
| --- | --- |
| Customers、Checkout Sessions、Subscriptions、Subscription Schedules | 读写 |
| Billing Portal Sessions / Configurations | 读写 |
| Products、Prices、Invoices、Invoice Payments、Payment Intents、Charges | 只读 |
| Webhook Endpoints | 无需授权 |

**交付**

通过公司机密交付渠道提供完整的 `rk_live_...` 密钥，并附正式 Stripe 账户名称。请使用本次创建的运行时受限密钥。

## 3. Webhook

在 **Developers / Workbench → Webhooks** 创建正式账户事件端点，接收地址为：

```text
https://app.hypercdr.com/api/v1/saas/subscription/webhook
```

使用 **Snapshot（完整事件）**，API 版本选择 `2026-11-18.endive`，与 HyperCDR 后端使用的 Stripe API 版本对齐。交付时附上端点版本及事件列表，供部署负责人核对。

订阅以下 17 个事件。

| 类别 | 事件 |
| --- | --- |
| Checkout | `checkout.session.completed`、`checkout.session.expired` |
| 订阅 | `customer.subscription.created`、`customer.subscription.updated`、`customer.subscription.deleted` |
| 发票 | `invoice.paid`、`invoice.payment_failed`、`invoice.voided` |
| 退款与争议 | `charge.refunded`、`charge.dispute.created`、`charge.dispute.closed` |
| 订阅计划 | `subscription_schedule.created`、`subscription_schedule.updated`、`subscription_schedule.released`、`subscription_schedule.completed`、`subscription_schedule.canceled`、`subscription_schedule.aborted` |

**交付**

提供 Webhook Endpoint ID（`we_...`）和该端点的 **Signing secret**（`whsec_...`）。签名密钥通过公司机密交付渠道提供。

## 最终交付

请将以下内容整理为一个 `stripe-live.env` 文件，通过公司机密渠道交给部署负责人。另附 **Stripe 账户名称、Product ID、Webhook Endpoint ID** 供核对。

```dotenv
HCDR_STRIPE_MODE=live
HCDR_STRIPE_SECRET_KEY=rk_live_...
HCDR_STRIPE_WEBHOOK_SECRET=whsec_...
HCDR_STRIPE_FLEX_MONTHLY_PRICE_ID=price_...
HCDR_STRIPE_FLEX_ANNUAL_PRICE_ID=price_...
```

Stripe 管理员的工作到配置交付为止。47 的预检、切换和正式支付验收由部署负责人按独立上线步骤执行。[47 上线步骤](stripe-live-47-rollout.zh.md)
