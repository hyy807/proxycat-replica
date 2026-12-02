# 签名自适应（让签名方派发 ID）

原版把 Bundle ID 和 App Group 写死在 `AppConfiguration.swift` 里，所以只有用 `io.proxycat.*` 这组 ID 签名才能用；换成任何代签服务（它给你自己的 App ID / App Group）必然"VPN 秒断、无报错"。

本复刻改成**运行时自适应**：签名方派什么 ID，App 就用什么，不需要改代码重编。

## 取值顺序

| 值 | 1. Info.plist 覆盖 | 2. 运行时自动探测 | 3. 兜底 |
| --- | --- | --- | --- |
| App Bundle ID | — | `Bundle.main.bundleIdentifier`（扩展进程里自动去掉最后一段） | `io.proxycat.Pcat` |
| 扩展 Bundle ID | `ProxyCatExtensionBundleID` | 扫描 `PlugIns/*.appex`，取 `NSExtensionPointIdentifier == com.apple.networkextension.packet-tunnel` 的那个 | `<AppID>.PcatExtension` |
| App Group | `ProxyCatAppGroupID` | 读本进程 entitlements 的 `com.apple.security.application-groups`，优先含 `proxycat` 的，否则取第一个 | `group.io.proxycat` |
| iCloud 容器 | `ProxyCatICloudContainerID` | entitlements 的 `com.apple.developer.icloud-container-identifiers` | `iCloud.<AppID>` |

关键点：**扩展 Bundle ID 是从安装好的 `.appex` 里扫出来的**，所以签名方把扩展改名成 `com.foo.Bar.Ext`，宿主也会自动按 `com.foo.Bar.Ext` 去建立 `NETunnelProviderProtocol`，不再依赖写死的字符串。

## 已安装 VPN 配置的自愈

`ExtensionProfile.refreshManager()` 会对比已存 VPN 配置里的 `providerBundleIdentifier` 与实际扩展 ID，不一致就改写并回写系统配置。重签换 ID 后不用手动删旧配置。

## 诊断面板

设置 → 高级 → Diagnostics 现在显示：实际 App Bundle / App Group / 扩展 Bundle，以及本二进制签进去的 `application-identifier`、`team-identifier`、`networkextension`、`app-groups`。装上之后一眼就能看出签名对不对。

## entitlements 现在跟随构建变量

- `Pcat/Pcat.entitlements`、`PcatExtension/PcatExtension.entitlements`、`PcatControl/PcatControl.entitlements` 都用 `$(APP_GROUP_ID)`
- `project.yml` 的 `settings.base.APP_GROUP_ID` 默认 `group.io.proxycat`，签名时可用 `xcodebuild APP_GROUP_ID=group.XXX.proxycat` 覆盖
- **iCloud 容器 entitlement 已移除**：绝大多数代签 profile 不带 iCloud，留着会直接签名失败。没有该 entitlement 时 UI 里的 iCloud 同步开关会自动禁用并提示改用 WebDAV / `.maam`。

## 签名要求（不可绕过）

1. `packet-tunnel-provider` 必须在**扩展**的 App ID 上启用，且用该 App ID 的 profile 签扩展
2. 主 App 与扩展的 profile 必须是**各自独立的两份**（不能三件套共用一个）
3. App Group 两个 profile 都要包含（同一个组）

满足这三条，无论 Bundle ID / Team / App Group 叫什么，装上就能连。

## 自签名补充：注入 `FileImportFix.dylib`（从下一版开始）

自签名安装的 App 里 SwiftUI `fileImporter` 点文件没反应（代理配置的 `.yaml` / `.maam` 导入全废）。上游修复方案：把 `UIDocumentPickerViewController(forOpeningContentTypes:asCopy:)` 的 `asCopy` 强制为 `true`。

- 来源：<https://github.com/huami1314/FileImportFix>（MIT）
- 文件：`FileImportFix.dylib`，Mach-O universal（**arm64 + arm64e**），182 KB
- sha256：`af8079044d214f6cb364d643a121bd6004341f8b1e100ed52dd7df5afb6fcb53`
- 安装名：`/usr/lib/FileImportFix.dylib`；依赖 `UIKit` / `Foundation` / `UniformTypeIdentifiers`

注入方式（签名工具侧，不需要改本仓库代码）：

1. 把 `FileImportFix.dylib` 放进 `Payload/ProxyCat.app/`
2. 给主二进制 `ProxyCat` 加 `LC_LOAD_DYLIB`（`optool install -c load -p @executable_path/FileImportFix.dylib -t ProxyCat`，或签名工具自带的注入功能）
3. 与 App 一起重签；dylib 本身也必须签名（同一 Team，否则加载被拒）
4. 未签名 IPA 里不要预置——由签名工具在重签阶段注入

状态：build 246（`55c959e6…0461f`）及之前**未注入**；下一版修复版开始随包注入。
