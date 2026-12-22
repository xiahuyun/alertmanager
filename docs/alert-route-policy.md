# Alertmanager 告警路由配置说明（hxia-transporter）

本文记录 `alertmanager.yml` 的字段含义、告警过滤方案、`continue` 的语义，以及一次端到端验证的过程与结果。

## 1. 目标

1. 只有带 `group_name: hxia` 标签的告警才发送到 `hxia-transporter` 的 webhook。
2. 其它告警不发送。
3. 命中 `hxia` 的告警不阻断后续同级路由（为将来新增接收器预留），即 `continue: true`。

## 2. 当前配置

文件：[alertmanager.yml](./alertmanager.yml)

```yaml
global:
  resolve_timeout: 5m

route:
  # 兜底接收器：不匹配任何子路由的告警发到这里，即直接丢弃
  receiver: "blackhole"
  group_by: ["alertname", "job"]
  group_wait: 10s
  group_interval: 1m
  repeat_interval: 1h

  routes:
    # 只有 group_name="hxia" 的告警才会进入 hxia-transporter
    - receiver: "hxia-transporter"
      matchers:
        - 'group_name="hxia"'
      # 命中后继续匹配后面的同级路由，不阻断其它 receiver 收到同一条告警
      continue: true

receivers:
  - name: "hxia-transporter"
    webhook_configs:
      - url: "http://127.0.0.1:5001/alerts"
        send_resolved: true
  # 空接收器，无任何集成配置，用于静默丢弃不匹配的告警
  - name: "blackhole"
```

## 3. 字段含义

### 3.1 `global`

| 字段 | 值 | 含义 |
| --- | --- | --- |
| `resolve_timeout` | `5m` | 告警自动过期时间。当告警未携带 `EndsAt` 时（非 Prometheus 客户端推送、恢复通知丢失等），Alertmanager 将过期时间置为 `now + 5m`，超时未刷新即判定为已恢复并发出 resolved 通知。Prometheus 自带 `EndsAt`，此项主要起兜底作用 |

### 3.2 `route`

| 字段 | 值 | 含义 |
| --- | --- | --- |
| `receiver` | `blackhole` | 兜底接收器，必填。仅在**没有任何子路由命中**时生效 |
| `group_by` | `["alertname","job"]` | 分组键。两标签都相同的告警合并为一条通知；标签不存在时按空字符串处理，缺少 `job` 的告警会落进同一组 |
| `group_wait` | `10s` | 新分组产生后先等 10 秒攒批，再发首次通知 |
| `group_interval` | `1m` | 已通知过的组，组内发生变化（新告警加入、告警恢复、标签变化）时，两次发送的最小间隔 |
| `repeat_interval` | `1h` | 组内内容无变化且未恢复时的重复提醒间隔 |
| `routes` | 见配置 | 子路由列表，按顺序从上到下匹配 |

三个时间参数的关系：`group_wait` 控制首次发送延迟，`group_interval` 控制"有变化时"的最快重发节奏，`repeat_interval` 控制"无变化时"的重发节奏。当前 `group_interval`(1m) 远小于 `repeat_interval`(1h)，因此持续涌入的新告警几乎每分钟触发一次，而静止的旧告警每小时才提醒一次。

### 3.3 `receivers`

- `hxia-transporter`：通过 webhook 以 `POST` 方式把 JSON（`version`、`status`、`groupKey`、`alerts[]` 等）发送到 `http://127.0.0.1:5001/alerts`。
- `send_resolved: true`：组内告警恢复时额外发送一次 `status: "resolved"` 的回调；设为 `false` 则接收端永远只看到 `firing`，需要自己按超时判断恢复。
- 未显式配置的默认值：HTTP 超时 10 秒、`max_alerts: 0`（不截断）、默认重试策略。
- `blackhole`：只有 `name`、没有任何集成配置的空接收器，用于"丢弃"告警。Alertmanager 的配置校验允许这种写法（`amtool check-config` 通过）。

## 4. 为什么过滤需要一个 "blackhole" 接收器

Alertmanager 的路由是**投递模型**，不是过滤模型：

1. `route.receiver` 必填，每条告警最终都必须落到某个接收器上，**不存在"不投递"这个结果**。
2. 分发从根路由出发，按 `routes` 顺序深度优先匹配；命中某个子路由后，该告警就由那条子路由的接收器负责，根路由的接收器不再参与。
3. 因此"不匹配就丢弃"唯一的表达方式是：让它落到一个什么都不做的接收器（`blackhole`）。

若不加 `blackhole`，把根 `receiver` 直接设为 `hxia-transporter`，则**所有告警**都会被推送到 `:5001`，等于没有过滤：

| 做法 | 结果 |
| --- | --- |
| 根 receiver = `hxia-transporter` | 非 hxia 告警照样推送，子路由形同虚设 |
| 根 receiver = `blackhole`（当前） | 非 hxia 告警在 Alertmanager 内部被消化，webhook 一次都不会被调用 |

另一种思路是把过滤放到接收端（`:5001` 服务里判断 `group_name`），可以省掉一个 receiver 名，但 Alertmanager 仍会为这些告警做分组、跑完计时器、发 HTTP 请求（失败还会重试），日志和资源都是白花的。

## 5. 一条告警只会发给一个 receiver

默认情况下，**一条告警最终只投递给一个接收器**：

- 分发时从根路由开始，按 `routes` 列表顺序自上而下检查 `matchers`；
- 一旦某条子路由匹配成功，就进入它的子树，**后续同级路由不再检查**（`continue` 默认 `false`）；
- 命中子路由后，根路由的 `blackhole` 不会再收到这条告警。

想让同一条告警同时到达多个接收器，必须显式设置 `continue: true`：

