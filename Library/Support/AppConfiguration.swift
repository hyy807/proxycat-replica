import Foundation


/// Bundle IDs and the App Group are *derived at runtime* so the build stays
/// signer-agnostic: whoever signs the IPA (own Xcode archive, a sideloading
/// tool, a signing service) may hand out its own Bundle IDs, App Group and
/// team prefix, and the app keeps working without a rebuild.
///
/// Resolution order for every value:
///   1. explicit Info.plist override (signers can inject these without code)
///   2. the value actually burned into this binary / installed bundle
///   3. the historical `io.proxycat` defaults (source builds)
public enum AppConfiguration {
    // MARK: - Info.plist override keys

    /// Optional: pin the App Group. Example value `group.ABCDE12345.proxycat`.
    public static let appGroupInfoKey = "ProxyCatAppGroupID"
    /// Optional: pin the Packet Tunnel extension bundle id.
    public static let extensionBundleIDInfoKey = "ProxyCatExtensionBundleID"
    /// Optional: pin the iCloud container id.
    public static let iCloudContainerInfoKey = "ProxyCatICloudContainerID"

    // MARK: - Derived values

    /// `true` when this process is an app extension (.appex).
    static let isExtensionProcess = Bundle.main.bundlePath.hasSuffix(".appex")

    /// Bundle id of the *containing* app, even when read from an extension.
    public static let appBundleID: String = {
        if let pinned = infoString("CFBundleIdentifier"), !isExtensionProcess {
            return pinned
        }
        guard let own = Bundle.main.bundleIdentifier else { return "io.proxycat.Pcat" }
        guard isExtensionProcess else { return own }
        // io.proxycat.Pcat.PcatExtension -> io.proxycat.Pcat
        if let dot = own.lastIndex(of: ".") { return String(own[own.startIndex..<dot]) }
        return own
    }()

    /// Bundle id of the Packet Tunnel extension actually installed in this app.
    public static let extensionBundleID: String = {
        if let pinned = infoString(extensionBundleIDInfoKey), !pinned.isEmpty {
            return pinned
        }
        if isExtensionProcess, let own = Bundle.main.bundleIdentifier,
           tunnelExtensionPointIdentifier(in: Bundle.main) != nil {
            return own
        }
        if let found = firstPacketTunnelExtensionID() { return found }
        return appBundleID + ".PcatExtension"
    }()

    /// App Group granted by the signing profile, so a signer that assigns its
    /// own group (e.g. `group.57234YHGTV.8FK1`) still gets a working container.
    /// Host and extension may be signed with different profiles, so preference
    /// goes to a group whose container actually resolves on this device.
    public static let appGroupID: String = {
        if let pinned = infoString(appGroupInfoKey), !pinned.isEmpty {
            return pinned
        }
        let granted = entitlementStrings("com.apple.security.application-groups")
        let usable = granted.filter {
            FileManager.default.containerURL(forSecurityApplicationGroupIdentifier: $0) != nil
        }
        if let best = usable.first(where: { $0.lowercased().contains("proxycat") }) {
            return best
        }
        if let first = usable.first { return first }
        if let best = granted.first(where: { $0.lowercased().contains("proxycat") }) {
            return best
        }
        if let first = granted.first { return first }
        return "group.io.proxycat"
    }()

    /// iCloud container id from the profile, else the historical default.
    public static let iCloudContainerID: String = {
        if let pinned = infoString(iCloudContainerInfoKey), !pinned.isEmpty {
            return pinned
        }
        if let granted = entitlementStrings("com.apple.developer.icloud-container-identifiers").first {
            return granted
        }
        return "iCloud.\(appBundleID)"
    }()

    /// Everything the running binary was signed with, for the diagnostics pane.
    public static var signingSnapshot: [String: String] {
        [
            "appBundleID": appBundleID,
            "extensionBundleID": extensionBundleID,
            "appGroupID": appGroupID,
            "iCloudContainerID": iCloudContainerID,
            "application-identifier": entitlementString("application-identifier") ?? "(none)",
            "team-identifier": entitlementString("com.apple.developer.team-identifier") ?? "(none)",
            "networkextension": (entitlementStrings("com.apple.developer.networking.networkextension").joined(separator: ",")).isEmpty
                ? "(none)" : entitlementStrings("com.apple.developer.networking.networkextension").joined(separator: ","),
            "app-groups": entitlementStrings("com.apple.security.application-groups").joined(separator: ","),
        ]
    }

