// SPDX-License-Identifier: Apache-2.0
#pragma once

#include <QAbstractListModel>
#include <QElapsedTimer>
#include <QJsonObject>
#include <QUrl>
#include <QtQml/qqmlregistration.h>

class BackendProcess;

// All uploads/downloads of the session ("Transfers" singleton), kept in sync
// with the backend's transfer.progress notifications. Whether a transfer is
// active or ended is the backend's word (its active/ended fields).
class TransferModel : public QAbstractListModel
{
    Q_OBJECT
    QML_NAMED_ELEMENT(Transfers)
    QML_SINGLETON

    Q_PROPERTY(int count READ count NOTIFY countChanged)
    Q_PROPERTY(int activeCount READ activeCount NOTIFY statsChanged)
    Q_PROPERTY(int failedCount READ failedCount NOTIFY statsChanged)
    // 0..1 over active transfers (and the ones finished while others run).
    Q_PROPERTY(double progress READ progress NOTIFY statsChanged)
    Q_PROPERTY(double bytesPerSecond READ bytesPerSecond NOTIFY statsChanged)

public:
    enum Roles {
        IdRole = Qt::UserRole + 1,
        KindRole,
        ConnectionIdRole,
        BucketRole,
        KeyRole,
        LocalPathRole,
        StateRole,
        BytesRole,
        TotalRole,
        ProgressRole,
        ErrorRole,
        ErrorKindRole,
        ErrorDetailRole,
        ActiveRole,
        EndedRole,
        // The backend restarted while it was active: it knows it no more.
        InterruptedRole,
        // While the storage asked the transfer to wait (a rate limit): until
        // when, RFC 3339 by the backend's clock; "" otherwise.
        WaitingUntilRole,
    };

    explicit TransferModel(QObject *parent = nullptr);
    void setBackend(BackendProcess *b);

    int rowCount(const QModelIndex &parent = {}) const override;
    QVariant data(const QModelIndex &index, int role) const override;
    QHash<int, QByteArray> roleNames() const override;

    int count() const { return int(m_items.size()); }
    int activeCount() const;
    int failedCount() const;
    double progress() const;
    double bytesPerSecond() const { return m_speed; }

    // Uploads local files/folders into the folder keyPrefix ("" or "dir/");
    // the backend names the objects.
    // onConflict: "ask" (existing keys are not touched; uploadConflicts is
    // emitted once for all urls that hit one), "skip" or "replace". One
    // request (a batch) for all urls: the backend collects the conflicts.
    Q_INVOKABLE void upload(const QString &connectionId, const QString &bucket, const QString &keyPrefix, const QList<QUrl> &urls,
                            const QString &onConflict = QStringLiteral("ask"));
    // Downloads objects into a local folder; the backend names the files
    // (localPath of each transfer).
    Q_INVOKABLE void download(const QString &connectionId, const QString &bucket, const QStringList &keys, const QUrl &folder);
    // Downloads folders (prefixes ending in "/"), each into a new folder in
    // folder named after it; the backend names it and the files in it. One
    // downloadSkipped for all of them.
    Q_INVOKABLE void downloadFolders(const QString &connectionId, const QString &bucket, const QStringList &prefixes,
                                     const QUrl &folder);
    // Downloads specific versions: items are {key, versionId}.
    Q_INVOKABLE void downloadVersions(const QString &connectionId, const QString &bucket, const QVariantList &items, const QUrl &folder);
    Q_INVOKABLE void cancel(const QString &id);
    // Asks the backend to forget the ended transfers; the rows become its
    // answer (rows of a backend run before are dropped too).
    Q_INVOKABLE void clearFinished();
    Q_INVOKABLE void resync();

Q_SIGNALS:
    void countChanged();
    void statsChanged();
    // A request was rejected before a transfer existed (bad path, conflict, …);
    // params are the values the text of detail shows.
    void requestFailed(const QString &what, const QString &message, const QString &kind, const QString &detail,
                       const QVariantMap &params);
    // A transfer ended (done, failed or canceled).
    void finished(const QString &id, const QString &state);
    // URLs held back for conflict resolution. requiresReplace means storage
    // cannot publish exclusively, even when the key currently appears absent.
    void uploadConflicts(const QString &connectionId, const QString &bucket, const QString &keyPrefix, const QList<QUrl> &urls,
                         const QStringList &conflicts, bool truncated, bool requiresReplace);
    // Local entries an upload did not upload (links inside folders, special
    // files, empty folders): paths are {localPath, reason}, up to the
    // backend's cap (truncated: there were more); counts are per reason.
    void uploadSkipped(const QVariantList &paths, const QVariantMap &counts, bool truncated);
    // Objects folder downloads left out (keys the local system cannot store
    // as names): keys are {key, reason}, as uploadSkipped.
    void downloadSkipped(const QVariantList &keys, const QVariantMap &counts, bool truncated);

private:
    void upsert(const QJsonObject &v);
    void onNotification(const QString &method, const QVariant &params);
    void updateSpeed();
    BackendProcess *backend() const;

    BackendProcess *m_backend = nullptr;
    QList<QJsonObject> m_items;
    QElapsedTimer m_speedClock;
    qint64 m_lastBytes = 0;
    double m_speed = 0;
};
