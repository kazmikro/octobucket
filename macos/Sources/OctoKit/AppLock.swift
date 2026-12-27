import Foundation
import Observation

/// The application lock of the macOS client. The backend's lock checks the
/// user through polkit, which macOS does not have, so on macOS the client
/// locks itself (an exception to "all logic in the backend", decided for this
/// client); the rules are the backend's (docs/rpc.md, Application lock):
/// the same settings and defaults, turning the lock on or off only after the
/// user is checked, a lock that cannot check the user turned off without a
/// check, and an app whose lock is on starts locked.
@MainActor
@Observable
public final class AppLock {
    public struct Settings: Codable, Equatable, Sendable {
        public var enabled = false
        public var onScreenLock = true
        /// 0…720; 0: no idle lock.
        public var idleMinutes = 15
        public var onMinimize = false

        public init() {}
    }

    public enum Trigger: String, Sendable {
        case manual, screenLock, idle, minimized
    }

    public static let maxIdleMinutes = 720

    public private(set) var settings: Settings
    public private(set) var locked: Bool
    /// Why it locked last.
    public private(set) var trigger: Trigger?
    public private(set) var checking = false

    /// Whether the user can be checked at all (a password or Touch ID).
    public var canCheck: Bool { available() }

    @ObservationIgnored private let store: UserDefaults
    @ObservationIgnored private let available: () -> Bool
    @ObservationIgnored private let authenticate: (String) async -> Bool
    private static let key = "appLock"

    public init(
        store: UserDefaults = .standard, available: @escaping () -> Bool,
        authenticate: @escaping (String) async -> Bool
    ) {
        self.store = store
        self.available = available
        self.authenticate = authenticate
        var s = Settings()
        if let data = store.data(forKey: Self.key), let saved = try? JSONDecoder().decode(Settings.self, from: data) {
            s = saved
        }
        settings = s
        locked = s.enabled
        trigger = s.enabled ? .manual : nil
    }

    /// Turns the lock on or off after checking the user; turning it off needs
    /// no check when the user cannot be checked. False when refused.
    @discardableResult
    public func setEnabled(_ on: Bool, reason: String) async -> Bool {
        guard on != settings.enabled, !locked else { return false }
        if on || available() {
            guard available(), await check(reason) else { return false }
        }
        var s = settings
        s.enabled = on
        save(s)
        return true
    }

    /// The other settings change without a check; refused while locked.
    public func update(onScreenLock: Bool? = nil, idleMinutes: Int? = nil, onMinimize: Bool? = nil) {
        guard !locked else { return }
        var s = settings
        if let v = onScreenLock { s.onScreenLock = v }
        if let v = idleMinutes { s.idleMinutes = min(max(v, 0), Self.maxIdleMinutes) }
        if let v = onMinimize { s.onMinimize = v }
        save(s)
    }

    /// Locks now (⌘L); nothing when the lock is off.
    public func lock() {
        guard settings.enabled else { return }
        locked = true
        trigger = .manual
    }

    /// What only the client sees: locks when the settings ask for it.
    public func fire(_ t: Trigger) {
        guard settings.enabled, !locked else { return }
        let wanted =
            switch t {
            case .manual: true
            case .screenLock: settings.onScreenLock
            case .idle: settings.idleMinutes > 0
            case .minimized: settings.onMinimize
            }
        guard wanted else { return }
        locked = true
        trigger = t
    }

    /// Locks whatever the settings say: pictures of the app (OCTOBUCKET_SNAPSHOT) only.
    public func debugLock() {
        locked = true
        trigger = .manual
    }

    /// Unlocks after checking the user.
    @discardableResult
    public func unlock(reason: String) async -> Bool {
        guard locked, available(), await check(reason) else { return false }
        locked = false
        return true
    }

    /// Turns the lock off while locked without a check, only when the user
    /// cannot be checked (as the backend's `lock.disable`).
    @discardableResult
    public func disableUnchecked() -> Bool {
        guard locked, !available() else { return false }
        var s = settings
        s.enabled = false
        save(s)
        locked = false
        return true
    }

    private func check(_ reason: String) async -> Bool {
        guard !checking else { return false }
        checking = true
        defer { checking = false }
        return await authenticate(reason)
    }

    private func save(_ s: Settings) {
        settings = s
        if let data = try? JSONEncoder().encode(s) {
            store.set(data, forKey: Self.key)
        }
    }
}
