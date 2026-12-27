// SPDX-License-Identifier: Apache-2.0
// Cases 0.6/0.8 end-to-end: the real application binary (offscreen) starts its
// backend, and leaves no backend process behind however it exits.
#include <QElapsedTimer>
#include <QFile>
#include <QProcess>
#include <QRegularExpression>
#include <QTemporaryDir>
#include <QTest>

#include <cerrno>
#include <csignal>

using namespace Qt::StringLiterals;

namespace
{
bool processAlive(qint64 pid)
{
    if (pid <= 0 || (::kill(pid_t(pid), 0) != 0 && errno == ESRCH)) {
        return false;
    }
    QFile status(u"/proc/%1/status"_s.arg(pid));
    return status.open(QIODevice::ReadOnly) && !status.readAll().contains("State:\tZ");
}
} // namespace

class TestAppLifecycle : public QObject
{
    Q_OBJECT

    QTemporaryDir m_config;

    void launchApp(QProcess &app)
    {
        QProcessEnvironment env = QProcessEnvironment::systemEnvironment();
        env.insert(u"OCTOD_PATH"_s, QStringLiteral(OCTOD_TEST_PATH));
        env.insert(u"OCTOD_CONFIG_DIR"_s, m_config.path());
        env.insert(u"QT_QPA_PLATFORM"_s, u"offscreen"_s);
        env.insert(u"QT_FORCE_STDERR_LOGGING"_s, u"1"_s);
        env.insert(u"QT_LOGGING_RULES"_s, u"octobucket.backend.info=true"_s);
        app.setProcessEnvironment(env);
        app.setProcessChannelMode(QProcess::MergedChannels);
        app.start(QStringLiteral(OCTOBUCKET_APP_PATH), {});
    }

    // Starts the app and returns the backend pid parsed from its log.
    qint64 startApp(QProcess &app, QByteArray &log)
    {
        launchApp(app);
        if (!app.waitForStarted(5000)) {
            return -1;
        }
        static const QRegularExpression re(u"backend ready pid=(\\d+)"_s);
        QElapsedTimer t;
        t.start();
        while (t.elapsed() < 15000) {
            app.waitForReadyRead(200);
            log += app.readAll();
            const auto m = re.match(QString::fromUtf8(log));
            if (m.hasMatch()) {
                return m.captured(1).toLongLong();
            }
            if (app.state() == QProcess::NotRunning) {
                break;
            }
        }
        return -1;
    }

private Q_SLOTS:
    void initTestCase()
    {
        QVERIFY2(QFile::exists(QStringLiteral(OCTOD_TEST_PATH)), "octod not built; run `make backend`");
        QVERIFY(QFile::exists(QStringLiteral(OCTOBUCKET_APP_PATH)));
        QVERIFY(m_config.isValid());
    }

    // A second app on the same settings gets its backend refused once, does
    // not restart it, and the first app keeps its backend.
    void secondInstanceRefused()
    {
        QProcess first;
        QByteArray firstLog;
        const qint64 backendPid = startApp(first, firstLog);
        QVERIFY2(backendPid > 0, firstLog.constData());

        QProcess second;
        launchApp(second);
        QVERIFY(second.waitForStarted(5000));
        QByteArray log;
        QElapsedTimer t;
        t.start();
        while (t.elapsed() < 10000 && !log.contains("backend refused to start")) {
            second.waitForReadyRead(200);
            log += second.readAll();
        }
        QVERIFY2(log.contains("backend refused to start: \"alreadyRunning\""), log.constData());
        QTest::qWait(1000);
        log += second.readAll();
        QCOMPARE(log.count("starting \""), 1);
        QVERIFY2(!log.contains("backend ready"), log.constData());
        QVERIFY2(!log.contains(".qml:"), "QML warnings in application log");
        QCOMPARE(second.state(), QProcess::Running);
        QVERIFY(processAlive(backendPid));

        second.kill();
        second.waitForFinished(5000);
        ::kill(pid_t(first.processId()), SIGTERM);
        QVERIFY(first.waitForFinished(10000));
    }

    // Graceful quit (SIGTERM, as the session manager does) → backend shut down.
    void quitStopsBackend()
    {
        QProcess app;
        QByteArray log;
        const qint64 backendPid = startApp(app, log);
        QVERIFY2(backendPid > 0, log.constData());
        QVERIFY(processAlive(backendPid));

        ::kill(pid_t(app.processId()), SIGTERM);
        QVERIFY(app.waitForFinished(10000));
        log += app.readAll();
        QCOMPARE(app.exitStatus(), QProcess::NormalExit);
        QCOMPARE(app.exitCode(), 0);
        QVERIFY2(!processAlive(backendPid), "backend survived application quit");
        QVERIFY2(log.contains("application exiting"), log.constData());
        QVERIFY2(!log.contains(".qml:"), log.constData());
    }

    // Hard kill of the GUI → backend notices (PDEATHSIG / stdin EOF) and exits.
    void killedAppLeavesNoOrphan()
    {
        QProcess app;
        QByteArray log;
        const qint64 backendPid = startApp(app, log);
        QVERIFY2(backendPid > 0, log.constData());
        app.kill();
        QVERIFY(app.waitForFinished(5000));
        QTRY_VERIFY2_WITH_TIMEOUT(!processAlive(backendPid), "orphaned backend still running", 3000);
    }
};

QTEST_GUILESS_MAIN(TestAppLifecycle)
#include "tst_applifecycle.moc"
