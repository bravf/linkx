# LinkX 双向连接引擎

桌面进程通过 C ABI 调用 Go 引擎。0.34.3 继续使用设备协议 v5。建议双方升级，保留本地设备身份、配对记录、原有权限和访问优先级。

- demand_control.go 管理每台设备唯一的控制 WebSocket。每对设备使用配对密钥认证临时证书，再建立双向 TLS。短暂断线时只重发未确认的控制记录。
- session_keys.go 和 peer_tls.go 负责会话绑定、证书更新和帧边界。控制连接不能承载业务流。
- demand.go 按方向建立独立网络，业务会话断开时优先在原网络上重新认证。prewarm.go 在入口生效后自动建网，复用两端各 4 个启动名额。排队后再次校验授权。健康中继和双端确认的直连在空闲时继续保持。网关排队时可提前释放空闲中继。详见[建网与保留设计](../../docs/network-prewarm-retention-proposal.md)。
- internal/servicequic 在每个方向的 EasyTier 虚拟 UDP 上建立一个双向认证的 QUIC 会话，每条 TCP 业务连接使用独立流。控制通道只交换能力、端口和握手结果。和 0.33.1 互联或双方协商回退时，沿用虚拟 TCP、TLS 和 yamux。业务 UDP 仍使用独立的原生数据报。已经交给业务层的请求不会自动重放。
- internal/easytier/bootstrap.go 将原生引导连接接入独立云网关。每台设备只知道自己的网络，设备之间不代为中继。

- desktop.go 负责设备、授权、日志和进程锁。设备配置包含私密配对信息，禁止复制到日志和发布文件。
- enrollment.go 负责固定设备编号、异步申请、处理结果和本地信任记录。
- links.go 负责已配对设备的连接、重连和逐条共享授权。固定服务仅接受服务 ID。主机和网段请求附带具体目标，policy.go 在每次连接前验证范围、端口、网卡和本机地址。
- share.go 以规则快照校验批量保存和设备授权，展开后上限 48 项。packets.go 处理原生数据报，沿用每项授权的撤销上下文。
- network.go 按本地网段和设备优先级选择目标。暂停接收、切换来源和撤销时取消原有流。
- automatic.go 按本机远程访问偏好和设备的接收设置启动网络组件。original.go 处理原 IP、回环端口和域名。映射绑定当前设备、服务、地址和端口。名称记录仅由本机网络组件写入，测试使用临时文件和模拟设备。
- internal/netservice 与 cmd/linkx-network 管理单个临时会话和本地调用者身份校验，系统停止服务会取消会话。
- internal/adapter 管理临时虚拟网卡与主机、网段路由。按协议分别匹配 TCP、UDP 和 IPv4 Echo。内部 loopback TLS 通道用于主程序和组件通讯。
- internal/testnic 提供隔离的 IPv4 和 IPv6 测试主机。
