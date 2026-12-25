# LinkX 0.27.1

两端升级后，「我的设备」按共享规则合并展示收到的服务。可复制地址，展开查看各端口和协议的状态。旧版共享端未提供规则标识时逐项显示。

[合并版设计与验证记录](docs/transport-0.27.0.md) · 支持批量共享、按设备管理权限、UDP 单播和单独授权的私有 IPv4 Ping。旧 TCP 规则不扩权。

在「我的设备」中复制 9 位设备 ID。另一台电脑通过「添加设备」发送申请，可填写 50 字验证消息。接收方可在 30 天内核对并同意，双方无需同时在线。已配对设备和白名单保留。

Mac 和 Windows 使用同一款桌面客户端。每台电脑都能同时访问多台已配对设备的服务，并向多台设备共享本机可达的私有 IPv4 服务、主机或网段。也可将本机、公网 IPv4 和 IPv6 上的单个 TCP 服务授权给指定设备，可接入原地址或独立入口。本地网络参与访问顺序，默认排在第一位。网站可以同时共享整名、子域名和 80、443 端口，支持共享端系统代理和响应检测。动态域名支持整名和子域名通配符，远程访问开启时按授权自动接入。完整域名使用临时 hosts 记录，通配域名使用分域 DNS，保留原有证书验证。授权按方向独立管理。详见 [使用说明](apps/desktop/README.txt) 和 [设计与验收](LinkX-design.md)。

- [桌面应用](apps/desktop) 用 Tauri、React 和 TypeScript 实现窗口、托盘和本机命令。
- [连接引擎](apps/direct) 用 Go 和 Pion 管理双向连接、白名单和网络组件。两端支持时，使用中继期间内置的 EasyTier 仍会尝试直连。操作系统通过临时主机或网段路由访问已接入的原始 IPv4 地址。
- [云端](cloud/cmd/linkx-discovery) 维护设备公钥目录及异步申请，交换短期信令，直连失败时按会话转发端到端加密数据。旧实验程序和 crates/linkx-core 的演示路由不参与桌面数据传输。
- [STUN](cloud/cmd/linkx-stun) 提供独立的公网地址映射查询，支持 UDP 和 TCP 3478。首次安装使用 `bash scripts/deploy-stun.sh`，安全组需允许这两个协议的入站访问。运行 `(cd cloud && LINKX_PUBLIC_STUN=1 go test -count=1 -v -run TestPublicBinding ./cmd/linkx-stun)` 可从外网复核，已安装时无需再次部署。
- [官网](site/DEPLOY.md) 提供安装包、SHA-256 和使用说明。

## 在构建机上验证

需要 Go 1.27.4 或更高版本、Rust、Node.js、Xcode 和 Windows 交叉编译工具链。先安装前端依赖，再从项目根目录执行以下命令。

```sh
(cd apps/desktop && npm ci)
bash scripts/build-network-helpers.sh
(cd apps/direct && go test -race -count=1 -timeout 100s ./...)
(cd cloud && go test ./...)
(cd cloud && LINKX_INTEGRATION=1 go test -race -count=1 -timeout 190s ./internal/signaling)
cargo test --workspace
(cd apps/desktop && npm test && npm run build)
```

直连和中继集成测试均可在本机使用临时发现服务、隔离网卡和测试目标完成。另有独立入口测试通过本机临时 HTTP 服务确认实际数据和停服后的检测状态。

安装包构建步骤见 [桌面构建说明](apps/desktop/README.md)。发布前需要分别验证真实系统授权和驱动行为。
