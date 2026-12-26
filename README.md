# LinkX 0.34.3 测试版

0.34.3 优化共享权限、设备选择、弹窗和空列表提示，沿用 0.34.2 的网络逻辑。

[0.34.2 验证记录](docs/network-0.34.2.md) · [0.34.0 传输基线](docs/network-0.34.0.md) · [架构设计](docs/linkx-network-design.md)

0.34.2 在授权同步和入口就绪后，自动为所有可访问方向准备独立网络。设备列表标记直连、中继和混合路径。健康的直连和中继在空闲时继续保留，网关繁忙时可释放空闲中继。主动断开或撤销最后一项授权会释放对应网络。

[官网下载](https://linkx.mushayu.com/#downloads) · [自动建网与空闲保留设计](docs/network-prewarm-retention-proposal.md) · 官网版本以实际发布为准。

双方使用 0.34.0 或更新版本时，优先在 EasyTier 的虚拟 UDP 上建立 QUIC 业务会话。单端更新时与 0.33.1 使用加密 TCP。连接诊断分别列出路径和业务传输。设备编号、已配对关系、访问优先级和已保存的共享规则继续使用。客户端与云端均已移除上一代连接协议。

在「我的设备」中复制 9 位设备 ID。另一台电脑通过「添加设备」发送申请，可填写 50 字验证消息。接收方可在 30 天内核对并同意，双方无需同时在线。已配对设备和白名单保留。

Mac 和 Windows 使用同一款桌面客户端。每台电脑都能同时访问多台已配对设备的服务，并向多台设备共享本机可达的私有 IPv4 服务、主机或网段。也可将本机、公网 IPv4 和 IPv6 上的单个 TCP 服务授权给指定设备，可接入原地址或独立入口。本地网络参与访问顺序，默认排在第一位。网站可以同时共享整名、子域名和 80、443 端口，支持共享端系统代理和响应检测。动态域名支持整名和子域名通配符，远程访问开启时按授权自动接入。完整域名使用临时 hosts 记录，通配域名使用分域 DNS，保留原有证书验证。授权按方向独立管理。详见 [使用说明](apps/desktop/README.txt) 和 [设计与验收](LinkX-design.md)。

- [桌面应用](apps/desktop) 用 Tauri、React 和 TypeScript 实现窗口、托盘和本机命令。
- [连接引擎](apps/direct) 用 Go 管理设备身份、共享授权和本机网络接入。由 EasyTier 负责业务组网、选路和传输。操作系统通过临时主机或网段路由访问已接入的原始 IPv4 地址。
- [云端](cloud/cmd/linkx-discovery) 维护设备公钥目录及异步申请，每台设备使用一条控制连接。[独立引导网关](cloud/cmd/linkx-seed) 按需运行原版 EasyTier，所有业务中继共享 1 MiB/s。
- [STUN](cloud/cmd/linkx-stun) 提供独立的公网地址映射查询，支持 UDP 和 TCP 3478。首次安装使用 `bash scripts/deploy-stun.sh`，安全组需允许这两个协议的入站访问。运行 `(cd cloud && LINKX_PUBLIC_STUN=1 go test -count=1 -v -run TestPublicBinding ./cmd/linkx-stun)` 可从外网复核，已安装时无需再次部署。
- [官网](site/DEPLOY.md) 提供安装包、SHA-256 和使用说明。

## 在构建机上验证

需要 Go 1.27.4 或更高版本、Rust、Node.js、Xcode 和 Windows 交叉编译工具链。先安装前端依赖，再从项目根目录执行以下命令。

```sh
(cd apps/desktop && npm ci)
bash scripts/build-network-helpers.sh
export LINKX_TEST_ET_LIBRARY="$PWD/target/easytier/aarch64-apple-darwin/libeasytier_ffi.dylib"
export LINKX_TEST_ET_SHA="$(shasum -a 256 "$LINKX_TEST_ET_LIBRARY" | cut -d' ' -f1)"
(cd apps/direct && go test -race -count=1 -timeout 180s ./...)
(cd cloud && go test ./...)
(cd apps/direct && go test -race -tags linkx_et_test -count=1 -timeout 180s -run '^TestDemandDesktop$' -v .)
cargo test --workspace
(cd apps/desktop && npm test && npm run build)
```

直连和中继集成测试均可在本机使用临时发现服务、隔离网卡和测试目标完成。另有独立入口测试通过本机临时 HTTP 服务确认实际数据和停服后的检测状态。

安装包构建步骤见 [桌面构建说明](apps/desktop/README.md)。发布前需要分别验证真实系统授权和驱动行为。
