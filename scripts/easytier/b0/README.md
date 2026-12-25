# 方案 B 原生三端隔离实验

仅供本地测试。每个原生用例在独立进程中创建一至两个共享实例、两名访客和零至两个引导实例。测试使用临时身份、回环端口和用户态虚拟地址，关闭 TUN、外部 STUN、UPnP、IPv6 和打洞。不要传入设备配置或生产身份。程序不需要管理员权限。

## 准备

使用 Rust 1.95 或更高版本、protoc、Python 3.10 或更高版本和平台构建工具。上游默认特性还需要 libclang。准备以下本地源码目录。

- `BUNDLE` 指向 0.32.0 随包的 `LinkX-EasyTier`，含 `native` 和 `deps`。
- `UPSTREAM` 指向 EasyTier v2.7.2 源码根目录，提交 `2d5d1c9ee8538dbed4e3111f4f19e73a279a7d3c`。
- `KCP` 指向 skywind3000/kcp 提交 `32da082e529a26730aea3eb19922f80634ee6dea`，这是随包 kcp-sys 锁定的子模块。完整特性构建需要其中的 ikcp.c 和 ikcp.h。测试不启用 KCP 传输。

从仓库根目录执行。输出目录须为新路径。构建复用随包锁文件和本地依赖路径，对两套核心和 FFI 源码校验摘要。上游组恢复原版 Rust 源码和 FFI 默认特性。两组都直接调用 Rust 实例与数据面接口，不装载正在使用的客户端动态库。Cargo 可按锁文件补齐缺失依赖，已有完整缓存时可设置 `CARGO_NET_OFFLINE=true`。

```sh
lab=scripts/easytier/b0
python3 "$lab/build.py" "$BUNDLE" target/b0-full --upstream "$UPSTREAM" --kcp "$KCP"
python3 "$lab/build.py" "$BUNDLE" target/b0-slim
```

## 运行

每条命令独立执行。出现隔离失败时退出码 2 属于有效实验结果，仍需继续跑其他组。默认串行，传入 `--jobs 3` 可并行三个独立用例。

```sh
python3 "$lab/matrix.py" target/b0-full/linkx_b0 target/b0-full/main --jobs 3
python3 "$lab/matrix.py" target/b0-slim/linkx_b0 target/b0-slim/main --jobs 3
python3 "$lab/matrix.py" target/b0-full/linkx_b0 target/b0-full/separate --split --jobs 3
python3 "$lab/matrix.py" target/b0-slim/linkx_b0 target/b0-slim/separate --split --jobs 3
python3 "$lab/matrix.py" target/b0-full/linkx_b0 target/b0-full/rooms --rooms --jobs 3
python3 "$lab/matrix.py" target/b0-slim/linkx_b0 target/b0-slim/rooms --rooms --jobs 3
```

也可单独执行 `target/b0-slim/linkx_b0 relay both`。第一个参数指定拓扑，第二个参数指定 A 先加入、B 先加入或同时加入，分别为 `ab`、`ba`、`both`。

| 拓扑 | 实际连接 |
| --- | --- |
| direct | A、B 分别只连接 H |
| relay | H、A、B 只连接同一公共引导实例 |
| mixed | A 只连接 H，B 只连接引导，H 同时连接引导 |
| dual | A、B 同时配置 H 和公共引导，检查到 H 的下一跳为直达 |
| split | 两个引导实例各连接 H 和一名访客，H 仍为同一个实例。仅作对照 |
| rooms | 一个引导实例同时服务两张独立网络，HA 和 HB 使用相同虚拟 IP 与端口。仅作对照 |

`rooms` 检查引导看到的网络及其成员、访客路由快照、同址交付和跨网交付。A 离开后检查 B 的有序回显。该组不运行主矩阵的旧凭据复查。

运行 `python3 scripts/easytier/b0/priority.py` 可单独复测现版原地址和排序。需要项目的 Go 工具链和依赖。脚本临时挂载一个测试文件，不修改客户端源码或系统路由，也无需构建 Rust 原型。

检查每轮的 `A-B` 和 `B-A`，任意一个协议收到测试载荷即为失败。检查 `AB` 和 `BA` 的路由字段以评审隐私。`direct_key` 表示直接连接快照中可核对测试公钥。它不能证明中继成员归属。每轮上限 65 秒，外层进程保护 80 秒。矩阵退出码 1 代表至少一轮未完成，2 代表完成且存在网络断言失败，0 只代表所测网络与撤权断言满足，隐私、正式业务认证及发布仍须独立评审。详见[结果报告](../../../docs/plan-b-b0-results.md)。
