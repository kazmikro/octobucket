// SPDX-License-Identifier: Apache-2.0
// Shared helpers for tests that talk to a real octod + the S3 test stand (RustFS, deploy/rustfs).
#pragma once

#include "backendprocess.h"

#include <QDateTime>
#include <QDir>
#include <QElapsedTimer>
#include <QFile>
#include <QJsonArray>
#include <QJsonObject>
#include <QSignalSpy>
#include <QTemporaryDir>
#include <QTest>

namespace TestEnv
{
inline QString env(const char *name, const QString &fallback)
{
    const QString v = qEnvironmentVariable(name);
    return v.isEmpty() ? fallback : v;
}
inline QString endpoint()
{
    return env("OCTO_TEST_S3_ENDPOINT", QStringLiteral("http://127.0.0.1:19000"));
}
inline QString rootKey()
{
    return env("OCTO_TEST_S3_KEY", QStringLiteral("octoroot"));
}
inline QString rootSecret()
{
    return env("OCTO_TEST_S3_SECRET", QStringLiteral("octoroot-secret-0001"));
}

// Points octod at a private config dir with the in-memory keyring and starts it.
inline bool startBackend(BackendProcess &b, const QTemporaryDir &configDir)
{
    qputenv("OCTOD_CONFIG_DIR", configDir.path().toUtf8());
    qputenv("OCTOD_KEYRING", "memory");
    b.setProgram(QStringLiteral(OCTOD_TEST_PATH));
    b.setExtraArguments({QStringLiteral("-debug-api")});
    QSignalSpy ready(&b, &BackendProcess::ready);
    b.start();
    return ready.wait(5000);
}

// Synchronous RPC call for tests.
inline QJsonValue call(BackendProcess &b, const QString &method, const QJsonObject &params, RpcError *error = nullptr)
{
    bool done = false;
    QJsonValue out;
    b.call(method, params, [&](const QJsonValue &r, const RpcError &e) {
        out = r;
        if (error) {
            *error = e;
        }
        done = true;
    });
    QElapsedTimer t;
    t.start();
    while (!done && t.elapsed() < 15000) {
        QTest::qWait(10);
    }
    if (!done) {
        qWarning() << "timeout waiting for" << method;
    }
    return out;
}

// A connection.create draft of a connection to the stand with root credentials.
inline QJsonObject standConnection(const QString &name = QStringLiteral("rustfs"))
{
    return {
        {QStringLiteral("name"), name},
        {QStringLiteral("provider"), QStringLiteral("rustfs")},
        {QStringLiteral("settings"),
         QJsonObject{
             {QStringLiteral("endpoint"), endpoint()},
             {QStringLiteral("region"), QStringLiteral("us-east-1")},
             {QStringLiteral("accessKeyId"), rootKey()},
             {QStringLiteral("pathStyle"), true},
         }},
        {QStringLiteral("secrets"), QJsonObject{{QStringLiteral("secretAccessKey"), rootSecret()}}},
    };
}

// Sets one setting of a draft built by standConnection.
inline void setSetting(QJsonObject &draft, const QString &name, const QJsonValue &value)
{
    QJsonObject s = draft.value(QStringLiteral("settings")).toObject();
    s.insert(name, value);
    draft.insert(QStringLiteral("settings"), s);
}

// The HTTPS endpoint of the stand: Octobucket sends customer keys (SSE-C) over TLS only.
inline QJsonObject standTlsConnection(const QString &name = QStringLiteral("rustfs-tls"))
{
    QJsonObject c = standConnection(name);
    setSetting(c, QStringLiteral("endpoint"), env("OCTO_TEST_S3_TLS_ENDPOINT", QStringLiteral("https://127.0.0.1:19443")));
    QFile ca(env("OCTO_TEST_S3_CA", QStringLiteral(OCTO_TEST_CA_PATH)));
    if (ca.open(QIODevice::ReadOnly)) {
        setSetting(c, QStringLiteral("caCert"), QString::fromUtf8(ca.readAll()));
    }
    return c;
}

// Uploads small files through the backend and waits for completion.
inline bool uploadText(BackendProcess &b, const QString &conn, const QString &bucket, const QStringList &keys, const QTemporaryDir &tmp,
                       const QString &keyId = {})
{
    QStringList ids;
    for (const QString &key : keys) {
        // The backend names an object after its file: key = prefix + file name.
        const qsizetype slash = key.lastIndexOf(u'/');
        const QString dir = tmp.filePath(QString::number(qHash(key)));
        if (!QDir().mkpath(dir)) {
            return false;
        }
        const QString path = dir + u'/' + key.mid(slash + 1);
        QFile f(path);
        if (!f.open(QIODevice::WriteOnly)) {
            return false;
        }
        f.write(key.toUtf8());
        f.close();
        RpcError err;
        const QJsonValue r = call(b, QStringLiteral("transfer.upload"),
                                  {{QStringLiteral("connectionId"), conn}, {QStringLiteral("bucket"), bucket},
                                   {QStringLiteral("prefix"), key.left(slash + 1)}, {QStringLiteral("localPath"), path},
                                   {QStringLiteral("keyId"), keyId}, {QStringLiteral("onConflict"), QStringLiteral("replace")}}, &err);
        if (err.isError()) {
            qWarning() << "upload" << key << err.message;
            return false;
        }
        ids << r.toObject().value(QStringLiteral("items")).toArray().at(0).toObject().value(QStringLiteral("id")).toString();
    }
    QElapsedTimer t;
    t.start();
    while (t.elapsed() < 20000) {
        int done = 0;
        const QJsonArray items = call(b, QStringLiteral("transfer.list"), {}).toObject().value(QStringLiteral("items")).toArray();
        for (const QJsonValue &v : items) {
            const QJsonObject o = v.toObject();
            if (ids.contains(o.value(QStringLiteral("id")).toString()) && o.value(QStringLiteral("state")).toString() == QStringLiteral("done")) {
                ++done;
            }
        }
        if (done == ids.size()) {
            return true;
        }
        QTest::qWait(50);
    }
    return false;
}

// Creates a versioned bucket "itest-qt-…" holding `deleted` keys that were
// uploaded and then deleted (delete markers) plus `live` keys.
inline QString versionedFixture(BackendProcess &b, const QString &conn, const QStringList &deleted, const QStringList &live = {})
{
    const QString name = QStringLiteral("itest-qt-%1").arg(QDateTime::currentMSecsSinceEpoch());
    RpcError err;
    call(b, QStringLiteral("bucket.create"), {{QStringLiteral("connectionId"), conn}, {QStringLiteral("name"), name}}, &err);
    if (!err.isError()) {
        call(b, QStringLiteral("bucket.setVersioning"),
             {{QStringLiteral("connectionId"), conn}, {QStringLiteral("bucket"), name}, {QStringLiteral("status"), QStringLiteral("Enabled")}}, &err);
    }
    QTemporaryDir tmp;
    if (err.isError() || !uploadText(b, conn, name, deleted + live, tmp)) {
        qWarning() << "fixture failed:" << err.message;
        return {};
    }
    if (!deleted.isEmpty()) {
        call(b, QStringLiteral("object.delete"),
             {{QStringLiteral("connectionId"), conn}, {QStringLiteral("bucket"), name}, {QStringLiteral("keys"), QJsonArray::fromStringList(deleted)}}, &err);
    }
    return err.isError() ? QString() : name;
}

// A bucket with Object Lock holding one object; returns {bucket, versionId}.
inline QPair<QString, QString> lockedFixture(BackendProcess &b, const QString &conn, const QString &key)
{
    const QString name = QStringLiteral("itest-qtlock-%1").arg(QDateTime::currentMSecsSinceEpoch());
    RpcError err;
    call(b, QStringLiteral("bucket.create"), {{QStringLiteral("connectionId"), conn}, {QStringLiteral("name"), name}, {QStringLiteral("objectLock"), true}}, &err);
    QTemporaryDir tmp;
    if (err.isError() || !uploadText(b, conn, name, {key}, tmp)) {
        return {};
    }
    const QJsonArray versions = call(b, QStringLiteral("object.listVersions"),
                                     {{QStringLiteral("connectionId"), conn}, {QStringLiteral("bucket"), name}, {QStringLiteral("key"), key}})
                                    .toObject().value(QStringLiteral("versions")).toArray();
    return {name, versions.isEmpty() ? QString() : versions.at(0).toObject().value(QStringLiteral("versionId")).toString()};
}

inline void dropBucket(BackendProcess &b, const QString &conn, const QString &bucket)
{
    if (!bucket.isEmpty()) {
        RpcError err;
        call(b, QStringLiteral("bucket.delete"), {{QStringLiteral("connectionId"), conn}, {QStringLiteral("name"), bucket}, {QStringLiteral("force"), true}}, &err);
        if (err.isError()) {
            qWarning() << "dropBucket" << bucket << err.message; // locked leftovers are harmless (the stand is reset by the gate)
        }
    }
}

// Deletes a saved key, confirming the loss of the objects and places key.list knows under it.
inline void deleteKey(BackendProcess &b, const QString &keyId, RpcError *error = nullptr)
{
    int objects = 0;
    qsizetype places = 0;
    const QJsonArray keys = call(b, QStringLiteral("key.list"), {}).toObject().value(QStringLiteral("items")).toArray();
    for (const QJsonValue &k : keys) {
        if (k.toObject().value(QStringLiteral("id")).toString() == keyId) {
            objects = k.toObject().value(QStringLiteral("knownObjects")).toInt();
            places = k.toObject().value(QStringLiteral("places")).toArray().size();
        }
    }
    call(b, QStringLiteral("key.delete"),
         {{QStringLiteral("id"), keyId}, {QStringLiteral("confirmObjects"), objects}, {QStringLiteral("confirmPlaces"), places}}, error);
}

// Creates a connection to the stand with root credentials as another
// provider whose quirks the stand satisfies (e.g. "minio": no move).
inline QString createConnectionAs(BackendProcess &b, const QString &provider)
{
    QJsonObject draft = standConnection(provider);
    draft.insert(QStringLiteral("provider"), provider);
    RpcError err;
    const QJsonValue c = call(b, QStringLiteral("connection.create"), draft, &err);
    if (err.isError()) {
        qWarning() << "connection.create failed:" << err.kind << err.message;
        return {};
    }
    return c.toObject().value(QStringLiteral("id")).toString();
}

// Creates a connection to the stand with root credentials; returns its id.
inline QString createConnection(BackendProcess &b)
{
    RpcError err;
    const QJsonValue c = call(b, QStringLiteral("connection.create"), standConnection(), &err);
    if (err.isError()) {
        qWarning() << "connection.create failed:" << err.kind << err.message;
        return {};
    }
    return c.toObject().value(QStringLiteral("id")).toString();
}
} // namespace TestEnv
