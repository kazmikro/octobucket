// SPDX-License-Identifier: Apache-2.0
#include "rpcclient.h"

#include <QJsonDocument>
#include <QJsonObject>

using namespace Qt::StringLiterals;

QVariantMap RpcError::toVariantMap() const
{
    QVariantMap m{{u"code"_s, code}, {u"message"_s, message}, {u"kind"_s, kind}, {u"detail"_s, detail}, {u"field"_s, field},
                  {u"params"_s, params}};
    if (partial.isValid()) {
        m.insert(u"partial"_s, partial);
    }
    return m;
}

RpcError RpcError::fromJson(const QJsonValue &v)
{
    const QJsonObject o = v.toObject();
    RpcError e;
    e.code = o.value("code"_L1).toInt();
    e.message = o.value("message"_L1).toString();
    const QJsonObject data = o.value("data"_L1).toObject();
    e.kind = data.value("kind"_L1).toString();
    e.detail = data.value("detail"_L1).toString();
    e.field = data.value("field"_L1).toString();
    e.params = data.value("params"_L1).toObject().toVariantMap();
    if (const QJsonValue p = data.value("partial"_L1); !p.isUndefined() && !p.isNull()) {
        e.partial = p.toVariant();
    }
    if (e.code == 0 && e.kind.isEmpty()) {
        e.kind = u"internal"_s; // malformed error object: still an error
    }
    return e;
}

RpcError RpcError::local(const QString &kind, const QString &message)
{
    return RpcError{-1, message, kind, {}};
}

RpcClient::RpcClient(QObject *parent)
    : QObject(parent)
{
}

void RpcClient::setWriter(Writer writer)
{
    m_writer = std::move(writer);
}

bool RpcClient::write(const QJsonObject &obj)
{
    if (!m_writer) {
        return false;
    }
    QByteArray line = QJsonDocument(obj).toJson(QJsonDocument::Compact);
    line.append('\n');
    return m_writer(line);
}

qint64 RpcClient::call(const QString &method, const QJsonValue &params, Callback callback)
{
    const qint64 id = m_nextId++;
    QJsonObject req{{"jsonrpc"_L1, "2.0"_L1}, {"id"_L1, id}, {"method"_L1, method}};
    if (!params.isUndefined() && !params.isNull()) {
        req.insert("params"_L1, params);
    }
    if (callback) {
        m_pending.insert(id, std::move(callback));
    }
    if (!write(req)) {
        if (Callback cb = m_pending.take(id)) {
            cb(QJsonValue(), RpcError::local(u"backendUnavailable"_s, u"Backend is not running"_s));
        }
        return -1;
    }
    return id;
}

void RpcClient::cancel(qint64 id)
{
    if (m_pending.contains(id)) {
        notify(u"$/cancelRequest"_s, QJsonObject{{"id"_L1, id}});
    }
}

bool RpcClient::notify(const QString &method, const QJsonValue &params)
{
    QJsonObject n{{"jsonrpc"_L1, "2.0"_L1}, {"method"_L1, method}};
    if (!params.isUndefined() && !params.isNull()) {
        n.insert("params"_L1, params);
    }
    return write(n);
}

void RpcClient::failAll(const RpcError &error)
{
    m_buffer.clear();
    // Move out first: callbacks may issue new calls.
    const auto pending = std::exchange(m_pending, {});
    for (auto it = pending.cbegin(); it != pending.cend(); ++it) {
        if (it.value()) {
            it.value()(QJsonValue(), error);
        }
    }
}

void RpcClient::feed(const QByteArray &bytes)
{
    m_buffer.append(bytes);
    qsizetype start = 0;
    for (;;) {
        const qsizetype nl = m_buffer.indexOf('\n', start);
        if (nl < 0) {
            break;
        }
        const QByteArray line = m_buffer.mid(start, nl - start).trimmed();
        start = nl + 1;
        if (!line.isEmpty()) {
            handleLine(line);
        }
    }
    m_buffer.remove(0, start);
    if (m_buffer.size() > MaxLineBytes) {
        m_buffer.clear();
        Q_EMIT protocolError(u"Backend message exceeds %1 bytes"_s.arg(MaxLineBytes));
    }
}

void RpcClient::handleLine(const QByteArray &line)
{
    QJsonParseError perr;
    const QJsonDocument doc = QJsonDocument::fromJson(line, &perr);
    if (perr.error != QJsonParseError::NoError || !doc.isObject()) {
        Q_EMIT protocolError(u"Invalid JSON from backend: %1"_s.arg(perr.errorString()));
        return;
    }
    const QJsonObject msg = doc.object();
    const QJsonValue id = msg.value("id"_L1);

    if (id.isUndefined()) { // notification
        const QString method = msg.value("method"_L1).toString();
        if (method.isEmpty()) {
            Q_EMIT protocolError(u"Backend message without id and method"_s);
            return;
        }
        Q_EMIT notificationReceived(method, msg.value("params"_L1));
        return;
    }

    if (id.isNull()) { // error response to a request the backend couldn't parse
        Q_EMIT protocolError(u"Backend reported: %1"_s.arg(RpcError::fromJson(msg.value("error"_L1)).message));
        return;
    }

    const qint64 rid = id.toInteger(-1);
    Callback cb = m_pending.take(rid);
    if (!cb) {
        return; // fire-and-forget call or unknown id
    }
    if (msg.contains("error"_L1)) {
        cb(QJsonValue(), RpcError::fromJson(msg.value("error"_L1)));
    } else {
        cb(msg.value("result"_L1), RpcError());
    }
}
