// SPDX-License-Identifier: Apache-2.0
#include "versionmodels.h"
#include "backendprocess.h"

#include <QDateTime>
#include <QJsonArray>
#include <QPointer>
#include <QTimer>

using namespace Qt::StringLiterals;

namespace
{
QDateTime parseTime(const QJsonValue &v)
{
    return QDateTime::fromString(v.toString(), Qt::ISODateWithMs);
}

QString relativeName(const QString &key, const QString &prefix)
{
    const QString n = key.startsWith(prefix) ? key.mid(prefix.size()) : key;
    return n.isEmpty() ? key : n;
}
} // namespace

// --- PagedListModel ----------------------------------------------------------------

PagedListModel::PagedListModel(const QList<QByteArray> &roles, QObject *parent)
    : QAbstractListModel(parent)
    , m_roles(roles)
{
    m_roles.append("selected");
}

BackendProcess *PagedListModel::backend() const
{
    return m_backend ? m_backend : BackendProcess::instance();
}

int PagedListModel::rowCount(const QModelIndex &parent) const
{
    return parent.isValid() ? 0 : int(m_rows.size());
}

QHash<int, QByteArray> PagedListModel::roleNames() const
{
    QHash<int, QByteArray> r;
    for (int i = 0; i < m_roles.size(); ++i) {
        r.insert(Qt::UserRole + 1 + i, m_roles.at(i));
    }
    return r;
}

QVariant PagedListModel::data(const QModelIndex &index, int role) const
{
    if (!checkIndex(index, CheckIndexOption::IndexIsValid | CheckIndexOption::ParentIsInvalid)) {
        return {};
    }
    const int k = role - Qt::UserRole - 1;
    if (k < 0 || k >= m_roles.size()) {
        return {};
    }
    return m_rows.at(index.row()).value(QString::fromLatin1(m_roles.at(k)));
}

bool PagedListModel::canFetchMore(const QModelIndex &parent) const
{
    return !parent.isValid() && !m_loading && !m_nextToken.isEmpty();
}

void PagedListModel::fetchMore(const QModelIndex &parent)
{
    if (canFetchMore(parent)) {
        requestPage();
    }
}

void PagedListModel::setPageSize(int n)
{
    if (n != m_pageSize) {
        m_pageSize = n;
        Q_EMIT pageSizeChanged();
    }
}

void PagedListModel::scheduleReload()
{
    if (m_reloadPending) {
        return;
    }
    m_reloadPending = true;
    clearListing();
    QTimer::singleShot(0, this, [this] {
        m_reloadPending = false;
        if (ready()) {
            requestPage();
        }
    });
}

void PagedListModel::clearListing()
{
    ++m_generation;
    const bool hadRows = !m_rows.isEmpty();
    beginResetModel();
    m_rows.clear();
    m_nextToken.clear();
    m_selected = 0;
    m_current = -1;
    endResetModel();
    if (hadRows) {
        Q_EMIT countChanged();
    }
    Q_EMIT selectionChanged();
    if (!m_error.isEmpty()) {
        m_error.clear();
        m_errorKind.clear();
        Q_EMIT errorChanged();
    }
    m_loading = false;
    Q_EMIT loadingChanged();
}

void PagedListModel::reload()
{
    if (m_reloadPending) {
        return;
    }
    clearListing();
    if (ready()) {
        requestPage();
    }
}

void PagedListModel::requestPage()
{
    BackendProcess *b = backend();
    if (!b) {
        return;
    }
    m_loading = true;
    Q_EMIT loadingChanged();
    QJsonObject p = params();
    p.insert("pageSize"_L1, m_pageSize);
    if (!m_nextToken.isEmpty()) {
        p.insert("pageToken"_L1, m_nextToken);
    }
    const int gen = m_generation;
    b->call(method(), p, [this, self = QPointer(this), gen](const QJsonValue &result, const RpcError &err) {
        if (!self || gen != m_generation) {
            return;
        }
        m_loading = false;
        if (err.isError()) {
            m_nextToken.clear();
            m_error = err.message;
            m_errorKind = err.kind;
            Q_EMIT errorChanged();
            Q_EMIT loadingChanged();
            Q_EMIT pageLoaded();
            return;
        }
        const QJsonObject page = result.toObject();
        QList<QVariantMap> rows;
        parsePage(page, rows);
        m_nextToken = page.value("nextToken"_L1).toString();
        if (!rows.isEmpty()) {
            const int first = int(m_rows.size());
            beginInsertRows({}, first, first + int(rows.size()) - 1);
            for (QVariantMap &r : rows) {
                r.insert(u"selected"_s, false);
            }
            m_rows.append(rows);
            endInsertRows();
            Q_EMIT countChanged();
        }
        Q_EMIT loadingChanged();
        Q_EMIT pageLoaded();
    });
}

