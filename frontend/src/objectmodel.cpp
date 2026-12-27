// SPDX-License-Identifier: Apache-2.0
#include "objectmodel.h"
#include "backendprocess.h"

#include <QJsonArray>
#include <QJsonObject>
#include <QPointer>
#include <QSet>
#include <QTimer>

#include <algorithm>

using namespace Qt::StringLiterals;

namespace
{
constexpr qsizetype maxCachedListings = 20;
}

ObjectModel::ObjectModel(QObject *parent)
    : QAbstractListModel(parent)
{
}

BackendProcess *ObjectModel::backend() const
{
    return m_backend ? m_backend : BackendProcess::instance();
}

int ObjectModel::rowCount(const QModelIndex &parent) const
{
    return parent.isValid() ? 0 : int(m_rows.size());
}

QHash<int, QByteArray> ObjectModel::roleNames() const
{
    return {
        {KeyRole, "key"},
        {NameRole, "name"},
        {IsFolderRole, "isFolder"},
        {SizeRole, "size"},
        {LastModifiedRole, "lastModified"},
        {ETagRole, "etag"},
        {StorageClassRole, "storageClass"},
        {SelectedRole, "selected"},
        {EncryptionRole, "encryption"},
        {EncryptionKeyIdRole, "encryptionKeyId"},
        {EncryptionPendingRole, "encryptionPending"},
    };
}

QVariant ObjectModel::data(const QModelIndex &index, int role) const
{
    if (!checkIndex(index, CheckIndexOption::IndexIsValid | CheckIndexOption::ParentIsInvalid)) {
        return {};
    }
    const Row &r = m_rows.at(index.row());
    switch (role) {
    case Qt::DisplayRole:
    case NameRole:
        return r.name;
    case KeyRole:
        return r.key;
    case IsFolderRole:
        return r.folder;
    case SizeRole:
        return r.size;
    case LastModifiedRole:
        return r.modified;
    case ETagRole:
        return r.etag;
    case StorageClassRole:
        return r.storageClass;
    case SelectedRole:
        return r.selected;
    case EncryptionRole:
        return r.encryption;
    case EncryptionKeyIdRole:
        return r.encryptionKeyId;
    case EncryptionPendingRole:
        return r.encryptionPending;
    }
    return {};
}

bool ObjectModel::canFetchMore(const QModelIndex &parent) const
{
    return !parent.isValid() && !m_stale && !m_loading && !m_nextToken.isEmpty();
}

void ObjectModel::fetchMore(const QModelIndex &parent)
{
    if (canFetchMore(parent)) {
        requestPage();
    }
}

// --- location -----------------------------------------------------------------

void ObjectModel::setLocation(const QString &conn, const QString &bucket, const QString &prefix)
{
    if (conn == m_connId && bucket == m_bucket && prefix == m_prefix) {
        return;
    }
    leaveLocation();
    m_focusKey.clear();
    if (conn == m_connId && bucket == m_bucket && m_prefix.startsWith(prefix)) {
        // Going up (also by breadcrumbs or back): the folder we came from.
        m_focusKey = m_prefix.left(m_prefix.indexOf(u'/', prefix.size()) + 1);
    }
    m_connId = conn;
    m_bucket = bucket;
    m_prefix = prefix;
    m_search.clear();
    m_keyList.clear();
    Q_EMIT locationChanged();
    scheduleReload();
}

void ObjectModel::scheduleReload()
{
    // Coalesce: QML often sets connectionId, bucket and prefix one after another.
    if (!m_reloadPending) {
        m_reloadPending = true;
        QTimer::singleShot(0, this, [this] {
            m_reloadPending = false;
            reload();
        });
    }
}

void ObjectModel::setConnectionId(const QString &id)
{
    setLocation(id, id == m_connId ? m_bucket : QString(), id == m_connId ? m_prefix : QString());
}

void ObjectModel::setBucket(const QString &bucket)
{
    setLocation(m_connId, bucket, bucket == m_bucket ? m_prefix : QString());
}

void ObjectModel::setPrefix(const QString &prefix)
{
    setLocation(m_connId, m_bucket, prefix);
}

