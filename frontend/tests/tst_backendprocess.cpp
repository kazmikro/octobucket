// SPDX-License-Identifier: Apache-2.0
// Cases 0.6–0.8 at the BackendProcess level, against a real octod.
#include "backendprocess.h"

#include <QElapsedTimer>
#include <QFile>
#include <QJsonObject>
#include <QSignalSpy>
#include <QTemporaryDir>
#include <QTest>

#include <cerrno>
#include <csignal>

using namespace Qt::StringLiterals;

namespace
{
// True while a process with this pid exists and is not a zombie.
bool processAlive(qint64 pid)
{
    if (pid <= 0) {
        return false;
    }
    if (::kill(pid_t(pid), 0) != 0 && errno == ESRCH) {
        return false;
    }
    QFile status(u"/proc/%1/status"_s.arg(pid));
    if (!status.open(QIODevice::ReadOnly)) {
        return false;
    }
    const QByteArray s = status.readAll();
    return !s.contains("State:\tZ");
}

QString writeScript(QTemporaryDir &dir, const QString &name, const QByteArray &body)
{
    const QString path = dir.filePath(name);
    QFile f(path);
    if (!f.open(QIODevice::WriteOnly)) {
        qFatal("cannot write %s", qPrintable(path));
    }
    f.write("#!/bin/sh\n" + body + "\n");
    f.close();
    f.setPermissions(QFile::ReadOwner | QFile::WriteOwner | QFile::ExeOwner);
    return path;
}
} // namespace

class TestBackendProcess : public QObject
{
    Q_OBJECT

    QTemporaryDir m_config;

private Q_SLOTS:
    void initTestCase()
    {
        if (!QFile::exists(QStringLiteral(OCTOD_TEST_PATH))) {
            QFAIL("octod not built; run `make backend` first");
        }
        QVERIFY(m_config.isValid());
        qputenv("OCTOD_CONFIG_DIR", m_config.path().toUtf8());
    }

    // A second backend on the same config directory refuses to start: the
    // state is "failed" at once, with no restarts, and the first one runs on.
    void secondBackendRefused()
    {
        BackendProcess first{nullptr};
        first.setProgram(QStringLiteral(OCTOD_TEST_PATH));
        QSignalSpy firstReady(&first, &BackendProcess::ready);
        first.start();
        QVERIFY(firstReady.wait(5000));

        BackendProcess second{nullptr};
        second.setProgram(QStringLiteral(OCTOD_TEST_PATH));
        second.setRestartDelayMs(10);
        QSignalSpy crashed(&second, &BackendProcess::crashed);
        QSignalSpy ready(&second, &BackendProcess::ready);
        second.start();
        QTRY_COMPARE_WITH_TIMEOUT(second.stateName(), u"failed"_s, 5000);
        QCOMPARE(second.startupFailure(), u"alreadyRunning"_s);
        QTRY_VERIFY_WITH_TIMEOUT(second.pid() == 0 || !processAlive(second.pid()), 3000);
        QTest::qWait(200);
        QCOMPARE(second.stateName(), u"failed"_s);
        QCOMPARE(crashed.size(), 0);
        QCOMPARE(ready.size(), 0);
        QVERIFY(first.isReady());

        first.stop();
        QSignalSpy readyAgain(&second, &BackendProcess::ready);
        second.restart();
        QVERIFY(readyAgain.wait(5000));
        QCOMPARE(second.startupFailure(), QString());
    }

    // The refusal is the notification, whatever the exit code.
    void startupFailedNotification()
    {
        QTemporaryDir dir;
        BackendProcess b{nullptr};
        b.setProgram(writeScript(dir, u"refused"_s,
                                 "echo '{\"jsonrpc\":\"2.0\",\"method\":\"startupFailed\","
                                 "\"params\":{\"code\":\"alreadyRunning\",\"message\":\"in use\"}}'\nexit 1"));
        b.setRestartDelayMs(10);
        QSignalSpy crashed(&b, &BackendProcess::crashed);
        b.start();
        QTRY_COMPARE_WITH_TIMEOUT(b.stateName(), u"failed"_s, 5000);
        QCOMPARE(b.startupFailure(), u"alreadyRunning"_s);
        QCOMPARE(b.lastError(), u"in use"_s);
        QTest::qWait(200);
        QCOMPARE(crashed.size(), 0);
    }