QVariantMap PagedListModel::get(int row) const
{
    return row >= 0 && row < m_rows.size() ? m_rows.at(row) : QVariantMap();
}

void PagedListModel::select(int row, int mode)
{
    if (row < 0 || row >= m_rows.size()) {
        return;
    }
    const int selectedRole = Qt::UserRole + int(m_roles.size()); // last role
    auto set = [&](int r, bool on) {
        if (m_rows[r].value(u"selected"_s).toBool() != on) {
            m_rows[r].insert(u"selected"_s, on);
            m_selected += on ? 1 : -1;
            Q_EMIT dataChanged(index(r), index(r), {selectedRole});
        }
    };
    switch (mode) {
    case Toggle:
        set(row, !m_rows.at(row).value(u"selected"_s).toBool());
        m_current = row;
        break;
    case Range: {
        const int from = m_current < 0 ? row : m_current;
        for (int r = 0; r < m_rows.size(); ++r) {
            set(r, r >= std::min(from, row) && r <= std::max(from, row));
        }
        break;
    }
    default:
        for (int r = 0; r < m_rows.size(); ++r) {
            set(r, r == row);
        }
        m_current = row;
    }
    Q_EMIT selectionChanged();
}

void PagedListModel::selectAll()
{
    for (int r = 0; r < m_rows.size(); ++r) {
        m_rows[r].insert(u"selected"_s, true);
    }
    m_selected = int(m_rows.size());
    if (!m_rows.isEmpty()) {
        Q_EMIT dataChanged(index(0), index(int(m_rows.size()) - 1));
    }
    Q_EMIT selectionChanged();
}

void PagedListModel::clearSelection()
{
    for (int r = 0; r < m_rows.size(); ++r) {
        m_rows[r].insert(u"selected"_s, false);
    }
    m_selected = 0;
    if (!m_rows.isEmpty()) {
        Q_EMIT dataChanged(index(0), index(int(m_rows.size()) - 1));
    }
    Q_EMIT selectionChanged();
}

void PagedListModel::setCurrent(int row)
{
    if (row >= -1 && row < m_rows.size() && row != m_current) {
        m_current = row;
        Q_EMIT selectionChanged();
    }
}

QVariantList PagedListModel::selectedRows() const
{
    QVariantList out;
    for (const QVariantMap &r : m_rows) {
        if (r.value(u"selected"_s).toBool()) {
            out.append(r);
        }
    }
    return out;
}

// --- VersionModel ---------------------------------------------------------------------

VersionModel::VersionModel(QObject *parent)
    : PagedListModel({"key", "name", "isFolder", "versionId", "isLatest", "isDeleteMarker", "size", "lastModified", "etag", "storageClass",
                      "encryption", "encryptionKeyId"},
                     parent)
{
}

void VersionModel::setConnectionId(const QString &v)
{
    if (v != m_connId) {
        m_connId = v;
        scheduleReload();
        Q_EMIT locationChanged();
    }
}

void VersionModel::setBucket(const QString &v)
{
    if (v != m_bucket) {
        m_bucket = v;
        scheduleReload();
        Q_EMIT locationChanged();
    }
}

void VersionModel::setPrefix(const QString &v)
{
    if (v != m_prefix) {
        m_prefix = v;
        scheduleReload();
        Q_EMIT locationChanged();
    }
}

void VersionModel::setKey(const QString &v)
{
    if (v != m_key) {
        m_key = v;
        scheduleReload();
        Q_EMIT locationChanged();
    }
}

