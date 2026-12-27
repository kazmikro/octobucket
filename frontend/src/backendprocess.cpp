// SPDX-License-Identifier: Apache-2.0
#include "backendprocess.h"
#include "octobucket_config.h"

#include <KLocalizedString>

#include <QCoreApplication>
#include <QDir>
#include <QFileInfo>
#include <QJSEngine>
#include <QJsonDocument>
#include <QJsonObject>
#include <QLoggingCategory>
#include <QPointer>
#include <QStandardPaths>

#include <csignal>
#include <sys/prctl.h>

using namespace Qt::StringLiterals;

Q_LOGGING_CATEGORY(lcBackend, "octobucket.backend")

BackendProcess *BackendProcess::create(QQmlEngine *, QJSEngine *jsEngine)
{
    s_jsEngine = jsEngine;
    Q_ASSERT_X(s_instance, "BackendProcess::create", "construct the BackendProcess before loading QML");
    QJSEngine::setObjectOwnership(s_instance, QJSEngine::CppOwnership);
    return s_instance;
}

BackendProcess::BackendProcess(QObject *parent)
    : QObject(parent)
    , m_program(locateBackend())
{
    if (!s_instance) {
        s_instance = this;
    }
    m_rpc.setWriter([this](const QByteArray &line) {
        return m_proc && m_proc->state() == QProcess::Running && m_proc->write(line) == line.size();
    });
    connect(&m_rpc, &RpcClient::notificationReceived, this, [this](const QString &method, const QJsonValue &params) {
        if (method == "startupFailed"_L1) {
            onStartupFailed(params.toObject());
            return;
        }
        if (method == "lock.changed"_L1) {
            setLocked(params.toObject().value("locked"_L1).toBool());
        }
        Q_EMIT notificationReceived(method, params.toVariant());
    });
    connect(&m_rpc, &RpcClient::protocolError, this, [](const QString &msg) {
        qCWarning(lcBackend) << "protocol error:" << msg;
    });

    m_helloTimer.setSingleShot(true);
    m_helloTimer.setInterval(HelloTimeoutMs);
    connect(&m_helloTimer, &QTimer::timeout, this, [this] {
        qCWarning(lcBackend) << "backend did not answer hello in time";
        setLastError(u"Backend did not respond"_s);
        if (m_proc) {
            m_proc->kill(); // onFinished → handleUnexpectedExit
        }
    });
}

BackendProcess::~BackendProcess()
{
    stop();
    if (s_instance == this) {
        s_instance = nullptr;
    }
}

QString BackendProcess::locateBackend()
{
    const QString env = qEnvironmentVariable("OCTOD_PATH");
    if (!env.isEmpty()) {
        return env;
    }
    const QString sibling = QDir(QCoreApplication::applicationDirPath()).filePath(u"octod"_s);
    if (QFileInfo(sibling).isExecutable()) {
        return sibling;
    }
    const QString installed = QStringLiteral(OCTOD_INSTALL_PATH);
    if (QFileInfo(installed).isExecutable()) {
        return installed;
    }
    return QStandardPaths::findExecutable(u"octod"_s);
}

qint64 BackendProcess::pid() const
{
    return m_proc ? m_proc->processId() : 0;
}

QString BackendProcess::stateName() const
{
    switch (m_state) {
    case State::Stopped:
        return u"stopped"_s;
    case State::Starting:
        return u"starting"_s;
    case State::Ready:
        return u"ready"_s;
    case State::Crashed:
        return u"crashed"_s;
    case State::Failed:
        return u"failed"_s;
    case State::Stopping:
        return u"stopping"_s;
    }
    return {};
}

void BackendProcess::setState(State s)
{
    if (m_state == s) {
        return;
    }
    m_state = s;
    qCInfo(lcBackend) << "state" << s;
    Q_EMIT stateChanged();
}

void BackendProcess::setLastError(const QString &e)
{
    if (m_lastError != e) {
        m_lastError = e;
        Q_EMIT lastErrorChanged();
    }
}

void BackendProcess::start()
{
    if (m_state == State::Starting || m_state == State::Ready) {
        return;
    }
    m_restartCount = 0;
    launch();
}

void BackendProcess::restart()
{
    stop();
    m_restartCount = 0;
    launch();
}

