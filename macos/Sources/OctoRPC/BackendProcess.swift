import Foundation
import Observation
import os

/// The octod child process and the client that talks to it (docs/rpc.md,
/// Lifecycle): starts it, says hello, restarts it after a crash (up to
/// `maxAutoRestarts` times) and stops it. Calls go through `call`; it answers
/// `backendUnavailable` unless the backend is ready.
@MainActor
@Observable
public final class BackendProcess {
    public enum State: String, Sendable {
        case stopped, starting, ready, crashed, failed, stopping
    }

    /// Why the backend is `failed`.
    public enum Failure: Equatable, Sendable {
        /// octod was not found (`Configuration.executable` is nil).
        case notFound
        /// octod could not be started.
        case launch(String)
        /// It speaks another protocol version.
        case protocolMismatch(client: Int, backend: Int?)
        /// It did not answer hello in time, or crashed, too often.
        case crashedTooOften
        /// It refused to start: `startupFailed` with this code (`alreadyRunning`).
        case startup(code: String)
    }

    public struct Configuration: Sendable {
        public var executable: URL?
        public var arguments: [String]
        public var environment: [String: String]
        public var protocolVersion: Int
        public var helloTimeout: Duration
        public var restartDelay: Duration

        public init(
            executable: URL? = Configuration.locateOctod(),
            arguments: [String] = [],
            environment: [String: String] = ProcessInfo.processInfo.environment,
            protocolVersion: Int = BackendProcess.protocolVersion,
            helloTimeout: Duration = .seconds(5),
            restartDelay: Duration = .milliseconds(500)
        ) {
            self.executable = executable
            self.arguments = arguments
            self.environment = environment
            self.protocolVersion = protocolVersion
            self.helloTimeout = helloTimeout
            self.restartDelay = restartDelay
        }

        /// `$OCTOD_PATH`, else the app bundle's `Contents/Helpers/octod`, else
        /// next to the executable, else `$PATH`.
        public static func locateOctod() -> URL? {
            let fm = FileManager.default
            let env = ProcessInfo.processInfo.environment
            var candidates: [URL] = []
            if let p = env["OCTOD_PATH"], !p.isEmpty {
                candidates.append(URL(fileURLWithPath: p))
            }
            candidates.append(Bundle.main.bundleURL.appending(path: "Contents/Helpers/octod"))
            if let exe = Bundle.main.executableURL {
                candidates.append(exe.deletingLastPathComponent().appending(path: "octod"))
            }
            for dir in (env["PATH"] ?? "").split(separator: ":") {
                candidates.append(URL(fileURLWithPath: String(dir)).appending(path: "octod"))
            }
            return candidates.first { fm.isExecutableFile(atPath: $0.path) }
        }
    }

    /// Must equal rpc.ProtocolVersion of the backend (checked by its tests).
    nonisolated public static let protocolVersion = 1
    nonisolated public static let maxAutoRestarts = 3
    /// The wait for octod to exit after `shutdown` before SIGTERM, when
    /// nothing is active; with something active the caller passes up to 45 s.
    nonisolated public static let quickShutdown: Duration = .seconds(3)
    nonisolated public static let cleanupShutdown: Duration = .seconds(45)

    public private(set) var state: State = .stopped
    public private(set) var failure: Failure?
    public private(set) var version: String?
    public private(set) var pid: Int32?
    public private(set) var locked = false
    public private(set) var restartCount = 0
    /// Increases every time the backend becomes ready (after a start or a
    /// restart, and after unlocking): what a client shows must be loaded again.
    public private(set) var readyCount = 0

    public var configuration: Configuration

    @ObservationIgnored private var process: Process?
    @ObservationIgnored private var stdin: FileHandle?
    @ObservationIgnored private var client: RPCClient?
    @ObservationIgnored private var generation = 0
    @ObservationIgnored private var subscribers: [UUID: AsyncStream<RPCNotification>.Continuation] = [:]
    @ObservationIgnored private var restartTask: Task<Void, Never>?
    @ObservationIgnored private let log = Logger(subsystem: "org.octobucket.Octobucket", category: "backend")

    public init(configuration: Configuration = Configuration()) {
        self.configuration = configuration
    }

    // MARK: Lifecycle

    public func start() {
        guard state == .stopped || state == .crashed || state == .failed else { return }
        restartTask?.cancel()
        restartTask = nil
        failure = nil
        launch()
    }

    /// Starts again after `failed` (the menu's Restart Backend), or now.
    public func restart() async {
        restartCount = 0
        if process != nil {
            await shutdown(timeout: Self.quickShutdown)
        }
        state = .stopped
        start()
    }

