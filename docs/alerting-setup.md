# Prometheus 告警接入 Alertmanager 配置与验证说明

> 验证环境：macOS (darwin/arm64)、Prometheus 3.17.0、Alertmanager 0.28.1、node_exporter 1.13.1、Go 1.25.4
> 验证结论：**端到端已跑通**，`firing` 与 `resolved` 两条通知均实际推送到了接收端。
> 接收端现状：调试用的临时 Python 落盘脚本已被自研 Go 服务 [bin/alert-receiver](file:///Users/hxia/project/alertmanager/bin/alert-receiver) 取代（源码 [server/](file:///Users/hxia/project/alertmanager/server)），该脚本已随后续清理删除；接收端仍监听 `127.0.0.1:5001`，提供结构化日志与状态页（见 [§6](#6-接收端服务go-实现)）。

## 1. 组件与端口

| 组件 | 版本 | 路径 | 监听地址 | 日志 |
| --- | --- | --- | --- | --- |
| Prometheus | 3.17.0 | `/Users/hxia/project/prometheus/install_package/prometheus-3.17.0.darwin-arm64` | `0.0.0.0:9090` | `/tmp/prometheus.log` |
| Alertmanager | 0.28.1 | `/Users/hxia/project/alertmanager/bin/alertmanager` | `127.0.0.1:9093` | `/tmp/alertmanager.log` |
| node_exporter | 1.13.1 | `/Users/hxia/project/prometheus/node_exporter/node_exporter-1.13.1.darwin-arm64` | `127.0.0.1:9100` | `/tmp/node_exporter.log` |
| 告警接收服务 | Go 1.25.4 | `/Users/hxia/project/alertmanager/bin/alert-receiver`（源码 `server/`） | `127.0.0.1:5001` | `/tmp/alert-receiver.log`；状态页 <http://127.0.0.1:5001/> |

Prometheus 界面：<http://127.0.0.1:9090> ，Alertmanager 界面：<http://127.0.0.1:9093> ，接收端状态页：<http://127.0.0.1:5001/> 。

## 2. 原有状态（未破坏的部分）

- 启动方式：在安装目录前台执行 `./prometheus --config.file=prometheus.yml`，默认 `--web.listen-address=:9090`，TSDB 数据落在 `./data`（已存在历史 block 与 WAL，继续沿用）。
- 原 `prometheus.yml`：`global` 抓取/评估间隔各 15s；抓取 `prometheus` 自身与 `node_exporter`（`localhost:9100`）；`alerting` 与 `rule_files` 均处于注释状态。
- 本次**未改动**：`global`、`scrape_configs` 两条抓取任务（含 `scrape_native_histograms`、`app` 标签）、`data` 目录。只新增了告警相关配置。
- 启动前确认 `9090 / 9093 / 9100 / 5001` 全部空闲，本机此前没有 Prometheus 与 Alertmanager 进程，因此本次启动不影响任何已运行服务。

## 3. 配置改动

### 3.1 备份

```bash
cd /Users/hxia/project/prometheus/install_package/prometheus-3.17.0.darwin-arm64
cp -p prometheus.yml prometheus.yml.bak.20261222
```

回滚只需：`cp -p prometheus.yml.bak.20261222 prometheus.yml`。

### 3.2 `prometheus.yml`（仅两处）

```diff
 alerting:
   alertmanagers:
     - static_configs:
         - targets:
-          # - alertmanager:9093
+          - 127.0.0.1:9093

 # Load rules once and periodically evaluate them according to the global 'evaluation_interval'.
 rule_files:
+  - "rules/*.yml"
   # - "first_rules.yml"
   # - "second_rules.yml"
```

### 3.3 新增 `rules/alert_rules.yml`

```yaml
groups:
  - name: local-target-alerts
    rules:
      - alert: TargetDown
        expr: up == 0
        for: 1m
        labels:
          severity: warning
        annotations:
          summary: "抓取目标 {{ $labels.job }} 不可用 ({{ $labels.instance }})"
          description: "Prometheus 已持续 1 分钟无法抓取 {{ $labels.instance }}，目标可能未启动或端口不可达。"
```

### 3.4 Alertmanager

二进制直接复用本机已有的安装包（`/Users/hxia/project/go-by-example/prometheus/03/alertmanager-0.28.1.darwin-arm64`），复制到 `/Users/hxia/project/alertmanager/bin/`，配置 [alertmanager.yml](file:///Users/hxia/project/alertmanager/alertmanager.yml)：

```yaml
global:
  resolve_timeout: 5m

route:
  receiver: "hxia-transporter"
  group_by: ["alertname", "job"]
  group_wait: 10s        # 便于快速看到通知
  group_interval: 1m
  repeat_interval: 1h

receivers:
  - name: "hxia-transporter"
    webhook_configs:
      - url: "http://127.0.0.1:5001/alerts"
        send_resolved: true   # 恢复时也发通知
```

### 3.5 配置校验

```bash
./promtool check config prometheus.yml        # SUCCESS: 1 rule files found / is valid prometheus config file syntax
./bin/amtool check-config alertmanager.yml    # SUCCESS
```

## 4. 启动与停止

后台进程通过 `launchctl submit` 托管，脱离当前终端会话（直接 `nohup ... &` 会被会话回收）。

```bash
# Alertmanager
launchctl submit -l trae-alertmanager -- /bin/sh -c 'cd /Users/hxia/project/alertmanager && exec ./bin/alertmanager --config.file=/Users/hxia/project/alertmanager/alertmanager.yml --storage.path=/Users/hxia/project/alertmanager/data --web.listen-address=127.0.0.1:9093 --cluster.listen-address= >> /tmp/alertmanager.log 2>&1'

# Prometheus（沿用原配置与原 data 目录）
launchctl submit -l trae-prometheus -- /bin/sh -c 'cd /Users/hxia/project/prometheus/install_package/prometheus-3.17.0.darwin-arm64 && exec ./prometheus --config.file=prometheus.yml --storage.tsdb.path=/Users/hxia/project/prometheus/install_package/prometheus-3.17.0.darwin-arm64/data --web.listen-address=0.0.0.0:9090 >> /tmp/prometheus.log 2>&1'

# node_exporter
launchctl submit -l trae-node-exporter -- /bin/sh -c 'exec /Users/hxia/project/prometheus/node_exporter/node_exporter-1.13.1.darwin-arm64/node_exporter --web.listen-address=127.0.0.1:9100 >> /tmp/node_exporter.log 2>&1'

# 告警接收服务（Go 实现）
launchctl submit -l trae-alert-receiver -- /bin/sh -c 'cd /Users/hxia/project/alertmanager && exec ./bin/alert-receiver -listen 127.0.0.1:5001 >> /tmp/alert-receiver.log 2>&1'
```

查看 / 停止：

```bash
launchctl list | grep 'trae-'                  # 第一列为 pid，第二列为退出码
launchctl remove trae-prometheus               # 停止；其余同理
launchctl remove trae-alertmanager
launchctl remove trae-node-exporter
launchctl remove trae-alert-receiver
```

说明：
- `--cluster.listen-address=` 显式关闭了 Alertmanager 集群 gossip，避免额外占用 9094 端口（单机场景不需要 HA）。
- `launchctl submit` 注册的任务**机器重启后不会自动恢复**，重启后需重新执行上面的启动命令。若需要开机自启，可改为写 `~/Library/LaunchAgents/*.plist`（`RunAtLoad=true`）。
- 也可按原来的方式在前台启动调试：`cd <安装目录> && ./prometheus --config.file=prometheus.yml`。

## 5. 验证过程与结果

| 时间 | 事件 | 证据 |
| --- | --- | --- |
| 16:03:56 | Alertmanager 启动 | `curl 127.0.0.1:9093/-/healthy` → `OK` |
| 16:03:57 | Prometheus 启动 | `/-/ready` → `Prometheus Server is Ready.` |
| 16:04:00 | Prometheus 发现 Alertmanager | `/api/v1/alertmanagers` → `activeAlertmanagers: http://127.0.0.1:9093/api/v2/alerts` |
| 16:04:35 | 规则进入 pending（此时 node_exporter 未启动） | `/api/v1/rules` → `pending` |
| 16:05:50 | 规则转为 **firing** | `/api/v1/rules` → `TargetDown firing`，`startsAt=2026-12-22T08:05:50Z` |
| 16:06:01 | Alertmanager 推送 **firing** 通知 | webhook 收到 `status: firing`；`alertmanager_notifications_total{integration="webhook"} 1` |
| 16:06:17 | 启动 node_exporter（告警源恢复） | `127.0.0.1:9100/metrics` 正常返回 |
| 16:06:35 | 规则恢复为 inactive | `/api/v1/rules` → `inactive`，`up{job="node_exporter"}=1` |
| 16:07:01 | Alertmanager 推送 **resolved** 通知 | webhook 收到 `status: resolved`，`endsAt=2026-12-22T08:06:35Z`；通知计数 `2` |
| 16:37:20 | 接收端切换：移除 `trae-am-webhook`，启动 `trae-alert-receiver` | `/healthz` → `200`，监听 `127.0.0.1:5001`（pid 35454），`alertmanager.yml` 无需改动（原本即指向 5001） |
| 16:37:43 | 新接收端收到注入的 firing 通知（`ReceiverSwitchCheck`） | 日志 `status=firing ... new_firing=1`；16:38:43 收到对应 `resolved` |
| 16:38:35 | 断开真实告警源（`launchctl remove trae-node-exporter`） | `9100` 关闭，`up{job="node_exporter"} = 0` |
| 16:39:50 | `TargetDown` 规则转 firing | `/api/v1/rules` → `firing`，`startsAt=16:39:50` |
| 16:40:00 | 新接收端收到 **firing** 通知 | 日志 `status=firing alertname=TargetDown labels="instance=\"localhost:9100\"..."`；`alertmanager_notifications_total{integration="webhook"} 5`，`failed_total` 各原因均为 `0` |
| 16:40:45 | 恢复 node_exporter | `up{job="node_exporter"} = 1`，规则回到 `inactive` |
| 16:41:00 | 新接收端收到 **resolved** 通知 | 日志 `status=resolved endsAt=16:40:50`；`/api/state` → `firing 0 / resolved 2` |
| 16:48:47 | 改名：接收器 `local-webhook` → `kos-gpu-transporter`，路径 `/alertmanager-webhook` → `/alerts` | `amtool check-config` SUCCESS；接收端用新二进制重启（pid 36221，日志 `webhook=/alerts`）；`pkill -HUP` 重载后 `/api/v2/status` → `receiver: kos-gpu-transporter`；旧路径 `/alertmanager-webhook` → `405`，`/alerts` 对空 `alerts` 仍返回 `400` |
| 16:49:21 | 注入 `ReceiverRenameCheck` firing，16:50:21 对应 resolved | 日志 `receiver=kos-gpu-transporter`，`new_firing=1` / `new_resolved=1` |
| 16:49:35 → 16:50:50 | 再次断开真实告警源（停 node_exporter） | `up=0`，`TargetDown` 转 `firing` |
| 16:51:01 | 收到 **firing** 通知 | 日志 `status=firing receiver=kos-gpu-transporter alertname=TargetDown`；`notifications_total=9`，`failed_total` 全 `0` |
| 16:51:42 | 恢复 node_exporter | `up{job="node_exporter"} = 1`，规则回到 `inactive` |
| 16:52:01 | 收到 **resolved** 通知 | 日志 `status=resolved endsAt=16:51:50`；`/api/state` → `firing 0 / resolved 2` |
| 17:57:20 | 改名：接收器 `kos-gpu-transporter` → `hxia-transporter` | `amtool check-config` SUCCESS；`pkill -HUP` 重载后 `/api/v2/status` 的 config 中出现 `- receiver: hxia-transporter` |
| 17:57:30 | 注入 `ReceiverRenameCheck`（`group_name=kos`）验证新名字仍能投递 | 接收端日志 `status=firing receiver=hxia-transporter ... new_firing=1`（`fingerprint=270eea072be33361`） |
| 17:58:30 | 收到对应 **resolved** 通知 | 日志 `status=resolved receiver=hxia-transporter ... new_resolved=1`；`/api/state` → `firing 0 / resolved 3` |

关键命令：

```bash
# 1) Prometheus 是否已注册 Alertmanager
curl -s http://127.0.0.1:9090/api/v1/alertmanagers

# 2) 规则与告警状态
curl -s http://127.0.0.1:9090/api/v1/rules
curl -s http://127.0.0.1:9090/api/v1/alerts

# 3) Alertmanager 侧是否真的收到告警
curl -s http://127.0.0.1:9093/api/v2/alerts | python3 -m json.tool

# 4) 通知是否真的被推送出去（接收端日志与状态）
tail -f /tmp/alert-receiver.log
curl -s http://127.0.0.1:5001/api/state | python3 -m json.tool

# 5) 投递计数
curl -s http://127.0.0.1:9093/metrics | grep '^alertmanager_notifications_total{integration="webhook"}'
```

实测接收到的一条 firing 通知（节选）：

```json
{
  "status": "firing",
  "groupLabels": {"alertname": "TargetDown", "job": "node_exporter"},
  "alerts": [{"labels": {"alertname": "TargetDown", "instance": "localhost:9100", "job": "node_exporter", "severity": "warning"}, "status": "firing", "startsAt": "2026-12-22T08:05:50.825Z"}]
}
```

对应的 resolved 通知（节选）：

```json
{
  "status": "resolved",
  "alerts": [{"labels": {"alertname": "TargetDown", "instance": "localhost:9100", "job": "node_exporter", "severity": "warning"}, "status": "resolved", "startsAt": "2026-12-22T08:05:50.825Z", "endsAt": "2026-12-22T08:06:35.825Z"}]
}
```

可自行复现"先告警后恢复"：`launchctl remove trae-node-exporter`，约 1 分 15 秒后规则 firing 并推送通知；再执行 node_exporter 启动命令，约 1 分钟内收到 resolved 通知。

## 6. 接收端服务（Go 实现）

早期的临时 Python 脚本只做落盘、无状态管理，已被自研服务取代并删除：Go 1.25 标准库实现，零第三方依赖，单二进制部署。

### 6.1 代码结构与构建

| 文件 | 作用 |
| --- | --- |
| [server/main.go](file:///Users/hxia/project/alertmanager/server/main.go) | 命令行参数、HTTP 服务启动、SIGINT/SIGTERM 优雅退出 |
| [server/webhook.go](file:///Users/hxia/project/alertmanager/server/webhook.go) | Alertmanager webhook v4 载荷结构定义、输入校验、fingerprint 计算 |
| [server/store.go](file:///Users/hxia/project/alertmanager/server/store.go) | 内存状态表（按 fingerprint 去重）、通知历史环形截断、状态快照 |
| [server/handler.go](file:///Users/hxia/project/alertmanager/server/handler.go) | 路由与处理器、结构化日志、状态页渲染 |
| [server/web/index.html](file:///Users/hxia/project/alertmanager/server/web/index.html) | 状态页模板（编译期 `go:embed` 进二进制） |

```bash
cd /Users/hxia/project/alertmanager/server
go build -trimpath -o ../bin/alert-receiver .
```

### 6.2 接口

| 方法与路径 | 说明 |
| --- | --- |
| `POST /alerts` | 接收 Alertmanager 通知（接收器名 `hxia-transporter`）；成功返回 `200 ok`，非法 JSON / 空 `alerts` / 非法 `status` 返回 `400` 并记录错误 |
| `GET /` | 中文状态页：运行时长、计数（本次 firing / 已恢复 / 通知总数 / 累计数）、正在告警、已恢复、最近通知历史，每 10 秒自动刷新 |
| `GET /api/state` | 同上数据的 JSON 快照，便于脚本消费 |
| `GET /healthz` | 存活探针，返回 `ok` |

启动参数：`-listen`（默认 `127.0.0.1:8080`，部署时指定 `127.0.0.1:5001`）、`-history`（保留通知历史条数，默认 200）。

命名约定：接收器名为 `hxia-transporter`，接收路径为 `/alerts`；改名前的 `/alertmanager-webhook` 已移除（访问返回 `405`），回放旧脚本抓到的 payload 时需改用新路径。

### 6.3 处理逻辑

- 按 `fingerprint` 维护告警当前状态：同一告警重复推送只更新，不重复计数；`firing → resolved` 才计入 `resolvedTotal`。
- 顶层 `status` 只作为本次通知的概括；单条告警状态以 `alerts[].status` 为准（Alertmanager 允许组内混合状态）。
- 已恢复告警在内存中最多保留 100 条（按更新时间裁剪），通知历史按 `-history` 截断，避免长期运行内存增长。
- 状态为进程内内存态：进程重启后清空，历史通知以日志 `/tmp/alert-receiver.log` 为准。

### 6.4 与早期临时脚本的差异（脚本已删除，仅作历史对照）

| 维度 | 早期临时脚本 | 当前 `alert-receiver` |
| --- | --- | --- |
| 落地形式 | 每次把完整 payload 追加到 `/tmp/am_webhook_payload.log` | `slog` 结构化日志（通知级 + 逐条告警级），含 groupKey、fingerprint、startsAt/endsAt |
| 状态管理 | 无 | 按 fingerprint 去重维护 firing / resolved 状态与累计计数 |
| 展示 | 无 | HTML 状态页 + `/api/state` JSON |
| 输入校验 | 仅 JSON 解析，任何请求都返回 200 | 校验 status / alerts，坏请求返回 400 并记录 |
| 运行方式 | `launchctl submit -l trae-am-webhook` | `launchctl submit -l trae-alert-receiver` |

早期临时脚本已随后续清理一并删除（`trae-am-webhook` 更早已移除），上表仅用于记录当初替换的原因，不再提供回退脚本。

## 7. 日常维护

```bash
# 修改 prometheus.yml 或 rules/ 后热加载（无需重启）
pkill -HUP -f 'prometheus --config.file=prometheus.yml'

# 修改 alertmanager.yml 后热加载
pkill -HUP -f 'alertmanager --config.file=/Users/hxia/project/alertmanager/alertmanager.yml'

# 用 amtool 查看 Alertmanager 侧告警 / 静默
/Users/hxia/project/alertmanager/bin/amtool --alertmanager.url=http://127.0.0.1:9093 alert
/Users/hxia/project/alertmanager/bin/amtool --alertmanager.url=http://127.0.0.1:9093 silence add alertname=TargetDown --duration=1h
```

新增告警：在 `rules/` 下新增或编辑 `*.yml` → 校验 `./promtool check rules rules/<file>.yml` → `pkill -HUP`。

接真实通知渠道：把 `alertmanager.yml` 的 `receivers` 换成 `email_configs` / `webhook_configs`（钉钉、飞书、企业微信等）等，校验后 `pkill -HUP`。当前接收器 `hxia-transporter` 指向本机接收端 `http://127.0.0.1:5001/alerts`，日志写入 `/tmp/alert-receiver.log`；不需要时可 `launchctl remove trae-alert-receiver`。

重启接收端后若要重新确认链路，可执行：

```bash
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:5001/healthz
/Users/hxia/project/alertmanager/bin/amtool --alertmanager.url=http://127.0.0.1:9093 alert   # Alertmanager 侧现有告警
tail -f /tmp/alert-receiver.log                                                              # 接收端实时日志
```
