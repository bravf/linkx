# LinkX 桌面客户端

两个系统共享同一套页面和 IPC 命令。主程序内嵌连接引擎。Windows 安装包注册 LinkX Network 服务，macOS 首次接入时安装系统组件。桌面进程保持普通用户权限，网络会话按需建立。构建 Mac 客户端前须先构建网络组件，其签名后的摘要会嵌入客户端。

先按根目录说明安装依赖和构建网络组件。下列命令从仓库根目录执行。Windows 示例使用本机已准备的 MinGW、NSIS 和匹配 Rust 工具链，环境脚本使用当前绝对目录。

```sh
bash scripts/easytier/build.sh aarch64-apple-darwin
(
  source target/win-tools/env.sh
  export DYLD_FALLBACK_LIBRARY_PATH="$PWD/target/win-tools/rust-gnu/lib"
  bash scripts/easytier/build.sh x86_64-pc-windows-gnu
)
bash scripts/easytier/desktop.sh aarch64-apple-darwin
bash scripts/easytier/desktop.sh x86_64-pc-windows-gnu
bash scripts/package-desktop-release.sh
python3 scripts/prepare-desktop-site.py
```

原生库需要 protoc、Rust 及平台编译工具。两个桌面包依次构建，共用 Vite 输出目录。每个平台在 target/easytier 下有单独的二进制产物和打包目录。组件在加载前检查 SHA-256 和 LinkX 专用 ABI。Mac 版执行 `LinkX.app/Contents/MacOS/linkx-desktop --verify-easytier` 可验证打包后是否能加载，成功时退出码为 0，不启动窗口或读取配对配置。

本机验收可用以下命令。仅联络节点可达时不得建立业务流。三设备测试通过回环传输模拟直连链路，使用原生库处理实际数据。

```sh
export LINKX_TEST_ET_LIBRARY="$PWD/target/easytier/aarch64-apple-darwin/libeasytier_ffi.dylib"
export LINKX_TEST_ET_SHA="$(shasum -a 256 "$LINKX_TEST_ET_LIBRARY" | cut -d' ' -f1)"
(cd apps/direct && go test -race -count=1 -timeout 100s ./internal/easytier)
(cd cloud && LINKX_INTEGRATION=1 go test -race -count=1 -timeout 200s -run '^TestRelayDesktopIntegration$' ./internal/signaling)
```

Mac 目标为 Apple 芯片 macOS 13 及以上，采用临时签名。Windows 目标为 x64，安装包包含 Wintun、许可及 WebView2Loader。当前没有发行签名和公证。安装和使用步骤见 [README.txt](README.txt)。
