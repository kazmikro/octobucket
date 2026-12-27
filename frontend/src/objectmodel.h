// SPDX-License-Identifier: Apache-2.0
#pragma once

#include <QAbstractListModel>
#include <QDateTime>
#include <QHash>
#include <QtQml/qqmlregistration.h>

class BackendProcess;

// One "folder" level of a bucket: common prefixes ("folders") first, then
// objects. Pages of up to 1000 keys are loaded on demand (fetchMore), so
// very large prefixes stay responsive. Rows keep the order the backend
// lists in (by name); another order is only a presentation of the rows
// held, so it is offered once the backend says the listing is complete.
class ObjectModel : public QAbstractListModel
{
    Q_OBJECT
    QML_NAMED_ELEMENT(S3ObjectModel)

    Q_PROPERTY(QString connectionId READ connectionId WRITE setConnectionId NOTIFY locationChanged)
    Q_PROPERTY(QString bucket READ bucket WRITE setBucket NOTIFY locationChanged)
    Q_PROPERTY(QString prefix READ prefix WRITE setPrefix NOTIFY locationChanged)
    // Search mode: the backend lists every object the search finds under
    // prefix (object.list search), without folders.
    Q_PROPERTY(QString searchText READ searchText WRITE setSearchText NOTIFY locationChanged)
    // Key list mode: the objects of a key list from the root (object.list
    // list), whatever the prefix; the lines that found nothing gather in
    // missingKeys over the pages.
    Q_PROPERTY(QString keyList READ keyList WRITE setKeyList NOTIFY locationChanged)
    Q_PROPERTY(QStringList missingKeys READ missingKeys NOTIFY missingChanged)
    Q_PROPERTY(QVariantList breadcrumbs READ breadcrumbs NOTIFY locationChanged)
    // The connection has no buckets (its profile says so): the listing starts
    // at its root without one, named rootName in the breadcrumbs.
    Q_PROPERTY(bool bucketless READ isBucketless WRITE setBucketless NOTIFY locationChanged)
    Q_PROPERTY(QString rootName READ rootName WRITE setRootName NOTIFY locationChanged)
    // Whether rows get their encryption checked (the profile has SSE-C).
    Q_PROPERTY(bool encryptionChecks READ encryptionChecks WRITE setEncryptionChecks NOTIFY encryptionChanged)

    Q_PROPERTY(bool loading READ isLoading NOTIFY loadingChanged)
    // The rows on show still belong to the previous location: its first
    // page has not arrived yet.
    Q_PROPERTY(bool stale READ isStale NOTIFY loadingChanged)
    Q_PROPERTY(bool hasMore READ hasMore NOTIFY loadingChanged)
    // The rows held are the whole listing (its last page said complete):
    // sortBy may order them any way; until then they keep the backend's order.
    Q_PROPERTY(bool sortable READ isSortable NOTIFY loadingChanged)
    Q_PROPERTY(QString errorString READ errorString NOTIFY errorChanged)
    Q_PROPERTY(QString errorKind READ errorKind NOTIFY errorChanged)
    Q_PROPERTY(QString errorDetail READ errorDetail NOTIFY errorChanged)

    Q_PROPERTY(int folderCount READ folderCount NOTIFY countsChanged)
    Q_PROPERTY(int objectCount READ objectCount NOTIFY countsChanged)
    Q_PROPERTY(qint64 totalSize READ totalSize NOTIFY countsChanged)

    Q_PROPERTY(int selectedCount READ selectedCount NOTIFY selectionChanged)
    Q_PROPERTY(int currentRow READ currentRow NOTIFY selectionChanged)

    Q_PROPERTY(int sortColumn READ sortColumn NOTIFY sortChanged)
    Q_PROPERTY(bool sortDescending READ sortDescending NOTIFY sortChanged)

