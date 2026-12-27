// SPDX-License-Identifier: Apache-2.0
#include "transfermodel.h"
#include "backendprocess.h"

#include <QJsonArray>
#include <QSet>

#include <memory>


using namespace Qt::StringLiterals;

namespace
{
// A row the backend no longer knows (it restarted): kept for the user, never
// matched by a new transfer that happens to get its id.
const auto LostKey = "lost"_L1;
// Its error kind when it was still active: the client-side kind of a crash.
const auto BackendCrashed = "backendCrashed"_L1;

bool isLost(const QJsonObject &o)
{
    return o.value(LostKey).toBool();
}
bool isActive(const QJsonObject &o)
{
    return o.value("active"_L1).toBool();
}
} // namespace

TransferModel::TransferModel(QObject *parent)
    : QAbstractListModel(parent)
{
    setBackend(BackendProcess::instance());
}

void TransferModel::setBackend(BackendProcess *b)
{
    if (m_backend) {
        disconnect(m_backend, nullptr, this, nullptr);
    }
    m_backend = b;
    if (b) {
        connect(b, &BackendProcess::notificationReceived, this, &TransferModel::onNotification);
        connect(b, &BackendProcess::ready, this, &TransferModel::resync);
    }
}

BackendProcess *TransferModel::backend() const
{
    return m_backend;
}

int TransferModel::rowCount(const QModelIndex &parent) const
{
    return parent.isValid() ? 0 : int(m_items.size());
}

QHash<int, QByteArray> TransferModel::roleNames() const
{
    return {
        {IdRole, "transferId"},
        {KindRole, "kind"},
        {ConnectionIdRole, "connectionId"},
        {BucketRole, "bucket"},
        {KeyRole, "key"},
        {LocalPathRole, "localPath"},
        {StateRole, "transferState"},
        {BytesRole, "bytes"},
        {TotalRole, "total"},
        {ProgressRole, "progress"},
        {ErrorRole, "errorMessage"},
        {ErrorKindRole, "errorKind"},
        {ErrorDetailRole, "errorDetail"},
        {ActiveRole, "active"},
        {EndedRole, "ended"},
        {InterruptedRole, "interrupted"},
        {WaitingUntilRole, "waitingUntil"},
    };
}

QVariant TransferModel::data(const QModelIndex &index, int role) const
{
    if (!checkIndex(index, CheckIndexOption::IndexIsValid | CheckIndexOption::ParentIsInvalid)) {
        return {};
    }
    const QJsonObject &o = m_items.at(index.row());
    switch (role) {
    case IdRole:
        return o.value("id"_L1).toString();
    case KindRole:
        return o.value("kind"_L1).toString();
    case ConnectionIdRole:
        return o.value("connectionId"_L1).toString();
    case BucketRole:
        return o.value("bucket"_L1).toString();
    case KeyRole:
        return o.value("key"_L1).toString();
    case LocalPathRole:
        return o.value("localPath"_L1).toString();
    case StateRole:
        return o.value("state"_L1).toString();
    case BytesRole:
        return o.value("bytes"_L1).toInteger();
    case TotalRole:
        return o.value("total"_L1).toInteger();
    case ProgressRole: {
        const qint64 total = o.value("total"_L1).toInteger();
        if (total <= 0) {
            return o.value("ended"_L1).toBool() && !o.contains("error"_L1) ? 1.0 : 0.0;
        }
        return double(o.value("bytes"_L1).toInteger()) / double(total);
    }
    case ErrorRole:
        return o.value("error"_L1).toObject().value("message"_L1).toString();
    case ErrorKindRole:
        return o.value("error"_L1).toObject().value("data"_L1).toObject().value("kind"_L1).toString();
    case ErrorDetailRole:
        return o.value("error"_L1).toObject().value("data"_L1).toObject().value("detail"_L1).toString();
    case ActiveRole:
        return isActive(o);
    case EndedRole:
        return o.value("ended"_L1).toBool();
    case InterruptedRole:
        return isLost(o) && o.value("error"_L1).toObject().value("data"_L1).toObject().value("kind"_L1).toString() == BackendCrashed;
    case WaitingUntilRole:
        return o.value("waitingUntil"_L1).toString();
    }
    return {};
}

int TransferModel::activeCount() const
{
    int n = 0;
    for (const QJsonObject &o : m_items) {
        n += isActive(o) ? 1 : 0;
    }
    return n;
}

// Failed transfers are the ones with an error (a canceled one has none).
int TransferModel::failedCount() const
{
    int n = 0;
    for (const QJsonObject &o : m_items) {
        n += o.contains("error"_L1) ? 1 : 0;
    }
    return n;
}

double TransferModel::progress() const
{
    qint64 bytes = 0;
    qint64 total = 0;
    for (const QJsonObject &o : m_items) {
        if (isActive(o)) {
            bytes += o.value("bytes"_L1).toInteger();
            total += o.value("total"_L1).toInteger();
        }
    }
    return total > 0 ? double(bytes) / double(total) : 0.0;
}