    // MARK: - Helpers

    private static func infoString(_ key: String) -> String? {
        Bundle.main.object(forInfoDictionaryKey: key) as? String
    }

    private static func firstPacketTunnelExtensionID() -> String? {
        guard let plugins = Bundle.main.builtInPlugInsURL,
              let items = try? FileManager.default.contentsOfDirectory(
                at: plugins, includingPropertiesForKeys: nil
              ) else { return nil }
        for url in items where url.pathExtension == "appex" {
            guard let bundle = Bundle(url: url) else { continue }
            if tunnelExtensionPointIdentifier(in: bundle) != nil {
                return bundle.bundleIdentifier
            }
        }
        return nil
    }

    private static func tunnelExtensionPointIdentifier(in bundle: Bundle) -> String? {
        let ext = bundle.object(forInfoDictionaryKey: "NSExtension") as? [String: Any]
        let point = ext?["NSExtensionPointIdentifier"] as? String
        return point == "com.apple.networkextension.packet-tunnel" ? point : nil
    }

    // MARK: - Entitlements of this process
    //
    // The iOS public SDK exposes no SecTask* API, so the entitlements are read
    // from the profile that signed this bundle (`embedded.mobileprovision`).
    // That file is present in every sideloaded / enterprise / development
    // build — exactly the ones whose IDs are assigned by the signer.
    // App Store builds strip it; there the historical defaults hold.

    /// `true` when the signing profile granted an iCloud container. Profiles
    /// issued by a signing service usually do not, so the UI hides the switch.
    public static var hasICloudEntitlement: Bool {
        !entitlementStrings("com.apple.developer.icloud-container-identifiers").isEmpty
    }

    /// Entitlements granted by the profile embedded in this bundle.
    /// Write-once, read-only afterwards, hence `nonisolated(unsafe)`.
    nonisolated(unsafe) static let profileEntitlements: [String: Any] = loadProfileEntitlements()

    private static func loadProfileEntitlements() -> [String: Any] {
        let urls = [
            Bundle.main.bundleURL.appendingPathComponent("embedded.mobileprovision"),
            Bundle.main.bundleURL.deletingLastPathComponent()
                .appendingPathComponent("embedded.mobileprovision"),
        ]
        for url in urls {
            guard let data = try? Data(contentsOf: url) else { continue }
            guard let open = data.range(of: Data("<?xml".utf8)),
                  let close = data.range(of: Data("</plist>".utf8)),
                  open.lowerBound < close.upperBound else { continue }
            let xml = data[open.lowerBound..<close.upperBound]
            guard let plist = try? PropertyListSerialization.propertyList(
                from: Data(xml), options: [], format: nil
            ) as? [String: Any] else { continue }
            if let ents = plist["Entitlements"] as? [String: Any] { return ents }
        }
        return [:]
    }

    private static func entitlementString(_ key: String) -> String? {
        profileEntitlements[key] as? String
    }

    private static func entitlementStrings(_ key: String) -> [String] {
        if let list = profileEntitlements[key] as? [String] { return list }
        if let one = profileEntitlements[key] as? String { return [one] }
        return []
    }


    public static var supportsVPN: Bool {
        #if os(macOS)
        Bundle.main.object(forInfoDictionaryKey: "ProxyCatVPNEnabled") as? String != "NO"
        #else
        true
        #endif
    }

    /// Filename of the Unix-domain command socket placed in the App
    /// Group container. The Network Extension's gRPC command server
    /// listens here; the host app's CommandClient dials it.
    public static let commandSocketName = "command.sock"

    /// Filename of the Unix-domain socket where mihomo's REST controller
    /// listens (in addition to its HTTP loopback for the in-app web UI).
    /// The extension-side `ControllerRequest` RPC uses this private
    /// socket to talk to /proxies, /connections, /group/.../delay etc. —
    /// keeping the host's native UI off the loopback listener the user
    /// can toggle off.
    public static let controllerSocketName = "controller.sock"

    /// Loopback port mihomo's HTTP controller binds when the user has not
    /// disabled the Web Controller. Keep in sync with `applyControllerPolicy`
    /// in libmihomo/binding.go.
    public static let webControllerPort = 9090

