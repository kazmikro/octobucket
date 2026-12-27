// SPDX-License-Identifier: Apache-2.0
// Case 2.17: S3VersionModel and S3DeletedModel against octod + the S3 stand.
#include "testenv.h"
#include "versionmodels.h"

#include <QAbstractItemModelTester>

using namespace Qt::StringLiterals;

class TestVersionModels : public QObject
{
    Q_OBJECT

    QTemporaryDir m_cfg;
    BackendProcess m_backend{nullptr};
    QString m_conn;
    QString m_fixture;

    // Waits until all pages are loaded; returns the number of page loads.
    int loadAll(PagedListModel &m)
    {
        QSignalSpy pages(&m, &PagedListModel::pageLoaded);
        if (!pages.wait(10000)) {
            return -1;
        }
        while (m.hasMore() || m.isLoading()) {
            if (m.canFetchMore({})) {
                m.fetchMore({});
            }
            if (m.isLoading() && !pages.wait(10000)) {
                return -1;
            }
        }
        return int(pages.size());
    }

    QVariant at(const QAbstractItemModel &m, int row, const QByteArray &role)
    {
        return m.data(m.index(row, 0), m.roleNames().key(role));
    }

private Q_SLOTS:
    void initTestCase()
    {
        QVERIFY2(TestEnv::startBackend(m_backend, m_cfg), "octod did not start");
        m_conn = TestEnv::createConnection(m_backend);
        QVERIFY(!m_conn.isEmpty());
        m_fixture = TestEnv::versionedFixture(m_backend, m_conn,
                                              {u"d/a.txt"_s, u"d/b.txt"_s, u"d/c.txt"_s, u"d/sub/e.txt"_s, u"z.txt"_s},
                                              {u"d/live.txt"_s});
        QVERIFY(!m_fixture.isEmpty());
    }

    void cleanupTestCase()
    {
        TestEnv::dropBucket(m_backend, m_conn, m_fixture);
    }

    void keyHistory()
    {
        VersionModel m;
        QAbstractItemModelTester tester(&m, QAbstractItemModelTester::FailureReportingMode::QtTest);
        m.setBackend(&m_backend);
        m.setConnectionId(m_conn);
        m.setBucket(u"seed-versioned"_s);
        m.setKey(u"config/app.yaml"_s);
        QCOMPARE(loadAll(m), 1);
        QCOMPARE(m.count(), 4);
        QVERIFY(at(m, 0, "isDeleteMarker").toBool());
        QVERIFY(at(m, 0, "isLatest").toBool());
        for (int r = 1; r < 4; ++r) {
            QVERIFY(!at(m, r, "isDeleteMarker").toBool());
            QVERIFY(at(m, r - 1, "lastModified").toDateTime() >= at(m, r, "lastModified").toDateTime());
            QCOMPARE(at(m, r, "size").toLongLong(), 11);
        }
    }

    void folderView()
    {
        VersionModel m;
        QAbstractItemModelTester tester(&m, QAbstractItemModelTester::FailureReportingMode::QtTest);
        m.setBackend(&m_backend);
        m.setConnectionId(m_conn);
        m.setBucket(m_fixture);
        QCOMPARE(loadAll(m), 1);
        // root: folder d/ + z.txt (version + delete marker)
        QCOMPARE(m.count(), 3);
        QVERIFY(at(m, 0, "isFolder").toBool());
        QCOMPARE(at(m, 0, "key").toString(), u"d/"_s);
        QCOMPARE(at(m, 1, "name").toString(), u"z.txt"_s);
        QVERIFY(at(m, 1, "isDeleteMarker").toBool());

        QSignalSpy pages(&m, &PagedListModel::pageLoaded);
        m.setPrefix(u"d/"_s);
        QVERIFY(pages.wait(5000));
        QCOMPARE(at(m, 0, "key").toString(), u"d/sub/"_s);
        QCOMPARE(at(m, 1, "name").toString(), u"a.txt"_s); // relative to the prefix
        QCOMPARE(m.count(), 1 + 3 * 2 + 1); // sub/ + 3 deleted keys × 2 + live.txt
    }

    void deletedPagination()
    {
        DeletedModel m;
        QAbstractItemModelTester tester(&m, QAbstractItemModelTester::FailureReportingMode::QtTest);
        m.setBackend(&m_backend);
        m.setPageSize(2);
        m.setConnectionId(m_conn);
        m.setBucket(m_fixture);
        QVERIFY(loadAll(m) >= 3);
        QCOMPARE(m.count(), 5);
        QStringList keys;
        for (int r = 0; r < m.count(); ++r) {
            keys << at(m, r, "key").toString();
            QCOMPARE(at(m, r, "versionCount").toInt(), 1);
            QCOMPARE(at(m, r, "markers").toInt(), 1);
            QVERIFY(!at(m, r, "lastVersionId").toString().isEmpty());
        }
        QCOMPARE(keys, QStringList({u"d/a.txt"_s, u"d/b.txt"_s, u"d/c.txt"_s, u"d/sub/e.txt"_s, u"z.txt"_s}));

        // prefix filter is recursive
        DeletedModel sub;
        sub.setBackend(&m_backend);
        sub.setConnectionId(m_conn);
        sub.setBucket(m_fixture);
        sub.setPrefix(u"d/"_s);
        QCOMPARE(loadAll(sub), 1);
        QCOMPARE(sub.count(), 4);
    }

    void selection()
    {
        DeletedModel m;
        m.setBackend(&m_backend);
        m.setConnectionId(m_conn);
        m.setBucket(m_fixture);
        QCOMPARE(loadAll(m), 1);
        m.select(1, PagedListModel::Toggle);
        m.select(3, PagedListModel::Toggle);
        QCOMPARE(m.selectedCount(), 2);
        QCOMPARE(m.currentRow(), 3);
        const QVariantList rows = m.selectedRows();
        QCOMPARE(rows.size(), 2);
        QCOMPARE(rows.at(0).toMap().value(u"key"_s).toString(), u"d/b.txt"_s);
        m.select(1, PagedListModel::Toggle);
        QCOMPARE(m.selectedCount(), 1);
        m.selectAll();
        QCOMPARE(m.selectedCount(), 5);
        m.setCurrent(0);
        QCOMPARE(m.currentRow(), 0);
        QCOMPARE(m.selectedCount(), 5); // current row doesn't touch the selection
        m.clearSelection();
        QCOMPARE(m.selectedCount(), 0);
    }

    void unversionedBucketIsEmpty()
    {
        DeletedModel m;
        m.setBackend(&m_backend);
        m.setConnectionId(m_conn);
        m.setBucket(u"seed-plain"_s);
        QCOMPARE(loadAll(m), 1);
        QCOMPARE(m.count(), 0);
        QVERIFY(m.errorString().isEmpty());
    }
};

QTEST_GUILESS_MAIN(TestVersionModels)
#include "tst_versionmodels.moc"
