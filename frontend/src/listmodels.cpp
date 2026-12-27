// SPDX-License-Identifier: Apache-2.0
#include "listmodels.h"
#include "backendprocess.h"

#include <QJsonArray>
#include <QPointer>

using namespace Qt::StringLiterals;

JsonListModel::JsonListModel(const QList<QByteArray> &keys, QObject *parent)
    : QAbstractListModel(parent)
    , m_keys(keys)
{
}

BackendProcess *JsonListModel::backend() const
{
    return m_backend ? m_backend : BackendProcess::instance();
}

int JsonListModel::rowCount(const QModelIndex &parent) const
{
    return parent.isValid() ? 0 : int(m_items.size());
}

QHash<int, QByteArray> JsonListModel::roleNames() const
{
    QHash<int, QByteArray> r;
    for (int i = 0; i < m_keys.size(); ++i) {
        r.insert(Qt::UserRole + 1 + i, m_keys.at(i));
    }
    return r;
}

QVariant JsonListModel::data(const QModelIndex &index, int role) const
{
    if (!checkIndex(index, CheckIndexOption::IndexIsValid | CheckIndexOption::ParentIsInvalid)) {
        return {};
    }
    const int k = role - Qt::UserRole - 1;
    if (k < 0 || k >= m_keys.size()) {
        return {};
    }
    return m_items.at(index.row()).value(QString::fromLatin1(m_keys.at(k))).toVariant();
}

QVariantMap JsonListModel::get(int row) const
{
    return row >= 0 && row < m_items.size() ? m_items.at(row).toVariantMap() : QVariantMap();
}

int JsonListModel::indexOf(const QString &key, const QVariant &value) const
{
    for (int i = 0; i < m_items.size(); ++i) {
        if (m_items.at(i).value(key).toVariant() == value) {
            return i;
        }
    }
    return -1;
}

void JsonListModel::setItems(const QList<QJsonObject> &items)
{
    const int before = int(m_items.size());
    beginResetModel();
    m_items = items;
    endResetModel();
    if (before != m_items.size()) {
        Q_EMIT countChanged();
    }
}

void JsonListModel::updateItem(int row, const QJsonObject &patch)
{
    if (row < 0 || row >= m_items.size()) {
        return;
    }
    QJsonObject &o = m_items[row];
    for (auto it = patch.begin(); it != patch.end(); ++it) {
        o.insert(it.key(), it.value());
    }
    Q_EMIT dataChanged(index(row), index(row));
}

void JsonListModel::load(const QString &method, const QJsonObject &params)
{
    BackendProcess *b = backend();
    if (!b) {
        return;
    }
    const int gen = ++m_generation;
    m_loading = true;
    Q_EMIT loadingChanged();
    // The answer may arrive after the model is gone (its view closed meanwhile).
    b->call(method, params, [this, self = QPointer(this), gen](const QJsonValue &result, const RpcError &err) {
        if (!self || gen != m_generation) {
            return;
        }
        m_loading = false;
        Q_EMIT loadingChanged();
        if (err.isError()) {
            m_error = err.message;
            m_errorKind = err.kind;
            setItems({});
        } else {
            m_error.clear();
            m_errorKind.clear();
            QList<QJsonObject> items;
            for (const QJsonValue &v : result.toObject().value("items"_L1).toArray()) {
                items.append(v.toObject());
            }
            prepareItems(items);
            setItems(items);
            resultLoaded(result.toObject());
        }
        Q_EMIT errorChanged();
        Q_EMIT loaded();
    });
}

// --- connections ------------------------------------------------------------------

ConnectionModel::ConnectionModel(QObject *parent)
    : JsonListModel({"id", "name", "provider", "kind", "summary", "secrets"}, parent)
{
    if (BackendProcess *b = BackendProcess::instance()) {
        connect(b, &BackendProcess::ready, this, &ConnectionModel::reload);
        if (b->isReady()) {
            reload();
        }
    }
}

void ConnectionModel::reload()
{
    load(u"connection.list"_s, {});
}

void ConnectionModel::resultLoaded(const QJsonObject &result)
{
    const bool legacy = result.value("legacyIgnored"_L1).toBool();
    if (legacy != m_legacyIgnored) {
        m_legacyIgnored = legacy;
        Q_EMIT legacyIgnoredChanged();
    }
}

// --- buckets -------------------------------------------------------------------------

BucketModel::BucketModel(QObject *parent)
    : JsonListModel({"name", "created", "versioning", "objectLock", "emptySince", "emptyExpected", "unreadable", "infoLoaded"}, parent)
{
}

void BucketModel::setConnectionId(const QString &id)
{
    if (id == m_connId) {
        return;
    }
    m_connId = id;
    Q_EMIT connectionIdChanged();
    reload();
}

void BucketModel::reload()
{
    m_keepInfo = false;
    if (m_connId.isEmpty()) {
        setItems({});
        return;
    }
    load(u"bucket.list"_s, {{"connectionId"_L1, m_connId}});
}

void BucketModel::relist()
{
    reload();
    m_keepInfo = true;
}

void BucketModel::prepareItems(QList<QJsonObject> &items)
{
    if (!m_keepInfo) {
        return;
    }
    m_keepInfo = false;
    QHash<QString, QJsonObject> known;
    for (const QJsonObject &o : std::as_const(m_items)) {
        if (o.value("infoLoaded"_L1).toBool()) {
            known.insert(o.value("name"_L1).toString(), o);
        }
    }
    for (QJsonObject &o : items) {
        const auto it = known.constFind(o.value("name"_L1).toString());
        if (it == known.constEnd()) {
            continue;
        }
        for (const auto key : {"versioning"_L1, "objectLock"_L1, "emptySince"_L1, "emptyExpected"_L1, "unreadable"_L1, "infoLoaded"_L1}) {
            if (it->contains(key)) {
                o.insert(key, it->value(key));
            }
        }
    }
}

void BucketModel::refreshInfo(int row)
{
    if (row >= 0 && row < m_items.size()) {
        updateItem(row, {{"infoLoaded"_L1, false}});
        loadInfo(row);
    }
}

void BucketModel::loadInfo(int row)
{
    if (row < 0 || row >= m_items.size() || m_items.at(row).value("infoLoaded"_L1).toBool()) {
        return;
    }
    const QString name = m_items.at(row).value("name"_L1).toString();
    updateItem(row, {{"infoLoaded"_L1, true}}); // don't request twice
    BackendProcess *b = backend();
    if (!b) {
        return;
    }
    b->call(u"bucket.info"_s, QJsonObject{{"connectionId"_L1, m_connId}, {"bucket"_L1, name}},
            [this, self = QPointer(this), name](const QJsonValue &result, const RpcError &err) {
                if (!self || err.isError()) {
                    return;
                }
                const int r = indexOf(u"name"_s, name);
                const QJsonObject info = result.toObject();
                updateItem(r, {{"versioning"_L1, info.value("versioning"_L1)},
                                {"objectLock"_L1, info.value("objectLock"_L1)},
                                {"emptySince"_L1, info.value("emptySince"_L1).toString()},
                                {"emptyExpected"_L1, info.value("emptyExpected"_L1).toString()},
                                {"unreadable"_L1, info.value("unreadable"_L1)}});
            });
}