void ObjectModel::setSearchText(const QString &text)
{
    if (text == m_search) {
        return;
    }
    leaveLocation();
    m_search = text;
    m_keyList.clear();
    Q_EMIT locationChanged();
    reload();
}

void ObjectModel::setKeyList(const QString &text)
{
    if (text == m_keyList) {
        return;
    }
    leaveLocation();
    m_keyList = text;
    m_search.clear();
    Q_EMIT locationChanged();
    reload();
}

void ObjectModel::setBucketless(bool bucketless)
{
    if (bucketless == m_bucketless) {
        return;
    }
    m_bucketless = bucketless;
    Q_EMIT locationChanged();
    scheduleReload();
}

void ObjectModel::setRootName(const QString &name)
{
    if (name == m_rootName) {
        return;
    }
    m_rootName = name;
    Q_EMIT locationChanged();
}

void ObjectModel::setEncryptionChecks(bool on)
{
    if (on == m_encryptionChecks) {
        return;
    }
    m_encryptionChecks = on;
    Q_EMIT encryptionChanged();
}

QVariantList ObjectModel::breadcrumbs() const
{
    QVariantList out;
    if (m_bucket.isEmpty() && !m_bucketless) {
        return out;
    }
    out.append(QVariantMap{{u"name"_s, m_bucketless ? m_rootName : m_bucket}, {u"prefix"_s, QString()}});
    qsizetype start = 0;
    while (start < m_prefix.size()) {
        const qsizetype slash = m_prefix.indexOf(u'/', start);
        const qsizetype end = slash < 0 ? m_prefix.size() : slash;
        const QString name = m_prefix.mid(start, end - start);
        out.append(QVariantMap{{u"name"_s, name.isEmpty() ? u"/"_s : name}, {u"prefix"_s, m_prefix.left(end + 1)}});
        start = end + 1;
    }
    return out;
}

bool ObjectModel::enter(int row)
{
    if (m_stale || row < 0 || row >= m_rows.size() || !m_rows.at(row).folder) {
        return false;
    }
    setPrefix(m_rows.at(row).key);
    return true;
}

void ObjectModel::up()
{
    if (m_prefix.isEmpty()) {
        return;
    }
    QString p = m_prefix.chopped(1); // drop trailing '/'
    const qsizetype slash = p.lastIndexOf(u'/');
    setPrefix(slash < 0 ? QString() : p.left(slash + 1));
}

QString ObjectModel::displayName(const QString &key) const
{
    // Relative to the current prefix; in search mode keep the path below it.
    // A key list is from the root.
    if (!m_keyList.isEmpty()) {
        return key;
    }
    QString n = key.startsWith(m_prefix) ? key.mid(m_prefix.size()) : key;
    return n.isEmpty() ? key : n;
}

// --- loading ----------------------------------------------------------------------

void ObjectModel::setLoading(bool l)
{
    if (m_loading != l) {
        m_loading = l;
        Q_EMIT loadingChanged();
    }
}

void ObjectModel::setError(const QString &kind, const QString &message, const QString &detail)
{
    if (m_errorKind != kind || m_error != message || m_errorDetail != detail) {
        m_errorKind = kind;
        m_error = message;
        m_errorDetail = detail;
        Q_EMIT errorChanged();
    }
}

QString ObjectModel::locationKey() const
{
    return m_connId + u'\n' + m_bucket + u'\n' + m_prefix;
}

// Remembers the listing on show before the location changes.
void ObjectModel::leaveLocation()
{
    if (m_haveListing && m_search.isEmpty() && m_keyList.isEmpty() && m_error.isEmpty()) {
        Listing l;
        l.rows = m_rows;
        for (Row &r : l.rows) {
            r.encryptionPending = false; // its answer will not come back to the cache
        }
        l.currentKey = m_anchor >= 0 ? m_rows.at(m_anchor).key : QString();
        l.complete = m_complete;
        const QString key = locationKey();
        m_cache.insert(key, l);
        m_cacheOrder.removeAll(key);
        m_cacheOrder.append(key);
        while (m_cacheOrder.size() > maxCachedListings) {
            m_cache.remove(m_cacheOrder.takeFirst());
        }
    }
    ++m_generation; // Ignore replies even before the coalesced reload runs.
    m_haveListing = false;
    setStale(!m_rows.isEmpty());
    clearSelection();
}

