# mi-guard

<img src="https://raw.githubusercontent.com/lonelygo/mi-guard/main/deploy/macos/AppIcon.png" width="96" height="96" alt="mi-guard App 图标">

`mihomo-guard` 是运行在 macOS 上的带宽选线守护进程。默认由普通选择组独立监测和选线，可在换线成功后联动链式前置。它会保留容差内的手选节点，支持临时固定，并能独立记录长连接断流。手动 `bench` 可临时测试其他地区或新的机场订阅。

## 通过 Homebrew 安装

项目仓库同时作为 Homebrew tap。稳定版适用于运行 macOS 12 及以上版本的 Apple Silicon Mac。Homebrew 会校验发布包的 SHA-256 并安装预编译的 CLI 和通知助手。

```sh
brew tap lonelygo/mi-guard https://github.com/lonelygo/mi-guard.git
brew install lonelygo/mi-guard/mi-guard
mihomo-guard init    # 首次使用时创建配置，已有配置可直接沿用
```

Homebrew 把 `mihomo-guard` 链接到自己的 `bin`，同一版本的通知助手随包安装在 `$(brew --prefix mi-guard)/libexec/mi-guard.app`。默认的 `notifications.helper: auto` 会找到这个助手。已有 `make install` 安装的用户请参考下文的迁移说明。

要在 Finder 的「应用程序」中打开仪表盘，可以选择以下任一方式。已安装 CLI 的用户可以直接安装 App。