    // Encryption of the loaded objects. A listing does not include it: the
    // view asks for the rows it shows (checkEncryption), one HEAD request
    // per object the backend has no remembered answer for.
    Q_PROPERTY(int encryptionKnown READ encryptionKnown NOTIFY encryptionChanged)
    Q_PROPERTY(bool encryptionChecking READ encryptionChecking NOTIFY encryptionChanged)
    Q_PROPERTY(bool encryptionPaused READ encryptionPaused NOTIFY encryptionChanged)
    Q_PROPERTY(int encryptionRequests READ encryptionRequests NOTIFY encryptionChanged)
    Q_PROPERTY(int visibleObjects READ visibleObjects NOTIFY encryptionChanged)
    Q_PROPERTY(int visibleKnown READ visibleKnown NOTIFY encryptionChanged)

public:
    enum Roles {
        KeyRole = Qt::UserRole + 1,
        NameRole,
        IsFolderRole,
        SizeRole,
        LastModifiedRole,
        ETagRole,
        StorageClassRole,
        SelectedRole,
        // "" until checked, else the backend's encryption mode.
        EncryptionRole,
        EncryptionKeyIdRole,
        EncryptionPendingRole,
    };
    Q_ENUM(Roles)

    enum Column { NameColumn, SizeColumn, ModifiedColumn, ClassColumn };
    Q_ENUM(Column)

    enum SelectMode { Replace, Toggle, Range };
    Q_ENUM(SelectMode)

    explicit ObjectModel(QObject *parent = nullptr);

    // Tests may inject a backend; defaults to BackendProcess::instance().
    void setBackend(BackendProcess *backend) { m_backend = backend; }
    // Keys per page requested from the backend (default 1000).
    void setPageSize(int n) { m_pageSize = n; }

    int rowCount(const QModelIndex &parent = {}) const override;
    QVariant data(const QModelIndex &index, int role) const override;
    QHash<int, QByteArray> roleNames() const override;
    bool canFetchMore(const QModelIndex &parent) const override;
    void fetchMore(const QModelIndex &parent) override;

    QString connectionId() const { return m_connId; }
    QString bucket() const { return m_bucket; }
    QString prefix() const { return m_prefix; }
    QString searchText() const { return m_search; }
    QString keyList() const { return m_keyList; }
    QStringList missingKeys() const { return m_missing; }
    void setConnectionId(const QString &id);
    void setBucket(const QString &bucket);
    void setPrefix(const QString &prefix);
    void setSearchText(const QString &text);
    void setKeyList(const QString &text);
    QVariantList breadcrumbs() const;
    bool isBucketless() const { return m_bucketless; }
    void setBucketless(bool bucketless);
    QString rootName() const { return m_rootName; }
    void setRootName(const QString &name);
    bool encryptionChecks() const { return m_encryptionChecks; }
    void setEncryptionChecks(bool on);

    bool isLoading() const { return m_loading; }
    bool isStale() const { return m_stale; }
    bool hasMore() const { return !m_nextToken.isEmpty(); }
    bool isSortable() const { return m_complete; }
    QString errorString() const { return m_error; }
    QString errorKind() const { return m_errorKind; }
    QString errorDetail() const { return m_errorDetail; }
    int folderCount() const { return m_folders; }
    int objectCount() const { return int(m_rows.size()) - m_folders; }
    qint64 totalSize() const { return m_totalSize; }
    int selectedCount() const { return m_selected; }
    int currentRow() const { return m_anchor; }
    int sortColumn() const { return m_sortColumn; }
    bool sortDescending() const { return m_sortDesc; }

    Q_INVOKABLE void reload();
    Q_INVOKABLE void loadMore() { fetchMore({}); }
    // Navigates into a folder row; returns false for objects.
    Q_INVOKABLE bool enter(int row);
    // Goes one folder up (no-op at the bucket root).
    Q_INVOKABLE void up();

    Q_INVOKABLE void select(int row, int mode = Replace);
    Q_INVOKABLE void selectAll();
    Q_INVOKABLE void clearSelection();
    Q_INVOKABLE QStringList selectedKeys() const; // objects only
    Q_INVOKABLE QStringList selectedPrefixes() const; // folders only
    Q_INVOKABLE QVariantMap get(int row) const;
    Q_INVOKABLE int rowOfKey(const QString &key) const;
    // The first row from `from` on (wrapping around) whose name starts with
    // text, ignoring case; -1 if none.
    Q_INVOKABLE int rowStartingWith(const QString &text, int from) const;

    // Sorts by column; the same column again flips the order. Does nothing
    // while the listing is not complete (sortable).
    Q_INVOKABLE void sortBy(int column);

    int encryptionKnown() const { return m_encKnown; }
    bool encryptionChecking() const { return !m_encCalls.isEmpty(); }
    bool encryptionPaused() const { return m_encPaused; }
    int encryptionRequests() const { return m_encRequests; }
    int visibleObjects() const { return m_visObjects; }
    int visibleKnown() const { return m_visKnown; }