void TransferModel::updateSpeed()
{
    qint64 bytes = 0;
    for (const QJsonObject &o : m_items) {
        bytes += o.value("bytes"_L1).toInteger();
    }
    if (!m_speedClock.isValid()) {
        m_speedClock.start();
        m_lastBytes = bytes;
        return;
    }
    const qint64 ms = m_speedClock.elapsed();
    if (ms >= 1000) {
        const double instant = double(std::max<qint64>(0, bytes - m_lastBytes)) * 1000.0 / double(ms);
        m_speed = activeCount() == 0 ? 0.0 : (m_speed * 0.5 + instant * 0.5);
        m_lastBytes = bytes;
        m_speedClock.restart();
    }
}

void TransferModel::upsert(const QJsonObject &v)
{
    const QString id = v.value("id"_L1).toString();
    if (id.isEmpty()) {
        return;
    }
    for (int i = 0; i < m_items.size(); ++i) {
        if (!isLost(m_items.at(i)) && m_items.at(i).value("id"_L1).toString() == id) {
            const bool wasEnded = m_items.at(i).value("ended"_L1).toBool();
            m_items[i] = v;
            Q_EMIT dataChanged(index(i), index(i));
            if (!wasEnded && v.value("ended"_L1).toBool()) {
                Q_EMIT finished(id, v.value("state"_L1).toString());
            }
            updateSpeed();
            Q_EMIT statsChanged();
            return;
        }
    }
    beginInsertRows({}, int(m_items.size()), int(m_items.size()));
    m_items.append(v);
    endInsertRows();
    Q_EMIT countChanged();
    updateSpeed();
    Q_EMIT statsChanged();
}

void TransferModel::onNotification(const QString &method, const QVariant &params)
{
    if (method == "transfer.progress"_L1) {
        upsert(QJsonObject::fromVariantMap(params.toMap()));
    }
}

void TransferModel::upload(const QString &connectionId, const QString &bucket, const QString &keyPrefix, const QList<QUrl> &urls,
                           const QString &onConflict)
{
    BackendProcess *b = backend();
    if (!b || urls.isEmpty()) {
        return;
    }
    QJsonArray paths;
    for (const QUrl &url : urls) {
        paths.append(url.isLocalFile() ? url.toLocalFile() : url.toString());
    }
    const QJsonObject params{{"connectionId"_L1, connectionId}, {"bucket"_L1, bucket},     {"prefix"_L1, keyPrefix},
                             {"localPaths"_L1, paths},          {"onConflict"_L1, onConflict}};
    b->call(u"transfer.upload"_s, params, [=, this](const QJsonValue &result, const RpcError &err) {
        if (err.isError()) {
            for (const QJsonValue &p : paths) {
                Q_EMIT requestFailed(p.toString(), err.message, err.kind, err.detail, err.params);
            }
            return;
        }
        const QJsonObject r = result.toObject();
        for (const QJsonValue &v : r.value("items"_L1).toArray()) {
            upsert(v.toObject());
        }
        for (const QJsonValue &v : r.value("errors"_L1).toArray()) {
            const QJsonObject e = v.toObject().value("error"_L1).toObject();
            const QJsonObject data = e.value("data"_L1).toObject();
            Q_EMIT requestFailed(v.toObject().value("localPath"_L1).toString(), e.value("message"_L1).toString(),
                                 data.value("kind"_L1).toString(), data.value("detail"_L1).toString(),
                                 data.value("params"_L1).toObject().toVariantMap());
        }
        const QJsonArray skipped = r.value("skipped"_L1).toArray();
        if (!skipped.isEmpty()) {
            Q_EMIT uploadSkipped(skipped.toVariantList(), r.value("skippedCounts"_L1).toObject().toVariantMap(),
                                 r.value("skippedTruncated"_L1).toBool());
        }
        QList<QUrl> asked;
        for (const QJsonValue &p : r.value("conflictPaths"_L1).toArray()) {
            asked.append(QUrl::fromLocalFile(p.toString()));
        }
        if (!asked.isEmpty()) {
            QStringList conflicts;
            for (const QJsonValue &c : r.value("conflicts"_L1).toArray()) {
                conflicts.append(c.toString());
            }
            Q_EMIT uploadConflicts(connectionId, bucket, keyPrefix, asked, conflicts, r.value("conflictsTruncated"_L1).toBool(),
                                   r.value("requiresReplace"_L1).toBool());
        }
    });
}

void TransferModel::download(const QString &connectionId, const QString &bucket, const QStringList &keys, const QUrl &folder)
{
    QVariantList items;
    for (const QString &k : keys) {
        items.append(QVariantMap{{u"key"_s, k}});
    }
    downloadVersions(connectionId, bucket, items, folder);
}

