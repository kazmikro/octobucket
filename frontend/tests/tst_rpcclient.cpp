// SPDX-License-Identifier: Apache-2.0
#include "rpcclient.h"

#include <QJsonDocument>
#include <QJsonObject>
#include <QSignalSpy>
#include <QTest>

using namespace Qt::StringLiterals;

class TestRpcClient : public QObject
{
    Q_OBJECT

    QList<QJsonObject> m_sent;
    bool m_writerOk = true;

    void attach(RpcClient &c)
    {
        m_sent.clear();
        m_writerOk = true;
        c.setWriter([this](const QByteArray &line) {
            if (!m_writerOk) {
                return false;
            }
            Q_ASSERT(line.endsWith('\n') && line.count('\n') == 1);
            m_sent.append(QJsonDocument::fromJson(line).object());
            return true;
        });
    }

private Q_SLOTS:
    void requestFormat()
    {
        RpcClient c;
        attach(c);
        const qint64 id = c.call(u"ping"_s, QJsonValue(), nullptr);
        const qint64 id2 = c.call(u"echo"_s, QJsonObject{{"text"_L1, "x"_L1}}, [](auto, auto) {});
        QCOMPARE(m_sent.size(), 2);
        QCOMPARE(m_sent[0].value("jsonrpc"_L1).toString(), u"2.0"_s);
        QCOMPARE(m_sent[0].value("id"_L1).toInteger(), id);
        QVERIFY(!m_sent[0].contains("params"_L1));
        QCOMPARE(m_sent[1].value("id"_L1).toInteger(), id2);
        QCOMPARE(m_sent[1].value("params"_L1).toObject().value("text"_L1).toString(), u"x"_s);
        QVERIFY(id2 > id);
        QCOMPARE(c.pendingCount(), 1); // nullptr callback is not tracked
    }

    void resultSplitAcrossChunks()
    {
        RpcClient c;
        attach(c);
        QJsonValue got;
        bool called = false;
        RpcError gotErr{1, {}, {}, {}};
        const qint64 id = c.call(u"ping"_s, QJsonValue(), [&](const QJsonValue &r, const RpcError &e) {
            called = true;
            got = r;
            gotErr = e;
        });
        const QByteArray line = u"{\"jsonrpc\":\"2.0\",\"id\":%1,\"result\":{\"pong\":true}}\n"_s.arg(id).toUtf8();
        c.feed(line.left(10));
        QVERIFY(!called);
        c.feed(line.mid(10));
        QVERIFY(!gotErr.isError());
        QCOMPARE(got.toObject().value("pong"_L1).toBool(), true);
        QCOMPARE(c.pendingCount(), 0);
    }

    void multipleMessagesInOneChunk()
    {
        RpcClient c;
        attach(c);
        int done = 0;
        const qint64 a = c.call(u"a"_s, QJsonValue(), [&](auto, auto) { ++done; });
        const qint64 b = c.call(u"b"_s, QJsonValue(), [&](auto, auto) { ++done; });
        QSignalSpy notes(&c, &RpcClient::notificationReceived);
        const QByteArray chunk = u"{\"jsonrpc\":\"2.0\",\"id\":%2,\"result\":1}\r\n"
                                 "\n"
                                 "{\"jsonrpc\":\"2.0\",\"method\":\"transfer.progress\",\"params\":{\"pct\":50}}\n"
                                 "{\"jsonrpc\":\"2.0\",\"id\":%1,\"result\":2}\n"_s.arg(a)
                                     .arg(b)
                                     .toUtf8();
        c.feed(chunk);
        QCOMPARE(done, 2);
        QCOMPARE(notes.size(), 1);
        QCOMPARE(notes[0][0].toString(), u"transfer.progress"_s);
        QCOMPARE(notes[0][1].value<QJsonValue>().toObject().value("pct"_L1).toInt(), 50);
    }

