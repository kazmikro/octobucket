// SPDX-License-Identifier: Apache-2.0
#include "jobmodel.h"
#include "backendprocess.h"

#include <KLocalizedString>

#include "octobucket_config.h"

#include <QDBusArgument>
#include <QDBusConnection>
#include <QDBusMessage>
#include <QDBusPendingCall>
#include <QIcon>
#include <QImage>
#include <QJsonArray>
#include <QLocale>

using namespace Qt::StringLiterals;

namespace
{
bool isActive(const QString &state)
{
    return state == "queued"_L1 || state == "running"_L1;
}
bool isFinal(const QString &state)
{
    return state == "done"_L1 || state == "failed"_L1 || state == "canceled"_L1;
}
QString stateOf(const QJsonObject &job)
{
    return job.value("run"_L1).toObject().value("state"_L1).toString();
}
} // namespace

JobModel::JobModel(QObject *parent)
    : QAbstractListModel(parent)
{
    setBackend(BackendProcess::instance());
}

void JobModel::setBackend(BackendProcess *b)
{
    if (m_backend) {
        disconnect(m_backend, nullptr, this, nullptr);
    }
    m_backend = b;
    if (b) {
        connect(b, &BackendProcess::notificationReceived, this, &JobModel::onNotification);
        connect(b, &BackendProcess::ready, this, &JobModel::reload);
        if (b->isReady()) {
            reload();
        }
    }
}

int JobModel::rowCount(const QModelIndex &parent) const
{
    return parent.isValid() ? 0 : int(m_items.size());
}

QHash<int, QByteArray> JobModel::roleNames() const
{
    return {
        {IdRole, "jobId"},
        {NameRole, "name"},
        {ModeRole, "mode"},
        {SourceRole, "source"},
        {DestRole, "dest"},
        {OptionsRole, "options"},
        {StateRole, "runState"},
        {StatsRole, "stats"},
        {ErrorsRole, "errors"},
        {MessageRole, "message"},
        {DetailRole, "runDetail"},
        {PlanRole, "plan"},
        {ProgressRole, "progress"},
        {CanRunRole, "canRun"},
        {RunBlockedRole, "runBlocked"},
        {RouteRole, "route"},
    };
}

QString JobModel::endpointText(const QJsonObject &e)
{
    if (e.value("type"_L1).toString() == "local"_L1) {
        return e.value("path"_L1).toString();
    }
    return e.value("bucket"_L1).toString() + u'/' + e.value("prefix"_L1).toString();
}

QVariant JobModel::data(const QModelIndex &index, int role) const
{
    if (!checkIndex(index, CheckIndexOption::IndexIsValid | CheckIndexOption::ParentIsInvalid)) {
        return {};
    }
    const QJsonObject &j = m_items.at(index.row());
    const QJsonObject run = j.value("run"_L1).toObject();
    switch (role) {
    case IdRole:
        return j.value("id"_L1).toString();
    case NameRole:
        return j.value("name"_L1).toString();
    case ModeRole:
        return j.value("mode"_L1).toString();
    case SourceRole:
        return j.value("source"_L1).toObject().toVariantMap();
    case DestRole:
        return j.value("dest"_L1).toObject().toVariantMap();
    case OptionsRole:
        return j.value("options"_L1).toObject().toVariantMap();
    case StateRole:
        return run.value("state"_L1).toString();
    case StatsRole:
        return run.value("stats"_L1).toObject().toVariantMap();
    case ErrorsRole:
        return run.value("errors"_L1).toArray().toVariantList();
    case MessageRole:
        return run.value("message"_L1).toString();
    case DetailRole:
        return run.value("detail"_L1).toString();
    case PlanRole:
        return j.value("plan"_L1).isObject() ? QVariant(j.value("plan"_L1).toObject().toVariantMap()) : QVariant();
    case ProgressRole: {
        const QJsonObject st = run.value("stats"_L1).toObject();
        const double total = st.value("totalBytes"_L1).toDouble();
        return total > 0 ? st.value("bytes"_L1).toDouble() / total : 0.0;
    }
    case CanRunRole:
        return j.value("canRun"_L1).toBool();
    case RunBlockedRole:
        return j.value("runBlocked"_L1).toString();
    case RouteRole:
        return QString(endpointText(j.value("source"_L1).toObject()) + u" → "_s + endpointText(j.value("dest"_L1).toObject()));
    }
    return {};
}

int JobModel::runningCount() const
{
    int n = 0;
    for (const QJsonObject &j : m_items) {
        n += isActive(stateOf(j)) ? 1 : 0;
    }
    return n;
}

int JobModel::indexOf(const QString &id) const
{
    for (int i = 0; i < m_items.size(); ++i) {
        if (m_items.at(i).value("id"_L1).toString() == id) {
            return i;
        }
    }
    return -1;
}

QVariant JobModel::get(const QString &id) const
{
    const int i = indexOf(id);
    return i < 0 ? QVariant() : QVariant(m_items.at(i).toVariantMap());
}

QString JobModel::idAt(int row) const
{
    return row >= 0 && row < m_items.size() ? m_items.at(row).value("id"_L1).toString() : QString();
}

bool JobModel::canRunJob(const QString &id) const
{
    const int i = indexOf(id);
    return i >= 0 && m_items.at(i).value("canRun"_L1).toBool();
}

void JobModel::reload()
{
    if (!m_backend) {
        return;
    }
    m_loading = true;
    Q_EMIT loadingChanged();
    m_backend->call(u"job.list"_s, QJsonValue(), [this](const QJsonValue &result, const RpcError &err) {
        m_loading = false;
        Q_EMIT loadingChanged();
        if (err.isError()) {
            return;
        }
        beginResetModel();
        m_items.clear();
        for (const QJsonValue &v : result.toObject().value("items"_L1).toArray()) {
            m_items.append(v.toObject());
        }
        endResetModel();
        Q_EMIT countChanged();
        Q_EMIT statsChanged();
    });
}