void BackendProcess::launch()
{
    if (m_program.isEmpty()) {
        setLastError(u"Backend executable (octod) not found"_s);
        setState(State::Failed);
        return;
    }
    if (m_proc) {
        m_proc->disconnect(this);
        m_proc->deleteLater();
    }
    m_stderrBuf.clear();
    m_expectExit = false;
    m_startupFailure.clear();
    m_proc = new QProcess(this);
    m_proc->setProgram(m_program);
    // -agent-socket: only one backend can hold the config directory, so agents
    // (octod mcp) work through this one while the application is open.
    m_proc->setArguments(QStringList{u"-log-level"_s, qEnvironmentVariable("OCTOD_LOG_LEVEL", u"info"_s), u"-agent-socket"_s} + m_extraArgs);
    m_proc->setProcessChannelMode(QProcess::SeparateChannels);
    // If the GUI dies without cleanup, the kernel sends SIGTERM to the backend
    // (in addition to the stdin EOF it will see).
    m_proc->setChildProcessModifier([] {
        ::prctl(PR_SET_PDEATHSIG, SIGTERM);
    });

    connect(m_proc, &QProcess::started, this, &BackendProcess::onStarted);
    connect(m_proc, &QProcess::finished, this, &BackendProcess::onFinished);
    connect(m_proc, &QProcess::errorOccurred, this, &BackendProcess::onErrorOccurred);
    connect(m_proc, &QProcess::readyReadStandardOutput, this, [this] {
        m_rpc.feed(m_proc->readAllStandardOutput());
    });
    connect(m_proc, &QProcess::readyReadStandardError, this, &BackendProcess::onStderr);

    setState(State::Starting);
    qCInfo(lcBackend) << "starting" << m_program;
    m_proc->start();
}

void BackendProcess::onStarted()
{
    m_helloTimer.start();
    const QJsonObject params{{"client"_L1, u"octobucket/%1"_s.arg(QCoreApplication::applicationVersion())},
                             {"protocolVersion"_L1, ProtocolVersion}};
    m_rpc.call(u"hello"_s, params, [this](const QJsonValue &result, const RpcError &err) {
        m_helloTimer.stop();
        if (m_state != State::Starting) {
            return;
        }
        if (err.isError()) {
            const bool mismatch = err.detail == "protocolMismatch"_L1;
            failHello(mismatch ? protocolMismatchText(err.params.value(u"backend"_s).toInt()) : err.message, err.kind);
            return;
        }
        const int backendProtocol = result.toObject().value("protocolVersion"_L1).toInt();
        if (backendProtocol != ProtocolVersion) {
            failHello(protocolMismatchText(backendProtocol), u"protocol"_s);
            return;
        }
        const QString v = result.toObject().value("version"_L1).toString();
        if (v != m_version) {
            m_version = v;
            Q_EMIT versionChanged();
        }
        setLastError(QString());
        becomeReady();
    });
}

void BackendProcess::becomeReady()
{
    // A backend that starts locked must not see the models load (their calls
    // would be refused): ready() waits for the unlock. The hello timeout
    // covers this answer too.
    m_helloTimer.start();
    m_rpc.call(u"lock.state"_s, QJsonValue(), [this](const QJsonValue &result, const RpcError &err) {
        m_helloTimer.stop();
        if (m_state != State::Starting) {
            return;
        }
        if (err.isError()) {
            qCWarning(lcBackend) << "lock.state failed:" << err.message;
        }
        const bool locked = !err.isError() && result.toObject().value("locked"_L1).toBool();
        if (locked != m_locked) {
            m_locked = locked;
            Q_EMIT lockedChanged();
        }
        qCInfo(lcBackend).nospace() << "backend ready pid=" << m_proc->processId() << " version=" << m_version
                                    << " locked=" << m_locked;
        setState(State::Ready);
        if (!m_locked) {
            Q_EMIT ready();
        }
    });
}

void BackendProcess::setLocked(bool locked)
{
    if (locked == m_locked) {
        return;
    }
    m_locked = locked;
    Q_EMIT lockedChanged();
    if (!locked && m_state == State::Ready) {
        Q_EMIT ready();
    }
}

QString BackendProcess::protocolMismatchText(int backendProtocol)
{
    return i18n("This app speaks protocol version %1, the backend speaks %2. Install the app and the backend of the same release.",
                ProtocolVersion, backendProtocol);
}

void BackendProcess::failHello(const QString &text, const QString &kind)
{
    qCWarning(lcBackend) << "hello failed:" << kind << text;
    setLastError(text);
    m_expectExit = true; // incompatible backend: don't auto-restart
    setState(State::Failed);
    m_proc->kill();
}

void BackendProcess::onStartupFailed(const QJsonObject &params)
{
    if (m_state != State::Starting) {
        return;
    }
    m_helloTimer.stop();
    m_startupFailure = params.value("code"_L1).toString();
    qCWarning(lcBackend) << "backend refused to start:" << m_startupFailure;
    setLastError(params.value("message"_L1).toString());
    m_expectExit = true; // it exits by itself, and a restart would be refused again
    setState(State::Failed);
}

void BackendProcess::onStderr()
{
    // Forward backend logs (JSON lines on stderr) to our log category.
    m_stderrBuf.append(m_proc->readAllStandardError());
    qsizetype nl;
    while ((nl = m_stderrBuf.indexOf('\n')) >= 0) {
        const QByteArray line = m_stderrBuf.left(nl);
        m_stderrBuf.remove(0, nl + 1);
        qCDebug(lcBackend).noquote() << "octod:" << QString::fromUtf8(line);
    }
}