    // 0.6: start → hello handshake → ready; calls work.
    void startAndHandshake()
    {
        BackendProcess b{nullptr};
        b.setProgram(QStringLiteral(OCTOD_TEST_PATH));
        QSignalSpy ready(&b, &BackendProcess::ready);
        b.start();
        QCOMPARE(b.stateName(), u"starting"_s);
        QVERIFY(ready.wait(5000));
        QVERIFY(b.isReady());
        QVERIFY(!b.version().isEmpty());
        QVERIFY(b.pid() > 0);

        bool pong = false;
        b.call(u"ping"_s, QJsonValue(), [&](const QJsonValue &r, const RpcError &e) {
            QVERIFY(!e.isError());
            pong = r.toObject().value("pong"_L1).toBool();
        });
        QTRY_VERIFY_WITH_TIMEOUT(pong, 3000);

        RpcError err;
        b.call(u"no.such.method"_s, QJsonValue(), [&](auto, const RpcError &e) { err = e; });
        QTRY_COMPARE_WITH_TIMEOUT(err.kind, u"methodNotFound"_s, 3000);
    }

    // shutdown() does not block: the state is "stopping" until the backend has exited
    // by itself, and a backend that does not exit within the bound is terminated.
    void shutdownWaitsWithinBound()
    {
        BackendProcess b{nullptr};
        b.setProgram(QStringLiteral(OCTOD_TEST_PATH));
        QSignalSpy ready(&b, &BackendProcess::ready);
        QSignalSpy crashed(&b, &BackendProcess::crashed);
        b.start();
        QVERIFY(ready.wait(5000));
        b.shutdown();
        QCOMPARE(b.stateName(), u"stopping"_s);
        QTRY_COMPARE_WITH_TIMEOUT(b.stateName(), u"stopped"_s, 5000);
        QCOMPARE(crashed.size(), 0);

        // a backend that never gets to exit (stopped by SIGSTOP)
        b.setCleanupTimeoutMs(300);
        b.start();
        QVERIFY(ready.wait(5000));
        const qint64 pid = b.pid();
        ::kill(pid_t(pid), SIGSTOP);
        QElapsedTimer t;
        t.start();
        b.shutdown();
        QCOMPARE(b.stateName(), u"stopping"_s);
        QTRY_COMPARE_WITH_TIMEOUT(b.stateName(), u"stopped"_s, 5000);
        QVERIFY2(t.elapsed() >= 300, "terminated before the bound");
        QCOMPARE(crashed.size(), 0);
    }

    // 0.7: kill -9 → crash detected, pending calls fail, automatic restart.
    void crashAndAutoRestart()
    {
        BackendProcess b{nullptr};
        b.setProgram(QStringLiteral(OCTOD_TEST_PATH));
        b.setRestartDelayMs(50);
        QSignalSpy ready(&b, &BackendProcess::ready);
        QSignalSpy crashed(&b, &BackendProcess::crashed);
        b.start();
        QVERIFY(ready.wait(5000));
        const qint64 firstPid = b.pid();

        // A request in flight while the backend dies must complete with an error.
        // (debug.* is not enabled here, so use a normal call and kill before reading.)
        RpcError pendingErr;
        bool pendingDone = false;
        b.call(u"ping"_s, QJsonValue(), [&](auto, const RpcError &e) {
            pendingErr = e;
            pendingDone = true;
        });
        ::kill(pid_t(firstPid), SIGKILL);

        QTRY_VERIFY_WITH_TIMEOUT(crashed.size() == 1, 3000);
        QTRY_VERIFY_WITH_TIMEOUT(pendingDone, 3000);
        // The ping may have been answered before SIGKILL landed; either outcome is valid,
        // but an error must be the crash error.
        if (pendingErr.isError()) {
            QCOMPARE(pendingErr.kind, u"backendCrashed"_s);
        }
        QVERIFY(ready.wait(5000));
        QVERIFY(b.isReady());
        QVERIFY(b.pid() != firstPid);
        QCOMPARE(b.restartCount(), 1);
        QVERIFY(!processAlive(firstPid));
    }

    // Crash loop: after MaxAutoRestarts the state becomes "failed" and stays there.
    void crashLoopGivesUp()
    {
        QTemporaryDir dir;
        BackendProcess b{nullptr};
        b.setProgram(writeScript(dir, u"crashy"_s, "exit 3"));
        b.setRestartDelayMs(10);
        QSignalSpy crashed(&b, &BackendProcess::crashed);
        b.start();
        QTRY_COMPARE_WITH_TIMEOUT(b.stateName(), u"failed"_s, 5000);
        QCOMPARE(crashed.size(), BackendProcess::MaxAutoRestarts + 1);
        QVERIFY(b.lastError().contains(u"code 3"_s));

        RpcError err;
        b.call(u"ping"_s, QJsonValue(), [&](auto, const RpcError &e) { err = e; });
        QCOMPARE(err.kind, u"backendUnavailable"_s);
    }

    void missingBinaryFails()
    {
        BackendProcess b{nullptr};
        b.setProgram(u"/nonexistent/octod"_s);
        b.start();
        QTRY_COMPARE_WITH_TIMEOUT(b.stateName(), u"failed"_s, 3000);
        QVERIFY(!b.lastError().isEmpty());
    }