    /// In-app Web UI entry point served by the bundled metacubexd assets.
    public static var webUIURL: URL? {
        URL(string: "http://127.0.0.1:\(webControllerPort)/ui/")
    }

    /// Filename of the shared runtime-settings JSON. Written by the host
    /// app whenever the user toggles a preference or switches the active
    /// profile; read directly by the Go core on every Start / Reload so
    /// the host and extension stay in lock-step. Holds the active
    /// profile UUID alongside the runtime preference fields — one file
    /// is the cross-process source of truth for everything the Go core
    /// needs at lifecycle events.
    public static let runtimeSettingsFileName = "runtime_settings.json"

    /// Filename of the host-only settings JSON. Written by the host app
    /// for features the iOS side owns alone (e.g. on-demand rules
    /// configured on `NETunnelProviderManager`). The Go core never
    /// reads this file.
    public static let hostSettingsFileName = "host_settings.json"

    /// Filename of the local iCloud-sync metadata file. This is not
    /// backed up to iCloud; it records whether sync is enabled on this
    /// device and the checksum last reconciled with iCloud.
    public static let iCloudSyncStateFileName = "icloud_sync_state.json"

    /// Filename of the versioned iCloud snapshot. Stored under the app's
    /// iCloud Documents container and contains only user-authored
    /// profiles plus host/runtime settings. Logs, caches, usage history,
    /// MITM keys, and downloaded assets are intentionally excluded.
    public static let iCloudBackupFileName = "profile-settings-backup.json"

    /// Filename of the rolling daily-traffic log written by
    /// `DailyUsageStore`. Sits in the App Group root next to the other
    /// host-side JSONs; the Go core never touches it.
    public static let dailyUsageFileName = "daily_usage.json"

    /// Hidden marker inside `Logs/` containing the absolute path of the
    /// session log currently being written by the Network Extension.
    /// The host app reads this file when pruning or deleting saved logs;
    /// it cannot use `LibmihomoBridge.currentLogFilePath()` because that
    /// would query the host process' separate Go runtime.
    public static let activeLogMarkerFileName = ".active-log-path"

    /// Prefix for Swift-side per-session logs written by the Network
    /// Extension. Mihomo's Go-side log files keep using `mihomo-`.
    public static let proxyCatLogFilePrefix = "proxycat-"

    /// Hidden marker containing the active Swift-side session log path.
    /// Kept separate from `.active-log-path` so the Go persistence layer
    /// can keep its existing one-path marker format.
    public static let activeProxyCatLogMarkerFileName = ".active-proxycat-log-path"

    /// Filename of the profile catalog index. Lives inside
    /// `Profiles/` alongside the per-profile YAMLs and maps each
    /// profile UUID to its display name and on-disk filename. Written
    /// by `ProfileStore`; read by the Go core (libmihomo/binding.go)
    /// to resolve the active profile UUID from `runtime_settings.json`
    /// to a YAML path.
    public static let profileIndexFileName = "index.json"

    /// Posted by RuntimeSettings when the user changes a runtime
    /// preference *other than* log level (or when log level changes
    /// alongside another field). Subscribers (ExtensionEnvironment)
    /// react by asking the running tunnel to re-read
    /// runtime_settings.json and hot-apply via the heavyweight reload
    /// path (gRPC Reload RPC).
    public static let runtimeSettingsDidChange = Notification.Name("io.proxycat.RuntimeSettings.didChange")

    /// Posted by RuntimeSettings when only the log level changed.
    /// Currently only feeds iCloud sync: log level is a host-side
    /// display filter, so there is no IPC consumer — the running
    /// extension never needs to be told. Kept distinct from
    /// `runtimeSettingsDidChange` so the change does not falsely
    /// trigger the heavyweight tunnel Reload path.
    public static let runtimeLogLevelDidChange = Notification.Name("io.proxycat.RuntimeSettings.logLevelDidChange")

    /// Posted by HostSettingsStore whenever the user changes a
    /// host-only preference. Subscribers (ExtensionEnvironment) react by
    /// re-applying the relevant configuration to the
    /// NETunnelProviderManager (e.g. on-demand rules).
    public static let hostSettingsDidChange = Notification.Name("io.proxycat.HostSettings.didChange")
}
