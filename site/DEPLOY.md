# LinkX 0.34.3 发布与回滚

官网为 https://linkx.mushayu.com/ 。本版只提供设备协议 `device-v5`。0.34.3 测试版使用现有云端协议。双方使用 0.34.0 或更新版本即可尝试 QUIC。0.34.3 的空闲保留策略由访问端执行。保留原有设备目录、配对、授权和访问优先级。访问端在授权同步和入口就绪后为所有可用方向排队建网。健康直连和中继均可空闲保持，繁忙时空闲中继可让位。

## 生产拓扑

Nginx 通过 HTTPS 443 提供静态网站和 API。站点根目录为 `/srv/linkx/current`，指向版本目录下的 `site`。证书沿用 Certbot Webroot 配置。下列后端仅监听 IPv4 回环地址，安全组无需开放这些端口。

| 路径 | 后端 | 用途 |
| --- | --- | --- |
| `/api/v1/health`、`/api/v1/devices`、`/api/v1/control` | linkx-discovery，38460 | 健康检查、设备目录及异步申请、认证控制 WebSocket |
| `/api/v1/seed` | linkx-seed，38461 | 独立认证的引导 WebSocket，按房间启动原生节点 |
| `/verify` | linkx-discovery，38462 | 仅供网关在本机查询登记公钥，禁止反代至公网 |

设备目录为 `/var/lib/linkx-discovery/devices.json`。systemd 提供 StateDirectory，手工启动需要显式指定已有状态目录。目录及备份含设备绑定和申请，限制访问并置于网站之外。网关没有读取目录文件的需要。

双方须分别认证、互相指定并加入同一房间。每个方向独占一个原生节点，全服最多同时运行 32 个，双向访问占两个。满载时优先回收空闲或已确认直连的引导连接，等待窗口最多 20 秒。所有原生节点出站合计限速 1 MiB/s，突发 64 KiB。控制流量和外层协议开销另计。网关的 systemd 上限为 384 MiB、512 个任务，禁用交换。详见[验证记录](../docs/network-0.32.0.md)。

## 发布

1. 在仓库根目录按[桌面构建说明](../apps/desktop/README.md)构建两端和源码包。使用说明源文件为 `apps/desktop/README.txt`。检查 DMG 内的网络组件与原生库、Windows 安装包内容和版本，运行[隔离测试](../docs/network-0.32.0.md)。
2. 统一发布脚本用于已有生产环境。确认旧站点符号链接、托管的 Nginx 配置、目录服务、设备库及 Linux 原生程序齐全。脚本默认校验并复用 `/usr/local/bin/linkx-easytier-core`。首次迁移使用已核验、一次性解压后的程序，指定远端 `LINKX_REMOTE_CORE=/tmp/linkx-<随机目录>/core-shared`。避免每个实例重复解压占用内存。
3. 运行 `bash scripts/deploy-relay.sh`。脚本构建并校验两个 Go 程序、核对静态文件，备份现有配置和程序，更新 systemd、Nginx 及网站链接。服务重启会中断现有会话。保存输出中的回滚目录及站点路径。仅更新同一协议的静态网站时可以单独使用 `bash scripts/deploy-desktop-site.sh`。
4. 确认两个 systemd 服务为 active 且无反复重启。健康请求应返回 `status=ok` 和 `protocol=device-v5`。统一脚本还核对两个 WebSocket 的认证挑战、目录接口及旧版 relay 和 pairs 的 404。再从公网对照首页、指南、文本说明和校验清单，下载全部制品与本地逐字节对比。最后用两台已授权设备访问真实服务，确认授权与数据路径。

从仓库根目录校验公网制品，按实际版本替换发布目录。下载在临时目录内完成。

```sh
(
  set -eu
  release="$PWD/releases/linkx-v0.34.3"
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT
  cd "$tmp"
  for name in SHA256SUMS.txt LinkX-Windows-x64-Setup.exe LinkX-macOS-arm64.dmg LinkX-macOS-arm64.zip LinkX-EasyTier-source.tar.gz; do
    curl -fsS --retry 2 --max-time 180 "https://linkx.mushayu.com/downloads/$name" -o "$name"
    cmp "$name" "$release/$name"
  done
  shasum -a 256 -c SHA256SUMS.txt
)
```

### 本次 Linux x86_64 原生程序校验值

| EasyTier v2.7.2 文件 | SHA-256 |
| --- | --- |
| 上游 ZIP | `5778924eea15fc83f5019cbc26f578bb7d20e9e597c9306244d3561304b1329f` |
| ZIP 内的原始程序 | `f49cfa5474989eddae1bff258846437fc9cee2b5d0ea5dbe0343e63c36aa9366` |
| UPX 一次性解压后的生产程序 | `1341d7b307df3d27b969d685bed7622d013de56842f9d19c85c91fd5ecd5aba5` |

## 回滚

统一脚本在写入生产配置前启用错误回滚。切换阶段校验失败时，脚本尝试恢复原配置、二进制、服务和网站链接。检查实际健康状态和脚本退出码。发布成功后若需手工恢复，使用当次输出的 `/srv/linkx/releases/fabric-*` 备份，对照脚本中的 `files` 与 `rollback`，确认当前站点仍为本次版本。暂停新引导、恢复对应文件，原子切回 `previous-site` 记录的站点，重新加载 systemd、恢复原有服务，在 Nginx 配置检查通过后再重载。跨协议回滚还需同步匹配的客户端。

不要用旧设备库覆盖在线目录。保留切换后的登记、移除、屏蔽和撤销。备份目录中的 `devices.json` 仅供核对及单独的数据恢复。回滚后重新验证相应版本的目录、配对及授权。

## 独立 STUN

linkx-stun 独立使用公网 IPv4 的 UDP 和 TCP 3478，只回答地址映射查询。仅首次安装时执行 `bash scripts/deploy-stun.sh`。已部署时可单独验证。

```sh
(cd cloud && LINKX_PUBLIC_STUN=1 go test -count=1 -v -run TestPublicBinding ./cmd/linkx-stun)
```