    void errorResponse()
    {
        RpcClient c;
        attach(c);
        RpcError err;
        const qint64 id = c.call(u"x"_s, QJsonValue(), [&](auto, const RpcError &e) { err = e; });
        c.feed(u"{\"jsonrpc\":\"2.0\",\"id\":%1,\"error\":{\"code\":-32000,\"message\":\"nope\",\"data\":{\"kind\":\"accessDenied\"}}}\n"_s.arg(id).toUtf8());
        QVERIFY(err.isError());
        QCOMPARE(err.code, -32000);
        QCOMPARE(err.kind, u"accessDenied"_s);
        QCOMPARE(err.message, u"nope"_s);
        QCOMPARE(err.toVariantMap().value(u"kind"_s).toString(), u"accessDenied"_s);
        QVERIFY(!err.toVariantMap().contains(u"partial"_s));
    }

    // What a call did before its error reaches QML with the error.
    void errorWithPartialResult()
    {
        RpcClient c;
        attach(c);
        RpcError err;
        const qint64 id = c.call(u"x"_s, QJsonValue(), [&](auto, const RpcError &e) { err = e; });
        c.feed(u"{\"jsonrpc\":\"2.0\",\"id\":%1,\"error\":{\"code\":-32800,\"message\":\"request canceled\","
               "\"data\":{\"kind\":\"canceled\",\"partial\":{\"deleted\":3,\"failed\":1}}}}\n"_s.arg(id).toUtf8());
        const QVariantMap partial = err.toVariantMap().value(u"partial"_s).toMap();
        QCOMPARE(partial.value(u"deleted"_s).toInt(), 3);
        QCOMPARE(partial.value(u"failed"_s).toInt(), 1);
    }

    void garbageEmitsProtocolError()
    {
        RpcClient c;
        attach(c);
        QSignalSpy perr(&c, &RpcClient::protocolError);
        c.feed("not json\n[1,2]\n{\"jsonrpc\":\"2.0\"}\n{\"jsonrpc\":\"2.0\",\"id\":null,\"error\":{\"code\":-32700,\"message\":\"bad\"}}\n");
        QCOMPARE(perr.size(), 4);
        // unknown id is silently ignored
        c.feed("{\"jsonrpc\":\"2.0\",\"id\":12345,\"result\":1}\n");
        QCOMPARE(perr.size(), 4);
    }

    void cancelSendsNotification()
    {
        RpcClient c;
        attach(c);
        const qint64 id = c.call(u"slow"_s, QJsonValue(), [](auto, auto) {});
        c.cancel(id);
        QCOMPARE(m_sent.size(), 2);
        QCOMPARE(m_sent[1].value("method"_L1).toString(), u"$/cancelRequest"_s);
        QVERIFY(!m_sent[1].contains("id"_L1));
        QCOMPARE(m_sent[1].value("params"_L1).toObject().value("id"_L1).toInteger(), id);
        c.cancel(9999); // not pending: nothing sent
        QCOMPARE(m_sent.size(), 2);
    }

    void failAllCompletesPending()
    {
        RpcClient c;
        attach(c);
        QStringList kinds;
        for (int i = 0; i < 3; ++i) {
            c.call(u"x"_s, QJsonValue(), [&](auto, const RpcError &e) { kinds << e.kind; });
        }
        c.feed("{\"partial"); // must be discarded
        c.failAll(RpcError::local(u"backendCrashed"_s, u"boom"_s));
        QCOMPARE(kinds, QStringList(3, u"backendCrashed"_s));
        QCOMPARE(c.pendingCount(), 0);
        QSignalSpy perr(&c, &RpcClient::protocolError);
        c.feed("\n");
        QCOMPARE(perr.size(), 0);
    }

    void writerFailure()
    {
        RpcClient c;
        attach(c);
        m_writerOk = false;
        RpcError err;
        QCOMPARE(c.call(u"x"_s, QJsonValue(), [&](auto, const RpcError &e) { err = e; }), -1);
        QCOMPARE(err.kind, u"backendUnavailable"_s);
        QCOMPARE(c.pendingCount(), 0);
    }
};

QTEST_GUILESS_MAIN(TestRpcClient)
#include "tst_rpcclient.moc"
