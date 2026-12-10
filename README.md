# gb28181-relay

纯 Go 国标 **假设备 / FLV→GB28181** 中继：多设备 REGISTER 到（可不同的）上级平台，通道源为 HTTP-FLV，媒体由 **ZLMediaKit HTTP API** 拉流并 `startSendRtp` / `startSendRtpPassive` 推 PS-RTP。本进程 **不自己推 RTP/PS**。

> 本机命令行运行；无网页 UI、无云端编排依赖。

## 首版能力

- 多设备 `REGISTER` + Digest
- 心跳 `Keepalive`（MESSAGE Notify）
- `Catalog` / `DeviceInfo` / `DeviceStatus`：查询 MESSAGE 先空 200，再主动 MESSAGE 上报；Catalog 按 UDP MTU 多包分页（同 SN / SumNum，DeviceList 分片）
- 实时 `INVITE` 点播（Play）+ `BYE` 清理 ZLM 推流/代理
- 每设备可指向不同上级；每设备多通道；通道 = `channelId` + 镜头方向。点播时向 bdrtc `startLiveOneCamera` 取 FLV，再交给 ZLM 拉流

## 明确不做（首版）

- 回放 / 下载、云台 / PTZ、报警订阅
- 网页 UI、MySQL / Redis（仅 YAML + 内存会话）
- 本进程内 RTP/PS 收发（全部交给 ZLM）

## 依赖

