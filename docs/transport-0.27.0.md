# LinkX 0.27.0 合并版验证记录

2026 年 12 月 25 日。将共享交互、网络切换恢复、UDP 单播和可选 IPv4 回显合并为一次客户端更新。发现服务、中继协议及全服 1 MiB/s 的中继上限保持不变。

## 授权与交互

“我的共享”支持按行粘贴和同一地址多个端口，保存前预览范围。地址、协议或网站选项变化后清空已选设备。设备设置中的权限复制只补充缺少的共享。草稿要先编辑确认网络。批量指令基于打开窗口时的规则摘要，旧快照、无效输入或写盘失败时整批回滚。规则按协议、目标、端口展开后上限 48 项。原有授权保持原 ID 和 TCP 范围。连接握手未声明 packetsV1 时只下发 TCP 项。

设备优先级和覆盖判断包含协议。同一 IP 的 TCP 和 UDP 可以来自不同设备。主机及网段默认开放 TCP 与 UDP 全部端口，Ping 须另选。指定端口默认 TCP。网站代理与回环入口保持 TCP，动态域名按公网地址策略解析。数字 IP 未命中的 TCP、UDP 尝试本机原网卡，域名映射不能承诺同名其他端口可访问。

## 数据传输

系统网卡按协议接入流量。每条 UDP 映射通过已认证通道绑定到指定设备和规则。原生直连就绪并协商成功时，使用设备对独立的虚拟 UDP 套接字，检查来源地址、端口和本次映射的随机标记。其他路径用带长度的数据报帧，允许空包。可靠通道拥塞时会增加延迟。会话空闲 90 秒释放，撤权和断开立刻取消，切换时不重放已发送内容。每台对端同时最多 96 条业务流，网络组件最多 256 条、本机 IPC 最多 128 个连接。系统和路径对单个包的上限可能更低。可靠封装上限 65,507 字节，原生路径预留 16 字节标记。macOS 本机发送超限时丢掉该包，保留映射。

Ping 仅处理未分片的 IPv4 Echo。共享端向授权的私网主机独立探测，收到回复后接入端才回送匹配请求的应答。每台对端两次探测至少间隔 150 毫秒。未实现通用 ICMP、广播发现或组播。

换网或系统时间间隔超过 8 秒时主动刷新通道、补发心跳。1.5 秒未收到回应重试，4.5 秒仍无回应时重连。用代次识别过期计时器，避免误关已经恢复的连接。

## 隔离测试结果

- 48 项前端测试、30 项 Rust 测试、Go vet 和全包竞态测试通过。覆盖批量失败回滚、设备复制授权、旧版不扩权、不同协议同地址优先级、撤权、空闲清理及模拟唤醒。IPv4 Echo 分开验证本机回环探测和虚拟网卡校验、回应生成。
- 三实例测试覆盖 WebRTC、原生直连和纯中继。原生两轮均确认实际发出 6 个原生数据报，纯中继未走原生。每轮逐包回显 11、0、1、1300、4096、8192 字节，检查未授权设备不可见及撤权。原生组件另做三轮双向 0 至 16 KiB 测试。应用分帧独立验证至 65,507 字节。Mac 系统发送上限为 9,216 字节，验证超限后下一小包可送达。未改系统参数。
- TCP 模拟往返 20、50、100、200 毫秒与 0%、1%、3%、5%、10% 丢包的 20 个组合均通过。并行传输 100 MiB 和 1000 条 4 KiB 短流均校验成功。
- 同一原生组件、4 对并发，开关首次拨号等待各 100 次，全部成功。关闭时平均 1086 ms、中位数 1344 ms、P95 1365 ms，开启时分别为 595、266、1276 ms。包含实例创建、协调、收发和清理。0.24.1 已有该优化，因此这一组不代表相对 0.24.1 的提速。调度对照脚本使用 0.21.0 和 0.24.1 的定制发布源码及模拟 I/O。
- 不能据此推算跨网首次直连或浏览器首屏。Windows 真机、跨网 UDP 和 Ping、合盖唤醒以及长时间稳定性需要另测。

## 复现

在项目根目录执行。原生测试需要先构建 macOS 原生库并核实其摘要。

```sh
(cd apps/desktop && npm test && npm run build)
cargo test --locked --workspace
(cd apps/direct && go vet ./... && go test -race -count=1 -timeout 150s ./...)
(cd apps/direct && LINKX_STRESS=1 LINKX_EXTENDED=1 go test -count=1 -timeout 200s -parallel 20 -run '^Test(ImpairedTransport|MixedLoad)$' .)
export LINKX_TEST_ET_LIBRARY="$PWD/target/easytier/aarch64-apple-darwin/libeasytier_ffi.dylib"
export LINKX_TEST_ET_SHA="$(shasum -a 256 "$LINKX_TEST_ET_LIBRARY" | cut -d' ' -f1)"
(cd apps/direct && go test -race -count=3 -run '^TestPairDatagrams$' ./internal/easytier)
(cd apps/direct && LINKX_PAIR_RUNS=100 go test -tags linkx_et_test -count=1 -v -timeout 240s -run '^TestPairReconnectDistribution$' ./internal/easytier)
(cd cloud && LINKX_INTEGRATION=1 go test -race -count=1 -timeout 190s -run '^TestRelayDesktopIntegration$' ./internal/signaling)
(unset LINKX_TEST_ET_LIBRARY; cd cloud && LINKX_INTEGRATION=1 go test -race -count=1 -timeout 190s -run '^TestRelayDesktopIntegration$' ./internal/signaling)
```

## 上线后第一次重连

公司 Mac 0.27.0 与 Windows 0.24.0 跨网自动重连。Mac 首次可用 941 ms，可用至直连 1941 ms，合计约 2.88 秒。底层首条路径为 UDP，建立通道 1674 ms，验证 54 ms。随后收到一条已授权 HTTP 服务访问记录。升级前后本机身份、设备列表、顺序、远程访问偏好及五项原授权的摘要一致。这里的 UDP 描述底层路径，旧 Windows 未协商新版应用层数据报。本次样本无法验证两端都升级后的 UDP 或 Ping。
