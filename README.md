# Alertmanager 告警接入实验环境

本机（macOS / arm64）上的 Prometheus → Alertmanager → 自研接收端 端到端告警链路，用于验证告警规则、路由策略与 webhook 投递。

链路已实际跑通：Prometheus 规则触发 → Alertmanager 分组 → webhook 推送 `firing` / `resolved` → 接收端落日志并在状态页展示。

```text
node_exporter :9100  ──┐
                       ├─ scrape ─→ Prometheus :9090 ──(alerting)──→ Alertmanager :9093
Prometheus 自身 :9090 ─┘                                              │
                                                                     ├─ webhook → alert-receiver :5001/alerts
                                                                     └─ blackhole（兜底丢弃非 hxia 告警）
```

## 目录结构

```text
.
├── alertmanager.yml        # Alertmanager 配置：hxia 过滤 + 兜底黑洞 + continue
├── bin/                    # 本地二进制目录（不入库，见下方说明）
│   ├── alertmanager        # v0.28.1（darwin/arm64）
│   ├── amtool              # v0.28.1，配置校验 / 查询 / 静默
│   └── alert-receiver      # 自研接收端二进制（server/ 构建产物）
├── server/                 # 接收端源码（Go 标准库，零第三方依赖）
│   ├── main.go             # 参数解析、HTTP 启动、优雅退出
│   ├── webhook.go          # webhook v4 载荷结构、输入校验、fingerprint
│   ├── store.go            # 内存状态表、通知历史截断、状态快照
│   ├── handler.go          # 路由、结构化日志、状态页渲染
│   └── web/index.html      # 状态页模板（go:embed 打进二进制）
├── docs/
│   ├── alerting-setup.md   # 搭建过程、启动命令、逐条验证时间线
│   └── alert-route-policy.md # 路由字段含义、为什么需要 blackhole、continue 语义与对照实验
└── data/                   # Alertmanager 运行时数据（nflog / silences），可安全删除后重建
```

`bin/` 与 `data/` 已通过 [.gitignore](.gitignore) 排除，仓库只保留源码与配置。克隆后按下面两步补齐二进制：

```bash
mkdir -p bin

# 1. 出具官方 Alertmanager 包（含 alertmanager / amtool）
curl -fsSL -o /tmp/am.tar.gz \
  https://github.com/prometheus/alertmanager/releases/download/v0.28.1/alertmanager-0.28.1.darwin-arm64.tar.gz
tar xzf /tmp/am.tar.gz -C /tmp
cp /tmp/alertmanager-0.28.1.darwin-arm64/{alertmanager,amtool} bin/

# 2. 构建自研接收端
cd server && go build -trimpath -o ../bin/alert-receiver . && cd ..
```

## 组件与端口

| 组件 | 版本 | 监听地址 | 日志 |
| --- | --- | --- | --- |
| Prometheus | 3.17.0 | `0.0.0.0:9090` | `/tmp/prometheus.log` |
| Alertmanager | 0.28.1 | `127.0.0.1:9093` | `/tmp/alertmanager.log` |
| node_exporter | 1.13.1 | `127.0.0.1:9100` | `/tmp/node_exporter.log` |
| alert-receiver | 源码见 `server/` | `127.0.0.1:5001` | `/tmp/alert-receiver.log` |

- Prometheus 与 node_exporter 的安装目录不在本仓库内，分别位于同机 `prometheus/install_package/` 与 `prometheus/node_exporter/` 下。
- 入口：Prometheus <http://127.0.0.1:9090>、Alertmanager <http://127.0.0.1:9093>、接收端状态页 <http://127.0.0.1:5001/>。

## 快速开始

```bash
# 1. 构建接收端
cd server && go build -trimpath -o ../bin/alert-receiver . && cd ..

# 2. 校验配置
./bin/amtool check-config alertmanager.yml

# 3. 启动（用 launchctl 托管，避免终端退出后被回收）
#    把 $REPO 替换成本仓库的绝对路径
REPO=/Users/hxia/project/alertmanager

launchctl submit -l trae-alert-receiver -- /bin/sh -c \
  "cd $REPO && exec ./bin/alert-receiver -listen 127.0.0.1:5001 >> /tmp/alert-receiver.log 2>&1"

launchctl submit -l trae-alertmanager -- /bin/sh -c \
  "cd $REPO && exec ./bin/alertmanager --config.file=$REPO/alertmanager.yml \
   --storage.path=$REPO/data --web.listen-address=127.0.0.1:9093 \
   --cluster.listen-address= >> /tmp/alertmanager.log 2>&1"

# 4. 探活
curl -s 127.0.0.1:9093/-/healthy          # OK
curl -s 127.0.0.1:5001/healthz            # ok
```

