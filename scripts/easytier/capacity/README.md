# 共享端多实例容量实验

仅在 Apple Silicon macOS 和本地回环运行。所有进程由有限测试创建，使用随机临时身份。不会连接正式服务、修改系统路由、启用公网发现或启动桌面应用。请只使用可信本地构建。实验不会替换安装包或改写随包源码。

## 复测

需要 Python 3.10+、项目 Go 工具链、Xcode 命令行工具。构建对照还需 0.32.0 随包源码、Rust、protoc 和随包锁文件对应的依赖缓存。各输出目录必须尚不存在。从仓库根目录运行。

```sh
lab=scripts/easytier/capacity
python3 "$lab/run.py" target/cap-release --sizes 30 1 5 10 --seconds 12
python3 "$lab/build.py" target/032/LinkX-EasyTier target/capacity
python3 "$lab/run.py" target/cap-compare --compare target/capacity --sizes 30 1 --seconds 12
```

可用 `--release` 指定发行库路径。默认取 `target/032/mac/LinkX.app/Contents/Resources/libeasytier_ffi.dylib`。实验库只载入共享端，访客和模拟引导均用发行库。对照的 default 和 shared 取自同一份随包源码，分别使用默认实例管理器和 CLI 共享调度器。后者还将诊断快照改由现有 FFI 运行时调用同一异步方法。两个实验库均临时签名，仅限本机测试。

## 数据口径

- 通过 Go overlay 添加测试。每档启动一对独立测试进程，一端模拟共享设备，另一端模拟所有访客以及中继组的逐对引导。每个网络有独立的随机名称和密钥。每个测试进程超时 75 秒。
- 各实例依次准备，再同时打开每个网络的一条 TCP 流。核对目标路径后等待 2 秒，采样前后各回显一次网络序号和轮次。仅统计共享进程的资源。单条流的双向字节仅在连接一侧统计一次。直连组访客的测试桥接到共享端监听器，中继组共享端的测试桥接到专属引导。两组均只使用回环 TCP。
- `cpu_pct` 为 getrusage 用户态和内核态 CPU 增量除以采样时间，一颗逻辑核心为 100%。RSS、线程、文件描述符和所有 socket 描述符取每秒一次样本的下中位数。socket 含本机进程内部通信，不能作为公网端口数。单位 MiB。基线在载入动态库后、创建首个实例前采样。关闭后一秒的读数包含运行时和分配器保留的资源，不用于判定泄漏。
- `idle_Bps` 为窗口内原生连接双向字节增量除以时长，不含 TCP/IP 头、TLS、WebSocket 或 LinkX 心跳。短窗口将受周期性报文影响。诊断字段 `instance_drivers` 为采样前系统报告的名为 easytier-instance 的线程数，首批发行库记录尚未增加该字段。
- 任一连接失败、回显错序、预期路径未出现或计数桥发生重连，该档不写入结果并失败退出。详情见[实验报告](../../../docs/network-instance-capacity.md)。

## 业务回归

执行 `bash scripts/easytier/capacity/check.sh target/capacity`。需要 `LINKX_TEST_CORE` 指向可信的本机引导测试程序，默认使用仓库已有的 `target/031/core-macos`。脚本分别载入两个实验库，运行原生 TCP、UDP、独立中继、三端桌面流程、100 个在线身份中的 30 个并发访问端和 10 秒短负载。复用已有的 TestDemandDesktop、TestColdFanIn 和回环环境。不会运行 30 分钟或 24 小时长测。业务回归将模拟两端装入同一客户端测试进程，不能拿该进程总内存表示单个共享端开销。

追加冷启动对照可执行 `python3 scripts/easytier/capacity/cold.py target/capacity target/cap-cold.csv`。输出文件须为新路径。脚本用 overlay 为现有 TestColdFanIn 加入首字节计时，保留 100 个在线身份、30 个访问端各发 6 次请求以及响应内容检查。按 shared、default、default、shared 顺序逐次启动测试进程，单位微秒。每个请求从准备拨号到读到第一个字节计时，含排队、建网、认证、开流及服务响应。批次用时计算至所有请求完成。P50 和 P95 使用最近秩。
