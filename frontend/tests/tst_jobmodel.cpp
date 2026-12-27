// SPDX-License-Identifier: Apache-2.0
// Case 3.15: the Jobs model follows job.event / job.removed notifications and
// shows the backend's canRun / runBlocked (a sync needs a fresh dry run).
#include "jobmodel.h"
#include "testenv.h"

#include <QAbstractItemModelTester>
#include <QJsonObject>

using namespace Qt::StringLiterals;

class TestJobModel : public QObject
{
    Q_OBJECT

    QTemporaryDir m_cfg;
    QTemporaryDir m_src;
    BackendProcess m_backend{nullptr};
    QString m_conn;
    QString m_bucket;

    QJsonObject jobInput(const QString &name, const QString &mode)
    {
        return {
            {u"name"_s, name},
            {u"mode"_s, mode},
            {u"source"_s, QJsonObject{{u"type"_s, u"local"_s}, {u"path"_s, m_src.path()}}},
            {u"dest"_s, QJsonObject{{u"type"_s, u"connection"_s}, {u"connectionId"_s, m_conn}, {u"bucket"_s, m_bucket}, {u"prefix"_s, name}}},
        };
    }

    QVariant role(JobModel &m, const QString &id, int r)
    {
        return m.data(m.index(m.indexOf(id), 0), r);
    }

private Q_SLOTS:
    void initTestCase()
    {
        QVERIFY2(TestEnv::startBackend(m_backend, m_cfg), "octod did not start");
        m_conn = TestEnv::createConnection(m_backend);
        QVERIFY(!m_conn.isEmpty());
        m_bucket = TestEnv::versionedFixture(m_backend, m_conn, {});
        QVERIFY(!m_bucket.isEmpty());
        for (const char *f : {"a.txt", "b.txt"}) {
            QFile file(m_src.filePath(QString::fromLatin1(f)));
            QVERIFY(file.open(QIODevice::WriteOnly));
            file.write("data");
        }
    }

    void cleanupTestCase()
    {
        TestEnv::dropBucket(m_backend, m_conn, m_bucket);
    }

    void followsNotifications()
    {
        JobModel m;
        m.setNotificationsEnabled(false);
        m.setBackend(&m_backend);
        QAbstractItemModelTester tester(&m, QAbstractItemModelTester::FailureReportingMode::QtTest);
        QSignalSpy loaded(&m, &JobModel::loadingChanged);
        QTRY_VERIFY(!m.isLoading());
        const int before = m.count();

        // create → appears through job.event (no reload)
        const QString id = TestEnv::call(m_backend, u"job.create"_s, jobInput(u"sync-job"_s, u"sync"_s)).toObject().value(u"id"_s).toString();
        QVERIFY(!id.isEmpty());
        QTRY_COMPARE(m.count(), before + 1);
        QCOMPARE(role(m, id, JobModel::NameRole).toString(), u"sync-job"_s);
        QCOMPARE(role(m, id, JobModel::StateRole).toString(), u"idle"_s);
        QVERIFY(role(m, id, JobModel::RouteRole).toString().endsWith(m_bucket + u"/sync-job/"_s));

        // a sync without a dry run cannot start: the backend says so and why
        QVERIFY(!m.canRunJob(id));
        QVERIFY(!role(m, id, JobModel::CanRunRole).toBool());
        QCOMPARE(role(m, id, JobModel::RunBlockedRole).toString(), u"jobNoDryRun"_s);
        TestEnv::call(m_backend, u"job.dryRun"_s, {{u"id"_s, id}});
        QTRY_VERIFY(role(m, id, JobModel::PlanRole).isValid());
        QCOMPARE(role(m, id, JobModel::PlanRole).toMap().value(u"add"_s).toInt(), 2);
        QTRY_VERIFY(m.canRunJob(id));
        QCOMPARE(role(m, id, JobModel::RunBlockedRole).toString(), QString());

        // run → running → done, reported by runFinished; the plan is consumed
        QSignalSpy finished(&m, &JobModel::runFinished);
        TestEnv::call(m_backend, u"job.run"_s, {{u"id"_s, id}});
        QTRY_VERIFY_WITH_TIMEOUT(finished.size() == 1, 20000);
        QCOMPARE(finished.at(0).at(0).toString(), id);
        QCOMPARE(finished.at(0).at(2).toString(), u"done"_s);
        QCOMPARE(role(m, id, JobModel::StateRole).toString(), u"done"_s);
        QCOMPARE(role(m, id, JobModel::StatsRole).toMap().value(u"transfers"_s).toInt(), 2);
        QVERIFY(!role(m, id, JobModel::PlanRole).isValid());
        QVERIFY(!m.canRunJob(id));
        QCOMPARE(role(m, id, JobModel::RunBlockedRole).toString(), u"jobNoDryRun"_s);
        QCOMPARE(m.runningCount(), 0);

        // copy can start without a dry run
        const QString copyId = TestEnv::call(m_backend, u"job.create"_s, jobInput(u"copy-job"_s, u"copy"_s)).toObject().value(u"id"_s).toString();
        QTRY_VERIFY(m.indexOf(copyId) >= 0);
        QVERIFY(m.canRunJob(copyId));

        // delete → removed through job.removed
        TestEnv::call(m_backend, u"job.delete"_s, {{u"id"_s, copyId}});
        QTRY_COMPARE(m.indexOf(copyId), -1);
        TestEnv::call(m_backend, u"job.delete"_s, {{u"id"_s, id}});
        QTRY_COMPARE(m.count(), before);
    }