void ObjectModel::setStale(bool stale)
{
    if (m_stale != stale) {
        m_stale = stale;
        Q_EMIT loadingChanged();
    }
}

void ObjectModel::replaceRows(QList<Row> rows, const QString &currentKey)
{
    beginResetModel();
    m_rows = std::move(rows);
    std::stable_sort(m_rows.begin(), m_rows.end(), [this](const Row &a, const Row &b) {
        return lessThan(a, b);
    });
    m_selected = int(std::count_if(m_rows.cbegin(), m_rows.cend(), [](const Row &r) {
        return r.selected;
    }));
    m_anchor = currentKey.isEmpty() ? -1 : rowOfKey(currentKey);
    ensureSelectedAnchor();
    endResetModel();
    recount();
    Q_EMIT selectionChanged();
}

bool ObjectModel::applyFocus()
{
    const int row = m_focusKey.isEmpty() ? -1 : rowOfKey(m_focusKey);
    if (row < 0) {
        return false;
    }
    m_focusKey.clear();
    select(row, Replace);
    Q_EMIT focusRow(row);
    return true;
}

// The rows on show stay until the first page replaces them: a cached copy
// of the location, the location itself (a refresh) or, dimmed by the view,
// the previous location.
void ObjectModel::reload()
{
    ++m_generation;
    cancelEncryptionCalls(-1, -1);
    m_encCalls.clear(); // their answers belong to the previous listing
    m_encRequests = 0;
    m_encPaused = false;
    m_visFirst = m_visLast = -1;
    m_nextToken.clear();
    if (!m_missing.isEmpty()) {
        m_missing.clear();
        Q_EMIT missingChanged();
    }
    setError({}, {});
    setLoading(false);
    if (m_connId.isEmpty() || (m_bucket.isEmpty() && !m_bucketless)) {
        m_haveListing = false;
        m_complete = false;
        m_replace = false;
        m_focusKey.clear();
        replaceRows({}, {});
        setStale(false);
        Q_EMIT loadingChanged();
        return;
    }
    if (!m_haveListing) {
        const bool listing = m_search.isEmpty() && m_keyList.isEmpty();
        const auto cached = listing ? m_cache.constFind(locationKey()) : m_cache.cend();
        if (cached != m_cache.cend()) {
            m_complete = cached->complete;
            keepSortable();
            // Not stale before replaceRows: its selectionChanged restores the
            // cached selection, and get() of a stale model answers nothing.
            const bool wasStale = m_stale;
            m_stale = false;
            replaceRows(cached->rows, cached->currentKey);
            m_haveListing = true;
            if (wasStale) {
                Q_EMIT loadingChanged();
            }
            if (!applyFocus() && m_anchor >= 0) {
                Q_EMIT focusRow(m_anchor);
            }
        }
    }
    bool pending = false;
    for (Row &r : m_rows) {
        pending = pending || r.encryptionPending;
        r.encryptionPending = false;
    }
    if (pending) {
        Q_EMIT dataChanged(index(0), index(int(m_rows.size()) - 1), {EncryptionPendingRole});
    }
    m_replace = true;
    requestPage();
}