| 组件 | 用途 |
|------|------|
| [emiago/sipgo](https://github.com/emiago/sipgo) | SIP UA（REGISTER / MESSAGE / INVITE） |
| [mickeyzzc/gb28181-go/manscdp](https://github.com/mickeyzzc/gb28181-go) | **仅** MANSCDP XML 编解码（未用其 `device/` 全量） |
| [ZLMediaKit](https://github.com/ZLMediaKit/ZLMediaKit) | `addStreamProxy` + `startSendRtp` / `startSendRtpPassive` + `stopSendRtp` |

Go 版本：需 **≥ 1.26**（上游 `manscdp` 模块要求）。

## 目录

```
cmd/relay/main.go
internal/config/     # YAML
internal/sipua/      # 每设备注册循环 + MESSAGE/INVITE/BYE
internal/catalog/    # Catalog/Keepalive/DeviceInfo 组装
internal/zlm/        # ZLM HTTP API 客户端
internal/bdrtc/      # 向 bdrtc 按 vid + 镜头方向取 FLV
internal/session/    # 点播会话与清理
config.example.yaml
```

## 怎么跑

1. 部署并启动 ZLMediaKit，记下 HTTP API 地址与 `secret`。
2. 准备可访问的 bdrtc（`bdrtc.address` / `bdrtc.token`），以及每台车的 `vid`。
3. 配置：

```bash
cp config.example.yaml config.yaml
# 编辑 listen.publicHost、zlm.*、devices[]
```

4. 编译运行：

```bash
go build -o bin/relay ./cmd/relay
./bin/relay -config config.yaml
```

或：

```bash
go run ./cmd/relay -config config.yaml
```

SIGINT / SIGTERM 会注销设备并清理会话。

## ZLM 调用约定

点播成功时大致顺序：

1. `POST /bd/startLiveOneCamera?identify=&vin=&cameraType=` 取 `data.flv`
2. `addStreamProxy`：`url=<flv>` → `vhost/app/stream`
3. 根据 INVITE SDP：
   - UDP 或 TCP `setup:passive`（平台等设备连）→ `startSendRtp`
   - TCP `setup:active`（平台主动连设备）→ `startSendRtpPassive`
4. `BYE` / 失败 → `stopSendRtp` + `delStreamProxy`

`stream` 命名：`{channelId}_{callId前缀}`。

## 配置要点

见 `config.example.yaml`：

- `listen.publicHost`：写入 Contact / 应答 SDP `c=`，须上级可达
- 出站 Via 带 `;rport`（NAT）；Contact/SDP 仍用 `listen.publicHost`
- `platforms[]`：上级平台，`id` + `host/port/serverId/domain`、`transport: udp|tcp`、`expires/keepalive`、共享 `password`
- `devices[].platform`：引用 `platforms[].id`，一个设备只对应一个平台；`devices[].username`（空→`deviceId`）和可选 `devices[].password`（覆盖平台密码）留在设备上。旧的 `devices[].sip` 内嵌写法不再支持，加载会报错
- `devices[]` 可以为空
- `http.addr`：设备管理 HTTP 接口监听地址，默认 `0.0.0.0:18080`，无鉴权
- **REGISTER Request-URI** = `sip:{serverId}@{domain}`（LiveGBS / 常见国标上级）；**From/To** = `sip:{deviceId}@{domain}`。勿把设备 ID 放进 Request-URI，否则易被回 **400 Bad Request**
- `devices[].name`：DeviceInfo 显示名（空→`deviceId`）
- `devices[].channels[]`：`channelId` + `flvUrl` + `name`（Catalog Item 显示名；空→`channelId`）
- **channelId 作用域**：仅在**同一 device 内**唯一；**允许**不同设备复用相同 `channelId`。`deviceId` 仍全局唯一。SIP 解析优先 `deviceId`（Request-URI / To）；若 URI user 仅为 channelId 且多设备共享该 id，则**不匹配**（打 warn），避免静默绑到错误设备——平台应尽量用 `sip:{deviceId}@…` 点播
- `bdrtc.address` / `bdrtc.token`：打开镜头的 HTTP API；`token` 作为 query `identify`
- `devices[].vid`：车辆编号，作为 query `vin`
- `devices[].channels[]`：`channelId` + `camera`（`camera_front` / `camera_left` / `camera_right` / `camera_rear`）+ `name`（Catalog Item 显示名；空→`channelId`）。FLV 不写在配置里，点播时现取

## 联调注意（REGISTER 400）

1. 确认上级登记的设备编码 / 域 / 平台编码与 `deviceId`、`domain`、`serverId` 一致；密码勿猜，以平台侧为准。
2. 启动后日志会打完整出站报文（`REGISTER outbound`）。**Via / CSeq / Max-Forwards** 由 sipgo `ClientRequestBuild` 在发送前补齐；若你在代码里打印的是 build 前的 Request，会看起来像“缺 Via/CSeq”，那是截断观感，不是真缺。
3. 不要用 sipgo 的 `ClientRequestRegisterBuild`：它按 RFC 3261 剥掉 Request-URI 的 userinfo，国标上级通常仍要 `serverId@domain`。
4. 401/407 后走 Digest（`username` 默认 `deviceId`）；先 400 说明报文格式/URI 被拒，还没到鉴权。
5. `publicHost` 须上级能回连（Contact）；仅改 URI 不够时再查网络/端口映射。

## 联调注意（Catalog / MESSAGE MTU）

sipgo UDP 发送上限约 **1300 字节**（`UDPMTUSize-200`）。把整份 Catalog XML 塞进查询的 **200 body** 会触发 `size of packet larger than MTU`。

当前行为：查询 MESSAGE → **空 200 OK** → 设备侧再发 **Request MESSAGE**（`Content-Type: Application/MANSCDP+xml`，`To` = 平台 `serverId@domain`）上报 Response；通道多时按 body≤800B 分页，每页同 `SN`/`SumNum`，`DeviceList Num` 为本页条数。

日志期望：
- `inbound MESSAGE cmd=Catalog sn=<平台Query的SN> bodyLen=…`
- `Catalog MESSAGE sent … sn=<同一SN>`（**不能**再是 `sn=0`）

## 显示名称（Catalog / DeviceInfo）

两处 `name` **各归各位**，写入 MANSCDP 时**不会留空**：

| 配置 | 写入 XML | 用途 |
|------|----------|------|
| `devices[].name` | DeviceInfo `<DeviceName>` + `<Name>` | **设备级**显示名；空则回退 `deviceId` |
| `channels[].name` | Catalog 通道 Item `<Name>` | **通道/镜头**显示名；空则回退 `channelId` |

**不要**把 Catalog Item `<Name>` 填成 `devices[].name`。LiveGBS 等平台的「设备列表」往往列的是 Catalog 通道条目，因此那里看到的是 `channels[].name`（如 `ch1-flv`）是预期行为；设备名 `devices[].name`（如 `relay-cam-1`）出现在 DeviceInfo。

Load 时 `applyDefaults` 也会把空 name 填成 id；Catalog/DeviceInfo 组装再兜一层。

## manscdp 说明

直接依赖 `github.com/mickeyzzc/gb28181-go/manscdp`（v0.15.1）。该子包自带 GB2312/GBK 声明处理与 Catalog/Keepalive 等类型；本仓库 **不 vendor、不复制** 其源码。

适配点：入站 MESSAGE **一律**用 `internal/catalog.ProbeMessage`（`UTF8Body` + 最小 XML 头）取 `CmdType`/`SN`，再组 Response。不要依赖 `manscdp.Decode` 的类型断言——它返回的是**值类型**（如 `CatalogQuery` 而非 `*CatalogQuery`），旧代码 `switch` 打到指针会静默得到 **SN=0**，LiveGBS 就会一直重查 Catalog。DeviceInfo/DeviceStatus 的平台查询也是 `<Query>` 根，Decode 对 Response 型结构本身也会失败，同样走 Probe。

## 已知缺口 / 下一步

- 未做 TCP 监听与 UDP 同端口冲突时的精细分流；多 transport 时会对同一 `listen` 地址分别 `ListenAndServe`
- 未应答 `SUBSCRIBE`（Catalog 订阅 / 移动位置等）
- INVITE 鉴权、SSRC 自生成策略、ZLM 拉流就绪等待（`getMediaList` 轮询）可加强
- 无自动化联调测试（需真实/模拟上级 + ZLM）

## 设备管理 HTTP 接口

无鉴权。增删会写回 `-config` 指定的配置文件（临时文件 + rename，只改对应的 `devices[]` / `platforms[]` 块，保留注释和其它段落）；写盘失败时内存不变，返回 500。

| 方法 | 路径 | 说明 |
|------|------|------|
| GET | `/api/devices` | 列出设备，含 `regOK`（最近一次 REGISTER 是否成功）、`registering`（注册循环是否在跑）、`vehicleOnline`（车辆 MQTT 是否在线）；不返回密码 |
| POST | `/api/devices` | 添加设备，JSON 字段同 YAML：`deviceId`、`platform`、`vid`、`name`、`username`、`password`、`channels`。重复 deviceId / vid → 409。添加后不立即注册 |
| DELETE | `/api/devices/{deviceId}` | 删除设备；若曾注册成功则发 REGISTER Expires:0，并对活动 INVITE 发 BYE、清媒体 |
| GET | `/api/platforms` | 列出 `platforms[]`（读配置文件，含默认值）；不返回密码 |
| POST | `/api/platforms` | 添加平台，JSON 字段同 YAML：`id`、`host`、`port`、`serverId`、`domain`、`transport`、`expires`、`keepalive`、`password`。缺 `id`/`host`/`serverId` 或 transport 非 udp/tcp → 400；重复 id → 409。写回 `platforms[]`，之后添加的设备可引用 |
| DELETE | `/api/platforms/{id}` | 删除平台。不存在 → 404；仍有设备 `platform` 引用它 → 409 并列出这些 deviceId，不删设备、文件不变 |

## License

内部使用；第三方依赖遵循各自许可证（sipgo、gb28181-go/manscdp、等）。
