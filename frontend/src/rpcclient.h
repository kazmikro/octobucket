// SPDX-License-Identifier: Apache-2.0
#pragma once

#include <QByteArray>
#include <QHash>
#include <QJsonValue>
#include <QObject>
#include <QString>
#include <QVariantMap>

#include <functional>

// Error returned by the backend (JSON-RPC error object) or produced locally
// (e.g. kind "backendCrashed" when the process dies with requests in flight).
struct RpcError {
    int code = 0;
    QString message;
    QString kind;
    // detail narrows the kind down (e.g. "sseCBlocked" for accessDenied).
    QString detail;
    // field: the input a coded validation error is about.
    QString field;
    // params: the values the text of the detail shows (e.g. {min, max}).
    QVariantMap params;
    // partial: the result of what the call did before it failed or was
    // canceled; invalid when it did nothing.
    QVariant partial;

    bool isError() const { return code != 0 || !kind.isEmpty(); }
    QVariantMap toVariantMap() const;
    static RpcError fromJson(const QJsonValue &v);
    static RpcError local(const QString &kind, const QString &message);
};

// JSON-RPC 2.0 client over newline-delimited JSON. Transport-agnostic: the
// owner feeds inbound bytes with feed() and supplies a writer for outbound
// lines. Not thread-safe; lives in the GUI thread.
class RpcClient : public QObject
{
    Q_OBJECT
public:
    using Callback = std::function<void(const QJsonValue &result, const RpcError &error)>;
    using Writer = std::function<bool(const QByteArray &line)>;

    // Inbound lines larger than this are a protocol violation.
    static constexpr qsizetype MaxLineBytes = 64 * 1024 * 1024;

    explicit RpcClient(QObject *parent = nullptr);

    void setWriter(Writer writer);

    // Sends a request; returns its id (> 0) or -1 when it could not be written
    // (the callback is then invoked synchronously with an error).
    qint64 call(const QString &method, const QJsonValue &params, Callback callback);

    // Asks the backend to cancel a request. The callback still fires with the
    // backend's "canceled" error once it answers.
    void cancel(qint64 id);

    // Sends a notification (no response expected).
    bool notify(const QString &method, const QJsonValue &params);

    // Fails every pending request with the given error (e.g. backend crashed)
    // and clears the inbound buffer.
    void failAll(const RpcError &error);

    int pendingCount() const { return m_pending.size(); }

    // Feeds raw bytes read from the backend's stdout.
    void feed(const QByteArray &bytes);

Q_SIGNALS:
    void notificationReceived(const QString &method, const QJsonValue &params);
    void protocolError(const QString &message);

private:
    void handleLine(const QByteArray &line);
    bool write(const QJsonObject &obj);

    Writer m_writer;
    QByteArray m_buffer;
    QHash<qint64, Callback> m_pending;
    qint64 m_nextId = 1;
};