    // Checks the objects of rows first..last (the visible ones) that are
    // not known yet. Requests for rows that are no longer in the range are
    // canceled. Does nothing while paused.
    Q_INVOKABLE void checkEncryption(int first, int last);
    // Cancels running checks and pauses checking until resumed or reloaded.
    Q_INVOKABLE void pauseEncryptionCheck();
    Q_INVOKABLE void resumeEncryptionCheck();
    // Records an answer found elsewhere (the properties panel) for one row.
    Q_INVOKABLE void setEncryption(const QString &key, const QString &mode, const QString &keyId);

Q_SIGNALS:
    void locationChanged();
    void missingChanged();
    void loadingChanged();
    void errorChanged();
    void countsChanged();
    void selectionChanged();
    void sortChanged();
    void encryptionChanged();
    // Emitted after each page (also on error) — handy for tests.
    void pageLoaded();
    // The listing on show was replaced by a fresh copy of itself, so a view
    // may keep its scroll position.
    void refreshed();
    // A row worth bringing into view: the folder just left by going up, or
    // the current row of a listing shown again.
    void focusRow(int row);

private:
    struct Row {
        QString key;
        QString name;
        bool folder = false;
        qint64 size = 0;
        QDateTime modified;
        QString etag;
        QString storageClass;
        bool selected = false;
        QString modifiedText; // as listed: sent back unchanged with a check
        QString encryption;
        QString encryptionKeyId;
        bool encryptionPending = false;
        bool encryptionFailed = false; // not asked again until a reload
        qint64 seq = 0; // position in the backend's order
    };

    // A location left earlier, shown again at once on return while a fresh
    // copy is loading.
    struct Listing {
        QList<Row> rows;
        QString currentKey;
        bool complete = false;
    };

    BackendProcess *backend() const;
    QString locationKey() const;
    void leaveLocation();
    void setStale(bool stale);
    // Puts rows on show, sorted the current way, with their own selection.
    void replaceRows(QList<Row> rows, const QString &currentKey);
    void replaceWithFirstPage(QList<Row> rows);
    void continueKeyList();
    // Selects the folder going up came from, once it is on show.
    bool applyFocus();
    void requestPage();
    void setLoading(bool l);
    void setError(const QString &kind, const QString &message, const QString &detail = {});
    void applySort();
    void ensureSelectedAnchor();
    // Falls back to the backend's order where the listing is not complete.
    void keepSortable();
    bool lessThan(const Row &a, const Row &b) const;
    void recount();
    QString displayName(const QString &key) const;
    void setLocation(const QString &conn, const QString &bucket, const QString &prefix);
    void scheduleReload();
    void applyEncryption(const QStringList &keys, const QJsonValue &result, bool failed);
    void cancelEncryptionCalls(int keepFirst, int keepLast);
    void recountEncryption();

    BackendProcess *m_backend = nullptr;
    QList<Row> m_rows;
    QString m_connId, m_bucket, m_prefix, m_search, m_keyList;
    QStringList m_missing;
    bool m_bucketless = false;
    QString m_rootName;
    bool m_encryptionChecks = true;
    QString m_nextToken;
    bool m_complete = false;
    qint64 m_seq = 0;
    QString m_error, m_errorKind, m_errorDetail;
    int m_pageSize = 1000;
    int m_generation = 0;
    int m_folders = 0;
    qint64 m_totalSize = 0;
    int m_selected = 0;
    int m_anchor = -1;
    int m_sortColumn = NameColumn;
    bool m_sortDesc = false;
    bool m_loading = false;
    bool m_reloadPending = false;
    // A first page of the location (or the cached listing) is on show.
    bool m_haveListing = false;
    bool m_stale = false;
    // The next page answers a reload and replaces the rows on show.
    bool m_replace = false;
    // Row to select once the listing is there (the folder going up came from).
    QString m_focusKey;
    QHash<QString, Listing> m_cache;
    QStringList m_cacheOrder; // least recently left first

    QHash<qint64, QStringList> m_encCalls; // running encryption.check → its keys
    int m_encKnown = 0;
    int m_encRequests = 0;
    int m_visFirst = -1;
    int m_visLast = -1;
    int m_visObjects = 0;
    int m_visKnown = 0;
    bool m_encPaused = false;
};