void ObjectModel::requestPage()
{
    BackendProcess *b = backend();
    if (!b) {
        setError(u"backendUnavailable"_s, u"Backend is not running"_s);
        return;
    }
    setLoading(true);
    const int gen = m_generation;
    QJsonObject params{
        {"connectionId"_L1, m_connId},
        {"prefix"_L1, m_prefix},
        {"pageSize"_L1, m_pageSize},
    };
    if (!m_search.isEmpty()) {
        params.insert("search"_L1, m_search);
    }
    if (!m_keyList.isEmpty()) {
        params.insert("list"_L1, m_keyList);
    }
    if (!m_bucketless) {
        params.insert("bucket"_L1, m_bucket);
    }
    if (!m_nextToken.isEmpty()) {
        params.insert("pageToken"_L1, m_nextToken);
    }
    // The answer may arrive after the model is gone (a page closed meanwhile).
    b->call(u"object.list"_s, params, [this, self = QPointer(this), gen](const QJsonValue &result, const RpcError &err) {
        if (!self || gen != m_generation) {
            return; // stale response for a previous location
        }
        setLoading(false);
        if (err.isError()) {
            if (m_replace) {
                m_replace = false;
                m_haveListing = false;
                m_focusKey.clear();
                replaceRows({}, {});
                setStale(false);
            }
            m_nextToken.clear();
            m_complete = false;
            setError(err.kind, err.message, err.detail);
            Q_EMIT loadingChanged();
            Q_EMIT pageLoaded();
            return;
        }
        const QJsonObject page = result.toObject();
        if (m_replace) {
            m_seq = 0;
        }
        QList<Row> folders;
        QList<Row> objects;
        for (const QJsonValue &v : page.value("prefixes"_L1).toArray()) {
            Row r;
            r.seq = m_seq++;
            r.key = v.toString();
            r.folder = true;
            r.name = displayName(r.key);
            folders.append(r);
        }
        for (const QJsonValue &v : page.value("objects"_L1).toArray()) {
            const QJsonObject o = v.toObject();
            Row r;
            r.seq = m_seq++;
            r.key = o.value("key"_L1).toString();
            r.name = displayName(r.key);
            r.size = o.value("size"_L1).toInteger();
            r.modifiedText = o.value("lastModified"_L1).toString();
            r.modified = QDateTime::fromString(r.modifiedText, Qt::ISODateWithMs);
            r.etag = o.value("etag"_L1).toString();
            r.storageClass = o.value("storageClass"_L1).toString();
            const QJsonObject enc = o.value("encryption"_L1).toObject();
            r.encryption = enc.value("mode"_L1).toString();
            r.encryptionKeyId = enc.value("keyId"_L1).toString();
            objects.append(r);
        }
        m_nextToken = page.value("nextToken"_L1).toString();
        m_complete = page.value("complete"_L1).toBool();
        const QJsonArray missing = page.value("missing"_L1).toArray();
        for (const QJsonValue &v : missing) {
            m_missing.append(v.toString());
        }
        if (!missing.isEmpty()) {
            Q_EMIT missingChanged();
        }
        keepSortable();

        if (m_replace) {
            replaceWithFirstPage(folders + objects);
            Q_EMIT loadingChanged(); // hasMore
            Q_EMIT pageLoaded();
            continueKeyList();
            return;
        }

        // A further page means the rows keep the backend's order (by name,
        // folders and objects apart): new folders go after the loaded
        // folders, new objects at the end — two contiguous inserts.
        if (!folders.isEmpty()) {
            beginInsertRows({}, m_folders, m_folders + int(folders.size()) - 1);
            for (qsizetype i = 0; i < folders.size(); ++i) {
                m_rows.insert(m_folders + i, folders.at(i));
            }
            const bool shiftsAnchor = m_anchor >= m_folders;
            if (shiftsAnchor) {
                m_anchor += int(folders.size());
            }
            m_folders += int(folders.size());
            endInsertRows();
            if (shiftsAnchor) {
                Q_EMIT selectionChanged();
            }
        }
        if (!objects.isEmpty()) {
            const int first = int(m_rows.size());
            beginInsertRows({}, first, first + int(objects.size()) - 1);
            m_rows.append(objects);
            endInsertRows();
        }
        recount();
        Q_EMIT loadingChanged(); // hasMore
        Q_EMIT pageLoaded();
        continueKeyList();
    });
}

// A key list is loaded whole: it is bounded (object.list list), its pages may
// hold no row at all (only missing keys), so scrolling would not ask for the
// next one, and selecting all of it is what it is for.
void ObjectModel::continueKeyList()
{
    if (!m_keyList.isEmpty()) {
        fetchMore({});
    }
}

void ObjectModel::replaceWithFirstPage(QList<Row> rows)
{
    m_replace = false;
    // A fresh copy of the listing on show keeps its selection. Not the
    // encryption: a reload is also how the answers are asked again after
    // the keys changed.
    const bool same = m_haveListing;
    QString currentKey;
    if (same) {
        QSet<QString> selected;
        for (const Row &r : std::as_const(m_rows)) {
            if (r.selected) {
                selected.insert(r.key);
            }
        }
        for (Row &r : rows) {
            r.selected = selected.contains(r.key);
        }
        currentKey = m_anchor >= 0 ? m_rows.at(m_anchor).key : QString();
    }
    replaceRows(std::move(rows), currentKey);
    m_haveListing = true;
    setStale(false);
    if (!applyFocus() && same) {
        Q_EMIT refreshed();
    }
    m_focusKey.clear();
}

