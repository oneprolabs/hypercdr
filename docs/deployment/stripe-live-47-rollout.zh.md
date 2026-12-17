# 47 正式 Stripe 上线

部署负责人接收 Stripe 管理员交付的 `stripe-live.env`，并核对 Stripe 账户、Webhook Endpoint ID 和目标域名。47 的标准安装目录为 `/var/lib/hypercdr`。上线使用安装目录已有的 [switch-stripe-mode.sh](../../backend/cmd/platform-stripe-mode/switch-stripe-mode.sh)。

将交付文件安全传输到 47，再放到准备配置路径。若路径已存在，先核对已有准备文件。

```bash
cd /var/lib/hypercdr
sudo install -m 0600 /secure/handoff/stripe-live.env secrets/stripe-live.env
sudo bash ./switch-stripe-mode.sh check --to live
```

确认预检通过，核对当前依赖沙箱权益的组织，再安排维护窗口执行：

```bash
sudo bash ./switch-stripe-mode.sh switch --to live
```

按提示输入 `SWITCH TO LIVE`。脚本负责备份、短暂停 API、切换生效配置和数据库计费模式，以及启动后的就绪检查。

验收时确认订阅页显示正式模式、Stripe 正式 Webhook 投递成功，经授权后核对真实支付金额和 HyperCDR 节点权益。149 和 159 继续各自的沙箱配置。详见 [上线验收和回滚](stripe-live.zh.md#验收与回滚)。
