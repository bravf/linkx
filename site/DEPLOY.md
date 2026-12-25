# LinkX 官网部署说明

- `site/` 是官网静态文件，公开入口为 `https://linkx.mushayu.com/`。
- 安装包位于 `site/downloads/`。部署脚本会将网站发布到阿里云 `/srv/linkx/current`，Nginx 独立配置只匹配 `linkx.mushayu.com`。
- HTTPS 使用 Certbot Webroot 申请的 Let's Encrypt 证书。
- 发现 API 放在同域名的 `/api/v1/`，由 Nginx 转发到只监听回环地址的 Go 服务。
- API 在内存交换 SDP，有效期五分钟。/api/v1/relay 仅配对两个持有同次信令一次性凭证的 WebSocket，凭证在应答后一分内有效。每台设备使用一个主连接和最多两个数据连接。全局主连接最多 48 个、数据连接最多 96 个，双向合计限速 1 MiB/s。API 关闭访问日志。服务仅允许回环网络，无法主动访问用户内网。
- `cloud/cmd/linkx-lab` 保留为固定角色、单节点的旧实验程序，不对公网开放。

## 公网地址映射

阿里云的 linkx-stun 独立于 HTTPS、发现和中继。安全组对公网 IPv4 分别开放 UDP 3478 和 TCP 3478。该服务只回答自身地址映射查询，采用固定大小的限流表、并发上限和读写期限，不保存查询者地址。每个 TCP 连接处理一个请求。服务端只有一个地址，不提供更换来源 IP 或端口的测试。桌面端 UDP 也使用 Cloudflare STUN。0.16.0 起 TCP 使用自建服务及 Cloudflare、Twilio 的 TCP 3478 映射查询，未启用第三方中继。

首次安装使用 `bash scripts/deploy-stun.sh`。若仅公网验证失败，先检查安全组，保留服务并单独重跑下面的验证命令。第一项独立验证自建服务，第二项验证桌面端实际收集地址。两者均不上传配对信息。

```sh
(cd cloud && LINKX_PUBLIC_STUN=1 go test -count=1 -v -run TestPublicBinding ./cmd/linkx-stun)
(cd apps/direct && LINKX_PUBLIC_STUN=1 go test -count=1 -v -run TestOnlineSTUNGather .)
```

## 0.19.0 中继预算

所有主连接和数据连接共同使用全服限速器，两个方向均计入。每对设备的三条连接另共享同一设备对预算。未设置环境变量时，全服和每对设备上限均为 1 MiB/s。生产保留这一设置。部署时先更新发现和中继服务，再发布官网。长轮询最多等待 3 秒，反向代理的读取超时应高于这一时间。

## 发布

发布时从对应版本的 README.txt 生成 /guide.html 和带 UTF-8 BOM 的 /downloads/README.txt。官网的使用说明入口打开网页版，文本版保留原地址。修改使用说明请更新 apps/desktop/README.txt 并在打包时同步。

用 `bash scripts/deploy-relay.sh` 更新已有 LinkX 发现服务及其 Nginx 路径。重启会断开现有中继并清空短期信令，保留设备注册与异步申请。0.14.0 首次部署请先升级发现服务，确认 /api/v1/devices 接收 POST，再发布桌面包。脚本通过 systemd StateDirectory 为动态服务用户提供独立持久目录。设备号、公钥、屏蔽列表及加密申请存储在 /var/lib/linkx-discovery/devices.json，不要随静态网站发布。目录为单实例，使用原子替换，备份时保持访问权限。丢失目录会丢失设备号绑定。独立启动发现服务需要通过 -state 指定已创建的目录，未指定时仅保留原有信令功能。

从项目根目录执行 `bash scripts/package-desktop-release.sh`，挂载 DMG 并核对网络组件及 Windows 安装包，然后执行 `bash scripts/deploy-desktop-site.sh`。脚本同步安装包、比较版本和 SHA-256、原子切换网站并检查发现服务。不会替换 Nginx 配置或重启发现服务。发布后从公网重新下载 DMG 和 EXE 并与本地文件比较。旧的 deploy-linkx-aliyun.sh 属于早期原型。