    /// Asks the backend to exit and waits for it (docs/rpc.md, Lifecycle 4):
    /// `shutdown`, stdin closed, then SIGTERM after `timeout`, SIGKILL 1 s later.
    public func shutdown(timeout: Duration = BackendProcess.quickShutdown) async {
        restartTask?.cancel()
        restartTask = nil
        guard let process, process.isRunning else {
            state = .stopped
            return
        }
        state = .stopping
        if let client {
            // Not awaited: the answer may never come from a backend that hangs.
            Task { _ = try? await client.call("shutdown", params: nil) }
        }
        try? stdin?.close()
        stdin = nil
        if await waitForExit(process, timeout: timeout) {
            return
        }
        process.terminate()
        if await waitForExit(process, timeout: .seconds(1)) {
            return
        }
        kill(process.processIdentifier, SIGKILL)
        _ = await waitForExit(process, timeout: .seconds(1))
    }

    // MARK: Calls

    /// Calls `method` with `params`; `backendUnavailable` unless ready.
    public func call<R: Decodable>(
        _ method: String, _ params: some Encodable, as type: R.Type = R.self
    ) async throws -> R {
        guard state == .ready, let client else {
            throw RPCError.backendUnavailable()
        }
        return try await call(client, method, params, as: type)
    }

    /// Calls `method` without params.
    public func call<R: Decodable>(_ method: String, as type: R.Type = R.self) async throws -> R {
        guard state == .ready, let client else {
            throw RPCError.backendUnavailable()
        }
        let line = try await client.call(method, params: nil)
        return try RPCClient.decodeResult(type, from: line)
    }

    /// Every notification from now on, of every backend generation, until the
    /// stream is no longer iterated.
    public func notifications() -> AsyncStream<RPCNotification> {
        let (stream, continuation) = AsyncStream.makeStream(of: RPCNotification.self)
        let id = UUID()
        subscribers[id] = continuation
        continuation.onTermination = { _ in
            Task { @MainActor [weak self] in self?.subscribers[id] = nil }
        }
        return stream
    }

    // MARK: Internals

    private func call<R: Decodable>(
        _ client: RPCClient, _ method: String, _ params: some Encodable, as type: R.Type
    ) async throws -> R {
        let data = try JSONEncoder.rpc.encode(params)
        let line = try await client.call(method, params: data)
        return try RPCClient.decodeResult(type, from: line)
    }

    private func launch() {
        guard let exe = configuration.executable else {
            fail(.notFound)
            return
        }
        generation += 1
        let gen = generation
        state = .starting
        locked = false

        let p = Process()
        p.executableURL = exe
        let level = configuration.environment["OCTOD_LOG_LEVEL"] ?? "info"
        p.arguments = ["-log-level", level] + configuration.arguments
        p.environment = configuration.environment
        let inPipe = Pipe(), outPipe = Pipe(), errPipe = Pipe()
        p.standardInput = inPipe
        p.standardOutput = outPipe
        p.standardError = errPipe

        let writer = inPipe.fileHandleForWriting
        let client = RPCClient { line in try writer.write(contentsOf: line) }
        p.terminationHandler = { proc in
            let status = proc.terminationStatus
            Task { @MainActor [weak self] in self?.exited(generation: gen, status: status) }
        }
        do {
            try p.run()
        } catch {
            fail(.launch(error.localizedDescription))
            return
        }
        process = p
        stdin = writer
        self.client = client
        pid = p.processIdentifier
        log.info("started octod \(p.processIdentifier) from \(exe.path, privacy: .public)")

        let stdout = Self.chunks(of: outPipe.fileHandleForReading)
        Task.detached {
            for await chunk in stdout {
                await client.feed(chunk)
            }
        }
        // octod logs JSON lines without secrets (docs/rpc.md, Transport).
        let stderr = Self.chunks(of: errPipe.fileHandleForReading)
        let log = self.log
        Task.detached {
            var framer = LineFramer()
            for await chunk in stderr {
                for line in framer.append(chunk).lines {
                    log.info("\(String(decoding: line, as: UTF8.self), privacy: .public)")
                }
            }
        }
        Task { [weak self] in
            for await n in client.notifications {
                self?.received(n, generation: gen)
            }
        }
        Task { [weak self] in await self?.handshake(client, generation: gen) }
    }

    /// What is read from `handle`, in order, until EOF.
    private nonisolated static func chunks(of handle: FileHandle) -> AsyncStream<Data> {
        let (chunks, sink) = AsyncStream.makeStream(of: Data.self)
        handle.readabilityHandler = { h in
            let data = h.availableData
            if data.isEmpty {
                h.readabilityHandler = nil
                sink.finish()
            } else {
                sink.yield(data)
            }
        }
        return chunks
    }

