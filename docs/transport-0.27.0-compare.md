# LinkX 0.27.0 双向吞吐对照

2026 年 12 月 25 日，家中 Windows 与公司 Mac。使用[独立测试工具](../apps/direct/cmd/linkx-bench/README.md)，每种组合两次，第二轮调换顺序。每次下载和上传各 16 MiB，合计 256 MiB，不含预热及工具下载。八次数据逐字节校验成功。下表按 Windows 方向，使用两次总比特数除以两次总秒数，单位 Mbps。

| 应用连接数 | 路径 | 下载 | 上传 |
| --- | --- | ---: | ---: |
| 1 | EasyTier 原生流 | 24.24 | 14.22 |
| 1 | LinkX 系统访问 | 25.68 | 22.52 |
| 4 | EasyTier 原生流 | 23.28 | 35.61 |
| 4 | LinkX 系统访问 | 20.86 | 23.64 |

四连接上传的两次样本中，原生流分别为 31.21、41.45 Mbps，LinkX 分别为 23.48、23.82 Mbps。单连接上传的两次结果方向相反，下载差异在两轮间也有变化。优先记录并发上传的实际通道分配、同时活跃流数、写入阻塞时间及两端 CPU 占用。不要将四条应用连接直接当成四条独立的底层数据通道。

本轮采用 LinkX 自带的定制 EasyTier 动态库，原生组另建独立连接。Windows 承担协调节点后，Mac 记录原生首条 UDP 路径接入用时 1718 ms。正式测量期间 Mac 的 LinkX 日志没有路径切换事件。此前由 Mac 负责协调时，Windows 等待本机协调桥，未开始计时。角色调换与成功建连同时发生，无法据此确定失败根因。前期准备时曾有一次 LinkX 回退并恢复。每组只有两个样本，无法把差值直接归因于协议开销，也无法推算浏览器首屏耗时。

## 服务端记录

ET 表示定制 EasyTier 原生流，LX 表示 LinkX 系统访问。下方耗时由 Windows 计量，Mac 记录。

```text
1 ET n=1 bytes=16777216 down_ms=6251.41 up_ms=7323.56 down=21.47 up=18.33 Mbps verified
2 LX n=1 bytes=16777216 down_ms=5436.03 up_ms=5916.44 down=24.69 up=22.69 Mbps verified
3 ET n=4 bytes=16777216 down_ms=6199.50 up_ms=4300.35 down=21.65 up=31.21 Mbps verified
4 LX n=4 bytes=16777216 down_ms=5742.55 up_ms=5717.28 down=23.37 up=23.48 Mbps verified
5 LX n=4 bytes=16777216 down_ms=7128.08 up_ms=5635.49 down=18.83 up=23.82 Mbps verified
6 ET n=4 bytes=16777216 down_ms=5332.20 up_ms=3238.11 down=25.17 up=41.45 Mbps verified
7 LX n=1 bytes=16777216 down_ms=5016.11 up_ms=6005.55 down=26.76 up=22.35 Mbps verified
8 ET n=1 bytes=16777216 down_ms=4820.55 up_ms=11557.19 down=27.84 up=11.61 Mbps verified
```
