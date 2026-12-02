# 复刻说明（Replica Notes）

本仓库是 [`MMitsuha/proxycat`](https://github.com/MMitsuha/proxycat)（ProxyCat）的完整复刻副本。

- 上游许可证：**MIT**（`LICENSE` 未改动）
- 复刻基线：`91dce5f64eb6ae148aaaae23e8cb50e29995556e`（2026-12-02，tag `0.1.1`）
- 保留：全部提交历史（构建号取自 `git rev-list --count`，历史不能浅克隆）、全部 tag、`mihomo` submodule gitlink

## 结构

| 路径 | 作用 |
| --- | --- |
| `libmihomo/` | Go 封装，gomobile 编成 `Frameworks/Libmihomo.xcframework`（PROXYCAT 的"核心"） |
| `mihomo/` | submodule → `MMitsuha/mihomo`（Meta 分支，内核本体） |
| `Pcat/` | iOS / macOS 宿主 App |
| `PcatExtension/` | Packet Tunnel 网络扩展（`com.apple.developer.networking.networkextension` / `packet-tunnel-provider`） |
| `PcatControl/` | iOS 控制中心开关扩展 |
| `ApplicationLibrary/` `Library/` | SwiftUI 界面、模型、存储、服务 |
| `tools/proxycat_build/` | `build.py` 实现（mihomo 构建、资源、xcodegen、xcodebuild 分阶段） |

「核心」不需要逆向：`libmihomo` + `mihomo` 就是明文 Go 源码，`python3 build.py libmihomo --target device` 直接编。

## 与上游同步

```bash
git fetch upstream && git merge upstream/main
git submodule update --init --recursive
git push origin main
```

## 构建（仅在 macOS 上）

```bash
brew install xcodegen go
go install golang.org/x/mobile/cmd/gomobile@latest golang.org/x/mobile/cmd/gobind@latest
gomobile init
git clone --recurse-submodules <this repo> && cd proxycat-replica
python3 build.py assets
python3 build.py all            # libmihomo + xcodegen
open ProxyCat.xcodeproj
```

未签名 IPA：`.github/workflows/ios-unsigned.yml`（`workflow_dispatch`，可选 runner label），产物 artifact 名 `ProxyCat-iOS-unsigned`。

## 签名前提（重要）

App 与扩展带以下 entitlement，**免费 Apple ID 无法签发**：

- `com.apple.developer.networking.networkextension` = `packet-tunnel-provider`（VPN 必需）
- `com.apple.security.application-groups` = `group.io.proxycat`
- `com.apple.developer.icloud-container-identifiers`

所以未签名 IPA 只能：付费开发者证书（$99）签名并配置 Network Extension + App Group，或用 TrollStore（不受签名约束）安装。免费证书装上能开界面，但 VPN 起不来。
