# APRSGo 区域节点部署与验收

适用于 Linux 上接入一个获准 Hub 组、向终端提供 TCP 14580 的区域服务器。先取得运营方对软件、服务器 ID、上游、负载及监控安排的确认。不要用样例身份、客户端轮转地址或未经安排的核心服务器做联测。

[Tier 2 网络说明](https://www.aprs2.net/) 介绍了区域节点、Hub 和核心的关系，也明确提及运营者与带宽要求。公开页面没有列出所有准入条件或统一容量门槛。`-tier2` 是 APRSGo 的本地保护措施，检查通过不会分配身份、加入轮转或证明带宽与可用性。另见 [APRS-IS 服务器设计](https://www.aprs-is.net/ServerDesign.aspx)、[连接和端口](https://www.aprs-is.net/Connecting.aspx)、[Q 路径处理](https://www.aprs-is.net/qalgorithm.aspx) 和 [T2 状态站](https://status.aprs2.net/)。

## 1. 构建和核对版本

在服务端仓库中生成 `web/dist` 后，运行以下命令。默认按 `go.mod` 使用已发布的依赖。需要联调时，可给检查脚本传入 `../aprsutils`，并将打包脚本的第一个参数 `-` 换成同一路径。已收到独立 Linux 包的管理员可跳至第 2 节。

```sh
bash scripts/check-workspace.sh
bash scripts/package-linux.sh - amd64 /tmp/aprsgo-linux-amd64.tar.gz
```

按目标机器选择 `amd64` 或 `arm64` 等 Go 架构。打包使用 `CGO_ENABLED=0`，原生可执行文件直接由系统启动，含 `BUILDINFO`、本说明、模板、服务单元和两个许可文件。目标包已存在时会退出。分发时一并保留许可文件。打包脚本优先读取 `VERSION`，未指定时从 Git 取得版本。用 `aprsgo -v` 核对运行版本，同时记录包校验值和回退包。

## 2. 在没有公网链路的环境中演练

- 解包到独立版本目录，例如 `/opt/aprsgo/releases/candidate`。二进制、版本目录和 `/opt/aprsgo/current` 软链接由部署账户管理，服务账户只读。`current/aprsgo` 必须可执行。旧版本留作回退。
- 使用专用的非 root 用户及组 `aprsgo`。将 `tier2.example.conf` 复制成 `/etc/aprsgo/server.conf`，建议属主和组为 `root:aprsgo`，权限 `0640`。密钥、密码和访问表留在部署环境。避免把含凭据的配置写入日志或评审材料。
- `aprsgo-tier2.service` 由 systemd 以前台方式管理。它创建 `/var/lib/aprsgo` 和 `/run/aprsgo`，工作目录为前者。`RunDir .` 必须可写。ACL、证书、密钥和 HTTP 静态文件的相对路径均从工作目录算起。`-c` 不会自动解包 UI，既有 `static/` 优先于内嵌文件。使用绝对路径可减少目录迁移错误。
- 使用 `-t` 时，必须同时指定 `-u`，准备好隔离目录中的可执行文件、配置、运行目录、DNS 解析文件和需要的证书。系统日志需要可访问的日志套接字。不要给 systemd 示例额外加 `-f`。
- `-y` 读取配置、ACL 及本地 TLS 材料。下面的第一条应通过，第二条应以非零状态退出。模板故意缺少真实身份与授权上游。两条都不向上游拨号。

```sh
./aprsgo -y -c tier2.example.conf
./aprsgo -y -tier2 -c tier2.example.conf
```

原生 YAML 也可使用 `-tier2`。区域模式下变更服务器 ID 需要重启。即使省略 `-p`，区域模式的升级也保留进程号。建议设置可写的 `run_dir`，便于核对升级回执。首次无参数启动生成的样例只监听回环地址且不配置上游。已有配置不会被覆盖。显式 `-c` 不读取同目录中的 `config_debug.yaml`。迁移旧配置时先处理模板末尾的 `MagicBadness` 等人工检查项，未知指令会使预检失败。

## 3. 填写经确认的运行参数

| 项目 | 检查方法 |
| --- | --- |
| 身份与联系人 | 使用分配的 `ServerId`、匹配的 `PassCode`、维护人和有效邮件。ID 不可与其他服务器或注入流量的客户端重名。[Q 路径约定](https://www.aprs-is.net/q.aspx) 保留 8 位十六进制标识表示 IPv4 地址，区域模式拒绝将其用作本机、上游或客户端登录名。保留真实 APRSGo 软件标识。默认 `ShowEmail=0`。 |
| 终端入口 | 至少一个非回环普通 TCP 14580 客户端自定义过滤端口，不附固定过滤器。`0.0.0.0` 绑定 IPv4，`::` 尝试双栈。按实际网络验证 IPv4、IPv6、DNS、ACL、防火墙、NAT 和外部可达性。 |
| 访问控制 | 非空列表按首条命中规则处理，未命中拒绝。预检排除仅回环、地址族不符和被前置规则完全覆盖的允许项。允许某个内网源仍需核对出口与代理。预检还会拒绝 `DisallowLoginCall *` 等会一并阻断所有登录、源站或协议 A 的常见通配配置。 |
| 上游 | 在同一个组设置一个或多个 `full` 端点，主备轮换，同时只有一个活动写入链路。区域配置拒绝独立多组、只读组和网状对等链路。端口、传输和备份策略以主管方提供的信息为准。 |
| 路由 | `Q_protocol_id A`、`Disallow_other_q_protocols yes`、`Disallow_unverified yes`。未验证会话可接收过滤流，无法把数据转发到网络。不要把 APRS-IS passcode 当成加密保护。 |
| 传输 | 上游按约定选择普通 TCP、Linux SCTP 或 TLS。IS2 是实验协议，须确认双方版本及端口后再给 `Uplink` 加 `is2`。`-no-is2` 关闭协商，并拒绝显式二进制链路配置。不要在 SCTP 上配置 TLS。 |
| 单向上传 | 按需单独配置 `HTTPUpload` 或 `udpsubmit`。普通模式下 HTTP 使用 qAC，UDP 使用 qAU。`-tier2` 按 [APRS-IS 单向上传规则](https://www.aprs-is.net/SendOnlyPorts.aspx) 标记 qAO 或 qAo，按身份区分间接提交与匹配网关。HTTP 使用 `application/octet-stream` 和登录行，区域模式支持 gzip，压缩前后各限 4096 字节。UDP 数据报上限 2048 字节。 |
| 监控 | 保留 `HTTPStatus`，按运营方的可达范围发布状态服务。默认只在回环 14501 服务，通过受控代理为监控开放所需路径。独立 `HTTPUpload` 默认未启用。状态接口可能包含呼号和远端地址。 |
| 资源 | 先按预期过滤分布和全流比例测量。在服务管理器的实际限制下执行 `-y -tier2`，`FileLimit` 高于当前硬上限会失败。预检不调整任何进程限制。为热升级至少预留两倍 `MaxClients`、HTTP 上限和额外描述符，另核对监听器、日志及实际峰值。示例 1000 客户端和 4096 描述符只是初始配置。 |
| 缓存 | 位置上限 25 万条，区域模式默认 24 小时。占用达到 90% 时将有效保留期缩至最多 1 小时，降至 80% 时恢复。检查 `/status.json` 的 `historydb.storetime`、`memory.historydb_cells_used` 和 `memory.dupecheck_rejected`。后者上升表示去重窗口内已无法容纳新包。 |
| 时间和网络 | 核对时钟同步、上下行峰值、供应商流量限制、故障切换与值守安排。记录正常日和繁忙日的指标，按实际意见设告警阈值。 |

使用指令式配置时建议显式设置 `HTTPMaxClients`。例如 `FileLimit 10000` 和 `MaxClients 1000` 下，省略这一项会自动计算出共享 HTTP 上限 8800。满载时再复制 1000 个会话描述符就会超过 10000。预检会列出这一有效上限，便于按监控及上传需求缩减预算。systemd 单元中的 `LimitNOFILE` 作用于服务进程，交互式终端的限制可能不同。

用服务账户在实际工作目录执行正式预检，并逐条处理提示。此时服务仍未启动。

```sh
cd /var/lib/aprsgo
/opt/aprsgo/current/aprsgo -y -tier2 -c /etc/aprsgo/server.conf -o stderr
```

## 4. 联测、切换与回退

1. 在隔离网络使用受控 Hub 演练双向数据、转发环路、重复包、IGate 收信、过滤更新、失联与主备切换。关闭旧实例或使用单独获准的测试身份，不要让两个进程持同一身份并发接入。
2. 经运营方确认后安装单元并让 systemd 重读配置。安排维护窗口，先将旧服务移出流量分配并停止旧实例，再启动新服务。首次迁移时请安排客户端重连，并使用独立的运行目录。
3. 核对日志、`GET /healthz`、`GET /readyz`、`GET /status.json` 和 `GET /api/status`。本地健康应为 200。上游未验证、链路不可用或客户端容量耗尽时，就绪检查返回 503。核对只有一个有效上游、服务器 ID 和链路模式正确、无持续丢包、告警及队列增长。独立验证外部视角和监控方对 APRSGo 软件名的识别。
4. 用 `systemctl reload aprsgo-tier2` 发起重载。预检发现错误时不发信号。发送信号成功仅表示请求已发出，需复核日志中的 `New configuration read successfully` 和实际接口。无效配置或资源准备失败时保留旧服务。旧版兼容模式有 TLS 轮换例外，需核对证书和监听列表。修改服务器 ID、文件限制、运行目录或日志输出要重启。
5. 仅在两个支持相同移交协议的 APRSGo 构建之间进行原地升级。先在相同配置下预检新文件，保持配置和密钥不变，原子切换 `current`，再向主 PID 单独发送 `SIGUSR2`。核对 `/proc/<pid>/exe`、`liveupgrade.json.old` 中的 PID、`restored` 和 `transferred`，验证旧会话及新登录。明文已登录的 TCP、SCTP 和 IS2 流可移交。区域模式还会保留活动的非 TLS 上游，包括使用 IS2 的主用或备用连接。核对日志中的 `Resumed established uplink` 和状态中的 `addr_loc`、`t_connect`，数量回执仅统计下游会话。TLS、未完成登录的会话、不可继承的上游需要重连。移交文件上限 128 MiB。预检失败会保留原服务，成功执行替换后若新进程启动失败则需服务管理器和回退包介入。
6. 若上游无法恢复、连接反复抖动、指标异常或路由偏离预期，停止新服务并确认断开。恢复上次验证过的程序、配置和启动方式，复查端口、登录和监控，再由运营方恢复流量。勿把故障期间的缓存包重发到公网。

本地功能测试、离线部署准备和正式入网应分别记录。生产放行还取决于目标机器、网络、监控接入以及运营方确认。