```yaml
routes:
  - receiver: "hxia-transporter"
    matchers: ['group_name="hxia"']
    continue: true
  - receiver: "audit"
    matchers: ['severity="critical"']
```

需要注意：

1. 告警内容会被投递到多个地方，接收端会看到重复数据；
2. 每个接收器拥有**独立的 groupKey 和独立的分组计时器**，`group_wait` / `group_interval` / `repeat_interval` 各自计算，恢复通知也会分别触发。

`silence`（静默）与 `inhibit_rules`（抑制）属于另一层机制，只决定"通知是否被拦住"，不改变告警的路由归属。

## 6. 端到端验证记录

### 6.1 环境

- Alertmanager `v0.27.0`（darwin/arm64），本地直接运行二进制；
- 监听 `127.0.0.1:19093`，集群端口 `127.0.0.1:19094`，避免与既有实例冲突；
- 本机 5001 已被真实 `alert-rec` 进程占用，为避免污染真实链路，验证使用配置副本，**仅把 webhook 端口改为 15001 / 15002**，并额外挂了一条同级 `audit` 路由（`group_name="hxia"` + `severity="critical"`）用于验证 `continue`；
- 两个接收端为临时 Python HTTP 服务（验证用完即弃，未纳入仓库），记录收到的 JSON；
- 对照组使用同一份配置，仅把 `continue` 改为 `false`。

配置校验：

```bash
amtool check-config alertmanager.yml
# Checking 'alertmanager.yml'  SUCCESS
#  - 2 receivers, 0 inhibit rules
```

### 6.2 用例与结果

| 用例 | 告警标签 | `continue: true` | `continue: false` |
| --- | --- | --- | --- |
| A | `group_name=hxia, severity=critical` | 15001 收到 + 15002 也收到 | 15001 收到，15002 收不到 |
| B | `group_name=hxia`（无 severity） | 仅 15001 | 仅 15001 |
| C | `group_name=other` | 两端均无（落 blackhole） | 两端均无 |

恢复流程：把 `endsAt` 置为过去时间触发 resolved，`send_resolved: true` 生效，15001 与 15002 均收到 `status=resolved`。延迟约 80 秒，来自 `group_interval: 1m` 对恢复通知的排队，属预期行为。

实际回调样例（15001）：

```text
status=firing   groupKey={}/{group_name="hxia"}:{alertname="GPUXidError", job="gpu-exporter"}
status=firing   groupKey={}/{group_name="hxia"}:{alertname="GPUOOM", job="gpu-exporter"}
status=resolved alerts=[('GPUXidError','resolved','2026-12-22T09:38:39')]
```

两条不同 `alertname` 的告警被拆成两个组，说明 `group_by` 生效；`group_name=other` 的告警始终未触发任何 webhook，说明过滤生效；`continue` 的对照组确认了它确实决定"是否继续投递给同级路由"。

### 6.3 复现命令

```bash
# 1. 起接收端（本地任意实现，监听配置里的端口）
python3 hooks.py

# 2. 起 Alertmanager
alertmanager \
  --config.file=alertmanager.yml \
  --storage.path=/tmp/am-data \
  --web.listen-address=127.0.0.1:19093 \
  --cluster.listen-address=127.0.0.1:19094

# 3. 推送测试告警
curl -XPOST http://127.0.0.1:19093/api/v2/alerts \
  -H 'Content-Type: application/json' \
  -d '[{"labels":{"alertname":"GPUXidError","job":"gpu-exporter","group_name":"hxia","severity":"critical"},"annotations":{"summary":"xid 79"}}]'

# 4. 查看当前告警与路由归属
curl -s http://127.0.0.1:19093/api/v2/alerts | python3 -m json.tool
amtool config routes test --config.file=alertmanager.yml group_name=hxia job=gpu-exporter
```

## 7. 注意事项

1. **`127.0.0.1` 是 Alertmanager 视角的回环地址**：只有接收服务与其处于同一 Pod / 同一网络命名空间（或 hostNetwork）时才连得通，否则会持续 `connection refused` 并重试。
2. **当前只有一条子路由**，`continue: true` 暂时不产生行为差异，只是为后续新增同级路由预留。一旦新增：
   - 新路由也匹配该告警 → 会多投一份，且两个接收器的分组状态相互独立；
   - 新路由若是不带 `matchers` 的兜底路由 → hxia 告警会被"再发一次"到别处，属于典型坑点，兜底路由应放在最后并显式排除。
3. **没有 `inhibit_rules`**：同一故障引发的连带告警（节点宕机 + GPU 异常等）不会被抑制，需接收端自行降噪。
4. **`group_by` 粒度偏细**：带上 `alertname` 意味着不同告警名永不同组；若希望"一次故障一条通知"，通常要去掉 `alertname`，只按 `job`、`cluster` 之类维度聚合。
5. **被丢进 `blackhole` 的告警**不会出现在 webhook，但在 Alertmanager 里仍算已处理，UI 中过一段时间（`resolve_timeout`）即不可见。若担心标签写错导致告警被静默吞掉，应在 Prometheus 规则侧就用 `labels` 统一注入 `group_name`。
6. **`matchers` 语法要求 Alertmanager ≥ 0.22**；更老版本需写成 `match: {group_name: hxia}`（已废弃）。

## 8. 可选的匹配变体

| 需求 | 写法 |
| --- | --- |
| 值必须为 `hxia`（当前） | `'group_name="hxia"'` |
| 前缀/正则匹配 | `'group_name=~"hxia-.*"'` |
| 只要求标签存在 | `'group_name=~".+"'` |
| 允许多个取值 | `'group_name=~"hxia\|hxia-dev"'` |
