// SPDX-License-Identifier: Apache-2.0
// Versioning views: a generic paged list base, the version list (one folder
// or one key's history) and the "Deleted objects" list.
#pragma once

#include <QAbstractListModel>
#include <QJsonObject>
#include <QtQml/qqmlregistration.h>

class BackendProcess;

// Paged list of QVariantMap rows loaded from one backend method; handles
// stale responses, paging (fetchMore), errors and multi-selection.
class PagedListModel : public QAbstractListModel
{
    Q_OBJECT
    Q_PROPERTY(int count READ count NOTIFY countChanged)
    Q_PROPERTY(bool loading READ isLoading NOTIFY loadingChanged)
    Q_PROPERTY(bool hasMore READ hasMore NOTIFY loadingChanged)
    Q_PROPERTY(QString errorString READ errorString NOTIFY errorChanged)
    Q_PROPERTY(QString errorKind READ errorKind NOTIFY errorChanged)
    Q_PROPERTY(int selectedCount READ selectedCount NOTIFY selectionChanged)
    Q_PROPERTY(int currentRow READ currentRow NOTIFY selectionChanged)
    Q_PROPERTY(int pageSize READ pageSize WRITE setPageSize NOTIFY pageSizeChanged)

public:
    enum SelectMode { Replace, Toggle, Range };
    Q_ENUM(SelectMode)

    PagedListModel(const QList<QByteArray> &roles, QObject *parent);

    void setBackend(BackendProcess *b) { m_backend = b; }

    int rowCount(const QModelIndex &parent = {}) const override;
    QVariant data(const QModelIndex &index, int role) const override;
    QHash<int, QByteArray> roleNames() const override;
    bool canFetchMore(const QModelIndex &parent) const override;
    void fetchMore(const QModelIndex &parent) override;

    int count() const { return int(m_rows.size()); }
    bool isLoading() const { return m_loading; }
    bool hasMore() const { return !m_nextToken.isEmpty(); }
    QString errorString() const { return m_error; }
    QString errorKind() const { return m_errorKind; }
    int selectedCount() const { return m_selected; }
    int currentRow() const { return m_current; }
    int pageSize() const { return m_pageSize; }
    void setPageSize(int n);

    Q_INVOKABLE void reload();
    Q_INVOKABLE void loadMore() { fetchMore({}); }
    Q_INVOKABLE QVariantMap get(int row) const;
    Q_INVOKABLE void select(int row, int mode = Replace);
    Q_INVOKABLE void selectAll();
    Q_INVOKABLE void clearSelection();
    // Sets the current row without touching the selection (checkbox lists).
    Q_INVOKABLE void setCurrent(int row);
    Q_INVOKABLE QVariantList selectedRows() const;

Q_SIGNALS:
    void countChanged();
    void loadingChanged();
    void errorChanged();
    void selectionChanged();
    void pageSizeChanged();
    void pageLoaded();

protected:
    // Coalesces several property changes into one reload.
    void scheduleReload();
    virtual bool ready() const = 0;
    virtual QString method() const = 0;
    virtual QJsonObject params() const = 0;
    // Appends the rows of one result page.
    virtual void parsePage(const QJsonObject &page, QList<QVariantMap> &rows) const = 0;

private:
    BackendProcess *backend() const;
    void clearListing();
    void requestPage();

    QList<QByteArray> m_roles;
    QList<QVariantMap> m_rows;
    BackendProcess *m_backend = nullptr;
    QString m_nextToken, m_error, m_errorKind;
    int m_pageSize = 1000;
    int m_generation = 0;
    int m_selected = 0;
    int m_current = -1;
    bool m_loading = false;
    bool m_reloadPending = false;
};

// Versions of one folder level (folders + every version of the objects in it)
// or, with `key` set, the full history of one key. Newest first per key.
class VersionModel : public PagedListModel
{
    Q_OBJECT
    QML_NAMED_ELEMENT(S3VersionModel)
    Q_PROPERTY(QString connectionId MEMBER m_connId WRITE setConnectionId NOTIFY locationChanged)
    Q_PROPERTY(QString bucket MEMBER m_bucket WRITE setBucket NOTIFY locationChanged)
    Q_PROPERTY(QString prefix MEMBER m_prefix WRITE setPrefix NOTIFY locationChanged)
    Q_PROPERTY(QString key MEMBER m_key WRITE setKey NOTIFY locationChanged)
public:
    explicit VersionModel(QObject *parent = nullptr);
    void setConnectionId(const QString &v);
    void setBucket(const QString &v);
    void setPrefix(const QString &v);
    void setKey(const QString &v);
Q_SIGNALS:
    void locationChanged();

protected:
    bool ready() const override;
    QString method() const override;
    QJsonObject params() const override;
    void parsePage(const QJsonObject &page, QList<QVariantMap> &rows) const override;

private:
    QString m_connId, m_bucket, m_prefix, m_key;
};

// Keys under a prefix (recursive) whose current version is a delete marker.
class DeletedModel : public PagedListModel
{
    Q_OBJECT
    QML_NAMED_ELEMENT(S3DeletedModel)
    Q_PROPERTY(QString connectionId MEMBER m_connId WRITE setConnectionId NOTIFY locationChanged)
    Q_PROPERTY(QString bucket MEMBER m_bucket WRITE setBucket NOTIFY locationChanged)
    Q_PROPERTY(QString prefix MEMBER m_prefix WRITE setPrefix NOTIFY locationChanged)
public:
    explicit DeletedModel(QObject *parent = nullptr);
    void setConnectionId(const QString &v);
    void setBucket(const QString &v);
    void setPrefix(const QString &v);
Q_SIGNALS:
    void locationChanged();

protected:
    bool ready() const override;
    QString method() const override;
    QJsonObject params() const override;
    void parsePage(const QJsonObject &page, QList<QVariantMap> &rows) const override;

private:
    QString m_connId, m_bucket, m_prefix;
};
