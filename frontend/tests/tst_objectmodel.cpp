// SPDX-License-Identifier: Apache-2.0
// Case 1.16: S3ObjectModel against octod + the S3 stand (seed data).
#include "objectmodel.h"
#include "testenv.h"

#include <QAbstractItemModelTester>

using namespace Qt::StringLiterals;

class TestObjectModel : public QObject
{
    Q_OBJECT

    QTemporaryDir m_cfg;
    BackendProcess m_backend{nullptr};
    QString m_conn;

    // Waits until every page is loaded; returns the number of pages.
    // (QAbstractItemModelTester calls fetchMore() itself, so don't assume we
    // are the only one requesting pages.)
    int loadAll(ObjectModel &m)
    {
        QSignalSpy pages(&m, &ObjectModel::pageLoaded);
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

    void open(ObjectModel &m, const QString &bucket, const QString &prefix)
    {
        m.setBackend(&m_backend);
        m.setConnectionId(m_conn);
        m.setBucket(bucket);
        m.setPrefix(prefix);
    }

private Q_SLOTS:
    void initTestCase()
    {
        QVERIFY(m_cfg.isValid());
        QVERIFY2(TestEnv::startBackend(m_backend, m_cfg), "octod did not start");
        m_conn = TestEnv::createConnection(m_backend);
        QVERIFY2(!m_conn.isEmpty(), "cannot create a connection to the stand (is `make rustfs-up` running?)");
    }

    void pagination2500()
    {
        ObjectModel m;
        QAbstractItemModelTester tester(&m, QAbstractItemModelTester::FailureReportingMode::QtTest);
        open(m, u"seed-plain"_s, u"many/"_s);
        QCOMPARE(loadAll(m), 3);
        QCOMPARE(m.rowCount(), 2500);
        QCOMPARE(m.objectCount(), 2500);
        QCOMPARE(m.folderCount(), 0);
        QVERIFY(!m.hasMore());
        QCOMPARE(m.data(m.index(0), ObjectModel::NameRole).toString(), u"obj-0001.txt"_s);
        QCOMPARE(m.data(m.index(0), ObjectModel::KeyRole).toString(), u"many/obj-0001.txt"_s);
        QCOMPARE(m.data(m.index(2499), ObjectModel::NameRole).toString(), u"obj-2500.txt"_s);
        QSet<QString> keys;
        for (int r = 0; r < m.rowCount(); ++r) {
            keys.insert(m.data(m.index(r), ObjectModel::KeyRole).toString());
        }
        QCOMPARE(keys.size(), 2500);
        QCOMPARE(m.totalSize(), qint64(2500) * 12); // "object NNNN\n"
    }

    void foldersFirstAndNavigation()
    {
        ObjectModel m;
        QAbstractItemModelTester tester(&m, QAbstractItemModelTester::FailureReportingMode::QtTest);
        open(m, u"seed-plain"_s, QString());
        QCOMPARE(loadAll(m), 1);
        QCOMPARE(m.folderCount(), 5);
        QCOMPARE(m.objectCount(), 1);
        QStringList names;
        for (int r = 0; r < m.rowCount(); ++r) {
            names << m.data(m.index(r), ObjectModel::NameRole).toString();
        }
        QCOMPARE(names, QStringList({u"big/"_s, u"folder/"_s, u"many/"_s, u"nested/"_s, u"weird/"_s, u"empty.bin"_s}));
        QCOMPARE(m.breadcrumbs().size(), 1);

        // into nested/ → a/ → breadcrumbs follow
        QSignalSpy pages(&m, &ObjectModel::pageLoaded);
        QVERIFY(m.enter(3));
        QVERIFY(pages.wait(5000));
        QCOMPARE(m.prefix(), u"nested/"_s);
        QVERIFY(m.enter(m.rowOfKey(u"nested/a/"_s)));
        QVERIFY(pages.wait(5000));
        const QVariantList crumbs = m.breadcrumbs();
        QCOMPARE(crumbs.size(), 3);
        QCOMPARE(crumbs.at(0).toMap().value(u"name"_s).toString(), u"seed-plain"_s);
        QCOMPARE(crumbs.at(2).toMap().value(u"name"_s).toString(), u"a"_s);
        QCOMPARE(crumbs.at(2).toMap().value(u"prefix"_s).toString(), u"nested/a/"_s);
        QCOMPARE(m.rowCount(), 2); // b/ and top.txt
        QVERIFY(!m.enter(m.rowOfKey(u"nested/a/top.txt"_s))); // objects can't be entered

        m.up();
        QVERIFY(pages.wait(5000));
        QCOMPARE(m.prefix(), u"nested/"_s);
        m.up();
        QVERIFY(pages.wait(5000));
        QCOMPARE(m.prefix(), QString());
        m.up(); // no-op at root
        QCOMPARE(m.prefix(), QString());
    }

    void folderMarkerHidden()
    {
        ObjectModel m;
        open(m, u"seed-plain"_s, u"folder/"_s);
        QCOMPARE(loadAll(m), 1);
        QCOMPARE(m.rowCount(), 1);
        QCOMPARE(m.data(m.index(0), ObjectModel::NameRole).toString(), u"inside.txt"_s);
    }

    void sortingKeepsFoldersFirst()
    {
        ObjectModel m;
        QAbstractItemModelTester tester(&m, QAbstractItemModelTester::FailureReportingMode::QtTest);
        open(m, u"seed-plain"_s, u"weird/"_s);
        QCOMPARE(loadAll(m), 1);
        m.sortBy(ObjectModel::NameColumn); // same column → descending
        QVERIFY(m.sortDescending());
        QVERIFY(m.data(m.index(0), ObjectModel::NameRole).toString() > m.data(m.index(1), ObjectModel::NameRole).toString());

        ObjectModel root;
        open(root, u"seed-plain"_s, QString());
        QCOMPARE(loadAll(root), 1);
        root.sortBy(ObjectModel::SizeColumn);
        QVERIFY(root.data(root.index(0), ObjectModel::IsFolderRole).toBool()); // folders still first
        QVERIFY(!root.data(root.index(5), ObjectModel::IsFolderRole).toBool());
    }

    // Another order than the backend's (by name) is only a presentation of
    // the rows held: offered once the backend says the listing is complete,
    // and given up when a fresh listing is not.
    void sortingWaitsForTheWholeListing()
    {
        ObjectModel m;
        QAbstractItemModelTester tester(&m, QAbstractItemModelTester::FailureReportingMode::QtTest);
        QSignalSpy pages(&m, &ObjectModel::pageLoaded);
        open(m, u"seed-plain"_s, u"many/"_s);
        QVERIFY(pages.wait(10000));
        QVERIFY(m.hasMore());
        QVERIFY(!m.isSortable());
        m.sortBy(ObjectModel::SizeColumn);
        m.sortBy(ObjectModel::NameColumn);
        QCOMPARE(m.sortColumn(), int(ObjectModel::NameColumn));
        QVERIFY(!m.sortDescending());

        while (m.hasMore()) {
            m.loadMore();
            QVERIFY(pages.wait(10000));
        }
        QVERIFY(m.isSortable());
        m.sortBy(ObjectModel::NameColumn);
        QVERIFY(m.sortDescending());
        QCOMPARE(m.data(m.index(0), ObjectModel::NameRole).toString(), u"obj-2500.txt"_s);
        QCOMPARE(m.data(m.index(2499), ObjectModel::NameRole).toString(), u"obj-0001.txt"_s);

        pages.clear();
        m.reload();
        QVERIFY(pages.wait(10000));
        QVERIFY(m.hasMore());
        QVERIFY(!m.isSortable());
        QCOMPARE(m.sortColumn(), int(ObjectModel::NameColumn));
        QVERIFY(!m.sortDescending());
        QCOMPARE(m.data(m.index(0), ObjectModel::NameRole).toString(), u"obj-0001.txt"_s);
    }

    // FTP-like single pages and S3 pages alike come by name from the backend.
    void namesKeepTheBackendsOrder()
    {
        ObjectModel m;
        open(m, u"seed-plain"_s, u"weird/"_s);
        QCOMPARE(loadAll(m), 1);
        QVERIFY(m.isSortable());
        QStringList keys;
        for (int r = 0; r < m.rowCount(); ++r) {
            if (!m.data(m.index(r), ObjectModel::IsFolderRole).toBool()) {
                keys << m.data(m.index(r), ObjectModel::KeyRole).toString();
            }
        }
        QStringList bytewise = keys;
        std::sort(bytewise.begin(), bytewise.end(), [](const QString &a, const QString &b) {
            return a.toUtf8() < b.toUtf8();
        });
        QCOMPARE(keys, bytewise);
    }

    void selection()
    {
        ObjectModel m;
        open(m, u"seed-plain"_s, QString());
        QCOMPARE(loadAll(m), 1);
        m.select(0); // big/
        QCOMPARE(m.selectedCount(), 1);
        m.select(5, ObjectModel::Toggle); // empty.bin
        QCOMPARE(m.selectedCount(), 2);
        QCOMPARE(m.selectedPrefixes(), QStringList{u"big/"_s});
        QCOMPARE(m.selectedKeys(), QStringList{u"empty.bin"_s});
        m.select(1);
        m.select(3, ObjectModel::Range);
        QCOMPARE(m.selectedCount(), 3);
        QCOMPARE(m.selectedPrefixes(), QStringList({u"folder/"_s, u"many/"_s, u"nested/"_s}));
        m.selectAll();
        QCOMPARE(m.selectedCount(), 6);
        m.clearSelection();
        QCOMPARE(m.selectedCount(), 0);
        QVERIFY(m.selectedKeys().isEmpty());
    }

    void searchIsRecursive()
    {
        ObjectModel m;
        open(m, u"seed-plain"_s, u"nested/"_s);
        QCOMPARE(loadAll(m), 1);
        QSignalSpy pages(&m, &ObjectModel::pageLoaded);
        m.setSearchText(u"a/b"_s);
        QVERIFY(pages.wait(5000));
        QCOMPARE(m.folderCount(), 0);
        QCOMPARE(m.objectCount(), 2); // a/b/mid.txt, a/b/c/d/deep.txt
        QCOMPARE(m.data(m.index(0), ObjectModel::NameRole).toString(), u"a/b/c/d/deep.txt"_s);
    }

    void errorsAreReported()
    {
        ObjectModel m;
        open(m, u"no-such-bucket-xyz"_s, QString());
        QSignalSpy pages(&m, &ObjectModel::pageLoaded);
        QVERIFY(pages.wait(5000));
        QCOMPARE(m.errorKind(), u"notFound"_s);
        QVERIFY(!m.errorString().isEmpty());
        QCOMPARE(m.rowCount(), 0);
    }

    // Going up shows the parent seen before at once, the folder we came
    // from selected, and only then replaces it with a fresh listing.
    void upShowsCachedParent()
    {
        ObjectModel m;
        QAbstractItemModelTester tester(&m, QAbstractItemModelTester::FailureReportingMode::QtTest);
        open(m, u"seed-plain"_s, QString());
        QCOMPARE(loadAll(m), 1);
        QSignalSpy pages(&m, &ObjectModel::pageLoaded);
        QVERIFY(m.enter(m.rowOfKey(u"nested/"_s)));
        QVERIFY(pages.wait(5000));

        int rowsAtReset = -1;
        qsizetype pagesAtReset = -1;
        auto conn = connect(&m, &ObjectModel::modelReset, this, [&] {
            if (rowsAtReset < 0) {
                rowsAtReset = m.rowCount();
                pagesAtReset = pages.size();
            }
        });
        QSignalSpy focus(&m, &ObjectModel::focusRow);
        pages.clear();
        m.up();
        QVERIFY(pages.wait(5000));
        disconnect(conn);
        QCOMPARE(rowsAtReset, 6);
        QCOMPARE(pagesAtReset, 0);
        QVERIFY(!m.isStale());
        QCOMPARE(m.rowCount(), 6);
        QCOMPARE(m.selectedPrefixes(), QStringList{u"nested/"_s});
        QCOMPARE(m.currentRow(), m.rowOfKey(u"nested/"_s));
        QCOMPARE(focus.size(), 1);
        QCOMPARE(focus.first().first().toInt(), m.rowOfKey(u"nested/"_s));
    }

    void upSelectsChildWithoutCache()
    {
        ObjectModel m;
        open(m, u"seed-plain"_s, u"nested/a/"_s);
        QCOMPARE(loadAll(m), 1);
        QSignalSpy pages(&m, &ObjectModel::pageLoaded);
        QSignalSpy focus(&m, &ObjectModel::focusRow);
        m.setPrefix(QString()); // two levels up, as a breadcrumb does
        QTRY_VERIFY(m.isStale());
        QCOMPARE(m.selectedCount(), 0); // nothing stale to act on
        QVERIFY(pages.wait(5000));
        QVERIFY(!m.isStale());
        QCOMPARE(m.rowCount(), 6);
        QCOMPARE(m.selectedPrefixes(), QStringList{u"nested/"_s});
        QCOMPARE(focus.size(), 1);
    }

    // Back in a sibling folder: its own selection, not the one going up picks.
    void selectionRestoredOnReturn()
    {
        ObjectModel m;
        open(m, u"seed-plain"_s, u"nested/"_s);
        QCOMPARE(loadAll(m), 1);
        m.select(m.rowOfKey(u"nested/a/"_s));
        QSignalSpy pages(&m, &ObjectModel::pageLoaded);
        QSignalSpy focus(&m, &ObjectModel::focusRow);
        m.setPrefix(u"weird/"_s);
        QVERIFY(pages.wait(5000));
        QCOMPARE(m.selectedCount(), 0);
        pages.clear();
        m.setPrefix(u"nested/"_s);
        QTRY_COMPARE(focus.size(), 1); // shown from the cache
        QCOMPARE(m.selectedPrefixes(), QStringList{u"nested/a/"_s});
        if (pages.isEmpty()) {
            QVERIFY(pages.wait(5000));
        }
        QCOMPARE(m.selectedPrefixes(), QStringList{u"nested/a/"_s});
        QCOMPARE(m.currentRow(), m.rowOfKey(u"nested/a/"_s));
    }

    void reloadKeepsSelection()
    {
        ObjectModel m;
        QAbstractItemModelTester tester(&m, QAbstractItemModelTester::FailureReportingMode::QtTest);
        open(m, u"seed-plain"_s, QString());
        QCOMPARE(loadAll(m), 1);
        m.select(m.rowOfKey(u"many/"_s));
        QSignalSpy pages(&m, &ObjectModel::pageLoaded);
        QSignalSpy refreshed(&m, &ObjectModel::refreshed);
        m.reload();
        QVERIFY(!m.isStale());
        QCOMPARE(m.rowCount(), 6); // the rows stay while the fresh copy loads
        QVERIFY(pages.wait(5000));
        QCOMPARE(refreshed.size(), 1);
        QCOMPARE(m.selectedPrefixes(), QStringList{u"many/"_s});
        QCOMPARE(m.currentRow(), m.rowOfKey(u"many/"_s));
    }

    // A search result is not kept, the folder it was started in is.
    void searchAndBack()
    {
        ObjectModel m;
        open(m, u"seed-plain"_s, u"nested/"_s);
        QCOMPARE(loadAll(m), 1);
        const int folderRows = m.rowCount();
        QSignalSpy pages(&m, &ObjectModel::pageLoaded);
        m.setSearchText(u"a/b"_s);
        QVERIFY(m.isStale());
        QVERIFY(pages.wait(5000));
        QCOMPARE(m.objectCount(), 2);
        m.setSearchText(QString());
        QVERIFY(!m.isStale());
        QCOMPARE(m.rowCount(), folderRows);
        QVERIFY(pages.wait(5000));
        m.setSearchText(u"a/b"_s);
        QVERIFY(m.isStale());
        QVERIFY(pages.wait(5000));
    }

    void rowStartingWith()
    {
        ObjectModel m;
        open(m, u"seed-plain"_s, QString());
        QCOMPARE(loadAll(m), 1); // big/ folder/ many/ nested/ weird/ empty.bin
        QCOMPARE(m.rowStartingWith(u"N"_s, 0), 3);
        QCOMPARE(m.rowStartingWith(u"BIG"_s, 0), 0);
        QCOMPARE(m.rowStartingWith(u"e"_s, 0), 5);
        QCOMPARE(m.rowStartingWith(u"f"_s, 2), 1); // wraps around
        QCOMPARE(m.rowStartingWith(u"b"_s, 6), 0);
        QCOMPARE(m.rowStartingWith(u"zz"_s, 0), -1);
        QCOMPARE(m.rowStartingWith(QString(), 0), -1);
    }

    // Switching folders while a page is in flight never mixes listings.
    void staleResponsesIgnored()
    {
        ObjectModel m;
        QAbstractItemModelTester tester(&m, QAbstractItemModelTester::FailureReportingMode::QtTest);
        open(m, u"seed-plain"_s, u"many/"_s);
        QCoreApplication::processEvents(); // first request goes out
        m.setPrefix(u"weird/"_s);
        QSignalSpy pages(&m, &ObjectModel::pageLoaded);
        QVERIFY(pages.wait(5000));
        QTest::qWait(300); // let any stale many/ response arrive
        QCOMPARE(m.prefix(), u"weird/"_s);
        QCOMPARE(m.rowCount(), 5);
        for (int r = 0; r < m.rowCount(); ++r) {
            QVERIFY(m.data(m.index(r), ObjectModel::KeyRole).toString().startsWith(u"weird/"_s));
        }
    }
};

QTEST_GUILESS_MAIN(TestObjectModel)
#include "tst_objectmodel.moc"