    void reloadOnStart()
    {
        const QString id = TestEnv::call(m_backend, u"job.create"_s, jobInput(u"existing"_s, u"copy"_s)).toObject().value(u"id"_s).toString();
        JobModel m;
        m.setNotificationsEnabled(false);
        m.setBackend(&m_backend);
        QTRY_VERIFY(m.indexOf(id) >= 0);
        QCOMPARE(m.get(id).toMap().value(u"name"_s).toString(), u"existing"_s);
        QCOMPARE(m.idAt(m.indexOf(id)), id);
        TestEnv::call(m_backend, u"job.delete"_s, {{u"id"_s, id}});
    }

    void notificationText()
    {
        const auto job = [](const QString &state, int transfers, qint64 bytes, int deletes, const QString &message = {}) {
            return QJsonObject{
                {u"name"_s, u"Site"_s},
                {u"run"_s,
                 QJsonObject{{u"state"_s, state},
                             {u"message"_s, message},
                             {u"stats"_s, QJsonObject{{u"transfers"_s, transfers}, {u"bytes"_s, double(bytes)}, {u"deletes"_s, deletes}}}}},
            };
        };
        auto n = JobModel::notificationText(job(u"done"_s, 180, 39'400'000, 0));
        QCOMPARE(n.title, u"Synchronization finished"_s);
        QVERIFY2(n.body.startsWith(u"“Site”: 180 files, "_s), qPrintable(n.body));
        QVERIFY2(n.body.endsWith(u" transferred"_s), qPrintable(n.body));

        n = JobModel::notificationText(job(u"done"_s, 1, 10, 2));
        QCOMPARE(n.body, u"“Site”: 1 file, 10 B transferred, 2 files deleted"_s);

        n = JobModel::notificationText(job(u"done"_s, 0, 0, 0));
        QCOMPARE(n.body, u"“Site”: everything was already up to date"_s);

        n = JobModel::notificationText(job(u"failed"_s, 0, 0, 0, u"access denied"_s));
        QCOMPARE(n.title, u"Synchronization failed: “Site”"_s);
        QCOMPARE(n.body, u"access denied"_s);
    }
};

QTEST_GUILESS_MAIN(TestJobModel)
#include "tst_jobmodel.moc"