Prometheus 与 node_exporter 的启动命令见 [docs/alerting-setup.md](docs/alerting-setup.md#4-启动与停止)。

## 路由策略要点

完整说明见 [docs/alert-route-policy.md](docs/alert-route-policy.md)，核心只有三点：

1. **过滤靠子路由 + 黑洞**：`group_name="hxia"` 命中子路由后进入 `hxia-transporter`；其余告警落到根路由的 `blackhole`（无任何集成配置的空接收器）。Alertmanager 不允许"不投递"，丢弃只能用空接收器表达。
2. **`continue: true`**：命中 hxia 路由后不阻断后续同级路由，为将来新增接收器预留。当前只有一条子路由，因此暂时没有行为差异；新增兜底路由时要特别注意它会重复投递。
3. **一条告警只投一个 receiver**：路由按顺序深度优先匹配，首次命中即停止，`continue` 默认 `false`。

```yaml
route:
  receiver: "blackhole"          # 兜底：丢弃
  routes:
    - receiver: "hxia-transporter"
      matchers: ['group_name="hxia"']
      continue: true
```

## 接收端服务

| 方法与路径 | 说明 |
| --- | --- |
| `POST /alerts` | 接收 Alertmanager 通知；合法返回 `200 ok`，非法 JSON / 空 `alerts` / 非法 `status` 返回 `400` |
| `GET /` | 中文状态页：运行时长、计数、正在告警、已恢复、最近通知历史（10 秒自动刷新） |
| `GET /api/state` | 同一份数据的 JSON 快照，便于脚本消费 |
| `GET /healthz` | 存活探针 |

行为细节：

- 按 `fingerprint`（缺省时由 labels 的 SHA256 前 16 位生成）维护告警状态，重复推送只更新、不重复计数；只有 `firing → resolved` 才累加恢复计数。
- 请求体上限 1 MB；顶层 `status` 仅作概括，单条告警状态以 `alerts[].status` 为准。
- 已恢复告警内存中最多保留 100 条，通知历史按 `-history`（默认 200）截断。
- 状态是进程内内存态，重启即清空，持久记录以 `/tmp/alert-receiver.log` 为准。

启动参数：`-listen`（默认 `127.0.0.1:8080`，部署用 `127.0.0.1:5001`）、`-history`（默认 200）。

## 验证告警链路

```bash
# 手动注入一条告警（无需等 Prometheus 规则触发）
curl -XPOST 127.0.0.1:9093/api/v2/alerts -H 'Content-Type: application/json' -d \
 '[{"labels":{"alertname":"ManualCheck","job":"gpu-exporter","group_name":"hxia"},"annotations":{"summary":"manual"}}]'

# 观察接收端（group_wait 10s 后应出现 firing）
tail -f /tmp/alert-receiver.log
curl -s 127.0.0.1:5001/api/state | python3 -m json.tool

# 查看 Alertmanager 侧告警与投递计数
./bin/amtool --alertmanager.url=http://127.0.0.1:9093 alert
curl -s 127.0.0.1:9093/metrics | grep '^alertmanager_notifications_total{integration="webhook"}'
```

真实告警源验证：停掉 node_exporter（`launchctl remove trae-node-exporter`），约 1 分 15 秒后 `TargetDown` 规则转 `firing` 并推送；重新启动 node_exporter，约 1 分钟内收到 `resolved`。时间线记录见 [docs/alerting-setup.md](docs/alerting-setup.md#5-验证过程与结果)。

## 日常运维

```bash
# 修改 alertmanager.yml 后热加载
pkill -HUP -f 'alertmanager --config.file=/Users/hxia/project/alertmanager/alertmanager.yml'

# 修改 prometheus.yml / rules 后热加载
pkill -HUP -f 'prometheus --config.file=prometheus.yml'

# 查看 / 停止托管进程
launchctl list | grep 'trae-'
launchctl remove trae-alertmanager      # 其余同理

# 添加静默
./bin/amtool --alertmanager.url=http://127.0.0.1:9093 silence add alertname=TargetDown --duration=1h
```

`launchctl submit` 注册的任务机器重启后不会自动恢复，需要重新执行启动命令；若要开机自启，改成 `~/Library/LaunchAgents/*.plist` 并设置 `RunAtLoad=true`。

## 已知限制

1. **过滤会静默丢告警**：`group_name` 缺失或拼错的告警全部进 `blackhole`，webhook 不会有任何记录，只在 Alertmanager 内部存在到 `resolve_timeout`。建议在 Prometheus 规则侧统一注入该标签。
2. **没有 `inhibit_rules`**：同一故障引发的连带告警不会被抑制，需接收端自行降噪。
3. **`group_by` 粒度偏细**：带上 `alertname` 后不同告警名永不同组；若想"一次故障一条通知"，应去掉 `alertname`，改按 `job` / `cluster` 聚合。
4. **单机实验配置**：`127.0.0.1` 是 Alertmanager 视角的回环地址，容器化部署时必须与接收端同 Pod / 同网络命名空间，否则会持续 `connection refused`。
5. **接收端无持久化**：重启丢失状态，且无并发压测验证，仅用于本地观测。

## 相关文档

- [docs/alerting-setup.md](docs/alerting-setup.md)：Prometheus 抓取与规则改动、启动命令、完整验证时间线与证据。
- [docs/alert-route-policy.md](docs/alert-route-policy.md)：`alertmanager.yml` 逐字段说明、`blackhole` 的必要性、`continue` 的对照实验与匹配写法速查。