    // A backend of another protocol version is refused, said by the backend
    // (hello error) or found by the client (hello answer): no restart loop.
    void protocolMismatchFails_data()
    {
        QTest::addColumn<QByteArray>("reply");
        QTest::addColumn<QString>("backendVersion");
        QTest::newRow("refused by the backend")
            << QByteArray("{\"jsonrpc\":\"2.0\",\"id\":1,\"error\":{\"code\":-32000,\"message\":\"protocol mismatch\","
                          "\"data\":{\"kind\":\"protocol\",\"detail\":\"protocolMismatch\",\"params\":{\"client\":1,\"backend\":7}}}}")
            << u"7"_s;
        QTest::newRow("refused by the client")
            << QByteArray("{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"name\":\"fake\",\"version\":\"0\",\"protocolVersion\":99}}")
            << u"99"_s;
    }

    void protocolMismatchFails()
    {
        QFETCH(QByteArray, reply);
        QFETCH(QString, backendVersion);
        QTemporaryDir dir;
        BackendProcess b{nullptr};
        b.setProgram(writeScript(dir, u"other"_s, "read line\necho '" + reply + "'\nsleep 60"));
        b.setRestartDelayMs(10);
        QSignalSpy crashed(&b, &BackendProcess::crashed);
        QSignalSpy ready(&b, &BackendProcess::ready);
        b.start();
        QTRY_COMPARE_WITH_TIMEOUT(b.stateName(), u"failed"_s, 5000);
        QVERIFY2(b.lastError().contains(backendVersion), qPrintable(b.lastError()));
        QVERIFY2(b.lastError().contains(QString::number(BackendProcess::ProtocolVersion)), qPrintable(b.lastError()));
        QCOMPARE(crashed.size(), 0);
        QCOMPARE(ready.size(), 0);
    }

    // A process that never answers hello is killed after the timeout.
    void helloTimeout()
    {
        QTemporaryDir dir;
        BackendProcess b{nullptr};
        b.setProgram(writeScript(dir, u"mute"_s, "exec sleep 60"));
        b.setRestartDelayMs(60000); // don't restart within this test
        QSignalSpy crashed(&b, &BackendProcess::crashed);
        b.start();
        const qint64 pid = b.pid();
        QVERIFY(crashed.wait(BackendProcess::HelloTimeoutMs + 3000));
        QCOMPARE(b.stateName(), u"crashed"_s);
        QVERIFY(b.lastError().contains(u"did not respond"_s) || b.lastError().contains(u"crashed"_s));
        QTRY_VERIFY_WITH_TIMEOUT(!processAlive(pid), 2000);
    }

    // 0.8 (process level): stop() shuts the backend down gracefully, no zombie left.
    void stopLeavesNoProcess()
    {
        BackendProcess b{nullptr};
        b.setProgram(QStringLiteral(OCTOD_TEST_PATH));
        QSignalSpy ready(&b, &BackendProcess::ready);
        QSignalSpy crashed(&b, &BackendProcess::crashed);
        b.start();
        QVERIFY(ready.wait(5000));
        const qint64 pid = b.pid();
        QElapsedTimer t;
        t.start();
        b.stop();
        QVERIFY2(t.elapsed() < 2000, "graceful shutdown should be fast");
        QCOMPARE(b.stateName(), u"stopped"_s);
        QVERIFY(!processAlive(pid));
        QCOMPARE(crashed.size(), 0);
        b.stop(); // idempotent
    }

    // A backend that ignores shutdown/EOF/SIGTERM is still killed.
    void stopEscalatesToKill()
    {
        QTemporaryDir dir;
        // Answers hello and lock.state, then ignores everything (including SIGTERM).
        const QByteArray script =
            "trap '' TERM\n"
            "read line\n"
            "echo '{\"jsonrpc\":\"2.0\",\"id\":1,\"result\":{\"name\":\"fake\",\"version\":\"0\",\"protocolVersion\":1}}'\n"
            "read line\n"
            "echo '{\"jsonrpc\":\"2.0\",\"id\":2,\"result\":{\"locked\":false}}'\n"
            "while :; do sleep 1; done";
        BackendProcess b{nullptr};
        b.setProgram(writeScript(dir, u"stubborn"_s, script));
        QSignalSpy ready(&b, &BackendProcess::ready);
        b.start();
        QVERIFY(ready.wait(5000));
        const qint64 pid = b.pid();
        b.stop();
        QCOMPARE(b.stateName(), u"stopped"_s);
        QVERIFY(!processAlive(pid));
    }
};

QTEST_GUILESS_MAIN(TestBackendProcess)
#include "tst_backendprocess.moc"