- **Homebrew cask**。运行 `brew install --cask lonelygo/mi-guard/mi-guard-app`，Homebrew 默认将 App 安装到 `/Applications/mi-guard.app`。后续用 `brew upgrade --cask lonelygo/mi-guard/mi-guard-app` 更新。
- **GitHub Release**。下载 `mi-guard-app-<版本>-darwin-arm64.zip`，双击解压，把 `mi-guard.app` 拖入「应用程序」。同页的 `.zip.sha256` 可用于校验下载。[下载 macOS App](https://github.com/lonelygo/mi-guard/releases/latest)

当前 App 使用临时签名（ad hoc）。首次打开时若 macOS 提示无法验证开发者，可先核对发布页的 SHA-256，再按 Apple 的说明在「隐私与安全性」中确认打开。[Apple 的首次打开说明](https://support.apple.com/zh-cn/102445)

用 `mihomo-guard -v` 或 `--version` 查看版本，用 `mihomo-guard -h` 或 `--help` 查看命令列表。运行 `mihomo-guard bench --help` 可查看测速参数。

喜欢短命令可以在自己的 `~/.zshrc` 中加入 `alias mig=mihomo-guard`，打开新终端后即可使用 `mig bench --help`。macOS 的 `/usr/bin/mig` 是 Mach Interface Generator，启用别名后仍可用这个完整路径调用它。

也可以从发布页下载 Apple Silicon 的 `.tar.gz` 和 `SHA256SUMS`，在下载目录运行 `shasum -a 256 -c SHA256SUMS`。解包后保留目录结构，运行包内的 `bin/mihomo-guard` 即可找到配套助手。[下载发布包](https://github.com/lonelygo/mi-guard/releases/latest)

## 配置 guard 和接入 Mihomo

| 文件 | 用法 |
| --- | --- |
| `~/.config/mihomo-guard/mihomo-guard.yaml` | 你实际编辑的 guard 配置。首次用 `mihomo-guard init` 创建，已有文件会保留。Homebrew 登录服务读取此路径，命令行可用 `-c /path/to/guard.yaml` 指定其他文件。 |
| [share/mi-guard/mihomo-guard-default.yaml](share/mi-guard/mihomo-guard-default.yaml) | 当前版本的完整默认值、单位、字段说明和额外组示例。内容与该版本 `init` 生成的文件逐字节相同。升级后可用它对照自己的配置。 |
| [share/mi-guard/mihomo-overlay.yaml](share/mi-guard/mihomo-overlay.yaml) | Mihomo 的接线示例。将其中的条目手动并入生效的 Mihomo 配置，再重新加载。 |

从 v0.1.1 起，源码仓库和解压后的发布包都在顶层的 `share/mi-guard/` 提供这两份 YAML。`make install` 默认将它们复制到 `~/.local/share/mi-guard/`。Homebrew 用户可以用以下命令查看。

```sh
less "$(brew --prefix mi-guard)/share/mi-guard/mihomo-guard-default.yaml"
cat  "$(brew --prefix mi-guard)/share/mi-guard/mihomo-overlay.yaml"
```

初次 `init` 后，将 `mihomo.config_path` 改为正在使用的 Mihomo 主配置路径，按实际组名填写 `groups`。使用 `bench --source` 时，还需将 `mihomo.stable_binary` 指向可执行的 Mihomo 内核。在线守护连接 `mihomo.controller` 指定的现有内核。文件路径支持 `~/`，相对路径以 guard 配置所在目录为基准。

### 从 v1.1.0 开始，以普通选择组为主

每个 `mode: selector` 对应一个可写的 Mihomo `type: select`。按控制器中的完整名称填写，保留旗帜、空格和前缀。普通组独立心跳、快筛、整组测速和恢复，不需要配置 WireGuard 或 WARP。下面的第一组额外联动一个链式前置，第二组单独运行。

```yaml
selection:
  manual_bandwidth_pct: 50
  manual_latency_pct: 150
  sync_direct_on_warp_switch: false
  follow_groups: {}

groups:
  - name: direct-group-1
    mode: selector
    follow_group: primary-group-1
    exclude_regex: '^(trial-|maintenance-)'
  - name: direct-group-2
    mode: selector
```

- `follow_group` 选填。主组确认换线后才尝试将联动组切到同名直接成员。目标缺失、只读、没有同名节点、已被人改动或验证失败时，保留已成功的主组结果，并在决策中记录联动结果。不会反向跟随，启动、保持原节点和单纯观察到外部手选也不会强行对齐。
- `exclude_regex` 使用 Go 正则匹配完整节点名字符串，精确匹配可加 `^` 和 `$`。匹配项继续接受完整扫描、手测、出口观测和长连接测试，标记为「仅探测」。它们不能成为自动恢复、`bench --apply` 或地图内指定换线的目标，也不贡献新的选线延迟基准。全部排除时继续观测并保留当前选择。
- 如果旧版自动选中的节点被新规则排除，下次快筛或完整扫描后会复测并寻找合格替代，不要求替代节点比被排除者更快。外部手选仍按手选容差处理。单纯载入 YAML 不会写入生产选择器。

**从链式优先配置迁移**时，先同时升级 CLI 与 App。备份旧 YAML，将 `groups` 改为实际主组列表，在 `selection.google_country` 里只保留需要独立管理的主组，并清掉旧方向的 `follow_groups` 和 `direct`。无需联动可省略 `follow_group`。旧配置仍可继续使用原来的 `mode: chain`，升级不会自动重写配置或改变其方向。回退二进制前先恢复相应的旧 YAML。

在 **Mihomo 主配置**中，把接线示例的策略组和监听器分别加入现有的 `proxy-groups`、`listeners` 列表，并将 `proxy-providers-1` / `proxy-providers-2` 改为实际的 provider 名称。若主配置由订阅工具生成，请把这些条目维护在工具的持久覆写配置里。默认测速监听为 `127.0.0.1:17987`，测速组 `mi-guard-bench` 专供该监听器使用。

仅使用普通选择组时可以跳过链式监听。可选示例中的 `127.0.0.1:7898` 绑定链节点 `dialer-proxy-1`，用于检查这条链的最终出口。旧版域名检查使用成对的 `geo_proxy` 和 `expected_geo`，两者留空可关闭域名检查。需要按明确国家代码选线时，启用下面的 Google 条款地区校验。

从 v0.1.1 升级时，可以直接沿用已初始化的配置。手写精简配置如果曾省略路径或组名，请把实际值补入文件。

```sh
mihomo-guard validate  # 离线检查配置、组名和隔离监听，不请求控制器
mihomo-guard status
mihomo-guard check
```

`check` 核对生效的监听和链路，按主组显示当前节点、实测可用数和仅探测数、HTTP 延迟和最近带宽。可用数和延迟来自本次轻量 HTTP 探测，组间重叠节点只探测一次。带宽来自同一节点、供应商和路径的下载样本，附测量时间距今多久。运行 `check` 无需重新下载。

选用时长从 guard 确认换线或首次观察到该节点时算起，同组也会显示有记录以来选用最久的节点。外部手动换线会在下次观察时被发现。选线记录写在 `history.file` 同目录的 `<文件名>.selections.json`，可跨重启和账期使用。`status` 显示当前选择和账期用量，`status --probe` 还会探测实际链路和已配置的出口地区。

地区监听报 `connection refused` 时，先看 **Mihomo 内核启动或重载时的日志**。YAML 中存在 `listeners` 条目，只说明配置声明了这个端口。如果日志显示 `bind: address already in use`，说明当时端口已被占用，Mihomo 创建监听失败。解决占用后重新加载配置，再运行 `mihomo-guard check`。如果改用空闲端口，同时更新 Mihomo 的 `listeners[].port` 和对应 guard 组的 `geo_proxy`。

`GET /connections` 超时表示 guard 在本轮时限内未能通过控制器的连接表确认测速路径，相关时限由 `speedtest.timeout` 设置。`bench` 表格中的 `204 probe: HTTP 504` 表示节点健康检查超时，该节点本轮跳过下载。

### 分开管理 Stable 和普通组（v1.2.0）

适合长连接的节点和带宽最高的节点可以分组管理。先在 Mihomo 里增加两个 `type: select` 的 Stable 组，使用同地区的订阅成员。把需要共用出口的登录、API 和关联服务指向同一个 Stable 组。其他业务仍可用普通组。确认四个组都已加载，且候选是各自组和 `mi-guard-bench` 的直接成员。guard 不会修改分流规则或替你切换上层业务组。

下面是一份 guard 配置片段。把这些字段合并到相应的 YAML 区段，组名以当前内核为准。示例中的 `trial-` 和 `maintenance-` 是示意前缀，请按静默长连接测试结果替换或留空。

```yaml
selection:
  near_best_pct: 20
  ip_affinity_max_age: 30m
  google_country:
    '🇺🇲 US-Stable': US
    '🇸🇬 SG-Stable': SG
    '🇺🇲 美国节点': US
    '🇸🇬 狮城节点': SG

groups:
  - name: '🇺🇲 US-Stable'
    mode: selector
    ip_affinity: current
    exclude_regex: '^(trial-|maintenance-)'
  - name: '🇸🇬 SG-Stable'
    mode: selector
    ip_affinity: current
    exclude_regex: '^trial-'
  - name: '🇺🇲 美国节点'
    mode: selector
    ip_affinity: '🇺🇲 US-Stable'
  - name: '🇸🇬 狮城节点'
    mode: selector
    ip_affinity: '🇸🇬 SG-Stable'

long_connection:
  interval: 12h
  groups: ['🇺🇲 US-Stable', '🇸🇬 SG-Stable']
```

**出口 IP 亲和**只在已有选线流程内调整验证顺序，不主动触发换线。`ip_affinity` 省略或留空时保持原行为。`current` 以本组当前节点的近期公网 IP 为准，填另一个独立直出主组的全名时只读取它的当前选择，不做联动。两个组都启用 Google 地区校验时，要求预期地区相同。链式组不能用前置 IP 代替最终出口。

- 候选仍须通过原有排除、带宽、延迟和线路校验。按默认 `near_best_pct: 20`，最快 100 Mbps 时，80 Mbps 的同 IP 候选可优先，79 Mbps 的候选不享受优先。多个同 IP 候选之间保留原排序。手选容差、暂停、固定和明确指定节点的操作继续生效。
- 只比较规范化后的完整公网 IP。相同国家、Cloudflare 接入点或 IPv6 前缀均不足以证明同一 IP。`selection.ip_affinity_max_age` 默认 30 分钟，可设 1 秒至 24 小时。普通决策可通过隔离测速组按需补查 Trace，查找参考及候选地址合计最多 8 秒。断线或地区恢复时只用已有的近期观测来排列候选。提交前复核同 IP 候选及参照组，地区验证、隔离路径检查和并发变更保护仍然独立生效。
- 同档缺少可靠的同 IP 候选时，按原顺序验证，必要时可以换 IP。地区不符或无法确认的候选仍然禁选。亲和不保证所有应用连接共用 IP，也不保证已有连接在换线后继续存活。不会按应用进程是否常驻来冻结选线。
- 两组候选重合时，可以用 `long_connection.groups` 只对 Stable 组安排定时静默测试。它不改变手动测试、各组心跳、带宽或地区巡检的范围。监测页按配置显示定时任务。

在 App 的「线路选用 → 策略组状态」展开组名，可查看参考组和有效期。决策保留原始排名，并注明同 IP 优先或无法确认的原因。CLI 与 App 都升级后再启用以上字段。旧配置不需要迁移，回退程序前先恢复旧配置。

### 增加链或只管理一个手动选择组

在 guard 的现有 `groups:` 列表追加条目，名称使用 Mihomo 中的完整名称。下面的第三个条目管理链式前置，最后一个条目只切换指定的 `type: select` 组。候选节点需要同时属于该组和专用测速组。

```yaml
  - name: primary-group-3
    mode: chain
    chain: dialer-proxy-3
  - name: optional-selector-group
    mode: selector
```

`groups` 按整个列表替换默认值。希望继续管理两个默认示例时保留原有两项。v0.1.0 配置省略 `mode` 时仍按 `chain` 处理。若只管理一个普通组，保留对应的 `mode: selector` 条目即可。新增的普通组可以先用 `mihomo-guard bench -g optional-selector-group` 只看测速结果，再用同一命令加 `--apply` 应用选择。

### 美国和新加坡的 Google 条款地区校验

从 v0.7.5 起，可在 **guard 配置**中按选择器完整名称启用。默认 `google_country: {}`，保留旧配置的行为。先升级 CLI 和 App，再将下列键合并到已有配置段中，每个顶层键只保留一份。示例沿用上文的组名，实际名称须包含原有的 emoji、空格和标点。

```yaml
selection:
  google_country:
    direct-group-1: US
    direct-group-2: SG
schedule:
  google_interval: 30m
  google_retry_interval: 1m
notifications:
  region: true
```

可以只列出要保护的组。名称须来自 `groups[].name` 或该组有效的 `direct` / `follow_groups` 映射。旧配置中配置了地区保护的映射直出组会独立巡检、选线和恢复，不再随前置换线，也无须在 `groups` 重复声明。不会改写上层应用分流。用 `mihomo-guard status` 核对每组的目标国家，运行 `mihomo-guard check` 检查接线，再重启守护服务。回退旧版前移除新增键或恢复升级前的配置。

| 情况 | 守护进程的处理 |
| --- | --- |
| 选线或 `bench --apply` | 先按测速、延迟及原有规则排序。按顺序在隔离测速组核实物理节点，只有明确匹配 US 或 SG 才允许写入。落选节点不会被临时切入生产组。 |
| 在用节点地区异常 | 启动和换线后即检查，正常每 30 分钟检查。首次不符默认 1 分钟后复核。连续两次明确不符后，即使心跳成功、带宽正常，也会在冷静期结束后主动寻找同组合格节点。 |
| 寻找替代节点 | 优先复用同一提供商、路径与测法的近期成功记录，默认最长 36 小时。缺记录时补轻量测速。硬断网恢复沿用可靠性排序，也须有成功测速和新的地区校验。 |
| 所有候选都不合格 | 保持原选择，按实际结果分别统计地区不符和无法确认，通知关联当次决策。持续异常时默认以 1、5、15 分钟间隔逐步延长复查，恢复后回到常规周期。同一故障跨重启去重。 |
| 超时、页面变更、路径无法核实 | 结果记为未确认，不能凭此选中候选，也不会单凭查询失败把在用节点判为错区。限流或额度不足时暂停快速重试。 |

写入前会复核成员、当前选择、提供商及校验时间，结果最长有效 30 秒。切换后验证实际链路并回读选择，失败时仅回滚仍由本次操作持有的更改。守护进程完整扫描和快筛可在同一轮内复用同一物理节点的下载结果，切换许可独立取得。只读 `bench` 仍可测量任意可测节点。地图里手动指定节点只校验该节点，失败时保留原选择。

**WARP 前置与最终出口分开检查。** 前置资格来自物理节点直出。当前整条链通过绑定链节点的固定回环监听单独观测。最终出口连续异常会单独通知，并提前检查同地区已纳管的直出组。只有一条生产隧道时，无法在切换前证明其他前置经过 WARP 的最终地区。守护进程不会为试探最终地区轮换生产隧道。

国家依据是匿名请求 [Google 英文服务条款](https://policies.google.com/terms?hl=en) 读到的国家版本。受保护组不会使用 `.google.com`、Cloudflare Trace 或 `strict_geo: false` 作为放行条件。条款地区不代表 Gemini 或其他产品的账号与服务资格。查询使用账期额度，具体计费见下文。在用结果、复查请求和告警去重状态保存在 `<history.file>.regions.json`，无需另启服务。

## 手动测速

```sh
# 只测第二组候选，打印实际下载 Mbps、HTTP 探测延迟、失败次数及计费字节
mihomo-guard bench -g direct-group-2

# 临时测试任意已加载策略组；或按生效节点名、名字正则选择
mihomo-guard bench -g '日本节点'
mihomo-guard bench --node '控制器中显示的完整节点名'
mihomo-guard bench --filter '日本|Japan|JP'
# 两流，每流最多 4 MiB，每节点最多 8 MiB
mihomo-guard bench --filter 'JP' --streams 2 --bytes-per-stream 4194304
# 限定每节点合计 4 MiB，四条流各分到 1 MiB
mihomo-guard bench --filter 'JP' --streams 4 --bytes 4194304

# 临时读取一个未加载到在线内核的 provider 文件或订阅 URL
mihomo-guard bench --source path_to_your_provider.yaml -f 'JP|SG'
mihomo-guard bench --source 'https://example.org/subscription' --filter 'US'

# 用链名测试并切换前置组，终端会给出前置和随动组各自的结果
mihomo-guard bench -g dialer-proxy-1 --apply

# 临时测试普通策略组；唯一匹配即可省略 emoji 或只输入部分名称
mihomo-guard bench -g '日本' --apply
```

无参数的 `bench` 测 `groups` 中的所有纳管组。`-g` 优先匹配完整名称，其次匹配唯一的名称子串，英文字母忽略大小写。多个组或链命中时，命令会列出候选并在下载前退出。`--node` 仍按完整节点名匹配，`--filter` 仍使用正则表达式。

指定链名会测速该链的前置组。对普通组使用 `--apply` 无需先把它加入 daemon 的 `groups`。手动选择组只切换到它可以直接选择的合格成员。自动组也会出测速结果，并提示跳过切换。主组实际换线后，guard 才尝试让已配置的联动组选中同一节点。测速表保留所有原始结果。终端另列各组的历史延迟均值、本轮门槛和剔除的节点，`--apply` 再打印切换、保持或跳过的结果。

在交互终端中，`bench` 在同一屏更新进度、当前节点、用时和预计剩余时间。每测完一个节点就按下载速度更新排名，窗口变窄时优先显示节点名和速度。测速结束后，终端保留完整排名、失败原因和被截短的节点全名。`--apply` 的实际选线结果单独列在表后。设置 `NO_COLOR=1` 可关闭颜色。

重定向或使用管道时，进度写入标准错误，标准输出保留原有的纯文本结果列。`Mbps` 为每秒百万比特，`MiB/s` 为每秒 1,048,576 字节，HTTP 延迟来自 204 探测。「失败/尝试」（纯文本中的 `FAIL/TRY`）统计本轮应用层探测和下载的失败次数与尝试次数。

手动 `bench` 默认逐个节点测速，每个节点并发 **4 流 × 每流 4 MiB**，每节点最多 16 MiB，8 个节点一轮最多 128 MiB 下载响应体。每个节点开始时预留整份额度，余额不足即停止。正常结束或取消后按实际读取的响应体字节结算。四流的总吞吐量用所有流的实际字节总和除以同一段经过时间计算。

可用 `speedtest.bench_streams`（1～8）和 `speedtest.bench_bytes_per_stream` 修改手动默认值。`--bytes` 保留每节点总上限的含义，与 `--bytes-per-stream` 互斥。升级后，旧配置中的 `streams_per_node: 1` 自动使用新的手动默认值。旧值 2～8 在未填写 `bench_streams` 时沿用为手动并发数。原有 `sweep_bytes` 继续控制 daemon 完整扫描。希望手测也用单流时可写 `bench_streams: 1`，或临时加 `--streams 1`。

在线模式只测专用测速组可达的物理节点。每条下载连接在发出请求前都会核对实际 selector 和节点，测完会恢复测速组原选择。与其他测速工具比较时，请对齐节点、下载地址、并发数、每节点总额度和超时。guard 默认从 Cloudflare 下载。clash-speedtest v1.8.8 默认从 Google 下载，每节点 4 流、目标 50 MiB。它在界面上显示的 `MB/s` 按 1024 进制换算，可对照这里的 `MiB/s` 列。[clash-speedtest 默认参数](https://github.com/faceair/clash-speedtest/blob/v1.8.8/main.go#L32-L38) · [上游速度单位](https://github.com/faceair/clash-speedtest/blob/v1.8.8/speedtester/speedtester.go#L420-L431)

`--source` 接受带顶层 `proxies` 列表的 Mihomo YAML，可重复使用。它用配置中 `stable_binary` 指定的 Mihomo 启动临时核心。临时核心关闭 TUN，通过临时回环监听和独立 selector 串行测速，退出后回收进程和临时文件。独立模式会核对启动后的版本，默认要求正式版。需要试验 alpha 时可显式设置 `mihomo.allow_prerelease: true`。两个模式共享同一个 guard 配置的账期预算。若系统级 TUN 接管其他进程流量，使用独立实例测试前应确认该核心进程到机场服务器的连接直出，或采用在线测速组。

## 自动选线

| 设置 | 默认值 | 行为 |
| --- | --- | --- |
| 心跳 | 每 30 秒，3 秒超时 | 连续两次失败后轻量验证历史备选，恢复优先 |
| 全组下载 | 每 12 小时，每节点 4 MiB | 逐个扫描配置的主组，同轮相同物理节点共用可比结果 |
| 在用节点快筛 | 每 2 小时，每节点 1 MiB | 可设 `active_interval: 0s` 关闭 |
| 降速准备 | `severe_drop_pct: 20` | 当前带宽 ≤ 正常样本中位数 × 0.8 后进入复测 |
| 延迟筛选 | `latency_outlier_factor: 1.5` | 本轮 HTTP 204 延迟高于组历史均值的 1.5 倍时剔除。0 关闭，启用时至少为 1 |
| 复测 | 默认间隔 1 分钟，累计 2 次，单次最多 8 MiB | 守护进程确认在用节点持续降速，且有更快又通过延迟筛选的备选时才切换 |
| 选优容差 | `near_best_pct: 20` | 以通过延迟筛选的最快节点为基准，达到其带宽的 80% 即进入优先档 |
| 手选容差 | 带宽 ≥ 50%，延迟 ≤ 150% | 相对同一个合格替代节点，两项在边界上仍保留手选 |
| 历史和预算 | 每节点 50 次，20 GiB/账期 | 默认不允许超额。带宽测速、长连接测试和 Google 地区查询共用账本 |

例如当前节点的正常水平为 8 MB/s，降到 6.4 MB/s 就开始准备。若当初选中的节点为当时最快速度的 80%，再下降 20% 相当于那次最快速度的 64%。这个乘积只用来理解两个阈值，实际判断分别使用当前节点的历史基准和本轮各候选的新测量。

延迟基准取该组最近 20 轮有有效 HTTP 204 读数的测速，每次有效探测权重相同。若组均值为 300 ms，默认上限就是 450 ms。450 ms 仍可入选，451 ms 会被剔除。守护进程完整扫描和对实际策略组执行的 `bench` 都会积累基准，包括不带 `--apply` 的测速。链名归入其前置组。只用 `--filter` 或 `--source` 做跨组测速时，结果保留在节点历史中。手动和守护测速使用相同的 204 地址和超时时可共用延迟历史，带宽历史仍按测法区分。

本轮一开始即固定延迟门槛，随后的复测也沿用这个值。首次测速或历史均为 0 ms 时先按带宽选优。已建立门槛时，缺少有效延迟的候选也会跳过。全组均未通过时保持原节点。超限的有效读数，以及 204 成功但后续下载失败的读数，都会进入以后各轮的均值。心跳、单节点快筛和降速复测不计入组均值。自动选中的节点仍以带宽为主要依据。手选节点另有下述容差规则。链路硬故障仍按实时可用性恢复。

带宽探测分别统计一次 204 和一次有界下载，响应体中断会记录失败。冷启动缺少历史时，可以在组上设置绝对下限 `min_mbps`。该下限使用本次实测的 Mbps，daemon 取单流速度，手动 `--apply` 取所选流数的合计速度。连续下载失败也会触发确认。连续两次链路硬故障可以越过性能冷静期。

同档候选比较应用层探测失败比例和历史低分位带宽，平手时优先留用原节点。手动 `bench --apply` 使用本轮实测，并只参考相同节点、provider、路径、流数、请求额度、探测地址和超时的手测历史。第一次四流测试可直接选线。daemon 的降速基准来自它自己的单流扫描和复测。两种模式共用每个 provider 和节点的历史窗口，默认保留最近 50 条。升级后，守护进程写账本时会清理缺少流数、请求量或测速目标的旧测速样本。已消耗的测速额度和线路选用记录单独保留。

daemon 的完整扫描、快筛和复测固定单流。以完整扫描为例，16 个节点每个读满 4 MiB，每天两轮，30 天共 3.75 GiB 下载响应体。手动命令与 daemon 共用同一账期预算，协议开销和机场计费倍率另计。guard 互斥访问测速组、原子更新 JSON，进程异常退出时预留字节暂按已用处理。

未启用 `google_country` 的组继续沿用原有策略。前置切换后验证相应的 `dialer-proxy` 链，可选用旧版出口域名校验。已配置随动的普通组在主组验证成功后尽力同步，失败只影响该随动组。守护进程会接纳手动选线，并在换线前重新读取当前选择。

### 手选、固定与暂停

守护进程将已记录选择和当前选择比对，检测到非自身执行的变更时按手选处理。在 App 地图明确指定的节点也会标记为手选。首次观察没有足够信息判断来源。同名重复选择、两次观察之间切走又切回等操作无法从内核快照识别。使用 `control` 可以表达明确意图。

假设最优合格替代节点测得 100 Mbps、100 ms，默认保留带宽至少 50 Mbps、延迟至多 150 ms 的手选节点。两项比较使用同一替代节点。缺少有效延迟时不会仅凭这一项切换。带宽低于下限、连续心跳失败和已启用的地区异常恢复仍分别生效。快筛可用近期样本触发复测，提交前会重新确认当前选择。超出手选容差仍须复测、通过冷静期和正常的候选资格检查。

展开「线路选用 → 策略组状态」中的主组，打开「自动选线」。也可在终端操作。

```sh
mihomo-guard control -g '主组全名' --mode pin --for 1h
mihomo-guard control -g '主组全名' --mode pin --for 15m --allow-hard-failure
mihomo-guard control -g '主组全名' --mode pause
mihomo-guard control -g '主组全名' --mode resume
```

固定锁定当前节点，时长 1 秒至 24 小时。可用 `--expected '节点全名'` 避免固定已变化的选择。默认连硬断线也不会自动换线，`--allow-hard-failure` 只允许连续心跳失败后的恢复。观测到新的手选会解除原节点的固定。暂停对整个组持续生效，直到恢复。两种方式都继续监测，不阻止操作者主动换线。控制状态位于 `<history.file>.controls.json`，跨重启保留，按配置中账本路径共享。

### 长连接和应用异常

普通心跳和下载完成得很快，无法说明同一条连接能否熬过长时间没有应用数据的阶段。在「出口记分板」选择要测的主组，点右上角「长连接测试」。手测完成后会打开「长连接」页并显示这次的结果。查看已保存的结果直接选「长连接」页，不会发起新的测试。长连接和应用异常默认均关闭定时采集。

1. 先跑「静默 75 秒」，再按需跑「保活对照」。前者用于复查长时间等待时的断开，后者用周期 PING 检查有控制帧往来时能否存活。两列独立显示测试时间。若静默约 50 秒断开而保活通过，只能说明这次两种条件的结果不同，不能据此认定某个应用有保活机制或某台服务器的超时配置。
2. 「本轮」「上一轮」分别取两种模式最近两次有轮次编号的测试。摘要只统计标明的那一轮，次数以单个节点和目标的组合为单位。点开节点可对比目标、实际等待时长、协议及接入 IP。接入地址来自测试连接本身，地区由本机离线数据查询。出口地址只引用事前 30 分钟内同组同节点的 Trace，附独立时间。缺少观测时不推断出口。IPv4 和 IPv6 分开统计。
3. 「时段汇总」按顶部的 24 小时、7 天、30 天或 90 天统计，并保留各目标最近的结果。v1.3 及以前的记录没有轮次编号，仍可查阅，不能拼成完整的通过轮次。「当前静默状态」独立使用最多 93 天记录，不随统计周期改变。
4. 「配置排除 · 仅探测」来自该组的 `exclude_regex`，和实测状态分开显示。若要复核 Stable 的排除项，请在对应 Stable 主组中测试。同名节点在普通直出和 Stable 中独立计算。点恢复通知或通知记录里的「在长连接中复核节点」，可打开相应组的当前节点详情。

```yaml
long_connection:
  groups: []              # 留空覆盖全部主组，指定组名列表仅限制定时任务
  interval: 0s            # 可设 12h。首次开启且没有上次记录时会安排一次探测
  idle: 75s
  timeout: 8s
  ping_interval: 0s       # 设为 20s 可作保活对照
  targets: [https://cloudflare-dns.com, https://chatgpt.com]  # 双目标示例，沿用你自己的配置
notifications:
  enabled: true
  stability_recovery: true # 默认打开此类提醒，受通知总开关控制
app_watch:
  enabled: false
  log_path: ~/Library/Logs/Antigravity/language_server.log
```

```sh
mihomo-guard stability --days 7
mihomo-guard stability --probe -g '主组全名' --ping-interval 0s
mihomo-guard stability --probe -g '主组全名' --node '节点全名' --ping-interval 20s
```

每次测试通过专用测速组建立连接并核实路径，随后恢复测速组，释放互斥锁。同一连接完成 TLS 1.3、HTTP/2 协商和起止 PING 确认，期间按选项静默或周期发送 PING。不会提交账号、应用请求或对话内容。每条连接预留 128 KiB，按隧道内实际双向字节结算，包含 TLS 数据。最多 8 条连接同时等待。目标须为不含认证、路径和参数的 HTTPS 源站。协议不支持、超时和探测额度耗尽等情况单列为未判定。

**恢复复核**只适用于配置为仅探测、曾在静默阶段实测断开的节点。静默时长至少 75 秒，至少两个不同目标，每轮同一节点的全部配置目标均通过，连续三轮才提示。两个目标即 6/6。手测和定时任务均可计入，保活及应用错误单独记录。缺目标、超时、测试参数不一致、轮次重叠或已知出口 IP 变化均会中断连续计数。缺少 Trace 时只作节点级判断。没有断开记录的节点可以显示连续通过，不发送恢复提醒。

同一节点同一次断开恢复后只提醒一次，重启保留去重记录。再次实测断开后重新计算。提醒不会修改 YAML、解除排除或触发换线。保留原有目标和定时间隔即可继续观察。单目标或不足 75 秒的测试仍可查看，不触发恢复提醒。升级 CLI 后请重启守护进程，App 也需同步升级。`stability --probe` 默认仍返回事件数组，`--report` 供 App 读取本轮明细和未完成提示。

启用 `app_watch` 后，守护进程只读本机启动后新增的 Antigravity 生成日志，每 5 秒观察一次内核活跃连接。相同重试组聚合为一次事件，并单列失败尝试数。只有在时间窗口内能持续确认同一路径时才归属主组和节点。跨节点、并发歧义和缺少采样记为全局未归属。不保存日志正文、请求标识或原始连接表。缺少成功请求总数，无法由这些事件推导请求失败率。

长连接和应用异常只作诊断，不改变权重或触发换线。事件时间之前 30 分钟内同组同节点的直出 Trace IP 可作为参考，并保留 Trace 时间。该地址未必是单次应用请求的实际出口。重复出现相近的断开时长值得排查，但客户端观测无法证明哪一端或哪个配置项关闭了连接。记录与记分板共享本机 SQLite 的 93 天保留窗口。

## 账期额度

在 guard YAML 现有的 `speedtest` 段设置这两项。额度单位是字节，20 GiB 等于 21,474,836,480 字节。

```yaml
speedtest:
  monthly_bytes: 21474836480
  allow_over_budget: false
```

- `monthly_bytes` 必须为正整数。v0.7.7 起，新建配置和省略该项的配置默认使用 20 GiB。旧配置显式填写的 6 GiB 会保留。修改额度不会重置账期、已用量或待结算预留。
- `allow_over_budget: false` 是默认行为。预留不足时暂停对应的测速或 Google 地区查询。心跳仍会执行。一次 Google 查询需先预留 1 MiB 加 1 字节，因此余额大于零时也可能提示额度不足。
- 设为 `true` 后，允许超出账期额度继续执行。单次下载上限、超时、地区校验和记账规则保持不变。账本不可读时仍会停止相关操作。改回 `false` 后按当前累计用量判断，已超额时可提高额度或等待下一个账期。

使用同一账本的后台巡检、手动 `bench`、`--source` 和 App 都遵循各自加载的 guard YAML。建议统一使用同一份配置。Homebrew 用户更新 CLI 和 App 后再添加新开关，旧版无法识别该字段。修改后运行 `brew services restart lonelygo/mi-guard/mi-guard`，并在 App「概览」刷新查看剩余或超出额度。上次全扫时间记录任务发起时间，额度不足也会留下记录。

## macOS App

从 Finder 的「应用程序」打开 `mi-guard.app`。沿用 formula 随附的 App 时，可运行 `open "$(brew --prefix mi-guard)/libexec/mi-guard.app"`。在「mi-guard → 设置…」（⌘,）可以选择 guard YAML 和外观。默认「跟随系统」在浅色模式使用 macOS 原生配色，深色模式使用 Dracula。选择「Dracula」可固定深色。窗口和地图海洋底色为 `#282A36`，侧栏选中行使用 `#44475A`。选择「原生」可沿用 macOS 自身的浅色和深色外观。[Dracula 官方色板](https://draculatheme.com/contribute)

- **概览**先显示纳管线路、最近观测到的节点和选用跨度，然后是账期测速额度、最近扫描、监测状态和节点带宽趋势。
- **节点分析**按节点和测法查看吞吐量、HTTP 204 延迟及单次结果。点击或拖动图上的测量点可查看数值。节点和测法的整行都可点击。手动四流与守护单流各自绘图，「测速明细」可展开查看逐条结果。
- **线路选用**首先显示各组的节点和观测跨度。「近期决策」和「候选证据」默认折叠。展开后可查看本次使用的组延迟均值与上限、候选剔除原因、带宽采样时间及实际验证顺序。链路故障恢复按顺序验证候选，沿用历史带宽，记录在线验证的结果。旧决策没有逐节点验证原因的会标明。
- **出口记分板**按节点和公网 IP 对照 Google 地区、Cloudflare Trace、心跳、长连接、应用异常与测速记录。「换线」可核对切换节点后出口有没有变化。普通直出组支持手动勾选并复制 Nikki 节点名单。
- **飞行地图**使用随 App 离线提供的 Natural Earth 矢量底图，以东经 150° 居中。东亚到北美的航线完整穿过太平洋。默认显示直连、普通策略组和链式代理，可在「关注线路」筛选本次出现的组或节点。地图和连接列表随选择联动。[Natural Earth 地图数据](https://www.naturalearthdata.com/about/terms-of-use/)
- **通知记录**保存最近 200 条扫描、地区、换线和出口 IP 变更通知。点击 IP 变更横幅打开对应的地图记录，点击其他系统横幅会在 App 内展开该条原文。带有关联决策的通知可以继续打开当次选线详情。升级时，仍在通知中心的旧消息也可导入。

「线路选用 → 策略组状态」会分别显示已启用巡检的直出、前置和最终出口结果。展开一组可看观测时间，展开「候选证据」可看各节点的地区、跳过原因和验证顺序。点「查询当前出口」可查看公网 IPv4 或 IPv6、Trace 地区及 Google 条款地区。普通组查询在用节点的直出，WARP 组查询整条链的最终出口。两个请求分别核实实际线路。IP、接入机房和 Trace 地区来自默认的 Cloudflare Trace，Google 只提供条款地区。

两个来源分别记录观测时间。读到的地区不同会标出差异。Google 限流、超时、页面格式变化或额度不足时，显示「无法确认」及原因。Google 查询按读取的响应体字节结算到测速账期，压缩响应按压缩体积计。单次预留 1 MiB，另加 1 字节用于检测超限，未用额度在请求结束时退回。守护进程会随已启用的地区检查更新 Trace 记录。同一路线刷新到新 IP 后，需要重新查询 Google 才会在该 IP 下显示其地区。展开「出口检查」还可以单独查询普通组备用节点的 Trace IP。

链式组提示需要专属监听时，在 Mihomo 的持久覆写中加入一条仅绑定回环的监听。将下例的 `proxy` 改为链节点全名，并选择空闲端口。Mihomo 重新加载后即可查询，手动查 IP 可以独立于守护进程的 `expected_geo` 地区检查使用。

```yaml
listeners:
  - { name: egress-sg, type: mixed, listen: 127.0.0.1, port: 17989, proxy: "SG-WARP" }
```

实时地图在前台约每秒从本机 Mihomo 的 HTTP `/connections` 读取活跃连接，按两次读数的实际间隔计算速率。线宽随上下行合计速率变化，上传光点沿线路前进，下载光点反向移动，各自的速度跟随对应方向的速率。静默线路变淡，查看历史、窗口转为非活动或系统开启「减少动态效果」时显示静态飞线。[Mihomo 连接接口](https://github.com/MetaCubeX/mihomo/blob/v1.19.34/hub/route/connections.go)

把指针移到航段或地区落点上即可查看线路，点击可固定详情，按 Esc 收起。「线路排行」也支持悬停和上下方向键。详情显示匹配的规则、实时上下行、活跃连接数和累计流量，按当前合计速率列出最多三个目标。同一网站有多条连接时，还会显示最快一条连接的协议和速率。

实时视图的「仅看 MATCH」逐条筛选命中兜底规则的业务连接，以琥珀色虚线显示。线路、目标、连接数和速率跟随筛选。「匹配连接累计」合计当前匹配连接自建立以来的字节，连接关闭后会移出统计。固定线路后，点目标可选择策略并复制一条 YAML 规则。域名默认精确匹配，扩大匹配范围时由离线公共后缀表确定可注册域。IP 仅匹配单个地址。[Public Suffix List](https://publicsuffix.org/list/)

在「今天」「本周」「本月」中，底图按目标地区的观测流量着色。点击「目标地区流量」可查看各地区及未知地区的字节数。固定线路可查纳管组当前前置的同测法单流测速参考，以及所选时段内保留的真实决策。历史航线缺少足以识别组的字段时，由你选择要对照的组。自动切换、手动切换和保持分别显示。

**从地图测速和换线。** 在「实时」中点击线路固定详情，打开线路操作。经过多个策略组时，先选择要操作的组。预览会显示当前成员、候选数、测速流量上限、账期剩余额度和配置的随动组。

- 轻量测速只测所选节点，使用 1 流及配置的 `speedtest.quick_bytes`。整组测速使用手动 `bench` 的配置，默认每节点 4 流、每流最多 4 MiB。执行后可查看进度、取消或阅读各节点的延迟和下载结果。两种测速都通过专用测速组下载，按实际读取的字节结算。
- 在手动选择组中，选好节点后预览「当前成员 → 目标成员」，再确认切换。已配置的链式代理会验证前置和链路，主组实际切换后才尝试随动。结果按组显示。自动策略组可测速。预览后若组状态或配置发生变化，请刷新后重新选择。

在地图上双指捏合可围绕指针缩放至 5 倍，放大后用双指滚动平移。「回到全图」恢复初始视野。同一地区兼有起点、接入、出口或目标等角色时，可点地区徽标查看顺序，展开的位置仅用于辨认角色。静默线路使用细虚线，地区从静默转为有传输时会出现一次短波纹。

指向「内核在线」可看最近采样时间。实时读取停滞约 5 至 6 秒后，面板直接显示距上次采样多久，速率显示为「—」。已采到连续两帧、字节数相同的连接则显示真实的零速率。

在「飞行地图 → 实时」按 **⌘F** 搜索。例如输入 `apple` 查看相关连接，输入 `RuleSet: cn_ip` 查看命中该规则集的流量，输入节点名查看经过它的线路。普通搜索忽略大小写，点号按字面匹配。打开「正则」后可用 `chatgpt|openai` 同时查找两组关键字。搜索可以叠加「关注线路」和「仅看 MATCH」。航线、排行、速率和连接明细都按匹配的连接计算。清空搜索即可恢复当前范围的全部连接。

输入关键词会展开连接列表，点一行可在地图上固定对应链路。每行显示目标、协议、内核提供的进程名、命中规则、实际策略链和传输量。内核同时提供域名和目标 IP 时，两者都可查找。纳管链路的「配置前置」取自 guard 配置，实际经过的节点以内核报告的连接链为准。地图优先采用内核报告的目标地区，并用本机的地区库定位公网 IP。同一地区的两端合并为一个落点。

实时航线按起点、代理接入、出口、目标的顺序连接已知地区。青色线通往代理接入，绿色线通往出口，紫色线通往目标。例如「代理接入 HK → 观测出口 US」表示这条连接的代理对端 IP 被本机地区库归到香港，该节点近期的公网出口探测结果为美国。「观测出口 SG → 目标 US」表示出口在新加坡，目标 IP 归在美国。关闭「显示目标」仍能看见出口。

**接入 IP** 取自 Mihomo 对这条代理连接报告的 `metadata.remoteDestination`。悬停或点击飞线，在「应用路径」或「实时连接」中也可查看。相同节点接入多个 IP 时，即使地区相同，也会分开列出。只有域名、地址不公开或缺少字段时保留未知，不追加 DNS 查询，也不用网站地址或出口 IP 补填。直连没有代理接入。

「观测出口」取同一直出组和节点最近 30 分钟内的 Cloudflare Trace 地区（`loc`）。缺少可定位的观测时，地图使用 `flight_map.route_regions` 并标注「配置出口」。两者都缺失时跳过该落点。历史航线只使用采样时保存的地区。

将 `flight_map.country_database` 留空即可自动查找 Mihomo 配置目录中的 `Country.mmdb`、`geoip.metadb`、`geoip.db`、`GeoLite2-Country.mmdb` 和 `geoip.dat`。填写 `country.mmdb` 等相对路径时，先查 guard 配置目录，再查 Mihomo 配置目录。已指定的库优先；当某个 IP 在库中只有运营商标签（例如 `CLOUDFLARE`）时，会继续查本机其他可用地区库。整个过程在本机完成。只有域名、缺少可定位 IP 的连接仍可在列表中查看。

「本次观测」从打开地图后的首次成功采样起计。全部线路优先使用内核上传和下载总计数的增量。选定策略组或节点后，按连接实际经过的完整名称归集，连接关闭后已观测的字节保留到本次观察结束。短连接和关闭前的末段可能漏采，多个前后相接的组也可能承载同一批字节。首次采样及重连后的首帧以「—」表示速率待测。「当前活跃连接累计」显示这些连接自建立以来的字节数。[Mihomo 流量计数](https://github.com/MetaCubeX/mihomo/blob/v1.19.34/tunnel/statistic/manager.go)

实时连接列表只在前台内存中处理。离开地图或切到后台会停止读取并释放列表，再次打开重新观测。默认航线历史只保存策略链名称、地区、时间段、字节和新增连接数。可单独开启下方的 MATCH 兜底明细。

```yaml
flight_map:
  record_history: true
  record_match_details: false # 可选。仅在本机保留最近 7 天的 MATCH 业务连接明细
  country_database: ""       # 自动查找，或指定本机国家地区 MMDB / geoip.dat
  route_regions: {}          # 如 {"dialer-proxy-1": "US"}，使用内核中的准确名称
```

daemon 每 10 秒观察一次活跃连接，累计已观测的字节增量。「今天」「本周」「本月」按本地自然日、周一和月初划分。两个采样点之间关闭的短连接和断开前的尾部流量可能漏记，因此排行显示**已观测流量**。设 `record_history: false` 可关闭后台航线采集，前台实时地图可独立使用。

### 查看兜底连接的应用与目标

升级 CLI 和 App 到 v1.5.0 或更新版本。在 guard YAML 已有的 `flight_map` 下保持 `record_history: true`，将 `record_match_details` 设为 `true`。运行 `mihomo-guard validate`，然后运行 `brew services restart lonelygo/mi-guard/mi-guard` 并重新打开 App。旧配置不加这一项就不会记录明细。

在「飞行地图」选「今天」「本周」或「本月」，点飞线或线路排行中的一行固定详情。直接看「MATCH 兜底」，无需先选纳管组。点 SG → NL 可查这条策略链在该时段命中兜底、目标地区为 NL 的连接。按应用、进程、目标、已知目标 IP 和协议归并，按流量排序，可翻页。展开一项可查看完整目标、进程、协议、上下行字节和首末观测分钟。

与实时「仅看 MATCH」相同，按 Mihomo 返回的 `Match` 或 `Final` 判断，忽略大小写，排除 `Inner`。显式域名规则即使指向同一个兜底组也不记明细。整条航线计入其他规则，MATCH 只占其中一部分。一条连接可承载多个请求，新增连接数按观测增量统计。

**隐私和留存**　开启后，本机 `.analytics.sqlite3` 额外保存应用和进程的短名称、目标域名或公网 IP、端口、协议、观测分钟和计数。应用或目标缺失就标为未知，不保存程序路径、原始连接 ID、规则内容、完整 URL 或请求正文。不额外发起 DNS 或网站探测。分享数据库或备份前请留意其中的访问记录。

历史明细仅查所选时段与最近 7 天的交集，开启前的汇总无法补录。关闭开关并重启守护进程后停止新增，重新打开 App 后不再展示明细。已有明细仍按 7 天到期，运行中的守护进程每分钟清理一次，停机期间到期的记录在下次启动时清理。读取时排除过期记录。地区汇总仍保留 93 天。

### 查看一个应用的请求走了哪些线路

打开「飞行地图 → 实时 → 应用路径」，展开应用，查看目标域名或 IP 和端口、命中规则及规则集、策略链、实际节点、代理接入 IP 与地区和最近观测的出口 IP。点目标可在地图上定位对应航线。搜索支持应用、进程、目标、规则、节点名、接入和出口 IP、地区代码与 CF 机房代码，也可以和「仅看 MATCH」、关注线路叠加。计数只覆盖当前筛选范围内的活跃连接。

「只看跨线」筛出同时经过多个节点、多个接入 IP 或多个观测出口的应用。多个接入 IP 可能共用同一个出口。直连和代理并存、出口未知、观测到多个出口会分别标明。应用按 macOS 外层应用包名归组，缺失时使用进程名，同名进程可能合并。内核内部连接和未识别的进程仍可在「实时连接」中逐条查看。

节点和策略来自每条连接的实际路径。出口取同一直出主组与节点最近 30 分钟的独立探测，只在前台显示。超过时限、链路不匹配或缺少观测时显示待确认。远端网站地址和代理服务器地址都不会当成公网出口。已有连接可能早于探测，服务端实际看到的源 IP 也可能不同。地图不会为了显示详情额外发起出口探测。应用路径视图与后台可选的 MATCH 明细互相独立。

### 在地图上核对实际出口

打开「飞行地图 → 出口 IP」。**节点直出**把普通节点和链式前置按节点名去重，再按最近实测的公网 IPv4 或 IPv6 归并。**链式最终**单列当前前置所对应的整条链。打开和刷新页面仅读取内核清单和本地历史。内核离线时改看历史记录，无法确认仍在使用哪些节点。

1. 总览上的数字是独立地址数。**美国出口**按实测 IPv4 或 IPv6 估算城市。点城市或美国地址即可放大，查看州界、城市与出口 IP，切换标记可对照各自的节点和测速。点「全部地区」返回。同城多个 IP 共用标记，仍可逐个选择。搜索支持城市英文名、州名、IP、节点名和接入点。其他国家和地区保留汇总标记，点一次筛选，再点一次还原。「未观测」可单独打开，不计入出口数。
2. Cloudflare Trace 的 `loc` 确认国家或地区。只有明确为 US 的 IP 才查 App 内置的离线城市库。已有记录可直接显示，不向第三方发送 IP，不触发补测。查不到城市时只显示国家，有冲突的地区记录保留在列表。城市估算可能与测速网页不同，无法确认具体机房。`colo` 单列为 [Cloudflare 接入点](https://developers.cloudflare.com/support/troubleshooting/general-troubleshooting/geographic-traffic-routing/)，可能与出口不在同一城市。「仅看差异」只筛出同轮 CF 和 Google 条款地区均明确且不同的地址。Google 观测不能证明具体应用和账号的可用性。
3. 节点表展示上次带宽下载和同轮 HTTP 204 延迟（毫秒）。展开整行查看观测、测速时间、流数和下载上限。失败、未测速与缺失延迟分开显示。超过 24 小时的出口标为旧记录，测速早于最近一次地址变化则标明「换 IP 前测得」。链式最终出口不沿用前置测速值。
4. 「补测本组」需要确认，可临时检查隔离入口覆盖的普通 `Selector` 或 `URLTest` 组。只测出口和地区，Google 查询逐个预留并按实际读取量结算。补测不下载测速文件，不改业务组选项，也不把新组纳入自动巡检。中途停止会保留已完成记录。默认不增加常驻探测频率。

**比较同一出口下的不同接入**　选中出口地址，或直接搜索接入 IP、地区代码。列表会同时保留共用该出口的其他节点，便于对比同一时段、同种测法的吞吐量和延迟。接入数按每个节点最近一次出口探测和最近一次测速中的不同地址计算，排除已知早于出口变更的测速。

- 「测速接入」来自实际下载连接。并发下载要求全部流的接入地址可核实，按 IP 汇总流数，速度仍是整次下载的合计。HTTP 204 延迟是内核单独发起的请求，无法确认与下载走了同一入口。
- 「探测接入」与出口 IP 来自同一条 Trace 连接。两个来源地址相同会合并为一行。CF 机房代码描述响应 Trace 的 Cloudflare 机房。接入地区按查看时的本机 IP 库估算，库更新后标签可能变化。
- 共享公网 IP 无法证明位于同一台服务器。不同接入可以解释部分性能差异，实际的中转跳数、拥塞位置仍需另外验证。

这些记录从 v1.3.0 起随原有测速和出口探测采集，不补填旧记录。只有 mi-guard 自己核实的接入地址随测速、出口记录保存到本机 `.analytics.sqlite3`，最多查看最近 93 天。测速明细还受原有每节点样本窗口限制。实时请求的接入 IP 不写入航线历史。无需修改 YAML 或增加测速频率，升级 CLI 后请重启守护进程。

**离线数据来源**　美国城市估算使用 [DB-IP IP to City Lite](https://db-ip.com/db/download/ip-to-city-lite) 2026 年 12 月版（[CC BY 4.0](https://creativecommons.org/licenses/by/4.0/)）。mi-guard 提取美国地址段，去除街区后缀，坐标四舍五入到 0.1°，转换为分页索引。州界来自 [Natural Earth](https://www.naturalearthdata.com/about/terms-of-use/) 1:50m。数据随 App 发布，不在后台下载。维护者可使用 [生成脚本](deploy/macos/build_us_locations.py) 及其列出的两个输入文件重建资源。

### 出口 IP 变更与监测状态

**变更记录**对比同一节点、同一路径先后确认的地址。直出和同名物理前置共用记录，链式最终出口单独比较。不同节点间的正常切换、首次观测、重复地址和没有 IP 的探测不会触发地址变更。时间代表发现变化的时刻。新旧 IP 相同方向的多节点变更会在 90 秒内合并，由运行中的守护进程写入 `exit IP changed` 日志并发送一条通知。单击横幅或通知记录里的「在地图查看此次变更」可打开前后两次观测。

默认 `notifications.exit_change: true`，受 `notifications.enabled` 控制。关闭通知仍保存事件和日志。变更页最多展示近 93 天内的 100 条记录。升级时会从旧观测重建可核实的变更，仅供查询，不补发历史通知。系统通知、日志和本机事件中可能出现完整公网地址和节点名，分享前请脱敏。

**概览 → 监测状态**显示守护进程是否在运行，展开整行可按组查看心跳、Google 直出和链式最终巡检、快筛、完整扫描的最近执行、最近有效结果与预计下次时间。预算不足时列出单次预留还差的字节数，完整扫描按单节点计算。心跳正常也可能有地区异常或预算暂停。任务逾期、上次中断与服务停用分别提示。尚无调度记录时保留空值，升级后请重启 Homebrew 服务。

### 用出口记分板挑选节点

从 v0.7.6 起，在「出口记分板」选直出组和时间范围。默认看近 7 天，也可切换近 24 小时、30 天或 90 天。普通直出、链式前置、链式最终出口分别统计。打开和刷新页面只读取本地记录和内核清单。内核离线仍可看历史，恢复在线后刷新即可勾选节点。

1. **节点**。先看最近判定、符合率和有效天数，再比较带宽、延迟和心跳。符合率等于 Google 明确返回预期地区的次数除以明确返回地区的次数。8 次符合、2 次不符、3 次超时会显示 80%（8/10），另列 3 次未确认。无明确结果时显示「—」。最近判定超过 24 小时会标为已过期。综合顺序优先展示近期符合且本期无错区的当前成员，同档按有效天数和带宽排序。展开可看每小时或每日分布、地区变化、最近 12 条证据及来源。巡检、候选与手动观测频率不同，符合率不能用作在线时长占比。
2. **公网 IP**。同一地址汇总关联的节点，逐 IP 计算 Google 符合率和两个来源的分歧。顶部按当前成员在近 24 小时最后测得的 Trace IP 去重。多个节点共用一个 IP 时仅算一个近期出口。IPv4、IPv6 独立计数，两个地址也可能共用同一设备。Trace 和 Google 是分别核实路径的两次请求，Google 只返回匿名条款地区，无法证明 Google 实际看见的 IP 或某个账号、服务是否可用。
3. **换线**。只用换线前后相邻、各自在一次地区巡检间隔加 5 分钟之内的在用观测核对 IP。任一侧缺失或只有候选预检时显示「无法确认」。同一节点在用期间出现的 IP 变化另计。列表显示最近 60 次换线。
4. **留档或带回 Nikki**。「复制节点表」和「复制 IP 表」分别包含所选组的统计和时间，适合粘贴进表格。勾选直出节点时底栏提示对应的 IP 数和需要复核的记录。「复制节点名单」只生成所选节点的 `proxies:` YAML 片段。请核对家里订阅的实际节点名、前缀和出口。App 不连接路由器，也不改写生产配置。

心跳按 15 分钟汇总，起始边界不足一格的部分略去。带宽和 HTTP 延迟取与当前完整扫描设置相同的单流前置样本中位数，最终出口不借用前置的测速结果。升级前能恢复的只有最近出口快照、上次地区巡检、部分决策及原有测速样本。没有配对 IP 的 Google 结果仅计入节点。旧版不完整的换线证据、心跳空缺和未覆盖节点会保留为空。升级 CLI 后重启服务，后续才会持续积累新记录。

**可选的「补测本组」**适用于已配置 Google 目标地区和 Trace 的纳管直出组。确认后逐个检查可隔离观测的成员，包括标记为仅探测的节点，不运行带宽下载，也不触发选线。确认的 IP 变化会进入变更记录，通知遵循出口变更开关。优先用在用节点的固定监听，其他节点通过测速专用组探测后还原。Google 查询沿用账期额度，遇到限流、预算不足或无法确认路径时会中止或标为未确认，已完成的记录保留。平时复用原有地区检查，未增加自动探测频率。

### 历史文件和命令

`history.file` 和相邻的 `.selections.json` 记录预算、测速样本和选用跨度。各组任务最近一次调度结果存入 `<文件名>.monitor.json`。各组已完成测速的延迟总和及有效次数保存在 `<文件名>.latency.json`，重启后继续使用。同目录的 `<文件名>.analytics.sqlite3` 保存最近 1,000 次决策、93 天的航线观测、出口变更和记分板数据，以及按组、链和节点记录的最近出口 IP。记分板在写入时清理过期数据。导出文件包含节点名和公网地址，分享前请脱敏。通知正文存放在当前用户的 `~/Library/Application Support/mi-guard/notifications.json`。

```sh
mihomo-guard history                    # 本地测速、选用和近期决策
mihomo-guard history --decision ID      # 通知对应的具体决策
mihomo-guard exit-map                   # 出口、节点最近测速和变更记录
mihomo-guard exit-map --event ID        # 包含指定变更
mihomo-guard exit-map --survey -g "直出组全名"  # 一次性补测出口，消耗地区查询额度
mihomo-guard scoreboard --days 7        # 记分板 JSON，支持 1 至 93 天
mihomo-guard scoreboard -g "组全名" --days 30 --csv > scores.csv
mihomo-guard scoreboard --survey -g "直出组全名"  # 主动补测，消耗地区查询额度
mihomo-guard egress --list              # 当前内核中可以查询出口的组及节点
mihomo-guard egress -g "组全名"          # 查询当前路径的公网出口
mihomo-guard egress -g "组全名" --google-country  # 对照当前出口的 Trace 和 Google 条款地区
mihomo-guard egress -g "普通组全名" --node "节点全名"
mihomo-guard flights                    # 实时地区汇总及可读的历史窗口，JSON
mihomo-guard flights --watch            # 按行输出地图快照
mihomo-guard flights --watch --connections  # 含连接目标及本次观测用量，约每秒一帧
mihomo-guard map-context --range day --match-route "$matchKey" --match-page 0  # 从 flights 的 buckets 取对应的 matchKey
```

所有命令均支持 `-c path_to_your_guard_config.yaml`。`⌘R` 刷新本地历史。查询新出口需要内核在线，并已配置返回 `ip=` 字段的 `speedtest.trace_url`。内核离线时仍可查看已记录的出口 IP 和航线历史。

## 登录时运行与系统通知

初始化 guard 配置后，在当前 macOS 桌面会话运行 `mihomo-guard notify-setup`，即可单独申请通知权限。`check` 用于验证 Mihomo 接线，通知授权可以在接线完成前进行。首次请求时，macOS 会显示 mi-guard 的通知提示。如果系统已记录拒绝，可在「系统设置 → 通知 → mi-guard」打开「允许通知」。

```sh
mihomo-guard notify-setup
```

通过 Finder 首次打开 App 时，如果 macOS 尚未记录通知选择，系统会请求权限。授权后打开 App 会直接显示历史面板。关闭通知也能浏览历史。后台守护按已授予的权限发送通知。

接线检查通过后，启用登录服务。

```sh
brew services start lonelygo/mi-guard/mi-guard
brew services info lonelygo/mi-guard/mi-guard
```

`brew services start` 启动守护进程并注册当前用户的登录项。日志写入 `~/Library/Logs/mihomo-guard.log`。全组扫描结束后发送一条摘要，切换通知会报告主组和随动组的最终结果。可分别关闭 `notifications.summary`、`notifications.switch`、`notifications.region`、`notifications.exit_change` 和 `notifications.stability_recovery`。横幅显示遵循 macOS 的通知设置与专注模式。

```sh
brew update
brew upgrade lonelygo/mi-guard/mi-guard                # 升级到最新稳定版
brew services restart lonelygo/mi-guard/mi-guard       # 升级或修改配置后重启
brew services stop lonelygo/mi-guard/mi-guard          # 停止并取消登录自启
```

### 从 `make install` 迁移

Homebrew 版沿用原来的配置和测速历史。启用 Brew 服务前，若旧 LaunchAgent 已加载，先执行 `launchctl bootout "gui/$(id -u)/com.lonelygo.mi-guard"`。若 `~/Library/LaunchAgents/com.lonelygo.mi-guard.plist` 存在，把它移出 LaunchAgents 目录，避免下次登录启动两份守护进程。`command -v mihomo-guard` 应指向 Homebrew 的 `bin`。

旧配置若指定 `helper: ~/Applications/mi-guard.app`，且旧 App 仍在，通知会继续使用它。将该行改为 `helper: auto` 后，通知会使用当前安装包中的图标和助手。自定义助手仍可使用自己的路径。

### 从工作副本构建

源码构建需要 Go 和 Xcode Command Line Tools。要通过 Homebrew 跟踪 `main`，可使用 `brew install --HEAD lonelygo/mi-guard/mi-guard`。在源码目录运行 `make macos` 可得到 `build/mihomo-guard` 和 `build/mi-guard.app`，可直接用 `./build/mihomo-guard` 运行上述 CLI 命令。已有手动部署也可继续使用用户目录安装。

```sh
make install
~/.local/bin/mihomo-guard notify-setup
launchctl bootstrap "gui/$(id -u)" "$HOME/Library/LaunchAgents/com.lonelygo.mi-guard.plist"
```

## 验证与设计

`make test` 运行 Go 竞态测试和静态检查。`make smoke` 通过本机稳定内核、临时控制器和回环测试服务器检查 CLI 的手动测速和切换。可用 `make smoke STABLE_CORE=/path/to/mihomo` 选择测试用核心。[现行设计](https://github.com/lonelygo/mi-guard/blob/main/mihomo_guard_mac.md) · [实施计划](https://github.com/lonelygo/mi-guard/blob/main/.omx/plans/implementation.md)

维护者在 `main` 上推送带发布说明的 `vX.Y.Z` 标签后，GitHub Actions 会发布完整的 `.tar.gz`、独立 App ZIP 和各自的校验文件，再更新 tap 中的 formula 和 cask。工作流从公开 tap 安装 CLI 和 App，并检查版本和 App 签名。[发布工作流](https://github.com/lonelygo/mi-guard/blob/main/.github/workflows/release.yml)

## 致谢与许可证

感谢 **faceair/clash-speedtest** 提供节点下载测速的实现，以及 **MetaCubeX/mihomo** 提供协议内核、策略组和外部控制器。下载器裁剪自 clash-speedtest 提交 `1e1fb9e2bbb29282cce5613a6c6b946b85169fdc`。修改包含本地监听器拨号、按节点限制读取量、取消处理、部分读取错误和实际耗时计量。mi-guard 采用 GNU GPL v3 发布。[上游测速源码](https://github.com/faceair/clash-speedtest/blob/1e1fb9e2bbb29282cce5613a6c6b946b85169fdc/speedtester/speedtester.go) · [Mihomo](https://github.com/MetaCubeX/mihomo/tree/Meta) · [许可证](LICENSE)
