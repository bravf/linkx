# LinkX 双向吞吐对照

仅用于两台已授权设备的单次测试。工具独立运行，不读客户端配对文件，不安装驱动，不修改系统路由，也不会随桌面版发布。默认不提供目标地址或库摘要，直接构建的程序无法启动实测。

## 两条路径

- ET 使用这次构建固定的 EasyTier 动态库。Windows 承担协调节点，Mac 提供测试数据。两端另建一次私有组网，仅通过原有 LinkX 授权连接交换短期组网信息并接入协调节点。测速数据走独立的原生虚拟 TCP 流，禁用数据中继。这里测的是 LinkX 所用的定制组件。
- LX 使用 Windows 原有 LinkX 系统访问和 Mac 上的单端口共享。客户端直接拨号访问这条规则对应的 TCP 目标。

两条路径分开建连，底层套接字、流控和网络状态可能不同。检查客户端路径事件和原生首条路径，遇到中继切换或重连应分开分析。两个测量值的差距包含实际接入、转发和路径波动，不能用来单独估算某个模块的 CPU 成本。不要把应用连接数当作 LinkX 的底层通道数。

## 测量方法

两组各预建四条连接，每条先往返 16 KiB。按 ET 单、LX 单、ET 四、LX 四的顺序测一轮，再按逆序测一轮。每个阶段总计下载 16 MiB、上传 16 MiB，四连接时均分，八阶段合计 256 MiB。Mac 生成随机数据，Windows 收齐后回传，Mac 逐字节核对。Windows 记录开始请求至收齐数据，以及回传至收到全部校验确认的耗时。结果含起止信号和校验成本，不含建连、预热和随机数据生成。合并两轮时用总有效比特数除以对应的总秒数，同时保留单轮值。

## 本机验证

在仓库根目录核实动态库来源和摘要后执行以下命令。回环测试的 LX 分支使用本机 TCP，只验证测速流程和数据一致性，不代表跨网性能。

```sh
export LINKX_TEST_ET_LIBRARY="$PWD/target/easytier/aarch64-apple-darwin/libeasytier_ffi.dylib"
export LINKX_TEST_ET_SHA="$(shasum -a 256 "$LINKX_TEST_ET_LIBRARY" | cut -d' ' -f1)"
(cd apps/direct && go test -race -tags linkx_et_test -count=1 -timeout 110s ./cmd/linkx-bench)
```

## 实测约束

从 apps/direct 构建 ./cmd/linkx-bench，使用 CGO，分别将 main.target 固定为本次授权的 Mac IPv4 地址和 TCP 端口，将 linkx.local/direct/internal/easytier.librarySHA 固定为各自动态库的 SHA-256。macOS 使用 MacOS 目录下的程序和相邻 Resources 目录里的动态库，Windows 将程序、动态库和许可文件放在同一目录。Mac 从工作目录提供 LinkX-Compare3.zip 和本机 /health 检查。只允许来自本机的转发连接，测试端口只共享给指定设备。每次服务运行只接受一个测试会话。结束时关闭测试服务并撤销临时授权。
