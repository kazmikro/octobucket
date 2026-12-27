import Foundation
import Testing
@testable import OctoRPC

/// octod built by scripts/test.sh; the tests that need it are skipped without.
let octodPath = ProcessInfo.processInfo.environment["OCTOD_PATH"]

/// A backend configuration for tests: -debug-api, the in-memory keyring, its
/// own config directory.
func testConfiguration(
    configDir: URL? = nil, protocolVersion: Int = BackendProcess.protocolVersion
) -> BackendProcess.Configuration {
    let dir =
        configDir
        ?? FileManager.default.temporaryDirectory
        .appending(path: "octobucket-test-\(UUID().uuidString)")
    var env = ProcessInfo.processInfo.environment
    env["OCTOD_CONFIG_DIR"] = dir.path
    env["OCTOD_KEYRING"] = "memory"
    return BackendProcess.Configuration(
        executable: octodPath.map { URL(fileURLWithPath: $0) },
        arguments: ["-debug-api"], environment: env, protocolVersion: protocolVersion,
        restartDelay: .milliseconds(50))
}

/// Waits until `condition` holds, failing the test after `timeout`.
@MainActor
func eventually(
    _ timeout: Duration = .seconds(10), sourceLocation: SourceLocation = #_sourceLocation,
    _ condition: () -> Bool
) async {
    let deadline = ContinuousClock.now + timeout
    while !condition() {
        if ContinuousClock.now > deadline {
            Issue.record("condition not met in time", sourceLocation: sourceLocation)
            return
        }
        try? await Task.sleep(for: .milliseconds(10))
    }
}

struct Slept: Decodable {
    var sleptMs: Int?
}

struct SleepParams: Encodable {
    var ms: Int
}

@MainActor
@Suite(.serialized, .enabled(if: octodPath != nil, "needs OCTOD_PATH (scripts/test.sh)"))
struct BackendProcessTests {
    @Test func startsAndAnswers() async throws {
        let b = BackendProcess(configuration: testConfiguration())
        b.start()
        await eventually { b.state == .ready }
        #expect(b.version != nil)
        #expect(b.pid != nil)
        #expect(b.readyCount == 1)
        let pong: Pong = try await b.call("ping")
        #expect(pong.pong)
        await b.shutdown()
        #expect(b.state == .stopped)
        #expect(b.pid == nil)
    }

    @Test func callBeforeReadyIsUnavailable() async throws {
        let b = BackendProcess(configuration: testConfiguration())
        await #expect(throws: RPCError.backendUnavailable()) {
            let _: Pong = try await b.call("ping")
        }
    }

    @Test func secondBackendOnTheSameDirectoryFailsWithoutRestart() async throws {
        let first = BackendProcess(configuration: testConfiguration())
        first.start()
        await eventually { first.state == .ready }
        let dir = try #require(first.configuration.environment["OCTOD_CONFIG_DIR"])
        let second = BackendProcess(
            configuration: testConfiguration(configDir: URL(fileURLWithPath: dir)))
        second.start()
        await eventually { second.state == .failed }
        #expect(second.failure == .startup(code: "alreadyRunning"))
        try await Task.sleep(for: .milliseconds(300))
        #expect(second.state == .failed)
        #expect(second.restartCount == 0)
        await first.shutdown()
    }

    @Test func protocolMismatchFailsWithoutRestart() async throws {
        let b = BackendProcess(configuration: testConfiguration(protocolVersion: 999))
        b.start()
        await eventually { b.state == .failed }
        #expect(b.failure == .protocolMismatch(client: 999, backend: BackendProcess.protocolVersion))
        await b.shutdown()
    }

    @Test func missingBinaryFails() async throws {
        var config = testConfiguration()
        config.executable = nil
        let b = BackendProcess(configuration: config)
        b.start()
        #expect(b.state == .failed)
        #expect(b.failure == .notFound)
    }

    @Test func crashFailsPendingCallsAndRestarts() async throws {
        let b = BackendProcess(configuration: testConfiguration())
        b.start()
        await eventually { b.state == .ready }
        let firstPid = try #require(b.pid)
        let pending = Task { () async throws -> Slept in
            try await b.call("debug.sleep", SleepParams(ms: 30_000))
        }
        try await Task.sleep(for: .milliseconds(100))
        kill(firstPid, SIGKILL)
        await #expect(throws: RPCError.backendCrashed()) { try await pending.value }
        await eventually { b.state == .ready && b.pid != firstPid }
        #expect(b.restartCount == 1)
        #expect(b.readyCount == 2)
        await b.shutdown()
    }

    @Test func givesUpAfterRepeatedCrashes() async throws {
        let b = BackendProcess(configuration: testConfiguration())
        b.start()
        for _ in 0...BackendProcess.maxAutoRestarts {
            await eventually { b.state == .ready }
            kill(try #require(b.pid), SIGKILL)
            await eventually { b.state != .ready }
        }
        await eventually { b.state == .failed }
        #expect(b.failure == .crashedTooOften)
        await b.restart()
        await eventually { b.state == .ready }
        await b.shutdown()
    }

    @Test func cancelingACallCancelsItInTheBackend() async throws {
        let b = BackendProcess(configuration: testConfiguration())
        b.start()
        await eventually { b.state == .ready }
        let call = Task { () async throws -> Slept in
            try await b.call("debug.sleep", SleepParams(ms: 30_000))
        }
        try await Task.sleep(for: .milliseconds(100))
        let started = ContinuousClock.now
        call.cancel()
        do {
            _ = try await call.value
            Issue.record("no error")
        } catch let e as RPCError {
            #expect(e.isCanceled)
        }
        #expect(ContinuousClock.now - started < .seconds(5))
        await b.shutdown()
    }

    @Test func shutdownStopsTheProcess() async throws {
        let b = BackendProcess(configuration: testConfiguration())
        b.start()
        await eventually { b.state == .ready }
        let pid = try #require(b.pid)
        await b.shutdown()
        #expect(b.state == .stopped)
        #expect(kill(pid, 0) != 0)
    }
}