void ObjectModel::recount()
{
    int folders = 0;
    qint64 size = 0;
    for (const Row &r : std::as_const(m_rows)) {
        if (r.folder) {
            ++folders;
        } else {
            size += r.size;
        }
    }
    m_folders = folders;
    m_totalSize = size;
    Q_EMIT countsChanged();
    recountEncryption();
}

// --- encryption -------------------------------------------------------------------

void ObjectModel::recountEncryption()
{
    int known = 0;
    int visObjects = 0;
    int visKnown = 0;
    for (qsizetype i = 0; i < m_rows.size(); ++i) {
        const Row &r = m_rows.at(i);
        if (r.folder) {
            continue;
        }
        const bool visible = i >= m_visFirst && i <= m_visLast;
        visObjects += visible;
        if (!r.encryption.isEmpty()) {
            ++known;
            visKnown += visible;
        }
    }
    m_encKnown = known;
    m_visObjects = visObjects;
    m_visKnown = visKnown;
    Q_EMIT encryptionChanged();
}

void ObjectModel::cancelEncryptionCalls(int keepFirst, int keepLast)
{
    BackendProcess *b = backend();
    const QList<qint64> ids = m_encCalls.keys();
    for (qint64 id : ids) {
        bool wanted = false;
        for (const QString &key : std::as_const(m_encCalls[id])) {
            const int row = rowOfKey(key);
            wanted = wanted || (row >= keepFirst && row <= keepLast && keepFirst >= 0);
        }
        if (!wanted && b) {
            b->cancel(id); // answered with "canceled": the rows become askable again
        }
    }
}

void ObjectModel::checkEncryption(int first, int last)
{
    if (m_stale) {
        return; // rows of the previous location
    }
    first = qMax(0, first);
    last = qMin(last, int(m_rows.size()) - 1);
    m_visFirst = first;
    m_visLast = last;
    cancelEncryptionCalls(first, last);
    BackendProcess *b = backend();
    QJsonArray objects;
    QStringList keys;
    if (b && !m_encPaused && m_encryptionChecks) {
        for (int i = first; i <= last; ++i) {
            Row &r = m_rows[i];
            if (r.folder || !r.encryption.isEmpty() || r.encryptionPending || r.encryptionFailed) {
                continue;
            }
            r.encryptionPending = true;
            const QModelIndex idx = index(i);
            Q_EMIT dataChanged(idx, idx, {EncryptionPendingRole});
            keys.append(r.key);
            objects.append(QJsonObject{{"key"_L1, r.key}, {"etag"_L1, r.etag}, {"lastModified"_L1, r.modifiedText}});
        }
    }
    if (!keys.isEmpty()) {
        const int gen = m_generation;
        auto id = std::make_shared<qint64>(0);
        *id = b->call(u"encryption.check"_s,
                      QJsonObject{{"connectionId"_L1, m_connId}, {"bucket"_L1, m_bucket}, {"objects"_L1, objects}},
                      [this, self = QPointer(this), gen, keys, id](const QJsonValue &result, const RpcError &err) {
                          if (!self || gen != m_generation) {
                              return;
                          }
                          m_encCalls.remove(*id);
                          // A canceled check may be asked again; any other failure is not retried.
                          applyEncryption(keys, result, err.isError() && err.kind != "canceled"_L1);
                      });
        if (*id > 0) {
            m_encCalls.insert(*id, keys);
        }
    }
    recountEncryption();
}

