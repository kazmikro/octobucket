// SPDX-License-Identifier: Apache-2.0
#pragma once

#include "rpcclient.h"

#include <QJSValue>
#include <QObject>
#include <QProcess>
#include <QTimer>
#include <QtQml/qqmlregistration.h>

class QJsonObject;
class QQmlEngine;
class QJSEngine;

// Owns the octod child process: start, hello handshake, crash detection with
// bounded automatic restarts, and graceful shutdown. Exposed to QML as the
// "Backend" singleton.
class BackendProcess : public QObject
{
    Q_OBJECT
    QML_NAMED_ELEMENT(Backend)
    QML_SINGLETON
    Q_PROPERTY(State state READ state NOTIFY stateChanged)
    Q_PROPERTY(bool ready READ isReady NOTIFY stateChanged)
    // "stopped" | "starting" | "ready" | "crashed" | "failed" | "stopping" (for QML)
    Q_PROPERTY(QString stateName READ stateName NOTIFY stateChanged)
    Q_PROPERTY(QString version READ version NOTIFY versionChanged)
    Q_PROPERTY(int protocolVersion READ protocolVersion CONSTANT)
    Q_PROPERTY(qint64 pid READ pid NOTIFY stateChanged)
    Q_PROPERTY(QString lastError READ lastError NOTIFY lastErrorChanged)
    Q_PROPERTY(int restartCount READ restartCount NOTIFY stateChanged)
    // Code of the backend's startupFailed notification (docs/rpc.md, Lifecycle):
    // "" unless the backend refused to start; the state is then "failed".
    Q_PROPERTY(QString startupFailure READ startupFailure NOTIFY stateChanged)
    // The application lock of the backend (lock.state, lock.changed): while
    // locked the window shows only the lock screen.
    Q_PROPERTY(bool locked READ isLocked NOTIFY lockedChanged)

public:
    enum class State {
        Stopped,
        Starting, // process launched, waiting for hello
        Ready,
        Crashed, // died unexpectedly; a restart is scheduled
        Failed, // could not start, or crashed too often
        Stopping,
    };
    Q_ENUM(State)

    static constexpr int ProtocolVersion = 1;
    static constexpr int MaxAutoRestarts = 3;
    static constexpr int HelloTimeoutMs = 5000;
    static constexpr int ShutdownTimeoutMs = 3000;
    // How long shutdown() lets the backend cancel its operations and clean
    // up after them (aborting multipart uploads, removing temporary files:
    // up to 30 s each, run at once) before SIGTERM.
    static constexpr int ShutdownCleanupTimeoutMs = 45000;

    // No default argument on purpose: a default-constructible QML_SINGLETON
    // would be instantiated by the engine instead of using create().
    explicit BackendProcess(QObject *parent);
    ~BackendProcess() override;

    // The process-wide instance (the first one constructed). Models and the
    // QML singleton use it.
    static BackendProcess *instance() { return s_instance; }
    static BackendProcess *create(QQmlEngine *, QJSEngine *);

    // Extra command line arguments for octod (tests pass -debug-api).
    void setExtraArguments(const QStringList &args) { m_extraArgs = args; }

    // Resolves the backend executable: $OCTOD_PATH, next to the app binary,
    // the install libexec dir, then $PATH.
    static QString locateBackend();

    void setProgram(const QString &program) { m_program = program; }
    QString program() const { return m_program; }
    void setRestartDelayMs(int ms) { m_restartDelayMs = ms; }
    void setCleanupTimeoutMs(int ms) { m_cleanupTimeoutMs = ms; }

    State state() const { return m_state; }
    bool isReady() const { return m_state == State::Ready; }
    QString stateName() const;
    QString version() const { return m_version; }
    int protocolVersion() const { return ProtocolVersion; }
    qint64 pid() const;
    QString lastError() const { return m_lastError; }
    int restartCount() const { return m_restartCount; }
    QString startupFailure() const { return m_startupFailure; }
    bool isLocked() const { return m_locked; }

    RpcClient *rpc() { return &m_rpc; }

    // C++ API. Fails immediately with "backendUnavailable" when not ready.
    qint64 call(const QString &method, const QJsonValue &params, RpcClient::Callback callback);

    // QML API: callback(result, error) where error is null or {code, message, kind}.
    Q_INVOKABLE qint64 call(const QString &method, const QVariantMap &params, const QJSValue &callback);
    Q_INVOKABLE void cancel(qint64 id) { m_rpc.cancel(id); }

public Q_SLOTS:
    void start();
    // Graceful: "shutdown" request, wait, then SIGTERM, then SIGKILL. Blocks
    // for at most ShutdownTimeoutMs + 2 s. Safe to call repeatedly.
    void stop();
    // Manual restart from the UI (also resets the crash counter).
    void restart();
    // Graceful and asynchronous, for quitting while operations run: the
    // "shutdown" request, then the state turns "stopped" once the backend
    // has exited; SIGTERM after ShutdownCleanupTimeoutMs, SIGKILL 1 s later.
    void shutdown();

Q_SIGNALS:
    void stateChanged();
    void versionChanged();
    void lastErrorChanged();
    void lockedChanged();
    // The backend serves the user's data: after the handshake when it is not
    // locked, and again after each unlock (models reload on it).
    void ready();
    void crashed(int exitCode, const QString &reason);
    void notificationReceived(const QString &method, const QVariant &params);

private:
    void setState(State s);
    void setLastError(const QString &e);
    void launch();
    void onStarted();
    void onFinished(int exitCode, QProcess::ExitStatus status);
    void onErrorOccurred(QProcess::ProcessError error);
    void onStderr();
    void failHello(const QString &text, const QString &kind);
    void onStartupFailed(const QJsonObject &params);
    void becomeReady();
    void setLocked(bool locked);
    static QString protocolMismatchText(int backendProtocol);
    void handleUnexpectedExit(const QString &reason, int exitCode);

    QProcess *m_proc = nullptr;
    RpcClient m_rpc;
    QTimer m_helloTimer;
    QString m_program;
    QString m_version;
    QString m_lastError;
    QString m_startupFailure;
    QByteArray m_stderrBuf;
    State m_state = State::Stopped;
    int m_restartCount = 0;
    int m_restartDelayMs = 500;
    int m_cleanupTimeoutMs = ShutdownCleanupTimeoutMs;
    bool m_expectExit = false;
    bool m_locked = false;
    QStringList m_extraArgs;

    static inline BackendProcess *s_instance = nullptr;
    static inline QJSEngine *s_jsEngine = nullptr;
};