    private func handshake(_ client: RPCClient, generation gen: Int) async {
        struct Hello: Encodable {
            var client: String
            var protocolVersion: Int
        }
        struct HelloResult: Decodable {
            var version: String
            var protocolVersion: Int
            var pid: Int32
        }
        struct LockState: Decodable {
            var locked: Bool
        }
        let wanted = configuration.protocolVersion
        let clientName = "octobucket-macos/\(Bundle.main.shortVersion)"
        do {
            let hello: HelloResult = try await withTimeout(configuration.helloTimeout) {
                try await self.call(
                    client, "hello", Hello(client: clientName, protocolVersion: wanted),
                    as: HelloResult.self)
            }
            guard gen == generation else { return }
            guard hello.protocolVersion == wanted else {
                fail(.protocolMismatch(client: wanted, backend: hello.protocolVersion))
                return
            }
            version = hello.version
            let lock: LockState = try await withTimeout(configuration.helloTimeout) {
                let line = try await client.call("lock.state", params: nil)
                return try RPCClient.decodeResult(LockState.self, from: line)
            }
            guard gen == generation, state == .starting else { return }
            locked = lock.locked
            // A locked backend becomes ready when lock.changed unlocks it.
            if !locked {
                becomeReady()
            }
        } catch let e as RPCError where e.detail == "protocolMismatch" {
            guard gen == generation else { return }
            fail(.protocolMismatch(client: wanted, backend: e.params?["backend"]?.int))
        } catch {
            guard gen == generation, state == .starting else { return }
            // No hello in time: the start counts as a crash.
            log.error("backend handshake failed: \(error, privacy: .public)")
            process?.terminate()
        }
    }

    private func becomeReady() {
        state = .ready
        readyCount += 1
    }

    private func received(_ n: RPCNotification, generation gen: Int) {
        guard gen == generation else { return }
        switch n.method {
        case "startupFailed":
            struct Startup: Decodable {
                var code: String
            }
            let code = (try? n.params(Startup.self).code) ?? ""
            fail(.startup(code: code))
        case "lock.changed":
            struct Changed: Decodable {
                var locked: Bool
            }
            if let c = try? n.params(Changed.self) {
                locked = c.locked
                if !c.locked, state == .starting || state == .ready {
                    becomeReady()
                }
            }
        default:
            break
        }
        for s in subscribers.values {
            s.yield(n)
        }
    }

    private func exited(generation gen: Int, status: Int32) {
        guard gen == generation else { return }
        let client = self.client
        Task { await client?.failAll(.backendCrashed()) }
        self.client = nil
        process = nil
        stdin = nil
        pid = nil
        log.info("octod exited with status \(status)")
        switch state {
        case .stopping, .stopped:
            state = .stopped
        case .failed:
            break
        default:
            guard restartCount < Self.maxAutoRestarts else {
                fail(.crashedTooOften)
                return
            }
            restartCount += 1
            state = .crashed
            let delay = configuration.restartDelay * restartCount
            restartTask = Task { [weak self] in
                try? await Task.sleep(for: delay)
                guard !Task.isCancelled, let self, self.state == .crashed else { return }
                self.launch()
            }
        }
    }

    private func fail(_ f: Failure) {
        failure = f
        state = .failed
        log.error("backend failed: \(String(describing: f), privacy: .public)")
    }

    private func waitForExit(_ p: Process, timeout: Duration) async -> Bool {
        let clock = ContinuousClock()
        let deadline = clock.now + timeout
        while p.isRunning {
            if clock.now >= deadline {
                return false
            }
            try? await Task.sleep(for: .milliseconds(20))
        }
        // Let the termination handler record the exit first.
        while process === p {
            try? await Task.sleep(for: .milliseconds(5))
        }
        return true
    }
}

struct TimeoutError: Error {}

/// Runs `body`, canceling it after `timeout`.
func withTimeout<R: Sendable>(
    _ timeout: Duration, _ body: @escaping @Sendable () async throws -> R
) async throws -> R {
    try await withThrowingTaskGroup(of: R.self) { group in
        group.addTask { try await body() }
        group.addTask {
            try await Task.sleep(for: timeout)
            throw TimeoutError()
        }
        defer { group.cancelAll() }
        guard let first = try await group.next() else { throw TimeoutError() }
        return first
    }
}

extension Bundle {
    var shortVersion: String {
        infoDictionary?["CFBundleShortVersionString"] as? String ?? "dev"
    }
}