bool VersionModel::ready() const
{
    return !m_connId.isEmpty() && !m_bucket.isEmpty();
}

QString VersionModel::method() const
{
    return u"object.listVersions"_s;
}

QJsonObject VersionModel::params() const
{
    QJsonObject p{{"connectionId"_L1, m_connId}, {"bucket"_L1, m_bucket}, {"prefix"_L1, m_prefix}};
    if (!m_key.isEmpty()) {
        p.insert("key"_L1, m_key);
    }
    return p;
}

void VersionModel::parsePage(const QJsonObject &page, QList<QVariantMap> &rows) const
{
    for (const QJsonValue &v : page.value("prefixes"_L1).toArray()) {
        const QString key = v.toString();
        rows.append({{u"key"_s, key}, {u"name"_s, relativeName(key, m_prefix)}, {u"isFolder"_s, true}});
    }
    for (const QJsonValue &v : page.value("versions"_L1).toArray()) {
        const QJsonObject o = v.toObject();
        const QString key = o.value("key"_L1).toString();
        rows.append({
            {u"key"_s, key},
            {u"name"_s, relativeName(key, m_prefix)},
            {u"isFolder"_s, false},
            {u"versionId"_s, o.value("versionId"_L1).toString()},
            {u"isLatest"_s, o.value("isLatest"_L1).toBool()},
            {u"isDeleteMarker"_s, o.value("isDeleteMarker"_L1).toBool()},
            {u"size"_s, o.value("size"_L1).toInteger()},
            {u"lastModified"_s, parseTime(o.value("lastModified"_L1))},
            {u"etag"_s, o.value("etag"_L1).toString()},
            {u"storageClass"_s, o.value("storageClass"_L1).toString()},
            // What earlier checks remembered ("" = not checked).
            {u"encryption"_s, o.value("encryption"_L1).toObject().value("mode"_L1).toString()},
            {u"encryptionKeyId"_s, o.value("encryption"_L1).toObject().value("keyId"_L1).toString()},
        });
    }
}

// --- DeletedModel ----------------------------------------------------------------------

DeletedModel::DeletedModel(QObject *parent)
    : PagedListModel({"key", "deletedAt", "markers", "versionCount", "lastVersionId", "lastSize", "lastModified", "restoreBlocked"}, parent)
{
    setPageSize(200);
}

void DeletedModel::setConnectionId(const QString &v)
{
    if (v != m_connId) {
        m_connId = v;
        scheduleReload();
        Q_EMIT locationChanged();
    }
}

void DeletedModel::setBucket(const QString &v)
{
    if (v != m_bucket) {
        m_bucket = v;
        scheduleReload();
        Q_EMIT locationChanged();
    }
}

void DeletedModel::setPrefix(const QString &v)
{
    if (v != m_prefix) {
        m_prefix = v;
        scheduleReload();
        Q_EMIT locationChanged();
    }
}

bool DeletedModel::ready() const
{
    return !m_connId.isEmpty() && !m_bucket.isEmpty();
}

QString DeletedModel::method() const
{
    return u"object.listDeleted"_s;
}

QJsonObject DeletedModel::params() const
{
    return {{"connectionId"_L1, m_connId}, {"bucket"_L1, m_bucket}, {"prefix"_L1, m_prefix}};
}

void DeletedModel::parsePage(const QJsonObject &page, QList<QVariantMap> &rows) const
{
    for (const QJsonValue &v : page.value("items"_L1).toArray()) {
        const QJsonObject o = v.toObject();
        rows.append({
            {u"key"_s, o.value("key"_L1).toString()},
            {u"deletedAt"_s, parseTime(o.value("deletedAt"_L1))},
            {u"markers"_s, o.value("markers"_L1).toInt()},
            {u"versionCount"_s, o.value("versionCount"_L1).toInt()},
            {u"lastVersionId"_s, o.value("lastVersionId"_L1).toString()},
            {u"lastSize"_s, o.value("lastSize"_L1).toInteger()},
            {u"lastModified"_s, parseTime(o.value("lastModified"_L1))},
            {u"restoreBlocked"_s, o.value("restoreBlocked"_L1).toString()},
        });
    }
}