void ObjectModel::applyEncryption(const QStringList &keys, const QJsonValue &result, bool failed)
{
    QHash<QString, QJsonObject> answers;
    const QJsonObject reply = result.toObject();
    for (const QJsonValue &v : reply.value("items"_L1).toArray()) {
        const QJsonObject o = v.toObject();
        answers.insert(o.value("key"_L1).toString(), o);
    }
    m_encRequests += reply.value("requests"_L1).toInt();
    for (const QString &key : keys) {
        const int row = rowOfKey(key);
        if (row < 0) {
            continue;
        }
        Row &r = m_rows[row];
        r.encryptionPending = false;
        const auto it = answers.constFind(key);
        if (it != answers.constEnd() && it->contains("encryption"_L1)) {
            const QJsonObject enc = it->value("encryption"_L1).toObject();
            r.encryption = enc.value("mode"_L1).toString();
            r.encryptionKeyId = enc.value("keyId"_L1).toString();
        } else if (failed || it != answers.constEnd()) {
            r.encryptionFailed = true;
        }
        const QModelIndex idx = index(row);
        Q_EMIT dataChanged(idx, idx, {EncryptionRole, EncryptionKeyIdRole, EncryptionPendingRole});
    }
    recountEncryption();
}

void ObjectModel::setEncryption(const QString &key, const QString &mode, const QString &keyId)
{
    const int row = rowOfKey(key);
    if (row < 0) {
        return;
    }
    Row &r = m_rows[row];
    r.encryption = mode;
    r.encryptionKeyId = keyId;
    r.encryptionFailed = false;
    const QModelIndex idx = index(row);
    Q_EMIT dataChanged(idx, idx, {EncryptionRole, EncryptionKeyIdRole});
    recountEncryption();
}

void ObjectModel::pauseEncryptionCheck()
{
    m_encPaused = true;
    cancelEncryptionCalls(-1, -1);
    Q_EMIT encryptionChanged();
}

void ObjectModel::resumeEncryptionCheck()
{
    m_encPaused = false;
    checkEncryption(m_visFirst, m_visLast);
}

// --- sorting ------------------------------------------------------------------------

// Names are ordered as the backend listed them; the other columns by their
// values, rows with equal values in the backend's order.
bool ObjectModel::lessThan(const Row &a, const Row &b) const
{
    if (a.folder != b.folder) {
        return a.folder; // folders first, regardless of order
    }
    auto cmp = [&]() -> int {
        switch (m_sortColumn) {
        case SizeColumn:
            return a.size < b.size ? -1 : (a.size > b.size ? 1 : 0);
        case ModifiedColumn:
            return a.modified < b.modified ? -1 : (a.modified > b.modified ? 1 : 0);
        case ClassColumn:
            return a.storageClass.compare(b.storageClass);
        default:
            return 0;
        }
    }();
    if (cmp == 0) {
        cmp = a.seq < b.seq ? -1 : (a.seq > b.seq ? 1 : 0);
    }
    return m_sortDesc ? cmp > 0 : cmp < 0;
}

void ObjectModel::keepSortable()
{
    if (m_complete || (m_sortColumn == NameColumn && !m_sortDesc)) {
        return;
    }
    m_sortColumn = NameColumn;
    m_sortDesc = false;
    Q_EMIT sortChanged();
}

void ObjectModel::applySort()
{
    Q_EMIT layoutAboutToBeChanged({}, QAbstractItemModel::VerticalSortHint);
    const QModelIndexList oldPersistent = persistentIndexList();
    QList<QString> persistentKeys;
    for (const QModelIndex &i : oldPersistent) {
        persistentKeys.append(m_rows.at(i.row()).key);
    }
    const QString anchorKey = m_anchor >= 0 && m_anchor < m_rows.size() ? m_rows.at(m_anchor).key : QString();

    std::stable_sort(m_rows.begin(), m_rows.end(), [this](const Row &a, const Row &b) {
        return lessThan(a, b);
    });

    QModelIndexList newPersistent;
    for (const QString &k : std::as_const(persistentKeys)) {
        newPersistent.append(index(rowOfKey(k)));
    }
    changePersistentIndexList(oldPersistent, newPersistent);
    m_anchor = anchorKey.isEmpty() ? -1 : rowOfKey(anchorKey);
    Q_EMIT layoutChanged({}, QAbstractItemModel::VerticalSortHint);
    Q_EMIT selectionChanged();
}

void ObjectModel::sortBy(int column)
{
    if (!m_complete) {
        return;
    }
    if (column == m_sortColumn) {
        m_sortDesc = !m_sortDesc;
    } else {
        m_sortColumn = column;
        m_sortDesc = false;
    }
    applySort();
    Q_EMIT sortChanged();
}

// --- selection ---------------------------------------------------------------------