void BackendProcess::onErrorOccurred(QProcess::ProcessError error)
{
    if (error == QProcess::FailedToStart) {
        qCWarning(lcBackend) << "failed to start" << m_program << m_proc->errorString();
        setLastError(u"Cannot start backend: %1"_s.arg(m_proc->errorString()));
        m_rpc.failAll(RpcError::local(u"backendUnavailable"_s, m_lastError));
        setState(State::Failed);
    }
}

void BackendProcess::onFinished(int exitCode, QProcess::ExitStatus status)
{
    m_helloTimer.stop();
    if (m_expectExit || m_state == State::Stopping || m_state == State::Failed) {
        m_rpc.failAll(RpcError::local(u"backendUnavailable"_s, u"Backend stopped"_s));
        if (m_state != State::Failed) {
            setState(State::Stopped);
        }
        return;
    }
    const QString reason = status == QProcess::CrashExit ? u"crashed"_s : u"exited with code %1"_s.arg(exitCode);
    handleUnexpectedExit(reason, exitCode);
}

void BackendProcess::handleUnexpectedExit(const QString &reason, int exitCode)
{
    qCWarning(lcBackend) << "backend" << reason;
    m_rpc.failAll(RpcError::local(u"backendCrashed"_s, u"Backend %1"_s.arg(reason)));
    setLastError(u"Backend %1"_s.arg(reason));
    Q_EMIT crashed(exitCode, reason);

    if (m_restartCount >= MaxAutoRestarts) {
        setState(State::Failed);
        return;
    }
    ++m_restartCount;
    setState(State::Crashed);
    QTimer::singleShot(m_restartDelayMs * m_restartCount, this, [this] {
        if (m_state == State::Crashed) {
            launch();
        }
    });
}

void BackendProcess::stop()
{
    m_helloTimer.stop();
    if (!m_proc || m_proc->state() == QProcess::NotRunning) {
        if (m_state != State::Failed) {
            setState(State::Stopped);
        }
        return;
    }
    m_expectExit = true;
    setState(State::Stopping);

    if (m_proc->state() == QProcess::Running) {
        m_rpc.call(u"shutdown"_s, QJsonValue(), nullptr);
        m_proc->closeWriteChannel(); // EOF is a shutdown signal too
    }
    if (!m_proc->waitForFinished(ShutdownTimeoutMs)) {
        qCWarning(lcBackend) << "backend ignored shutdown, sending SIGTERM";
        m_proc->terminate();
        if (!m_proc->waitForFinished(1000)) {
            m_proc->kill();
            m_proc->waitForFinished(1000);
        }
    }
    m_rpc.failAll(RpcError::local(u"backendUnavailable"_s, u"Backend stopped"_s));
    setState(State::Stopped);
}

void BackendProcess::shutdown()
{
    m_helloTimer.stop();
    if (!m_proc || m_proc->state() == QProcess::NotRunning) {
        if (m_state != State::Failed) {
            setState(State::Stopped);
        }
        return;
    }
    if (m_state == State::Stopping) {
        return;
    }
    m_expectExit = true;
    setState(State::Stopping);
    if (m_proc->state() == QProcess::Running) {
        m_rpc.call(u"shutdown"_s, QJsonValue(), nullptr);
        m_proc->closeWriteChannel();
    }
    const QPointer<QProcess> proc = m_proc;
    QTimer::singleShot(m_cleanupTimeoutMs, this, [this, proc] {
        if (!proc || proc != m_proc || proc->state() == QProcess::NotRunning) {
            return;
        }
        qCWarning(lcBackend) << "backend did not finish its cleanup in time, sending SIGTERM";
        proc->terminate();
        QTimer::singleShot(1000, this, [proc] {
            if (proc && proc->state() != QProcess::NotRunning) {
                proc->kill();
            }
        });
    });
}

qint64 BackendProcess::call(const QString &method, const QJsonValue &params, RpcClient::Callback callback)
{
    if (m_state != State::Ready) {
        if (callback) {
            callback(QJsonValue(), RpcError::local(u"backendUnavailable"_s, u"Backend is not ready"_s));
        }
        return -1;
    }
    return m_rpc.call(method, params, std::move(callback));
}

qint64 BackendProcess::call(const QString &method, const QVariantMap &params, const QJSValue &callback)
{
    QJSValue cb = callback;
    return call(method, QJsonValue::fromVariant(params), [this, cb](const QJsonValue &result, const RpcError &err) mutable {
        if (!cb.isCallable()) {
            return;
        }
        QJSEngine *engine = qjsEngine(this);
        if (!engine) {
            engine = s_jsEngine;
        }
        if (!engine) {
            return;
        }
        const QJSValue res = engine->toScriptValue(result.toVariant());
        const QJSValue error = err.isError() ? engine->toScriptValue(err.toVariantMap()) : QJSValue(QJSValue::NullValue);
        cb.call({res, error});
    });
}
