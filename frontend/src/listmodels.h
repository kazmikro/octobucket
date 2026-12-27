// SPDX-License-Identifier: Apache-2.0
// Small list models backed by backend calls: connections and buckets.
#pragma once

#include <QAbstractListModel>
#include <QJsonObject>
#include <QtQml/qqmlregistration.h>

class BackendProcess;

// Generic list of JSON objects with roles derived from a fixed key list.
class JsonListModel : public QAbstractListModel
{
    Q_OBJECT
    Q_PROPERTY(int count READ count NOTIFY countChanged)
    Q_PROPERTY(bool loading READ isLoading NOTIFY loadingChanged)
    Q_PROPERTY(QString errorString READ errorString NOTIFY errorChanged)
    Q_PROPERTY(QString errorKind READ errorKind NOTIFY errorChanged)

public:
    JsonListModel(const QList<QByteArray> &keys, QObject *parent);

    void setBackend(BackendProcess *b) { m_backend = b; }

    int rowCount(const QModelIndex &parent = {}) const override;
    QVariant data(const QModelIndex &index, int role) const override;
    QHash<int, QByteArray> roleNames() const override;

    int count() const { return int(m_items.size()); }
    bool isLoading() const { return m_loading; }
    QString errorString() const { return m_error; }
    QString errorKind() const { return m_errorKind; }

    Q_INVOKABLE QVariantMap get(int row) const;
    Q_INVOKABLE int indexOf(const QString &key, const QVariant &value) const;

Q_SIGNALS:
    void countChanged();
    void loadingChanged();
    void errorChanged();
    void loaded();

protected:
    BackendProcess *backend() const;
    // Calls method and replaces the content with result.items.
    void load(const QString &method, const QJsonObject &params);
    // Lets a model adjust the items of a load that succeeded before they replace the content.
    virtual void prepareItems(QList<QJsonObject> &items)
    {
        Q_UNUSED(items)
    }
    // Called with the whole result of a load that succeeded, after the items.
    virtual void resultLoaded(const QJsonObject &result)
    {
        Q_UNUSED(result)
    }
    void setItems(const QList<QJsonObject> &items);
    void updateItem(int row, const QJsonObject &patch);
    QList<QJsonObject> m_items;

private:
    QList<QByteArray> m_keys;
    BackendProcess *m_backend = nullptr;
    QString m_error, m_errorKind;
    bool m_loading = false;
    int m_generation = 0;
};

// Saved connections ("ConnectionList" singleton). Reloads when the backend
// becomes ready.
class ConnectionModel : public JsonListModel
{
    Q_OBJECT
    QML_NAMED_ELEMENT(ConnectionList)
    QML_SINGLETON
    // Connections of an earlier version were not carried over (connection.list).
    Q_PROPERTY(bool legacyIgnored READ legacyIgnored NOTIFY legacyIgnoredChanged)
public:
    explicit ConnectionModel(QObject *parent = nullptr);
    Q_INVOKABLE void reload();
    bool legacyIgnored() const { return m_legacyIgnored; }
Q_SIGNALS:
    void legacyIgnoredChanged();

protected:
    void resultLoaded(const QJsonObject &result) override;

private:
    bool m_legacyIgnored = false;
};

// Buckets of one connection, with lazily loaded versioning / lock info.
class BucketModel : public JsonListModel
{
    Q_OBJECT
    QML_ELEMENT
    Q_PROPERTY(QString connectionId READ connectionId WRITE setConnectionId NOTIFY connectionIdChanged)
public:
    explicit BucketModel(QObject *parent = nullptr);
    QString connectionId() const { return m_connId; }
    void setConnectionId(const QString &id);
    Q_INVOKABLE void reload();
    // Lists the buckets again but keeps the info already loaded for those still
    // there: one request instead of one more per bucket.
    Q_INVOKABLE void relist();
    // Fetches bucket.info for a row once (versioning, objectLock).
    Q_INVOKABLE void loadInfo(int row);
    // Re-reads bucket.info for a row (after versioning changes).
    Q_INVOKABLE void refreshInfo(int row);
Q_SIGNALS:
    void connectionIdChanged();

protected:
    void prepareItems(QList<QJsonObject> &items) override;

private:
    QString m_connId;
    bool m_keepInfo = false;
};
