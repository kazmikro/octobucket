// SPDX-License-Identifier: Apache-2.0
#include "backendprocess.h"
#include "octobucket_config.h"

#include <KAboutData>
#include <KLocalizedQmlContext>
#include <KLocalizedString>
#include <KSignalHandler>

#include <QApplication>
#include <QIcon>
#include <QLoggingCategory>
#include <QQmlApplicationEngine>
#include <QQmlContext>
#include <QQuickStyle>
#include <QtQml/qqmlextensionplugin.h>

#include <csignal>

using namespace Qt::StringLiterals;

Q_IMPORT_QML_PLUGIN(org_octobucket_appPlugin)

Q_DECLARE_LOGGING_CATEGORY(lcBackend)

// Outside an icon theme (build tree) there are no sized files to pick from, so
// pre-render both artworks: the hand-drawn small mark up to 32 px, the full one above.
static QIcon builtinIcon()
{
    const QIcon micro(u":/qt/qml/org/octobucket/app/data/octobucket-micro.svg"_s);
    const QIcon full(u":/qt/qml/org/octobucket/app/data/octobucket.svg"_s);
    QIcon icon;
    for (const int px : {16, 22, 24, 32}) {
        icon.addPixmap(micro.pixmap(px, px));
    }
    for (const int px : {48, 64, 128, 256}) {
        icon.addPixmap(full.pixmap(px, px));
    }
    return icon;
}

int main(int argc, char *argv[])
{
    QApplication app(argc, argv);
    KLocalizedString::setApplicationDomain("octobucket");
    // Running from the build tree: use the freshly compiled translations.
    KLocalizedString::addDomainLocaleDir("octobucket", QStringLiteral(OCTOBUCKET_BUILD_LOCALE_DIR));

    KAboutData about(u"octobucket"_s,
                     i18nc("@title", "Octobucket"),
                     QStringLiteral(OCTOBUCKET_VERSION),
                     i18n("S3 storage manager"),
                     KAboutLicense::byKeyword(u"Apache-2.0"_s).key());
    // Matches the installed .desktop file (portals and the Flatpak use it).
    about.setDesktopFileName(QStringLiteral(OCTOBUCKET_APP_ID));
    KAboutData::setApplicationData(about);
    // QML Settings (column widths) need it; the file is ~/.config/octobucket/octobucket.conf.
    QCoreApplication::setOrganizationName(u"octobucket"_s);
    QGuiApplication::setWindowIcon(QIcon::fromTheme(QStringLiteral(OCTOBUCKET_APP_ID), builtinIcon()));

    if (qEnvironmentVariableIsEmpty("QT_QUICK_CONTROLS_STYLE")) {
        QQuickStyle::setStyle(u"org.kde.desktop"_s);
    }

    BackendProcess backend(nullptr);

    // Session logout / `kill` → quit cleanly so the backend is shut down too.
    // exit() rather than quit(): quit() closes the window first, and closing
    // the window asks the user while operations run.
    KSignalHandler::self()->watchSignal(SIGTERM);
    KSignalHandler::self()->watchSignal(SIGINT);
    QObject::connect(KSignalHandler::self(), &KSignalHandler::signalReceived, &app, [](int) {
        QCoreApplication::exit(0);
    });
    QObject::connect(&app, &QCoreApplication::aboutToQuit, &backend, &BackendProcess::stop);

    QQmlApplicationEngine engine;
    KLocalization::setupLocalizedContext(&engine);
    QObject::connect(&engine, &QQmlApplicationEngine::objectCreationFailed, &app, [] {
        QCoreApplication::exit(1);
    }, Qt::QueuedConnection);
    engine.loadFromModule("org.octobucket.app", "Main");

    backend.start();
    const int rc = app.exec();
    backend.stop();
    qCInfo(lcBackend) << "application exiting";
    return rc;
}