void ObjectModel::select(int row, int mode)
{
    if (m_stale || row < 0 || row >= m_rows.size()) {
        return;
    }
    auto set = [this](int r, bool on) {
        if (m_rows[r].selected != on) {
            m_rows[r].selected = on;
            m_selected += on ? 1 : -1;
            const QModelIndex i = index(r);
            Q_EMIT dataChanged(i, i, {SelectedRole});
        }
    };
    switch (mode) {
    case Toggle:
        set(row, !m_rows.at(row).selected);
        m_anchor = row;
        break;
    case Range: {
        const int from = m_anchor < 0 ? row : m_anchor;
        const int lo = std::min(from, row);
        const int hi = std::max(from, row);
        for (int r = 0; r < m_rows.size(); ++r) {
            set(r, r >= lo && r <= hi);
        }
        break; // anchor stays
    }
    default:
        for (int r = 0; r < m_rows.size(); ++r) {
            set(r, r == row);
        }
        m_anchor = row;
    }
    ensureSelectedAnchor();
    Q_EMIT selectionChanged();
}

void ObjectModel::ensureSelectedAnchor()
{
    if (m_anchor < 0 || !m_rows.at(m_anchor).selected) {
        const auto first = std::find_if(m_rows.cbegin(), m_rows.cend(), [](const Row &r) { return r.selected; });
        m_anchor = first == m_rows.cend() ? -1 : int(first - m_rows.cbegin());
    }
}

void ObjectModel::selectAll()
{
    if (m_stale) {
        return;
    }
    if (m_anchor < 0 && !m_rows.isEmpty()) {
        m_anchor = 0;
    }
    for (int r = 0; r < m_rows.size(); ++r) {
        m_rows[r].selected = true;
    }
    m_selected = int(m_rows.size());
    if (!m_rows.isEmpty()) {
        Q_EMIT dataChanged(index(0), index(int(m_rows.size()) - 1), {SelectedRole});
    }
    Q_EMIT selectionChanged();
}

void ObjectModel::clearSelection()
{
    for (int r = 0; r < m_rows.size(); ++r) {
        m_rows[r].selected = false;
    }
    m_selected = 0;
    m_anchor = -1;
    if (!m_rows.isEmpty()) {
        Q_EMIT dataChanged(index(0), index(int(m_rows.size()) - 1), {SelectedRole});
    }
    Q_EMIT selectionChanged();
}

QStringList ObjectModel::selectedKeys() const
{
    if (m_stale) {
        return {};
    }
    QStringList out;
    for (const Row &r : m_rows) {
        if (r.selected && !r.folder) {
            out.append(r.key);
        }
    }
    return out;
}

QStringList ObjectModel::selectedPrefixes() const
{
    if (m_stale) {
        return {};
    }
    QStringList out;
    for (const Row &r : m_rows) {
        if (r.selected && r.folder) {
            out.append(r.key);
        }
    }
    return out;
}

QVariantMap ObjectModel::get(int row) const
{
    if (m_stale || row < 0 || row >= m_rows.size()) {
        return {};
    }
    const Row &r = m_rows.at(row);
    return {
        {u"key"_s, r.key},
        {u"name"_s, r.name},
        {u"isFolder"_s, r.folder},
        {u"size"_s, r.size},
        {u"lastModified"_s, r.modified},
        {u"etag"_s, r.etag},
        {u"storageClass"_s, r.storageClass},
        {u"selected"_s, r.selected},
        {u"encryption"_s, r.encryption},
        {u"encryptionKeyId"_s, r.encryptionKeyId},
    };
}

int ObjectModel::rowStartingWith(const QString &text, int from) const
{
    const int n = int(m_rows.size());
    if (text.isEmpty() || n == 0) {
        return -1;
    }
    from = ((from % n) + n) % n;
    for (int i = 0; i < n; ++i) {
        const int r = (from + i) % n;
        if (m_rows.at(r).name.startsWith(text, Qt::CaseInsensitive)) {
            return r;
        }
    }
    return -1;
}

int ObjectModel::rowOfKey(const QString &key) const
{
    for (int r = 0; r < m_rows.size(); ++r) {
        if (m_rows.at(r).key == key) {
            return r;
        }
    }
    return -1;
}
