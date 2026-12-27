// SPDX-License-Identifier: Apache-2.0
#pragma once

#include <QAbstractListModel>
#include <QJsonObject>
#include <QtQml/qqmlregistration.h>

class BackendProcess;

// Saved sync jobs ("Jobs" singleton), kept current by job.event /
// job.removed notifications. Sends a desktop notification when a run ends.
class JobModel : public QAbstractListModel
{
    Q_OBJECT
    QML_NAMED_ELEMENT(Jobs)
    QML_SINGLETON

    Q_PROPERTY(int count READ count NOTIFY countChanged)
    Q_PROPERTY(int runningCount READ runningCount NOTIFY statsChanged)
    Q_PROPERTY(bool loading READ isLoading NOTIFY loadingChanged)

public:
    enum Roles {
        IdRole = Qt::UserRole + 1,
        NameRole,
        ModeRole,
        SourceRole, // QVariantMap endpoint
        DestRole,
        OptionsRole,
        StateRole,
        StatsRole,
        ErrorsRole,
        MessageRole,
        DetailRole, // run.detail: a code BackendTexts translates in place of the message
        PlanRole, // QVariantMap or null
        ProgressRole, // 0..1 while running
        CanRunRole, // the backend's canRun: job.run would start the job now
        RunBlockedRole, // the backend's runBlocked: why not, a code BackendTexts translates
        RouteRole, // "src → dst" display string
    };

    struct Notification {
        QString title;
        QString body;
    };
    // The desktop notification text for a job whose run has ended.
    static Notification notificationText(const QJsonObject &job);
    static Notification lockedNotificationText(bool ok);

    explicit JobModel(QObject *parent = nullptr);
    void setBackend(BackendProcess *b);
    // Desktop notifications on finished runs (on by default; tests turn it off).
    void setNotificationsEnabled(bool on) { m_notify = on; }

    int rowCount(const QModelIndex &parent = {}) const override;
    QVariant data(const QModelIndex &index, int role) const override;
    QHash<int, QByteArray> roleNames() const override;

    int count() const { return int(m_items.size()); }
    int runningCount() const;
    bool isLoading() const { return m_loading; }

    Q_INVOKABLE void reload();
    Q_INVOKABLE int indexOf(const QString &id) const;
    // The job as a JS object (null when unknown).
    Q_INVOKABLE QVariant get(const QString &id) const;
    Q_INVOKABLE QString idAt(int row) const;
    Q_INVOKABLE bool canRunJob(const QString &id) const;

    // Human readable endpoint: "/home/me/site" or "bucket/prefix".
    static QString endpointText(const QJsonObject &endpoint);

Q_SIGNALS:
    void countChanged();
    void statsChanged();
    void loadingChanged();
    void runFinished(const QString &id, const QString &name, const QString &state, const QString &message);

private:
    void upsert(const QJsonObject &job);
    void remove(const QString &id);
    void onNotification(const QString &method, const QVariant &params);
    void notifyDesktop(const QJsonObject &job);

    BackendProcess *m_backend = nullptr;
    QList<QJsonObject> m_items;
    bool m_loading = false;
    bool m_notify = true;
};
