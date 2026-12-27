import Foundation
import Testing
import OctoRPC
@testable import OctoKit

/// rclone as octod finds it: `$OCTOD_RCLONE`, else on PATH.
let rcloneAvailable: Bool = {
    let env = ProcessInfo.processInfo.environment
    if let p = env["OCTOD_RCLONE"], FileManager.default.isExecutableFile(atPath: p) {
        return true
    }
    return (env["PATH"] ?? "").split(separator: ":").contains {
        FileManager.default.isExecutableFile(atPath: "\($0)/rclone")
    }
}()

@MainActor
@Suite(.serialized, .enabled(if: octodPath != nil && rcloneAvailable, "needs OCTOD_PATH (scripts/test.sh) and rclone"))
struct JobsTests {
    @Test func validateDryRunRunAndConfirmDeletes() async throws {
        let s = PathsStand()
        try await s.start(files: ["dest/"])
        defer { Task { await s.stop() } }
        let api = s.api
        let jobs = Jobs(api: api)
        var finished: [String] = []
        jobs.onRunFinished = { finished.append($0.run?.state ?? "") }

        let src = FileManager.default.temporaryDirectory.appending(path: "octo-job-\(UUID().uuidString)")
        let defaults = try await api.jobDefaults()
        var input = JobInput(
            name: "site", mode: .sync, source: .local(src.path),
            dest: .connection(s.connectionId, bucket: nil, prefix: "dest/"), options: defaults.options)
        #expect(try await api.jobValidate(input).reason == "jobSourceNotFound")
        for i in 0..<12 {
            try FileManager.default.createDirectory(at: src, withIntermediateDirectories: true)
            try Data("file \(i)".utf8).write(to: src.appending(path: "f\(i).txt"))
        }
        #expect(try await api.jobValidate(input).reason == nil)
        let job = try await api.jobCreate(input)
        jobs.put(job)
        // No dry run yet: it cannot run (absent canRun is false).
        #expect(jobs.job(job.id)?.canRun != true)

        let plan = try await api.jobDryRun(id: job.id)
        #expect(plan.add == 12)
        #expect(plan.confirmReason == nil)
        try await until { jobs.job(job.id)?.canRun == true }
        _ = try await api.jobRun(id: job.id)
        try await until(.seconds(60)) { jobs.job(job.id)?.run?.active == false && jobs.job(job.id)?.run?.state != "idle" }
        #expect(jobs.job(job.id)?.run?.state == "done")
        #expect(finished == ["done"])
        #expect(FileManager.default.fileExists(atPath: s.root.appending(path: "dest/f11.txt").path))

        // Most of the destination would go: the run needs the number confirmed.
        for i in 0..<11 {
            try FileManager.default.removeItem(at: src.appending(path: "f\(i).txt"))
        }
        let deleting = try await api.jobDryRun(id: job.id)
        #expect(deleting.delete == 11)
        #expect(deleting.confirmReason == "jobMostDeleted")
        do {
            _ = try await api.jobRun(id: job.id)
            Issue.record("ran without the confirmation")
        } catch let e as RPCError {
            #expect(e.detail == "jobMostDeleted")
        }
        _ = try await api.jobRun(id: job.id, confirmDeletes: deleting.delete)
        try await until(.seconds(60)) { jobs.job(job.id)?.run?.active == false && finished.count == 2 }
        #expect(!FileManager.default.fileExists(atPath: s.root.appending(path: "dest/f0.txt").path))

        input.name = "renamed"
        _ = try await api.jobUpdate(id: job.id, input)
        try await api.jobDelete(id: job.id)
        try await until { jobs.job(job.id) == nil }
    }
}