void JobModel::upsert(const QJsonObject &job)
{
    const QString id = job.value("id"_L1).toString();
    const int i = indexOf(id);
    if (i < 0) {
        beginInsertRows({}, int(m_items.size()), int(m_items.size()));
        m_items.append(job);
        endInsertRows();
        Q_EMIT countChanged();
        Q_EMIT statsChanged();
        return;
    }
    const QString before = stateOf(m_items.at(i));
    m_items[i] = job;
    Q_EMIT dataChanged(index(i), index(i));
    Q_EMIT statsChanged();
    const QString after = stateOf(job);
    if (isActive(before) && isFinal(after)) {
        const QString name = job.value("name"_L1).toString();
        const QString message = job.value("run"_L1).toObject().value("message"_L1).toString();
        Q_EMIT runFinished(id, name, after, message);
        if (m_notify && after != "canceled"_L1) {
            notifyDesktop(job);
        }
    }
}

void JobModel::remove(const QString &id)
{
    const int i = indexOf(id);
    if (i < 0) {
        return;
    }
    beginRemoveRows({}, i, i);
    m_items.removeAt(i);
    endRemoveRows();
    Q_EMIT countChanged();
    Q_EMIT statsChanged();
}

void JobModel::onNotification(const QString &method, const QVariant &params)
{
    if (method == "job.event"_L1) {
        upsert(QJsonObject::fromVariantMap(params.toMap()));
    } else if (method == "job.removed"_L1) {
        remove(params.toMap().value(u"id"_s).toString());
    }
}

JobModel::Notification JobModel::notificationText(const QJsonObject &job)
{
    const QString name = job.value("name"_L1).toString();
    const QJsonObject run = job.value("run"_L1).toObject();
    if (stateOf(job) != "done"_L1) {
        const QString message = run.value("message"_L1).toString();
        return {
            i18nc("@title notification", "Synchronization failed: “%1”", name),
            message.isEmpty() ? i18nc("@info notification", "The synchronization stopped with an error.") : message,
        };
    }
    const QJsonObject stats = run.value("stats"_L1).toObject();
    const int files = int(stats.value("transfers"_L1).toDouble());
    const int deletes = int(stats.value("deletes"_L1).toDouble());
    const qint64 bytes = qint64(stats.value("bytes"_L1).toDouble());
    QStringList facts;
    if (files > 0) {
        const QString size = bytes < 1024 ? i18nc("@item:intext size in bytes", "%1 B", bytes)
                                          : QLocale().formattedDataSize(bytes, 1, QLocale::DataSizeTraditionalFormat);
        facts << i18ncp("@info notification", "%1 file, %2 transferred", "%1 files, %2 transferred", files, size);
    }
    if (deletes > 0) {
        facts << i18ncp("@info notification", "%1 file deleted", "%1 files deleted", deletes);
    }
    return {
        i18nc("@title notification", "Synchronization finished"),
        facts.isEmpty() ? i18nc("@info notification", "“%1”: everything was already up to date", name)
                        : i18nc("@info notification", "“%1”: %2", name, facts.join(i18nc("@item:intext list separator", ", "))),
    };
}

// While the application is locked a notification says no more than that a
// job ended: its name and error message may show buckets and paths.
JobModel::Notification JobModel::lockedNotificationText(bool ok)
{
    if (!ok) {
        return {i18nc("@title notification", "Synchronization failed"), i18nc("@info notification", "Unlock Octobucket to see the details.")};
    }
    return {i18nc("@title notification", "Synchronization finished"), i18nc("@info notification", "Unlock Octobucket to see the details.")};
}

// org.freedesktop.Notifications works in Plasma, GNOME and through the
// Flatpak notification portal proxy (--talk-name=org.freedesktop.Notifications).
void JobModel::notifyDesktop(const QJsonObject &job)
{
    const bool ok = stateOf(job) == "done"_L1;
    const BackendProcess *backend = BackendProcess::instance();
    const Notification text = backend && backend->isLocked() ? lockedNotificationText(ok) : notificationText(job);

    // image-data wins over app_icon, so the logo shows even when the icon is
    // not in any theme (a run from the build tree); app_icon and desktop-entry
    // keep the notification tied to the app in the theme and in Plasma's history.
    QVariantMap hints{
        {u"desktop-entry"_s, QStringLiteral(OCTOBUCKET_APP_ID)},
        {u"urgency"_s, QVariant::fromValue(uchar(ok ? 1 : 2))},
    };
    const QImage logo = QIcon(u":/qt/qml/org/octobucket/app/data/octobucket.svg"_s).pixmap(128, 128).toImage().convertToFormat(QImage::Format_RGBA8888);
    if (!logo.isNull()) {
        QDBusArgument image;
        image.beginStructure();
        image << logo.width() << logo.height() << int(logo.bytesPerLine()) << true << 8 << 4
              << QByteArray(reinterpret_cast<const char *>(logo.constBits()), qsizetype(logo.sizeInBytes()));
        image.endStructure();
        hints.insert(u"image-data"_s, QVariant::fromValue(image));
    }

    QDBusMessage msg = QDBusMessage::createMethodCall(u"org.freedesktop.Notifications"_s, u"/org/freedesktop/Notifications"_s,
                                                      u"org.freedesktop.Notifications"_s, u"Notify"_s);
    msg << u"Octobucket"_s << uint(0) << QStringLiteral(OCTOBUCKET_APP_ID) << text.title << text.body << QStringList() << hints << int(-1);
    QDBusConnection::sessionBus().asyncCall(msg);
}