void TransferModel::downloadFolders(const QString &connectionId, const QString &bucket, const QStringList &prefixes,
                                    const QUrl &folder)
{
    BackendProcess *b = backend();
    if (!b || prefixes.isEmpty()) {
        return;
    }
    const QString dir = folder.isLocalFile() ? folder.toLocalFile() : folder.toString();
    struct Skipped {
        qsizetype left = 0;
        QVariantList keys;
        QVariantMap counts;
        bool truncated = false;
    };
    auto all = std::make_shared<Skipped>();
    all->left = prefixes.size();
    const auto done = [this, all] {
        if (--all->left == 0 && !all->keys.isEmpty()) {
            Q_EMIT downloadSkipped(all->keys, all->counts, all->truncated);
        }
    };
    for (const QString &prefix : prefixes) {
        const QJsonObject params{{"connectionId"_L1, connectionId}, {"bucket"_L1, bucket}, {"prefix"_L1, prefix}, {"folder"_L1, dir}};
        b->call(u"transfer.downloadFolder"_s, params, [this, prefix, all, done](const QJsonValue &result, const RpcError &err) {
            if (err.isError()) {
                Q_EMIT requestFailed(prefix, err.message, err.kind, err.detail, err.params);
                done();
                return;
            }
            const QJsonObject r = result.toObject();
            for (const QJsonValue &v : r.value("items"_L1).toArray()) {
                upsert(v.toObject());
            }
            all->keys.append(r.value("skipped"_L1).toArray().toVariantList());
            const QVariantMap counts = r.value("skippedCounts"_L1).toObject().toVariantMap();
            for (auto it = counts.cbegin(); it != counts.cend(); ++it) {
                all->counts[it.key()] = all->counts.value(it.key()).toInt() + it.value().toInt();
            }
            all->truncated = all->truncated || r.value("skippedTruncated"_L1).toBool();
            done();
        });
    }
}

void TransferModel::downloadVersions(const QString &connectionId, const QString &bucket, const QVariantList &items, const QUrl &folder)
{
    BackendProcess *b = backend();
    if (!b) {
        return;
    }
    const QString dir = folder.isLocalFile() ? folder.toLocalFile() : folder.toString();
    for (const QVariant &item : items) {
        const QString key = item.toMap().value(u"key"_s).toString();
        const QString versionId = item.toMap().value(u"versionId"_s).toString();
        // A saved encryption key chosen for this item ("" = the backend decides).
        const QString keyId = item.toMap().value(u"keyId"_s).toString();
        QJsonObject params{{"connectionId"_L1, connectionId}, {"bucket"_L1, bucket}, {"key"_L1, key}, {"folder"_L1, dir}};
        if (!versionId.isEmpty()) {
            params.insert("versionId"_L1, versionId);
        }
        if (!keyId.isEmpty()) {
            params.insert("keyId"_L1, keyId);
        }
        b->call(u"transfer.download"_s, params, [this, key](const QJsonValue &result, const RpcError &err) {
            if (err.isError()) {
                Q_EMIT requestFailed(key, err.message, err.kind, err.detail, err.params);
                return;
            }
            upsert(result.toObject());
        });
    }
}

void TransferModel::cancel(const QString &id)
{
    if (BackendProcess *b = backend()) {
        b->call(u"transfer.cancel"_s, QJsonObject{{"id"_L1, id}}, nullptr);
    }
}

void TransferModel::clearFinished()
{
    BackendProcess *b = backend();
    if (!b) {
        return;
    }
    b->call(u"transfer.clearFinished"_s, QJsonValue(), [this](const QJsonValue &result, const RpcError &err) {
        if (err.isError()) {
            return;
        }
        QList<QJsonObject> left;
        for (const QJsonValue &v : result.toObject().value("items"_L1).toArray()) {
            left.append(v.toObject());
        }
        beginResetModel();
        m_items = left;
        endResetModel();
        Q_EMIT countChanged();
        Q_EMIT statsChanged();
    });
}

void TransferModel::resync()
{
    BackendProcess *b = backend();
    if (!b) {
        return;
    }
    b->call(u"transfer.list"_s, QJsonValue(), [this](const QJsonValue &result, const RpcError &err) {
        if (err.isError()) {
            return;
        }
        // A restarted backend knows nothing about earlier transfers: keep
        // them as lost rows; one that was still active is marked with the
        // client-side kind of a crash, the page says what happened.
        QList<QJsonObject> merged;
        QSet<QString> known;
        for (const QJsonValue &v : result.toObject().value("items"_L1).toArray()) {
            merged.append(v.toObject());
            known.insert(v.toObject().value("id"_L1).toString());
        }
        for (QJsonObject o : std::as_const(m_items)) {
            if (!isLost(o) && known.contains(o.value("id"_L1).toString())) {
                continue;
            }
            if (isActive(o)) {
                o.insert("active"_L1, false);
                o.insert("ended"_L1, true);
                o.insert("error"_L1, QJsonObject{{"data"_L1, QJsonObject{{"kind"_L1, BackendCrashed}}}});
            }
            o.insert(LostKey, true);
            merged.prepend(o);
        }
        beginResetModel();
        m_items = merged;
        endResetModel();
        Q_EMIT countChanged();
        Q_EMIT statsChanged();
    });
}
