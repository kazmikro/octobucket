// SPDX-License-Identifier: Apache-2.0
// Case 1.17 and a browser smoke test: the real QML pages from the
// org.octobucket.app module, driven against octod + the S3 stand (offscreen).
#include "listmodels.h"
#include "octobucket_config.h"
#include "objectmodel.h"
#include "transfermodel.h"
#include "versionmodels.h"
#include "testenv.h"

#include <KLocalizedQmlContext>
#include <KLocalizedString>

#include <QCryptographicHash>
#include <QDesktopServices>
#include <QDir>
#include <QElapsedTimer>
#include <QFile>
#include <QFileInfo>
#include <QGuiApplication>
#include <QJSValue>
#include <QJsonArray>
#include <QLocale>
#include <QTimeZone>
#include <QNetworkAccessManager>
#include <QNetworkReply>
#include <QScopeGuard>
#include <QSet>
#include <QSettings>
#include <QSignalSpy>
#include <QStandardPaths>
#include <QTemporaryDir>
#include <QQmlApplicationEngine>
#include <QQmlComponent>
#include <QQuickItem>
#include <QQuickStyle>
#include <QQuickWindow>
#include <QtQml/qqmlextensionplugin.h>

#include <csignal>

using namespace Qt::StringLiterals;

Q_IMPORT_QML_PLUGIN(org_octobucket_appPlugin)

namespace
{
QStringList g_qmlWarnings;
QtMessageHandler g_prevHandler = nullptr;

void collectWarnings(QtMsgType type, const QMessageLogContext &ctx, const QString &msg)
{
    // Kirigami itself warns when a layer is pushed over a page with toolbar
    // actions (PrivateActionToolButton binding loop, PageRow anchors); those
    // come from its own files and are not actionable here. Ours still fail.
    const bool kirigamiInternal = msg.contains(u"/org/kde/kirigami/"_s);
    if (type >= QtWarningMsg && !kirigamiInternal && (msg.contains(u".qml:"_s) || msg.contains(u"qrc:"_s) || msg.startsWith(u"QQmlComponent:"_s))) {
        g_qmlWarnings << msg;
    }
    if (g_prevHandler) {
        g_prevHandler(type, ctx, msg);
    }
}

// Breadth-first search over QObject children and visual children. QObject and
// visual children mostly overlap, so track visited nodes (a naive recursion
// over both is exponential in the depth of a Kirigami tree).
QObject *findByName(QObject *root, const QString &name)
{
    QList<QObject *> queue{root};
    QSet<QObject *> seen;
    while (!queue.isEmpty()) {
        QObject *o = queue.takeFirst();
        if (!o || seen.contains(o)) {
            continue;
        }
        seen.insert(o);
        if (o->objectName() == name) {
            return o;
        }
        queue.append(o->children());
        if (auto *item = qobject_cast<QQuickItem *>(o)) {
            for (QQuickItem *c : item->childItems()) {
                queue.append(c);
            }
        }
        if (auto *win = qobject_cast<QQuickWindow *>(o)) {
            queue.append(win->contentItem());
        }
    }
    return nullptr;
}
// With OCTO_SCREENSHOT_DIR set, saves the window as <dir>/<name>.png (for
// eyeballing layouts; not an assertion).
void screenshot(QObject *window, const QString &name)
{
    const QString dir = qEnvironmentVariable("OCTO_SCREENSHOT_DIR");
    auto *win = qobject_cast<QQuickWindow *>(window);
    if (dir.isEmpty() || !win) {
        return;
    }
    // OCTO_SCREENSHOT_LANG: only the picture is translated; the test goes on in English.
    const QString lang = qEnvironmentVariable("OCTO_SCREENSHOT_LANG");
    QQmlEngine *engine = qmlEngine(win->contentItem());
    if (!engine) {
        engine = qmlEngine(window);
    }
    if (!lang.isEmpty() && engine) {
        KLocalizedString::setLanguages({lang});
        engine->retranslate();
    }
    QTest::qWait(300); // let animations settle
    win->grabWindow().save(dir + u'/' + name + u".png"_s);
    if (!lang.isEmpty() && engine) {
        KLocalizedString::setLanguages({u"en"_s});
        engine->retranslate();
        QTest::qWait(50);
    }
}
} // namespace

// The browser of a sign-in: Qt.openUrlExternally of an http URL lands here
// (QDesktopServices::setUrlHandler). openUrl follows the redirects of the
// fake authorization server to the backend's listener as a browser would.
class FakeBrowser : public QObject
{
    Q_OBJECT
public:
    QString opened;
    QString page;

public Q_SLOTS:
    // A browser that never gets to the page.
    void remember(const QUrl &url) { opened = url.toString(); }

    void openUrl(const QUrl &url)
    {
        opened = url.toString();
        QNetworkReply *reply = m_net.get(QNetworkRequest(url));
        connect(reply, &QNetworkReply::finished, this, [this, reply] {
            page = QString::fromUtf8(reply->readAll());
            reply->deleteLater();
        });
    }

private:
    QNetworkAccessManager m_net;
};

class TestQmlPages : public QObject
{
    Q_OBJECT

    QTemporaryDir m_cfg;
    BackendProcess m_backend{nullptr};

    QObject *waitFor(QObject *root, const QString &name, int ms = 5000)
    {
        QObject *o = nullptr;
        QElapsedTimer t;
        t.start();
        while (!(o = findByName(root, name)) && t.elapsed() < ms) {
            QTest::qWait(20);
        }
        return o;
    }

    // The profile the backend has for a connection (bucket "": its matrix).
    QVariantMap profile(const QString &conn, const QString &bucket = {})
    {
        QJsonObject params{{u"connectionId"_s, conn}};
        if (!bucket.isEmpty()) {
            params.insert(u"bucket"_s, bucket);
        }
        return TestEnv::call(m_backend, u"connection.profile"_s, params).toObject().toVariantMap();
    }

    static void setFeature(QVariantMap &profile, const QString &id, const QString &status, const QString &reason = {})
    {
        QVariantList features = profile.value(u"features"_s).toList();
        for (QVariant &f : features) {
            QVariantMap m = f.toMap();
            if (m.value(u"id"_s).toString() != id) {
                continue;
            }
            m.insert(u"status"_s, status);
            m.insert(u"reason"_s, reason);
            if (status == u"unsupported"_s) {
                m.remove(u"params"_s);
            }
            f = m;
        }
        profile.insert(u"features"_s, features);
    }

    // Hands the UI a profile as if the backend had sent it.
    static void prime(QQmlEngine &engine, const QString &conn, const QString &bucket, const QVariantMap &profile)
    {
        auto *profiles = engine.singletonInstance<QObject *>("org.octobucket.app", "Profiles");
        QVERIFY(profiles);
        QVERIFY(QMetaObject::invokeMethod(profiles, "prime", Q_ARG(QVariant, conn), Q_ARG(QVariant, bucket), Q_ARG(QVariant, profile)));
    }

    std::unique_ptr<QObject> load(QQmlEngine &engine, const QByteArray &qml)
    {
        QQmlComponent c(&engine);
        c.setData(qml, QUrl(u"qrc:/test.qml"_s));
        std::unique_ptr<QObject> obj(c.create());
        if (!obj) {
            qWarning() << c.errors();
        }
        return obj;
    }

private Q_SLOTS:
    void initTestCase()
    {
        KLocalizedString::setApplicationDomain("octobucket");
        // Must precede the first lookup in the domain (catalog paths are cached).
        KLocalizedString::addDomainLocaleDir("octobucket", QStringLiteral(OCTOBUCKET_BUILD_LOCALE_DIR));
        KLocalizedString::setLanguages({u"en"_s}); // assertions below use English texts
        // The style of the app (main.cpp), so that the pages are checked as users see them.
        if (qEnvironmentVariableIsEmpty("QT_QUICK_CONTROLS_STYLE"))
            QQuickStyle::setStyle(u"org.kde.desktop"_s);
        // QML Settings: a throwaway file instead of the user's own.
        QStandardPaths::setTestModeEnabled(true);
        QCoreApplication::setOrganizationName(u"octobucket-test"_s);
        QCoreApplication::setOrganizationDomain(u"test.octobucket.org"_s);
        QSettings::setPath(QSettings::NativeFormat, QSettings::UserScope, m_cfg.path());
        QSettings::setPath(QSettings::IniFormat, QSettings::UserScope, m_cfg.path());
        g_prevHandler = qInstallMessageHandler(collectWarnings);
        QVERIFY(m_cfg.isValid());
        QVERIFY2(TestEnv::startBackend(m_backend, m_cfg), "octod did not start");
    }

    void init()
    {
        g_qmlWarnings.clear();
    }

    void cleanup()
    {
        // Connections a test leaves behind would push the sidebar rows of later
        // tests out of view (delegates are created only for rows on screen).
        const QJsonArray conns = TestEnv::call(m_backend, u"connection.list"_s, {}).toObject().value(u"items"_s).toArray();
        for (const QJsonValue &c : conns) {
            TestEnv::call(m_backend, u"connection.delete"_s, {{u"id"_s, c.toObject().value(u"id"_s).toString()}});
        }
        QVERIFY2(g_qmlWarnings.isEmpty(), qPrintable(g_qmlWarnings.join(u'\n')));
    }

    // 1.17: provider presets, endpoint derived from region, Save enabled only
    // when the form is complete, Test Connection and Save against the stand.
    void connectionForm()
    {
        QQmlEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        auto win = load(engine, R"(
            import QtQuick
            import org.kde.kirigami as Kirigami
            import org.octobucket.app
            Kirigami.ApplicationWindow {
                width: 1200; height: 900; visible: true
                pageStack.initialPage: ConnectionPage { objectName: "connectionPage" }
            })");
        QVERIFY(win);
        QCOMPARE(engine.singletonInstance<BackendProcess *>("org.octobucket.app", "Backend"), &m_backend);
        QObject *page = waitFor(win.get(), u"connectionPage"_s);
        QVERIFY(page);
        QTRY_VERIFY2_WITH_TIMEOUT(page->property("loaded").toBool(), qPrintable(page->property("saveError").toString()), 5000);

        QObject *endpoint = waitFor(win.get(), u"field-endpoint"_s);
        QObject *region = waitFor(win.get(), u"field-region"_s);
        QObject *name = waitFor(win.get(), u"nameField"_s);
        QObject *access = waitFor(win.get(), u"field-accessKeyId"_s);
        QObject *secret = waitFor(win.get(), u"field-secretAccessKey"_s);
        QObject *save = waitFor(win.get(), u"saveButton"_s);
        QObject *test = waitFor(win.get(), u"testButton"_s);
        QVERIFY(endpoint && region && name && access && secret && save && test);

        // Hetzner is the first preset: the backend derives the endpoint from the
        // region (provider.resolve); it is read-only until "edit by hand"; the
        // header links to the key documentation.
        QTRY_COMPARE(endpoint->property("text").toString(), u"https://fsn1.your-objectstorage.com"_s);
        QVERIFY(endpoint->property("readOnly").toBool());
        QVERIFY(!findByName(win.get(), u"field-params.jurisdiction"_s));
        QVERIFY(waitFor(win.get(), u"keysLink"_s)->property("visible").toBool());
        QVERIFY(waitFor(win.get(), u"keysLink"_s)->property("url").toString().contains(u"hetzner"_s));
        region->setProperty("currentIndex", 1);
        QMetaObject::invokeMethod(region, "activated", Q_ARG(int, 1));
        QTRY_COMPARE(endpoint->property("text").toString(), u"https://nbg1.your-objectstorage.com"_s);
        QMetaObject::invokeMethod(waitFor(win.get(), u"edit-endpoint"_s), "clicked");
        QVERIFY(!endpoint->property("readOnly").toBool());
        region->setProperty("currentIndex", 2);
        QMetaObject::invokeMethod(region, "activated", Q_ARG(int, 2));
        QCOMPARE(endpoint->property("text").toString(), u"https://nbg1.your-objectstorage.com"_s); // edited by hand: kept

        // Save stays disabled until name, access key and secret are present.
        QVERIFY(!save->property("enabled").toBool());
        name->setProperty("text", u"local-rustfs"_s);
        access->setProperty("text", TestEnv::rootKey());
        QVERIFY(!save->property("enabled").toBool());
        secret->setProperty("text", TestEnv::rootSecret());
        QTRY_VERIFY(save->property("enabled").toBool());
        endpoint->setProperty("text", u"ftp://wrong"_s);
        QVERIFY(!save->property("enabled").toBool());
        // the backend's problem code, translated, under the field
        QTRY_COMPARE(waitFor(win.get(), u"hint-endpoint"_s)->property("text").toString(), u"Enter an http:// or https:// URL."_s);
        QVERIFY(!save->property("enabled").toBool());

        // RustFS preset: endpoint is required (no template).
        QObject *rustfs = waitFor(win.get(), u"provider-rustfs"_s);
        QVERIFY(rustfs);
        QMetaObject::invokeMethod(rustfs, "clicked");
        QCOMPARE(page->property("provider").toMap().value(u"id"_s).toString(), u"rustfs"_s);
        // The form is built anew for the provider's fields: look them up again.
        endpoint = waitFor(win.get(), u"field-endpoint"_s);
        access = waitFor(win.get(), u"field-accessKeyId"_s);
        secret = waitFor(win.get(), u"field-secretAccessKey"_s);
        QVERIFY(endpoint && access && secret);
        endpoint->setProperty("text", QString());
        QVERIFY(!save->property("enabled").toBool());
        endpoint->setProperty("text", TestEnv::endpoint());
        QTRY_VERIFY(save->property("enabled").toBool());

        // Test Connection against the stand
        QMetaObject::invokeMethod(test, "clicked");
        QTRY_COMPARE_WITH_TIMEOUT(page->property("testState").toString(), u"ok"_s, 10000);
        QVERIFY2(page->property("testMessage").toString().contains(u"buckets · response in"_s),
                 qPrintable(page->property("testMessage").toString()));
        QCOMPARE(test->property("text").toString(), u"Test Again"_s);
        // capabilities now come from the server probe
        QTRY_VERIFY_WITH_TIMEOUT(findByName(win.get(), u"cap-versioning"_s)
                                     && findByName(win.get(), u"cap-versioning"_s)->property("probed").toBool(), 5000);
        QCOMPARE(findByName(win.get(), u"cap-objectLock"_s)->property("status").toString(), u"supported"_s);
        screenshot(win.get(), u"connection-form"_s);
        // editing a key makes the result stale
        access->setProperty("text", QString(TestEnv::rootKey() + u"x"_s));
        QMetaObject::invokeMethod(access, "textEdited");
        QCOMPARE(page->property("testState").toString(), QString());
        access->setProperty("text", TestEnv::rootKey());

        // A wrong secret is reported as an authentication problem.
        secret->setProperty("text", u"wrong-secret"_s);
        QMetaObject::invokeMethod(test, "clicked");
        QTRY_COMPARE_WITH_TIMEOUT(page->property("testState").toString(), u"error"_s, 10000);
        QVERIFY2(page->property("testMessage").toString().contains(u"Authentication"_s),
                 qPrintable(page->property("testMessage").toString()));
        secret->setProperty("text", TestEnv::rootSecret());

        // Save → appears in connection.list (the page then pops its layer)
        QMetaObject::invokeMethod(save, "clicked");
        QTRY_VERIFY_WITH_TIMEOUT(!page->property("saving").toBool(), 5000);
        QCOMPARE(page->property("saveError").toString(), QString());
        const QJsonArray items = TestEnv::call(m_backend, u"connection.list"_s, {}).toObject().value(u"items"_s).toArray();
        bool found = false;
        for (const QJsonValue &v : items) {
            found = found || v.toObject().value(u"name"_s).toString() == u"local-rustfs"_s;
        }
        QVERIFY(found);
    }

    // Russian translation is compiled into the build tree and used by C++ and QML.
    void russianTranslation()
    {
        KLocalizedString::setLanguages({u"ru"_s});
        QCOMPARE(i18nc("@title", "New Connection"), u"Новое подключение"_s);
        QCOMPARE(i18np("%1 object", "%1 objects", 1), u"1 объект"_s);
        QCOMPARE(i18np("%1 object", "%1 objects", 3), u"3 объекта"_s);
        QCOMPARE(i18np("%1 object", "%1 objects", 25), u"25 объектов"_s);

        QQmlEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        auto win = load(engine, R"(
            import QtQuick
            import org.kde.kirigami as Kirigami
            import org.octobucket.app
            Kirigami.ApplicationWindow {
                width: 1200; height: 900; visible: true
                pageStack.initialPage: ConnectionPage { objectName: "connectionPage" }
            })");
        QVERIFY(win);
        QObject *page = waitFor(win.get(), u"connectionPage"_s);
        QVERIFY(page);
        QCOMPARE(page->property("title").toString(), u"Новое подключение"_s);
        QTRY_VERIFY_WITH_TIMEOUT(page->property("loaded").toBool(), 5000);
        screenshot(win.get(), u"connection-form-ru"_s);
        KLocalizedString::setLanguages({u"en"_s});
    }

    // 2.16: the destructive confirmation needs the exact, case-sensitive name.
    // The shared design components load without warnings and keep their
    // controlled state: a click asks (activated/clicked), the page decides.
    void designComponents()
    {
        QQmlEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        auto win = load(engine, R"(
            import QtQuick
            import QtQuick.Controls as QQC2
            import QtQuick.Layouts
            import org.kde.kirigami as Kirigami
            import org.octobucket.app
            Kirigami.ApplicationWindow {
                id: w
                width: 1100; height: 900; visible: true
                property string mode: "objects"
                property string tab: "lifecycle"
                property string choice: "now"
                pageStack.initialPage: Kirigami.Page {
                    padding: 0
                    globalToolBarStyle: Kirigami.ApplicationHeaderStyle.None
                    header: ColumnLayout {
                        spacing: 0
                        PageHeader {
                            Layout.fillWidth: true
                            title: "Bucket Settings"
                            path: ["hetzner-fsn1", "backups-prod"]
                            detail: "Versioning on"
                            SegmentedControl {
                                objectName: "segments"
                                currentValue: w.mode
                                onActivated: value => w.mode = value
                                model: [
                                    { value: "objects", text: "Objects", objectName: "segObjects" },
                                    { value: "versions", text: "All Versions", objectName: "segVersions" },
                                    { value: "deleted", text: "Deleted · 7", enabled: false },
                                    { value: "hidden", text: "Hidden", visible: false }
                                ]
                            }
                        }
                        TabNav {
                            objectName: "tabs"
                            Layout.fillWidth: true
                            currentValue: w.tab
                            onActivated: value => w.tab = value
                            model: [
                                { value: "lifecycle", text: "Lifecycle", objectName: "tabLifecycle" },
                                { value: "policy", text: "Policy", objectName: "tabPolicy" },
                                { value: "sseC", text: "Encryption" }
                            ]
                        }
                    }
                    Rectangle {
                        anchors.fill: parent
                        color: Kirigami.Theme.backgroundColor
                        Kirigami.Theme.colorSet: Kirigami.Theme.Window
                        Kirigami.Theme.inherit: false
                        RowLayout {
                            anchors.fill: parent
                            anchors.margins: Tokens.pageMargin
                            spacing: Tokens.pageMargin
                            ColumnLayout {
                                Layout.alignment: Qt.AlignTop
                                Layout.preferredWidth: 1
                                Layout.fillWidth: true
                                spacing: Tokens.spacingLarge
                                Card {
                                    Layout.fillWidth: true
                                    title: "Default keys"
                                    subtitle: "New uploads are encrypted with the write key."
                                    headerItems: [ Badge { text: "v0.3"; tone: "accent" } ]
                                    OptionCard {
                                        objectName: "optNow"
                                        Layout.fillWidth: true
                                        title: "Delete everything now"
                                        description: "Deletes all objects, versions and unfinished uploads."
                                        checked: w.choice === "now"
                                        onClicked: w.choice = "now"
                                    }
                                    OptionCard {
                                        objectName: "optLater"
                                        Layout.fillWidth: true
                                        title: "Let the provider empty it"
                                        description: "Adds lifecycle rules."
                                        checked: w.choice === "later"
                                        onClicked: w.choice = "later"
                                        Badge { text: "Recommended"; tone: "positive" }
                                    }
                                    OptionCard {
                                        Layout.fillWidth: true
                                        compact: true
                                        indicatorKind: "check"
                                        checkable: true
                                        title: "Enable Object Lock"
                                    }
                                    MessageBanner { Layout.fillWidth: true; tone: "warning"; text: "Object Lock also enables versioning for good." }
                                    footer: FooterBar {
                                        subtle: true
                                        radius: Tokens.radius - 1
                                        note: "Run becomes available after the check."
                                        QQC2.Button { text: "Check Again"; implicitHeight: Tokens.controlHeightMedium }
                                        AccentButton { text: "Run Sync"; implicitHeight: Tokens.controlHeightMedium }
                                    }
                                }
                                MessageBanner { Layout.fillWidth: true; tone: "info"; text: "Hidden by a delete marker." }
                                MessageBanner { Layout.fillWidth: true; tone: "positive"; compact: false; title: "Connection works"; text: "4 buckets" }
                                MessageBanner {
                                    Layout.fillWidth: true
                                    tone: "negative"
                                    bordered: true
                                    title: "Delete version forever?"
                                    text: "This cannot be undone."
                                    RowLayout {
                                        Item { Layout.fillWidth: true }
                                        QQC2.Button { text: "Cancel" }
                                        AccentButton { kind: "destructive"; enabled: false; text: "Delete Version" }
                                    }
                                }
                                SegmentedControl {
                                    Layout.fillWidth: true
                                    variant: "trough"
                                    currentValue: "local"
                                    model: [{ value: "local", text: "Local folder" }, { value: "remote", text: "Storage" }]
                                }
                            }
                            ColumnLayout {
                                Layout.alignment: Qt.AlignTop
                                Layout.preferredWidth: 1
                                Layout.fillWidth: true
                                spacing: Tokens.spacingLarge
                                SectionLabel { text: "Object" }
                                PropertyGrid {
                                    objectName: "grid"
                                    Layout.fillWidth: true
                                    model: [
                                        { label: "Size", value: "1.82 GB" },
                                        { label: "ETag", value: "9f2c…e41a-15", mono: true },
                                        { label: "Hidden", value: "x", visible: false, objectName: "hiddenRow" }
                                    ]
                                }
                                RowLayout {
                                    spacing: Tokens.spacingSmall
                                    Badge { text: "Current"; tone: "positive" }
                                    Badge { text: "Delete marker"; tone: "negative" }
                                    Badge { text: "Draft"; tone: "warning" }
                                    Badge { text: "Not checked"; outlined: true; small: false }
                                    EncryptionChip { mode: "sseC"; keyName: "backups-2026" }
                                    StatusDot { tone: "positive" }
                                    StatusDot { tone: "warning"; size: 10 }
                                }
                                RowLayout {
                                    AccentButton { text: "Upload"; icon.name: "upload-media" }
                                    QQC2.Button { text: "Download"; implicitHeight: Tokens.controlHeight }
                                    AccentButton { kind: "destructiveOutline"; text: "Delete"; icon.name: "edit-delete" }
                                    AccentButton { kind: "destructive"; text: "Delete Bucket" }
                                }
                                ColumnLayout {
                                    spacing: 0
                                    TimelineItem { tone: "negative"; hollow: true; QQC2.Label { text: "Delete marker · current" } }
                                    TimelineItem { QQC2.Label { text: "02.11.2026" } HintLabel { text: "3HL4kqtJ"; mono: true } }
                                    TimelineItem { step: "1"; active: true; last: true; QQC2.Label { text: "Prefix rule" } }
                                }
                                ColumnTitle { text: "Name" }
                            }
                        }
                    }
                }
                AppDialog {
                    id: dlg
                    objectName: "dlg"
                    title: "New Bucket in “hetzner-fsn1”"
                    preferredWidth: Kirigami.Units.gridUnit * 26
                    footerNote: "Stopping keeps the bucket."
                    primaryAction: Kirigami.Action { text: "Create Bucket"; enabled: false }
                    secondaryActions: [ Kirigami.Action { text: "Bucket Settings…" } ]
                    ColumnLayout {
                        QQC2.Label { text: "Name" }
                        QQC2.TextField { Layout.fillWidth: true; font: Tokens.monoFont }
                    }
                }
            })");
        QVERIFY(win);
        QObject *segObjects = waitFor(win.get(), u"segObjects"_s);
        QObject *segVersions = waitFor(win.get(), u"segVersions"_s);
        QVERIFY(segObjects && segVersions);
        QVERIFY(segObjects->property("checked").toBool());
        QMetaObject::invokeMethod(segVersions, "clicked");
        QCOMPARE(win->property("mode").toString(), u"versions"_s);
        QVERIFY(segVersions->property("checked").toBool());
        QVERIFY(!segObjects->property("checked").toBool());

        QObject *tabs = waitFor(win.get(), u"tabs"_s);
        QMetaObject::invokeMethod(waitFor(win.get(), u"tabPolicy"_s), "clicked");
        QCOMPARE(win->property("tab").toString(), u"policy"_s);
        QCOMPARE(tabs->property("currentIndex").toInt(), 1);
        win->setProperty("tab", u"lifecycle"_s);
        QCOMPARE(tabs->property("currentIndex").toInt(), 0);

        QObject *optLater = waitFor(win.get(), u"optLater"_s);
        QMetaObject::invokeMethod(optLater, "clicked");
        QCOMPARE(win->property("choice").toString(), u"later"_s);
        QVERIFY(optLater->property("checked").toBool());
        QVERIFY(!waitFor(win.get(), u"optNow"_s)->property("checked").toBool());

        QVERIFY(!findByName(win.get(), u"hiddenRow"_s));
        screenshot(win.get(), u"design-components"_s);

        QObject *dlg = waitFor(win.get(), u"dlg"_s);
        QMetaObject::invokeMethod(dlg, "open");
        QTRY_VERIFY(dlg->property("opened").toBool());
        screenshot(win.get(), u"design-dialog"_s);
        QMetaObject::invokeMethod(waitFor(win.get(), u"dialogCancel"_s), "clicked");
        QTRY_VERIFY(!dlg->property("visible").toBool());
    }

    void dangerConfirmNeedsExactName()
    {
        QQmlEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        auto win = load(engine, R"(
            import QtQuick
            import org.kde.kirigami as Kirigami
            import org.octobucket.app
            Kirigami.ApplicationWindow {
                width: 800; height: 600; visible: true
                property int confirmations: 0
                DangerConfirm {
                    objectName: "confirm"
                    title: "Delete version"
                    message: "Delete it?"
                    confirmText: "config/app.yaml"
                    onConfirmed: confirmations++
                }
            })");
        QVERIFY(win);
        QObject *dlg = waitFor(win.get(), u"confirm"_s);
        QVERIFY(dlg);
        QMetaObject::invokeMethod(dlg, "open");
        QObject *field = waitFor(win.get(), u"confirmField"_s);
        QVERIFY(field);
        QTRY_VERIFY(dlg->property("opened").toBool());
        QVERIFY(!dlg->property("canConfirm").toBool());
        for (const QString &wrong : {u"config/app.ya"_s, u"Config/App.yaml"_s, u"config/app.yaml "_s, u"app.yaml"_s}) {
            field->setProperty("text", wrong);
            QVERIFY2(!dlg->property("canConfirm").toBool(), qPrintable(wrong));
        }
        field->setProperty("text", u"config/app.yaml"_s);
        QVERIFY(dlg->property("canConfirm").toBool());
        QMetaObject::invokeMethod(field, "accepted"); // Enter in the field confirms
        QCOMPARE(win->property("confirmations").toInt(), 1);
        // re-opening clears the typed text
        QMetaObject::invokeMethod(dlg, "open");
        QTRY_COMPARE(field->property("text").toString(), QString());
        QVERIFY(!dlg->property("canConfirm").toBool());
    }

    // Deleted mode end to end: counter, list, history panel, restore through the UI.
    void deletedModeRestore()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        const QString bucket = TestEnv::versionedFixture(m_backend, conn, {u"docs/report.txt"_s}, {u"docs/keep.txt"_s});
        QVERIFY(!bucket.isEmpty());
        auto cleanup = qScopeGuard([&] { TestEnv::dropBucket(m_backend, conn, bucket); });

        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QObject *win = engine.rootObjects().first();
        QObject *page = waitFor(win, u"browserPage"_s);
        QVERIFY(page);
        QMetaObject::invokeMethod(page, "openBucket", Q_ARG(QVariant, conn), Q_ARG(QVariant, u"rustfs"_s),
                                  Q_ARG(QVariant, TestEnv::endpoint()), Q_ARG(QVariant, bucket), Q_ARG(QVariant, u"Enabled"_s));

        QObject *modeDeleted = waitFor(win, u"modeDeleted"_s);
        QVERIFY(modeDeleted);
        QTRY_VERIFY_WITH_TIMEOUT(modeDeleted->property("text").toString().contains(u"1"_s), 5000);
        QMetaObject::invokeMethod(modeDeleted, "clicked");
        QCOMPARE(page->property("mode").toString(), u"deleted"_s);

        auto *deleted = qobject_cast<PagedListModel *>(waitFor(win, u"deletedModel"_s));
        QVERIFY(deleted);
        QTRY_COMPARE_WITH_TIMEOUT(deleted->count(), 1, 5000);
        page->setProperty("historyKey", u"docs/report.txt"_s);
        QObject *historyList = waitFor(win, u"historyList"_s);
        QVERIFY(historyList);
        QTRY_COMPARE_WITH_TIMEOUT(historyList->property("count").toInt(), 2, 5000); // marker + data
        QVERIFY(waitFor(win, u"restoreButton"_s));
        screenshot(win, u"deleted-mode"_s);

        deleted->select(0, PagedListModel::Toggle);
        QObject *restore = waitFor(win, u"restoreSelected"_s);
        QVERIFY(restore);
        QTRY_VERIFY(restore->property("enabled").toBool());
        QMetaObject::invokeMethod(restore, "clicked");
        QTRY_COMPARE_WITH_TIMEOUT(deleted->count(), 0, 5000);
        QTRY_VERIFY_WITH_TIMEOUT(modeDeleted->property("text").toString() == u"Deleted"_s, 5000);

        // back in Objects mode the file is listed again
        QMetaObject::invokeMethod(waitFor(win, u"modeObjects"_s), "clicked");
        auto *objects = qobject_cast<ObjectModel *>(waitFor(win, u"objectModel"_s));
        QVERIFY(objects->enter(objects->rowOfKey(u"docs/"_s)));
        QTRY_COMPARE_WITH_TIMEOUT(objects->rowCount(), 2, 5000);
        QVERIFY(objects->rowOfKey(u"docs/report.txt"_s) >= 0);
    }

    // "Restore Object" tells what happened: a key restored meanwhile has
    // nothing to restore, a key with only delete markers cannot be restored.
    void historyRestoreTellsTheOutcome()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        const QString bucket = TestEnv::versionedFixture(m_backend, conn, {u"gone.txt"_s, u"ghost.txt"_s});
        QVERIFY(!bucket.isEmpty());
        auto cleanup = qScopeGuard([&] { TestEnv::dropBucket(m_backend, conn, bucket); });
        auto call = [&](const QString &method, QJsonObject params) {
            params.insert(u"connectionId"_s, conn);
            params.insert(u"bucket"_s, bucket);
            RpcError err;
            const QJsonValue r = TestEnv::call(m_backend, method, params, &err);
            if (err.isError()) {
                qWarning() << method << err.message;
            }
            return r.toObject();
        };
        // ghost.txt: its data version is purged, only the delete marker is left
        for (const QJsonValue &v : call(u"object.listVersions"_s, {{u"key"_s, u"ghost.txt"_s}}).value(u"versions"_s).toArray()) {
            if (!v.toObject().value(u"isDeleteMarker"_s).toBool()) {
                call(u"object.deleteVersion"_s, {{u"key"_s, u"ghost.txt"_s}, {u"versionId"_s, v.toObject().value(u"versionId"_s)}});
            }
        }

        QQmlEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        auto win = load(engine, QStringLiteral(R"(
            import QtQuick
            import org.kde.kirigami as Kirigami
            import org.octobucket.app
            Kirigami.ApplicationWindow {
                width: 900; height: 800; visible: true
                VersionHistoryPanel { objectName: "history"; anchors.fill: parent; connectionId: "%1"; bucket: "%2"; key: "gone.txt" }
            })").arg(conn, bucket).toUtf8());
        QVERIFY(win);
        QObject *panel = waitFor(win.get(), u"history"_s);
        QVERIFY(panel);
        QObject *list = waitFor(win.get(), u"historyList"_s);
        QTRY_COMPARE_WITH_TIMEOUT(list->property("count").toInt(), 2, 5000); // marker + data
        QObject *notice = waitFor(win.get(), u"historyNotice"_s);
        QVERIFY(notice);

        // another client restored it while the panel showed the marker
        QCOMPARE(call(u"object.restore"_s, {{u"keys"_s, QJsonArray{u"gone.txt"_s}}}).value(u"restored"_s).toInt(), 1);
        QMetaObject::invokeMethod(panel, "restore");
        QTRY_VERIFY_WITH_TIMEOUT(notice->property("visible").toBool(), 5000);
        QCOMPARE(notice->property("text").toString(), u"The object is not deleted any more: there is nothing to restore."_s);
        QCOMPARE(panel->property("error").toString(), QString());
        QTRY_COMPARE_WITH_TIMEOUT(list->property("count").toInt(), 1, 5000); // the panel shows it current again

        panel->setProperty("key", u"ghost.txt"_s);
        QVERIFY(!notice->property("visible").toBool());
        QTRY_COMPARE_WITH_TIMEOUT(list->property("count").toInt(), 1, 5000); // the marker only
        QMetaObject::invokeMethod(panel, "restore");
        QTRY_VERIFY_WITH_TIMEOUT(notice->property("visible").toBool(), 5000);
        QCOMPARE(notice->property("text").toString(), u"No version of the object is left, only delete markers: it cannot be restored."_s);
        screenshot(win.get(), u"history-restore-nothing"_s);
    }

    // A deleted key with only delete markers left is shown as one that
    // cannot be restored, and the result counts it apart from the others.
    void deletedKeyWithoutVersions()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        const QString bucket = TestEnv::versionedFixture(m_backend, conn, {u"a.txt"_s, u"ghost.txt"_s});
        QVERIFY(!bucket.isEmpty());
        auto cleanup = qScopeGuard([&] { TestEnv::dropBucket(m_backend, conn, bucket); });
        const QJsonObject ref{{u"connectionId"_s, conn}, {u"bucket"_s, bucket}, {u"key"_s, u"ghost.txt"_s}};
        QJsonObject listParams = ref;
        const QJsonArray versions = TestEnv::call(m_backend, u"object.listVersions"_s, listParams).toObject().value(u"versions"_s).toArray();
        for (const QJsonValue &v : versions) {
            if (!v.toObject().value(u"isDeleteMarker"_s).toBool()) {
                QJsonObject purge = ref;
                purge.insert(u"versionId"_s, v.toObject().value(u"versionId"_s));
                RpcError err;
                TestEnv::call(m_backend, u"object.deleteVersion"_s, purge, &err);
                QVERIFY2(!err.isError(), qPrintable(err.message));
            }
        }

        QQmlEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        auto win = load(engine, QStringLiteral(R"(
            import QtQuick
            import org.kde.kirigami as Kirigami
            import org.octobucket.app
            Kirigami.ApplicationWindow {
                width: 1000; height: 700; visible: true
                S3DeletedModel { id: deleted; objectName: "deletedModel"; connectionId: "%1"; bucket: "%2" }
                DeletedTable { objectName: "deletedTable"; anchors.fill: parent; model: deleted; connectionId: "%1"; bucket: "%2" }
            })").arg(conn, bucket).toUtf8());
        QVERIFY(win);
        auto *model = qobject_cast<PagedListModel *>(waitFor(win.get(), u"deletedModel"_s));
        QVERIFY(model);
        QTRY_COMPARE_WITH_TIMEOUT(model->count(), 2, 5000);
        const int ghost = model->get(0).value(u"key"_s).toString() == u"ghost.txt"_s ? 0 : 1;
        QCOMPARE(model->get(ghost).value(u"restoreBlocked"_s).toString(), u"noVersions"_s);
        QCOMPARE(model->get(1 - ghost).value(u"restoreBlocked"_s).toString(), QString());

        QObject *table = waitFor(win.get(), u"deletedTable"_s);
        QObject *restore = waitFor(win.get(), u"restoreSelected"_s);
        QVERIFY(table && restore);
        model->select(ghost, PagedListModel::Toggle);
        QTRY_VERIFY(!table->property("selectionRestorable").toBool());
        QVERIFY(!restore->property("enabled").toBool());
        QCOMPARE(restore->property("why").toString(), u"No version of the object is left, only delete markers: it cannot be restored."_s);
        screenshot(win.get(), u"deleted-no-versions"_s);

        model->select(1 - ghost, PagedListModel::Toggle);
        QTRY_VERIFY(restore->property("enabled").toBool());
        QMetaObject::invokeMethod(restore, "clicked");
        QTRY_VERIFY_WITH_TIMEOUT(!table->property("message").toString().isEmpty(), 5000);
        QCOMPARE(table->property("message").toString(), u"1 object restored. 1 cannot be restored: no version of it is left."_s);
        QCOMPARE(table->property("messageTone").toString(), u"warning"_s);
    }

    // The COMPLIANCE confirmation is of the inputs it was typed for: any
    // edit asks for it again, and the backend refuses a put of other inputs.
    // Nothing is ever put here (a COMPLIANCE version could not be deleted).
    void retentionConfirmationFollowsTheInputs()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        const auto [bucket, version] = TestEnv::lockedFixture(m_backend, conn, u"k.txt"_s);
        QVERIFY(!bucket.isEmpty() && !version.isEmpty());
        auto cleanup = qScopeGuard([&] { TestEnv::dropBucket(m_backend, conn, bucket); });

        QQmlEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        auto win = load(engine, QStringLiteral(R"(
            import QtQuick
            import org.kde.kirigami as Kirigami
            import org.octobucket.app
            Kirigami.ApplicationWindow {
                width: 800; height: 700; visible: true
                RetentionDialog {
                    objectName: "retention"
                    connectionId: "%1"; bucket: "%2"
                    limits: ({ modes: ["GOVERNANCE", "COMPLIANCE"], maxDays: 36500, maxYears: 100 })
                }
            })").arg(conn, bucket).toUtf8());
        QVERIFY(win);
        QObject *dialog = waitFor(win.get(), u"retention"_s);
        QVERIFY(dialog);
        auto planOf = [&] { return dialog->property("plan").toMap(); };
        const QVariantMap info{{u"key"_s, u"k.txt"_s}, {u"versionId"_s, version}};
        QMetaObject::invokeMethod(dialog, "edit", Q_ARG(QVariant, info));
        QTRY_VERIFY(!planOf().isEmpty());
        QObject *mode = waitFor(win.get(), u"retentionMode"_s);
        QObject *unit = waitFor(win.get(), u"retentionUnit"_s);
        QObject *period = waitFor(win.get(), u"retentionPeriod"_s);
        QObject *field = waitFor(win.get(), u"complianceConfirmName"_s);
        QVERIFY(mode && unit && period && field);
        // as the user picks them: each control reports its edit
        auto pick = [&](QObject *combo, int index) {
            combo->setProperty("currentIndex", index);
            QMetaObject::invokeMethod(combo, "activated", Q_ARG(int, index));
        };
        auto setPeriod = [&](int n) {
            period->setProperty("value", n);
            QMetaObject::invokeMethod(period, "valueModified");
        };
        auto confirm = [&] {
            QTRY_VERIFY_WITH_TIMEOUT(planOf().value(u"requiresConfirmation"_s).toBool(), 5000);
            QVERIFY(!planOf().value(u"confirmation"_s).toMap().isEmpty());
            QVERIFY(!dialog->property("confirmed").toBool());
            field->setProperty("text", u"k.txt"_s);
            QVERIFY(dialog->property("confirmed").toBool());
        };
        auto untilIn = [&](qint64 secs) {
            const QDateTime until = QDateTime::fromString(planOf().value(u"retainUntil"_s).toString(), Qt::ISODate);
            return qAbs(until.secsTo(QDateTime::currentDateTimeUtc().addSecs(secs))) < 120;
        };

        pick(mode, 1); // COMPLIANCE
        pick(unit, 1); // hours
        setPeriod(48);
        confirm();
        QVERIFY(untilIn(48 * 3600));

        // switching the unit makes 48 hours 48 days: confirmed again or not at all
        pick(unit, 0);
        QCOMPARE(field->property("text").toString(), QString());
        QTRY_VERIFY_WITH_TIMEOUT(!planOf().isEmpty(), 5000);
        QVERIFY(untilIn(48 * 86400));
        QVERIFY(!dialog->property("confirmed").toBool());
        confirm();
        setPeriod(49);
        QCOMPARE(field->property("text").toString(), QString());
        confirm();
        pick(mode, 0);
        QCOMPARE(field->property("text").toString(), QString());
        QTRY_VERIFY_WITH_TIMEOUT(!planOf().isEmpty(), 5000);
        QVERIFY(!planOf().value(u"requiresConfirmation"_s).toBool());

        // a put of other inputs than the confirmed ones is refused by the backend
        pick(mode, 1);
        confirm(); // 49 days
        unit->setProperty("currentIndex", 1); // 49 hours, the edit not reported
        QMetaObject::invokeMethod(dialog, "save");
        QTRY_VERIFY_WITH_TIMEOUT(!dialog->property("busy").toBool() && !dialog->property("error").toString().isEmpty(), 5000);
        QCOMPARE(dialog->property("error").toString(),
                 u"Not saved: the retention is not the one you confirmed (it was changed, or confirmed too long ago). Check the date and confirm again."_s);
        QCOMPARE(field->property("text").toString(), QString());
        QTRY_VERIFY_WITH_TIMEOUT(!planOf().isEmpty(), 5000);
        QVERIFY(untilIn(49 * 3600));
        QVERIFY(!dialog->property("error").toString().isEmpty()); // the refusal stays shown
        const QJsonObject current = TestEnv::call(m_backend, u"object.getRetention"_s,
            {{u"connectionId"_s, conn}, {u"bucket"_s, bucket}, {u"key"_s, u"k.txt"_s}, {u"versionId"_s, version}}).toObject();
        QCOMPARE(current.value(u"mode"_s).toString(), QString());
        screenshot(win.get(), u"retention-confirmation-refused"_s);
        QMetaObject::invokeMethod(dialog, "close");
    }

    // Version modes are disabled for a bucket that never had versioning.
    void versionModesNeedVersioning()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QObject *win = engine.rootObjects().first();
        QObject *page = waitFor(win, u"browserPage"_s);
        // The mode switch is in the page, which Kirigami enables once it is shown.
        QTRY_VERIFY(page->property("enabled").toBool());
        QMetaObject::invokeMethod(page, "openBucket", Q_ARG(QVariant, conn), Q_ARG(QVariant, u"rustfs"_s),
                                  Q_ARG(QVariant, TestEnv::endpoint()), Q_ARG(QVariant, u"seed-plain"_s), Q_ARG(QVariant, QString()));
        QVERIFY(!waitFor(win, u"modeVersions"_s)->property("enabled").toBool());
        QVERIFY(!waitFor(win, u"modeDeleted"_s)->property("enabled").toBool());
        QMetaObject::invokeMethod(page, "openBucket", Q_ARG(QVariant, conn), Q_ARG(QVariant, u"rustfs"_s),
                                  Q_ARG(QVariant, TestEnv::endpoint()), Q_ARG(QVariant, u"seed-versioned"_s), Q_ARG(QVariant, u"Enabled"_s));
        QVERIFY(waitFor(win, u"modeVersions"_s)->property("enabled").toBool());

        // All Versions mode on seed-versioned root: one folder row
        QMetaObject::invokeMethod(waitFor(win, u"modeVersions"_s), "clicked");
        auto *versions = qobject_cast<PagedListModel *>(waitFor(win, u"versionsModel"_s));
        QTRY_COMPARE_WITH_TIMEOUT(versions->count(), 1, 5000);
        QCOMPARE(versions->get(0).value(u"key"_s).toString(), u"config/"_s);
    }

    // A feature the profile calls unsupported is not offered anywhere: the
    // versioning menu and view modes, Object Lock for a new bucket, emptying
    // by lifecycle rules.
    void profileHidesUnsupported()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QObject *win = engine.rootObjects().first();
        QObject *page = waitFor(win, u"browserPage"_s);
        QVERIFY(page);

        const QStringList off{u"versioning"_s, u"objectLock"_s, u"lifecycle"_s};
        auto without = [&](const QString &bucket) {
            QVariantMap p = profile(conn, bucket);
            for (const QString &id : off) {
                setFeature(p, id, u"unsupported"_s);
            }
            return p;
        };
        prime(engine, conn, QString(), without(QString()));
        prime(engine, conn, u"seed-plain"_s, without(u"seed-plain"_s));
        prime(engine, conn, u"seed-versioned"_s, without(u"seed-versioned"_s));

        QMetaObject::invokeMethod(page, "openBucket", Q_ARG(QVariant, conn), Q_ARG(QVariant, u"rustfs"_s),
                                  Q_ARG(QVariant, TestEnv::endpoint()), Q_ARG(QVariant, u"seed-versioned"_s), Q_ARG(QVariant, u"Enabled"_s));
        QTRY_VERIFY(waitFor(win, u"modeObjects"_s)->property("visible").toBool());
        QVERIFY(!waitFor(win, u"modeVersions"_s)->property("visible").toBool());
        QVERIFY(!waitFor(win, u"modeDeleted"_s)->property("visible").toBool());

        // The sidebar shows the buckets of the open connection.
        auto menuItem = [&](const QString &bucket, const QString &item) {
            QObject *menu = waitFor(win, u"bucketMenu-"_s + bucket);
            QVERIFY2(menu, qPrintable(bucket));
            QMetaObject::invokeMethod(menu, "open");
            auto close = qScopeGuard([&] {
                QMetaObject::invokeMethod(menu, "close");
                QTRY_VERIFY(!menu->property("opened").toBool());
            });
            QTRY_VERIFY(menu->property("opened").toBool());
            QObject *o = waitFor(win, item);
            QVERIFY2(o, qPrintable(item));
            QVERIFY2(!o->property("visible").toBool(), qPrintable(bucket + u' ' + item));
        };
        menuItem(u"seed-plain"_s, u"enableVersioning"_s);
        menuItem(u"seed-versioned"_s, u"suspendVersioning"_s);

        QObject *newBucket = waitFor(win, u"newBucketDialog"_s);
        QVERIFY(newBucket);
        newBucket->setProperty("connectionId", conn);
        QMetaObject::invokeMethod(newBucket, "open");
        QTRY_VERIFY(newBucket->property("opened").toBool());
        QObject *nameField = waitFor(win, u"bucketNameField"_s);
        QVERIFY(nameField->property("visible").toBool());
        QVERIFY(!waitFor(win, u"objectLockBox"_s)->property("visible").toBool());
        // the backend checks the name (its rules, the provider's reserved names) as it is typed
        QObject *nameError = waitFor(win, u"bucketNameError"_s);
        nameField->setProperty("text", u"a..b"_s);
        QTRY_COMPARE_WITH_TIMEOUT(newBucket->property("nameError").toString(), u"bucketNameAdjacent"_s, 3000);
        QVERIFY(nameError->property("visible").toBool());
        QCOMPARE(nameError->property("text").toString(), u"Dots and hyphens cannot be next to each other."_s);
        // the bounds of the length are the backend's, in the params of the problem
        nameField->setProperty("text", u"ab"_s);
        QTRY_COMPARE_WITH_TIMEOUT(newBucket->property("nameError").toString(), u"bucketNameLength"_s, 3000);
        QCOMPARE(nameError->property("text").toString(), u"3 to 63 characters."_s);
        nameField->setProperty("text", u"xn--fine-on-rustfs"_s);
        QVERIFY(!nameError->property("visible").toBool());
        QTest::qWait(400);
        QCOMPARE(newBucket->property("nameError").toString(), QString());
        // The create error is shown in the body, at the dialog's width.
        nameField->setProperty("text", u"seed-plain"_s);
        QTest::qWait(400);
        QMetaObject::invokeMethod(newBucket, "submit");
        QObject *createError = waitFor(win, u"bucketCreateError"_s);
        QTRY_VERIFY_WITH_TIMEOUT(createError->property("visible").toBool(), 5000);
        QVERIFY2(createError->property("text").toString().contains(u"already exists"_s),
                 qPrintable(createError->property("text").toString()));
        QVERIFY(newBucket->property("opened").toBool());
        screenshot(win, u"new-bucket-conflict"_s);
        QMetaObject::invokeMethod(newBucket, "close");

        QObject *del = waitFor(win, u"bucketDeleteDialog"_s);
        QVERIFY(del);
        QMetaObject::invokeMethod(del, "ask", Q_ARG(QVariant, conn), Q_ARG(QVariant, u"seed-versioned"_s), Q_ARG(QVariant, false));
        QTRY_COMPARE_WITH_TIMEOUT(del->property("phase").toString(), u"full"_s, 5000);
        QVERIFY(waitFor(win, u"choice-now"_s)->property("visible").toBool());
        QVERIFY(!waitFor(win, u"choice-lifecycle"_s)->property("visible").toBool());
        QMetaObject::invokeMethod(del, "close");
    }

    // New design: empty state → "Create Job" → one-page dialog (folder size,
    // bucket versioning, deletion warning, auto name, swap) → job with an
    // automatic dry run.
    void syncEmptyStateAndCreateJob()
    {
        for (const QJsonValue &j : TestEnv::call(m_backend, u"job.list"_s, {}).toObject().value(u"items"_s).toArray()) {
            TestEnv::call(m_backend, u"job.delete"_s, {{u"id"_s, j.toObject().value(u"id"_s).toString()}});
        }
        const QString conn = TestEnv::createConnection(m_backend);
        const QString bucket = TestEnv::versionedFixture(m_backend, conn, {});
        QVERIFY(!bucket.isEmpty());
        auto cleanup = qScopeGuard([&] { TestEnv::dropBucket(m_backend, conn, bucket); });
        QTemporaryDir site;
        for (const char *f : {"index.html", "app.js"}) {
            QFile file(site.filePath(QString::fromLatin1(f)));
            QVERIFY(file.open(QIODevice::WriteOnly));
            file.write("12345");
        }

        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QObject *win = engine.rootObjects().first();
        QMetaObject::invokeMethod(win, "showSync", Q_ARG(QVariant, QVariant()));
        QObject *empty = waitFor(win, u"syncEmpty"_s);
        QVERIFY(empty);
        QTRY_VERIFY_WITH_TIMEOUT(empty->property("visible").toBool(), 5000);
        QVERIFY(waitFor(win, u"emptyTitle"_s));
        screenshot(win, u"sync-empty"_s);

        QMetaObject::invokeMethod(waitFor(win, u"emptyCreate"_s), "clicked");
        QObject *dialog = waitFor(win, u"jobDialog"_s);
        QTRY_VERIFY(dialog->property("opened").toBool());
        QObject *src = waitFor(win, u"src"_s);
        QObject *dst = waitFor(win, u"dst"_s);
        src->setProperty("value", QVariantMap{{u"type"_s, u"local"_s}, {u"path"_s, site.path()}});
        QMetaObject::invokeMethod(src, "edited");
        QTRY_VERIFY_WITH_TIMEOUT(waitFor(win, u"srcStat"_s)->property("text").toString().contains(u"2 files"_s), 5000);
        QTRY_VERIFY_WITH_TIMEOUT(dialog->property("buckets").toList().size() >= 4, 5000);
        dst->setProperty("value", QVariantMap{{u"type"_s, u"connection"_s}, {u"connectionId"_s, conn}, {u"bucket"_s, bucket}, {u"prefix"_s, u"site"_s}});
        QMetaObject::invokeMethod(dst, "edited");
        QTRY_VERIFY_WITH_TIMEOUT(waitFor(win, u"dstInfo"_s)->property("text").toString().contains(u"Versioning enabled"_s), 5000);
        QCOMPARE(waitFor(win, u"dstBucket"_s)->property("currentText").toString(), bucket);

        const QString dirName = QFileInfo(site.path()).fileName();
        QCOMPARE(waitFor(win, u"jobName"_s)->property("text").toString(), dirName + u" → "_s + bucket);
        QObject *warning = waitFor(win, u"modeWarning"_s);
        QVERIFY2(warning->property("text").toString().contains(u"can be restored"_s), qPrintable(warning->property("text").toString()));
        QMetaObject::invokeMethod(waitFor(win, u"mode-copy"_s), "clicked");
        QCOMPARE(dialog->property("mode").toString(), u"copy"_s);
        QCOMPARE(dialog->property("warning").toString(), QString());
        QMetaObject::invokeMethod(waitFor(win, u"mode-sync"_s), "clicked");

        // The dialog keeps its size: modes, folder ↔ bucket, overlapping buckets.
        auto size = [dialog] { return QSizeF(dialog->property("width").toReal(), dialog->property("height").toReal()); };
        QTest::qWait(300); // open animation
        const QSizeF before = size();
        const QVariant srcValue = src->property("value");
        for (const char *m : {"mode-copy", "mode-move", "mode-sync"}) {
            QMetaObject::invokeMethod(waitFor(win, QString::fromLatin1(m)), "clicked");
            QTest::qWait(50);
            QCOMPARE(size(), before);
        }
        src->setProperty("value", QVariantMap{{u"type"_s, u"connection"_s}, {u"connectionId"_s, conn}, {u"bucket"_s, bucket}, {u"prefix"_s, u""_s}});
        QTest::qWait(400); // bucket.info refresh
        QCOMPARE(size(), before);
        QVERIFY(!dialog->property("problem").toString().isEmpty()); // same bucket, nested prefixes
        QVERIFY(!dialog->property("canSave").toBool());
        src->setProperty("value", srcValue);
        QTest::qWait(400);
        QCOMPARE(size(), before);
        QCOMPARE(dialog->property("problem").toString(), QString());

        // swap twice: the auto name follows
        QMetaObject::invokeMethod(waitFor(win, u"swapEndpoints"_s), "clicked");
        QCOMPARE(waitFor(win, u"jobName"_s)->property("text").toString(), bucket + u" → "_s + dirName);
        QMetaObject::invokeMethod(waitFor(win, u"swapEndpoints"_s), "clicked");
        screenshot(win, u"sync-new-job"_s);

        QVERIFY(dialog->property("canSave").toBool());
        QMetaObject::invokeMethod(dialog, "save");
        QTRY_VERIFY_WITH_TIMEOUT(!empty->property("visible").toBool(), 5000);
        QObject *add = waitFor(win, u"planAdd"_s);
        QTRY_VERIFY_WITH_TIMEOUT(add->property("visible").toBool(), 10000); // automatic dry run
        QVERIFY2(add->property("text").toString().contains(u"+2"_s), qPrintable(add->property("text").toString()));
        screenshot(win, u"sync-after-create"_s);
        for (const QJsonValue &j : TestEnv::call(m_backend, u"job.list"_s, {}).toObject().value(u"items"_s).toArray()) {
            TestEnv::call(m_backend, u"job.delete"_s, {{u"id"_s, j.toObject().value(u"id"_s).toString()}});
        }
    }

    // Filters go to the backend as typed; its problems show in the section.
    void jobDialogFilters()
    {
        for (const QJsonValue &j : TestEnv::call(m_backend, u"job.list"_s, {}).toObject().value(u"items"_s).toArray()) {
            TestEnv::call(m_backend, u"job.delete"_s, {{u"id"_s, j.toObject().value(u"id"_s).toString()}});
        }
        const QString conn = TestEnv::createConnection(m_backend);
        const QString bucket = TestEnv::versionedFixture(m_backend, conn, {});
        QVERIFY(!bucket.isEmpty());
        // The connection goes too: the sidebar only creates the delegates it
        // shows, and later tests look for theirs there.
        auto cleanup = qScopeGuard([&] {
            TestEnv::dropBucket(m_backend, conn, bucket);
            TestEnv::call(m_backend, u"connection.delete"_s, {{u"id"_s, conn}});
        });
        QTemporaryDir site;
        for (const char *f : {"a.jpg", "b.tmp", "c.txt"}) {
            QFile file(site.filePath(QString::fromLatin1(f)));
            QVERIFY(file.open(QIODevice::WriteOnly));
            file.write("12345");
        }

        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QObject *win = engine.rootObjects().first();
        QMetaObject::invokeMethod(win, "showSync", Q_ARG(QVariant, QVariant()));
        QObject *empty = waitFor(win, u"syncEmpty"_s);
        QTRY_VERIFY_WITH_TIMEOUT(empty->property("visible").toBool(), 5000);
        QMetaObject::invokeMethod(waitFor(win, u"emptyCreate"_s), "clicked");
        QObject *dialog = waitFor(win, u"jobDialog"_s);
        QTRY_VERIFY(dialog->property("opened").toBool());
        QObject *src = waitFor(win, u"src"_s);
        QObject *dst = waitFor(win, u"dst"_s);
        src->setProperty("value", QVariantMap{{u"type"_s, u"local"_s}, {u"path"_s, site.path()}});
        QMetaObject::invokeMethod(src, "edited");
        dst->setProperty("value", QVariantMap{{u"type"_s, u"connection"_s}, {u"connectionId"_s, conn}, {u"bucket"_s, bucket}, {u"prefix"_s, u"f"_s}});
        QMetaObject::invokeMethod(dst, "edited");
        QTRY_VERIFY_WITH_TIMEOUT(dialog->property("canSave").toBool(), 5000);
        QObject *srcStat = waitFor(win, u"srcStat"_s);
        QTRY_VERIFY_WITH_TIMEOUT(srcStat->property("text").toString().contains(u"3 files"_s), 5000);

        QObject *summary = waitFor(win, u"filtersSummary"_s);
        QCOMPARE(summary->property("text").toString(), u"all files"_s);
        QMetaObject::invokeMethod(waitFor(win, u"filtersToggle"_s), "clicked");
        QVERIFY(dialog->property("filtersOpen").toBool());

        QObject *include = waitFor(win, u"filterInclude"_s);
        include->setProperty("text", u"photos/"_s);
        QTRY_COMPARE_WITH_TIMEOUT(dialog->property("problemField").toString(), u"filters.include"_s, 5000);
        QVERIFY(waitFor(win, u"filtersProblem"_s)->property("visible").toBool());
        QVERIFY(!dialog->property("canSave").toBool());

        include->setProperty("text", u"*.jpg\n*.txt\n"_s);
        waitFor(win, u"filterExclude"_s)->setProperty("text", u"*.tmp"_s);
        QTRY_VERIFY_WITH_TIMEOUT(dialog->property("canSave").toBool(), 5000);
        QVERIFY(!waitFor(win, u"filtersProblem"_s)->property("visible").toBool());
        const QString text = summary->property("text").toString();
        QVERIFY2(text.contains(u"1 exclusion"_s) && text.contains(u"only 2 patterns"_s), qPrintable(text));
        // The folder counts only the files the filters select (a.jpg, c.txt).
        QTRY_VERIFY_WITH_TIMEOUT(srcStat->property("text").toString().contains(u"2 files"_s), 5000);
        QVERIFY2(srcStat->property("text").toString().contains(u"after filters"_s), qPrintable(srcStat->property("text").toString()));
        screenshot(win, u"sync-job-filters"_s);

        QMetaObject::invokeMethod(dialog, "save");
        QTRY_VERIFY_WITH_TIMEOUT(!empty->property("visible").toBool(), 5000);
        const QJsonArray jobs = TestEnv::call(m_backend, u"job.list"_s, {}).toObject().value(u"items"_s).toArray();
        QCOMPARE(jobs.size(), 1);
        const QJsonObject filters = jobs.first().toObject().value(u"filters"_s).toObject();
        QCOMPARE(filters.value(u"include"_s).toArray(), (QJsonArray{u"*.jpg"_s, u"*.txt"_s}));
        QCOMPARE(filters.value(u"exclude"_s).toArray(), QJsonArray{u"*.tmp"_s});
        QObject *add = waitFor(win, u"planAdd"_s);
        QTRY_VERIFY_WITH_TIMEOUT(add->property("visible").toBool(), 10000); // automatic dry run
        QVERIFY2(add->property("text").toString().contains(u"+2"_s), qPrintable(add->property("text").toString()));
        QTRY_VERIFY(waitFor(win, u"jobFiltersLine"_s)->property("visible").toBool());
        for (const QJsonValue &j : TestEnv::call(m_backend, u"job.list"_s, {}).toObject().value(u"items"_s).toArray()) {
            TestEnv::call(m_backend, u"job.delete"_s, {{u"id"_s, j.toObject().value(u"id"_s).toString()}});
        }
    }

    // A local folder is judged by job.validate only: a destination folder that
    // does not exist yet is accepted (the job creates it), a file is not; the
    // option ranges and defaults come from job.defaults.
    void jobDialogLocalDestination()
    {
        for (const QJsonValue &j : TestEnv::call(m_backend, u"job.list"_s, {}).toObject().value(u"items"_s).toArray()) {
            TestEnv::call(m_backend, u"job.delete"_s, {{u"id"_s, j.toObject().value(u"id"_s).toString()}});
        }
        const QString conn = TestEnv::createConnection(m_backend);
        const QString bucket = TestEnv::versionedFixture(m_backend, conn, {});
        QVERIFY(!bucket.isEmpty());
        auto cleanup = qScopeGuard([&] {
            TestEnv::dropBucket(m_backend, conn, bucket);
            TestEnv::call(m_backend, u"connection.delete"_s, {{u"id"_s, conn}});
        });
        QTemporaryDir parent;
        const QString missing = parent.filePath(u"new/folder"_s);
        QFile file(parent.filePath(u"a-file"_s));
        QVERIFY(file.open(QIODevice::WriteOnly));
        file.close();

        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QObject *win = engine.rootObjects().first();
        QMetaObject::invokeMethod(win, "showSync", Q_ARG(QVariant, QVariant()));
        QObject *empty = waitFor(win, u"syncEmpty"_s);
        QTRY_VERIFY_WITH_TIMEOUT(empty->property("visible").toBool(), 5000);
        QMetaObject::invokeMethod(waitFor(win, u"emptyCreate"_s), "clicked");
        QObject *dialog = waitFor(win, u"jobDialog"_s);
        QTRY_VERIFY(dialog->property("opened").toBool());

        const QJsonObject defaults = TestEnv::call(m_backend, u"job.defaults"_s, {}).toObject();
        const QJsonObject transfersLimit = defaults.value(u"limits"_s).toObject().value(u"transfers"_s).toObject();
        QObject *transfers = waitFor(win, u"transfers"_s);
        QTRY_COMPARE(transfers->property("to").toInt(), transfersLimit.value(u"max"_s).toInt());
        QCOMPARE(transfers->property("from").toInt(), transfersLimit.value(u"min"_s).toInt());
        QCOMPARE(transfers->property("value").toInt(), defaults.value(u"options"_s).toObject().value(u"transfers"_s).toInt());
        QCOMPARE(waitFor(win, u"retries"_s)->property("value").toInt(),
                 defaults.value(u"options"_s).toObject().value(u"retries"_s).toInt());
        QCOMPARE(dialog->property("mode").toString(), defaults.value(u"mode"_s).toString());

        QObject *src = waitFor(win, u"src"_s);
        QObject *dst = waitFor(win, u"dst"_s);
        src->setProperty("value", QVariantMap{{u"type"_s, u"connection"_s}, {u"connectionId"_s, conn}, {u"bucket"_s, bucket}, {u"prefix"_s, QString()}});
        QMetaObject::invokeMethod(src, "edited");
        dst->setProperty("value", QVariantMap{{u"type"_s, u"local"_s}, {u"path"_s, missing}});
        QMetaObject::invokeMethod(dst, "edited");
        QTRY_VERIFY_WITH_TIMEOUT(dialog->property("validated").toBool(), 5000);
        QCOMPARE(dialog->property("problemCode").toString(), QString());
        QVERIFY(dialog->property("canSave").toBool());
        QTRY_VERIFY_WITH_TIMEOUT(waitFor(win, u"dstStat"_s)->property("text").toString().contains(u"does not exist yet"_s), 5000);

        dst->setProperty("value", QVariantMap{{u"type"_s, u"local"_s}, {u"path"_s, file.fileName()}});
        QMetaObject::invokeMethod(dst, "edited");
        QTRY_COMPARE_WITH_TIMEOUT(dialog->property("problemCode").toString(), u"jobPathNotDirectory"_s, 5000);
        QCOMPARE(dialog->property("problemField").toString(), u"dest"_s);
        QVERIFY(!dialog->property("canSave").toBool());
        QVERIFY(!dialog->property("problem").toString().isEmpty());
    }

    // A saved job whose destination bucket is being emptied stays editable:
    // job.validate warns of the emptying instead of blocking the save, and
    // the dialog shows that warning whole.
    void jobDialogEmptyingDestination()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        const QString bucket = TestEnv::versionedFixture(m_backend, conn, {});
        QVERIFY(!bucket.isEmpty());
        QTemporaryDir local;
        const QJsonObject ref{{u"connectionId"_s, conn}, {u"bucket"_s, bucket}};
        RpcError err;
        const QJsonObject job = TestEnv::call(m_backend, u"job.create"_s,
                                              {{u"name"_s, u"up"_s},
                                               {u"mode"_s, u"copy"_s},
                                               {u"source"_s, QJsonObject{{u"type"_s, u"local"_s}, {u"path"_s, local.path()}}},
                                               {u"dest"_s, QJsonObject{{u"type"_s, u"connection"_s}, {u"connectionId"_s, conn}, {u"bucket"_s, bucket}}}},
                                              &err)
                                    .toObject();
        QVERIFY2(!err.isError(), qPrintable(err.message));
        auto cleanup = qScopeGuard([&] {
            TestEnv::call(m_backend, u"job.delete"_s, {{u"id"_s, job.value(u"id"_s).toString()}});
            TestEnv::call(m_backend, u"bucket.cancelEmpty"_s, ref);
            TestEnv::dropBucket(m_backend, conn, bucket);
            TestEnv::call(m_backend, u"connection.delete"_s, {{u"id"_s, conn}});
        });
        TestEnv::call(m_backend, u"bucket.scheduleEmpty"_s, ref, &err);
        QVERIFY2(!err.isError(), qPrintable(err.message));

        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QObject *win = engine.rootObjects().first();
        QMetaObject::invokeMethod(win, "showSync", Q_ARG(QVariant, QVariant()));
        QObject *dialog = waitFor(win, u"jobDialog"_s);
        QVERIFY(dialog);
        QMetaObject::invokeMethod(dialog, "edit", Q_ARG(QVariant, job.toVariantMap()), Q_ARG(QVariant, QVariant()));
        QTRY_VERIFY(dialog->property("opened").toBool());
        QTRY_COMPARE_WITH_TIMEOUT(dialog->property("backendWarningCode").toString(), u"bucketEmptying"_s, 5000);
        QCOMPARE(dialog->property("problemCode").toString(), QString());
        QVERIFY(dialog->property("canSave").toBool());
        QObject *line = waitFor(win, u"modeWarning"_s);
        QVERIFY2(line->property("text").toString().contains(u"Stop the emptying first"_s), qPrintable(line->property("text").toString()));
        QVERIFY(!line->property("truncated").toBool());

        QObject *dst = waitFor(win, u"dst"_s);
        QVariantMap moved = dst->property("value").toMap();
        moved[u"prefix"_s] = u"elsewhere/"_s;
        dst->setProperty("value", moved);
        QMetaObject::invokeMethod(dst, "edited");
        QTRY_COMPARE_WITH_TIMEOUT(dialog->property("problemCode").toString(), u"bucketEmptying"_s, 5000);
        QVERIFY(!dialog->property("canSave").toBool());
    }

    // The job dialog shows which key reads and which writes: a bucket with a
    // default write key gets it pre-selected, and "no key" is refused there.
    void jobDialogShowsKeys()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        const QString bucket = TestEnv::versionedFixture(m_backend, conn, {});
        QVERIFY(!bucket.isEmpty());
        const QString keyId = TestEnv::call(m_backend, u"key.import"_s, {
            {u"name"_s, u"Archive"_s}, {u"key"_s, QString::fromLatin1(QByteArray(32, 'k').toBase64())},
        }).toObject().value(u"id"_s).toString();
        QVERIFY(!keyId.isEmpty());
        TestEnv::call(m_backend, u"key.setDefault"_s, {
            {u"connectionId"_s, conn}, {u"bucket"_s, bucket}, {u"keyId"_s, keyId},
        });
        auto cleanup = qScopeGuard([&] {
            TestEnv::call(m_backend, u"key.clearDefault"_s, {{u"connectionId"_s, conn}, {u"bucket"_s, bucket}});
            TestEnv::call(m_backend, u"key.delete"_s, {{u"id"_s, keyId}});
            TestEnv::dropBucket(m_backend, conn, bucket);
        });
        QTemporaryDir site;

        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QObject *win = engine.rootObjects().first();
        QMetaObject::invokeMethod(win, "showSync", Q_ARG(QVariant, QVariant()));
        QObject *dialog = waitFor(win, u"jobDialog"_s);
        QMetaObject::invokeMethod(dialog, "create", Q_ARG(QVariant, QVariant()));
        QTRY_VERIFY(dialog->property("opened").toBool());
        QObject *src = waitFor(win, u"src"_s);
        QObject *dst = waitFor(win, u"dst"_s);
        src->setProperty("value", QVariantMap{{u"type"_s, u"local"_s}, {u"path"_s, site.path()}});
        const QVariantMap dstValue{{u"type"_s, u"connection"_s}, {u"connectionId"_s, conn}, {u"bucket"_s, bucket}, {u"prefix"_s, u""_s}};
        dst->setProperty("value", dstValue);

        // The S3 profile has no customer keys in jobs: no key is picked or
        // described, and the backend says why the bucket cannot be written.
        QObject *summary = waitFor(win, u"keySummary"_s);
        QTRY_VERIFY_WITH_TIMEOUT(dialog->property("problem").toString().contains(u"redirect"_s), 5000);
        QCOMPARE(dst->property("keyId").toString(), QString());
        QVERIFY(!dst->property("keysAvailable").toBool());
        QVERIFY(!summary->property("visible").toBool());
        QVERIFY(!waitFor(win, u"dstKey"_s)->property("visible").toBool());
        QVERIFY(!waitFor(win, u"dstKeyInfo"_s)->property("visible").toBool());
        screenshot(win, u"sync-job-no-keys"_s);

        // A profile with keys in jobs (primed: no S3 provider has them) shows
        // the picker with the bucket's default key and what it means.
        QVariantMap keyed = profile(conn, bucket);
        setFeature(keyed, u"sseC"_s, u"supported"_s);
        setFeature(keyed, u"syncKeys"_s, u"supported"_s);
        prime(engine, conn, bucket, keyed);
        dst->setProperty("value", QVariantMap{});
        dst->setProperty("value", dstValue);
        QTRY_COMPARE_WITH_TIMEOUT(dst->property("keyId").toString(), keyId, 5000);
        QTRY_VERIFY(summary->property("visible").toBool());
        const QString write = waitFor(win, u"keyWriteLine"_s)->property("text").toString();
        QVERIFY2(write.contains(u"Archive"_s), qPrintable(write));
        const QString outcome = waitFor(win, u"keyOutcome"_s)->property("text").toString();
        QVERIFY2(outcome.contains(u"only with the key"_s), qPrintable(outcome));
        QVERIFY2(waitFor(win, u"dstKeyInfo"_s)->property("text").toString().contains(u"Archive"_s),
                 qPrintable(waitFor(win, u"dstKeyInfo"_s)->property("text").toString()));
        QTRY_VERIFY_WITH_TIMEOUT(dialog->property("canSave").toBool(), 5000);
        screenshot(win, u"sync-job-keys"_s);

        // "No key" on a bucket that encrypts by default: the backend refuses it
        // (on S3 because jobs cannot use the key it needs).
        const QVariantMap noKey{{u"keyId"_s, u""_s}};
        QMetaObject::invokeMethod(dst, "update", Q_ARG(QVariant, noKey));
        QTRY_VERIFY_WITH_TIMEOUT(dialog->property("problem").toString().contains(u"redirect"_s), 5000);
        QVERIFY(!dialog->property("canSave").toBool());
        QMetaObject::invokeMethod(dialog, "close");
    }

    // A long dry run scrolls inside its card; the run buttons stay in the window.
    void dryRunListScrolls()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        const QString bucket = TestEnv::versionedFixture(m_backend, conn, {});
        QVERIFY(!bucket.isEmpty());
        auto cleanup = qScopeGuard([&] { TestEnv::dropBucket(m_backend, conn, bucket); });
        QTemporaryDir src;
        for (int i = 0; i < 80; ++i) {
            QFile file(src.filePath(u"file-%1.txt"_s.arg(i, 3, 10, QLatin1Char('0'))));
            QVERIFY(file.open(QIODevice::WriteOnly));
            file.write("x");
        }
        const QString id = TestEnv::call(m_backend, u"job.create"_s, {
            {u"name"_s, u"Many"_s}, {u"mode"_s, u"copy"_s},
            {u"source"_s, QJsonObject{{u"type"_s, u"local"_s}, {u"path"_s, src.path()}}},
            {u"dest"_s, QJsonObject{{u"type"_s, u"connection"_s}, {u"connectionId"_s, conn}, {u"bucket"_s, bucket}, {u"prefix"_s, QString()}}},
        }).toObject().value(u"id"_s).toString();
        QVERIFY(!id.isEmpty());
        auto dropJob = qScopeGuard([&] { TestEnv::call(m_backend, u"job.delete"_s, {{u"id"_s, id}}); });

        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        auto *win = qobject_cast<QQuickWindow *>(engine.rootObjects().first());
        QVERIFY(win);
        win->resize(1000, 600);
        QMetaObject::invokeMethod(win, "showSync", Q_ARG(QVariant, QVariant()));
        QObject *list = waitFor(win, u"jobList"_s);
        QTRY_VERIFY_WITH_TIMEOUT(list->property("count").toInt() >= 1, 5000);
        QObject *syncPage = list;
        while (syncPage && !syncPage->property("currentId").isValid()) {
            syncPage = syncPage->parent();
        }
        syncPage->setProperty("currentId", id);
        QMetaObject::invokeMethod(waitFor(win, u"dryRunButton"_s), "clicked");
        auto *plan = qobject_cast<QQuickItem *>(waitFor(win, u"planList"_s));
        QVERIFY(plan);
        QTRY_COMPARE_WITH_TIMEOUT(plan->property("count").toInt(), 80, 10000);
        QTRY_VERIFY(plan->height() > 0);
        QVERIFY2(plan->property("contentHeight").toReal() > plan->height(), "the list must scroll");
        auto *run = qobject_cast<QQuickItem *>(waitFor(win, u"runButton"_s));
        const QPointF bottom = run->mapToScene(QPointF(0, run->height()));
        QVERIFY2(bottom.y() <= win->height(), qPrintable(u"run button at %1, window %2"_s.arg(bottom.y()).arg(win->height())));
        screenshot(win, u"sync-dry-run-long"_s);
    }

    // Sync page end to end: dry run preview, run, finished state.
    void syncPageFlow()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        const QString bucket = TestEnv::versionedFixture(m_backend, conn, {});
        QVERIFY(!bucket.isEmpty());
        auto cleanup = qScopeGuard([&] { TestEnv::dropBucket(m_backend, conn, bucket); });
        QTemporaryDir src;
        for (const char *f : {"index.html", "app.js"}) {
            QFile file(src.filePath(QString::fromLatin1(f)));
            QVERIFY(file.open(QIODevice::WriteOnly));
            file.write("content");
        }
        const QJsonObject job = TestEnv::call(m_backend, u"job.create"_s, {
            {u"name"_s, u"Site"_s}, {u"mode"_s, u"sync"_s},
            {u"source"_s, QJsonObject{{u"type"_s, u"local"_s}, {u"path"_s, src.path()}}},
            {u"dest"_s, QJsonObject{{u"type"_s, u"connection"_s}, {u"connectionId"_s, conn}, {u"bucket"_s, bucket}, {u"prefix"_s, u"site"_s}}},
        }).toObject();
        const QString id = job.value(u"id"_s).toString();
        QVERIFY(!id.isEmpty());

        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QObject *win = engine.rootObjects().first();
        QMetaObject::invokeMethod(win, "showSync", Q_ARG(QVariant, QVariant()));
        QObject *list = waitFor(win, u"jobList"_s);
        QVERIFY(list);
        QTRY_VERIFY_WITH_TIMEOUT(list->property("count").toInt() >= 1, 5000);
        QObject *syncPage = list;
        while (syncPage && !syncPage->property("currentId").isValid()) {
            syncPage = syncPage->parent();
        }
        QVERIFY(syncPage);
        syncPage->setProperty("currentId", id);

        QObject *runButton = waitFor(win, u"runButton"_s);
        QVERIFY(runButton);
        QVERIFY(!runButton->property("enabled").toBool()); // sync needs a dry run first
        QMetaObject::invokeMethod(waitFor(win, u"dryRunButton"_s), "clicked");
        QObject *add = waitFor(win, u"planAdd"_s);
        QTRY_VERIFY_WITH_TIMEOUT(add->property("visible").toBool(), 10000);
        QVERIFY2(add->property("text").toString().contains(u"+2"_s), qPrintable(add->property("text").toString()));
        QTRY_VERIFY(runButton->property("enabled").toBool());
        screenshot(win, u"sync-dry-run"_s);

        QMetaObject::invokeMethod(runButton, "clicked");
        QTRY_COMPARE_WITH_TIMEOUT(syncPage->property("runState").toString(), u"done"_s, 20000);
        QVERIFY2(waitFor(win, u"runStats"_s)->property("text").toString().contains(u"2 of 2 files"_s),
                 qPrintable(waitFor(win, u"runStats"_s)->property("text").toString()));
        screenshot(win, u"sync-done"_s);
        TestEnv::call(m_backend, u"job.delete"_s, {{u"id"_s, id}});
    }

    // Delete threshold: set in the job dialog; a dry run over it warns, and
    // Start asks for the number of deletions before the sync runs. A dry run
    // of an empty source asks for it under the threshold too.
    void syncDeleteThreshold()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        const QString bucket = TestEnv::versionedFixture(m_backend, conn, {});
        QVERIFY(!bucket.isEmpty());
        auto cleanup = qScopeGuard([&] { TestEnv::dropBucket(m_backend, conn, bucket); });
        QTemporaryDir src;
        const QStringList files{u"a.txt"_s, u"b.txt"_s, u"c.txt"_s, u"keep.txt"_s};
        for (const QString &f : files) {
            QFile file(src.filePath(f));
            QVERIFY(file.open(QIODevice::WriteOnly));
            file.write("content");
        }

        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QObject *win = engine.rootObjects().first();
        const QVariantMap preset{
            {u"name"_s, u"Threshold"_s},
            {u"source"_s, QVariantMap{{u"type"_s, u"local"_s}, {u"path"_s, src.path()}}},
            {u"dest"_s, QVariantMap{{u"type"_s, u"connection"_s}, {u"connectionId"_s, conn}, {u"bucket"_s, bucket}, {u"prefix"_s, u"t/"_s}}},
        };
        QMetaObject::invokeMethod(win, "showSync", Q_ARG(QVariant, QVariant(preset)));
        QObject *dialog = waitFor(win, u"jobDialog"_s);
        QVERIFY(dialog);
        QTRY_VERIFY(dialog->property("opened").toBool());
        QMetaObject::invokeMethod(waitFor(win, u"optionsToggle"_s), "clicked");
        QObject *maxDelete = waitFor(win, u"maxDelete"_s);
        QVERIFY(maxDelete);
        QVERIFY(maxDelete->property("visible").toBool());
        QCOMPARE(maxDelete->property("displayText").toString(), u"No limit"_s);
        maxDelete->setProperty("value", 2);
        QTRY_VERIFY_WITH_TIMEOUT(dialog->property("canSave").toBool(), 5000);
        screenshot(win, u"sync-threshold-option"_s);
        QMetaObject::invokeMethod(dialog, "save");

        QObject *list = waitFor(win, u"jobList"_s);
        QTRY_VERIFY_WITH_TIMEOUT(list->property("count").toInt() >= 1, 5000);
        QObject *syncPage = list;
        while (syncPage && !syncPage->property("currentId").isValid()) {
            syncPage = syncPage->parent();
        }
        QVERIFY(syncPage);
        QTRY_VERIFY(!syncPage->property("currentId").toString().isEmpty());
        const QString id = syncPage->property("currentId").toString();
        auto dropJob = qScopeGuard([&] { TestEnv::call(m_backend, u"job.delete"_s, {{u"id"_s, id}}); });
        const QJsonObject saved = TestEnv::call(m_backend, u"job.get"_s, {{u"id"_s, id}}).toObject();
        QCOMPARE(saved.value(u"options"_s).toObject().value(u"maxDelete"_s).toInt(), 2);

        // the first sync only uploads: no confirmation
        QObject *runButton = waitFor(win, u"runButton"_s);
        QObject *add = waitFor(win, u"planAdd"_s);
        QTRY_VERIFY_WITH_TIMEOUT(add->property("visible").toBool(), 10000); // automatic dry run
        QTRY_VERIFY(runButton->property("enabled").toBool());
        QMetaObject::invokeMethod(runButton, "clicked");
        QTRY_COMPARE_WITH_TIMEOUT(syncPage->property("runState").toString(), u"done"_s, 20000);

        for (const QString &f : {u"a.txt"_s, u"b.txt"_s, u"c.txt"_s}) {
            QVERIFY(QFile::remove(src.filePath(f)));
        }
        QMetaObject::invokeMethod(waitFor(win, u"dryRunButton"_s), "clicked");
        QObject *warning = waitFor(win, u"planConfirmReason"_s);
        QVERIFY(warning);
        QTRY_VERIFY_WITH_TIMEOUT(warning->property("visible").toBool(), 10000);
        QVERIFY2(warning->property("text").toString().contains(u"delete 3 files"_s)
                     && warning->property("text").toString().contains(u"threshold"_s),
                 qPrintable(warning->property("text").toString()));
        screenshot(win, u"sync-threshold-warning"_s);

        // the backend refuses a run without the number, in words the user reads
        const QVariant runParams = QVariantMap{{u"id"_s, id}};
        QMetaObject::invokeMethod(syncPage, "start", Q_ARG(QVariant, runParams));
        QTRY_VERIFY(syncPage->property("error").toString().contains(u"Confirm the number of deletions"_s));

        QTRY_VERIFY(runButton->property("enabled").toBool());
        QMetaObject::invokeMethod(runButton, "clicked");
        QObject *confirm = waitFor(win, u"confirmDeletes"_s);
        QVERIFY(confirm);
        QTRY_VERIFY(confirm->property("opened").toBool());
        QCOMPARE(confirm->property("confirmText").toString(), u"3"_s);
        QObject *field = findByName(confirm, u"confirmField"_s);
        QVERIFY(field);
        for (const QString &wrong : {u"2"_s, u"4"_s, u"three"_s, u"3 "_s}) {
            field->setProperty("text", wrong);
            QVERIFY2(!confirm->property("canConfirm").toBool(), qPrintable(wrong));
        }
        field->setProperty("text", u"3"_s);
        QVERIFY(confirm->property("canConfirm").toBool());
        screenshot(win, u"sync-threshold-confirm"_s);
        QMetaObject::invokeMethod(field, "accepted");
        // the state was "done" before: wait for this run's deletions
        QObject *stats = waitFor(win, u"runStats"_s);
        QTRY_VERIFY2_WITH_TIMEOUT(syncPage->property("runState").toString() == u"done"_s
                                      && stats->property("text").toString().contains(u"3 deleted"_s),
                                  qPrintable(stats->property("text").toString()), 20000);
        QCOMPARE(syncPage->property("error").toString(), QString());

        // an empty source (an unmounted disk looks the same) needs the number
        // even under the threshold
        QVERIFY(QFile::remove(src.filePath(u"keep.txt"_s)));
        QMetaObject::invokeMethod(waitFor(win, u"dryRunButton"_s), "clicked");
        QTRY_VERIFY2_WITH_TIMEOUT(warning->property("visible").toBool()
                                      && warning->property("text").toString().contains(u"unmounted"_s),
                                  qPrintable(warning->property("text").toString()), 10000);
        screenshot(win, u"sync-empty-source-warning"_s);
        QMetaObject::invokeMethod(syncPage, "start", Q_ARG(QVariant, runParams));
        QTRY_VERIFY(syncPage->property("error").toString().contains(u"unmounted"_s));
        QTRY_VERIFY(runButton->property("enabled").toBool());
        QMetaObject::invokeMethod(runButton, "clicked");
        QTRY_VERIFY(confirm->property("opened").toBool());
        QCOMPARE(confirm->property("confirmText").toString(), u"1"_s);
        QVERIFY(confirm->property("message").toString().contains(u"unmounted"_s));
        field->setProperty("text", u"1"_s);
        QMetaObject::invokeMethod(field, "accepted");
        QTRY_VERIFY2_WITH_TIMEOUT(syncPage->property("runState").toString() == u"done"_s
                                      && stats->property("text").toString().contains(u"1 deleted"_s),
                                  qPrintable(stats->property("text").toString()), 20000);
        QCOMPARE(syncPage->property("error").toString(), QString());
    }

    // "Synchronize…" in the browser opens a new job prefilled with the bucket.
    void browserSynchronizePrefills()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QObject *win = engine.rootObjects().first();
        QVariantMap dest{{u"type"_s, u"connection"_s}, {u"connectionId"_s, conn}, {u"bucket"_s, u"seed-plain"_s}, {u"prefix"_s, u"nested/"_s}};
        const QVariant preset = QVariantMap{{u"name"_s, u"prefilled"_s}, {u"dest"_s, dest}};
        QMetaObject::invokeMethod(win, "showSync", Q_ARG(QVariant, preset));
        QObject *name = waitFor(win, u"jobName"_s);
        QVERIFY(name);
        QTRY_COMPARE(name->property("text").toString(), u"prefilled"_s);
        QObject *bucket = waitFor(win, u"dstBucket"_s);
        QVERIFY(bucket);
        QTest::qWait(500); // let the bucket list load: it must not wipe the preset
        QTRY_COMPARE(bucket->property("currentText").toString(), u"seed-plain"_s);
        QCOMPARE(waitFor(win, u"dst"_s)->property("value").toMap().value(u"connectionId"_s).toString(), conn);
        QCOMPARE(waitFor(win, u"dstPrefix"_s)->property("text").toString(), u"nested/"_s);
        screenshot(win, u"job-dialog"_s);
    }

    void lifecycleTagDraft()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        QVERIFY(!conn.isEmpty());
        auto cleanup = qScopeGuard([&] { TestEnv::call(m_backend, u"connection.delete"_s, {{u"id"_s, conn}}); });
        QQmlEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        auto win = load(engine, R"(
            import QtQuick
            import org.kde.kirigami as Kirigami
            import org.octobucket.app
            Kirigami.ApplicationWindow {
                visible: true; width: 800; height: 700
                LifecycleRuleDialog { objectName: "ruleDialog"; limits: ({ maxDays: 36500 }) }
            })");
        QVERIFY(win);
        QObject *dialog = waitFor(win.get(), u"ruleDialog"_s);
        dialog->setProperty("connectionId", conn);
        dialog->setProperty("bucket", u"test"_s);
        const QVariantMap tags{{u"a=b"_s, u"one\ntwo"_s}};
        const QVariantMap rule{{u"id"_s, u"rule"_s}, {u"enabled"_s, true}, {u"expirationDays"_s, 3}, {u"tags"_s, tags}};
        QVERIFY(QMetaObject::invokeMethod(dialog, "edit", Q_ARG(QVariant, 0), Q_ARG(QVariant, rule)));
        auto checked = [&] { return dialog->property("validatedRule").toMap(); };
        QTRY_COMPARE(checked().value(u"tags"_s).toMap(), tags);
        QObject *field = waitFor(win.get(), u"ruleTags"_s);
        field->setProperty("text", u"env:stage"_s);
        QVERIFY(!dialog->property("valid").toBool());
        QTRY_COMPARE(dialog->property("problemCode").toString(), u"ruleInvalidTags"_s);
        QVERIFY(!dialog->property("valid").toBool());
        field->setProperty("text", u"env=stage=one"_s);
        QTRY_COMPARE(checked().value(u"tags"_s).toMap().value(u"env"_s).toString(), u"stage=one"_s);
        dialog->setProperty("connectionId", u"missing"_s);
        QTRY_VERIFY(!dialog->property("checkError").toString().isEmpty());
        QVERIFY(!dialog->property("valid").toBool());
    }

    // Bucket settings: lifecycle save with server warnings, policy validation,
    // Object Lock explanation for a bucket without lock.
    void bucketSettings()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        const QString bucket = TestEnv::versionedFixture(m_backend, conn, {});
        QVERIFY(!bucket.isEmpty());
        auto cleanup = qScopeGuard([&] { TestEnv::dropBucket(m_backend, conn, bucket); });

        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QObject *win = engine.rootObjects().first();
        QMetaObject::invokeMethod(win, "showBucketSettings", Q_ARG(QVariant, conn), Q_ARG(QVariant, bucket), Q_ARG(QVariant, QString()));
        QVERIFY(waitFor(win, u"tab-lifecycle"_s));
        QTRY_VERIFY(waitFor(win, u"tab-multipartUploads"_s)); // RustFS: all four tabs

        // lifecycle: a rule saves, and RustFS keeps every setting the editor has, so no
        // warning is shown
        QObject *lifecycle = waitFor(win, u"lifecycleTab"_s);
        QVERIFY(lifecycle);
        QTRY_VERIFY(!lifecycle->property("loading").toBool());
        const QVariantList rules{QVariantMap{{u"id"_s, u"tmp"_s}, {u"enabled"_s, true}, {u"prefix"_s, u"tmp/"_s},
                                             {u"expirationDays"_s, 3}}};
        QMetaObject::invokeMethod(lifecycle, "setRules", Q_ARG(QVariant, rules));
        QObject *saveLifecycle = waitFor(win, u"saveLifecycle"_s);
        QVERIFY(saveLifecycle->property("enabled").toBool());
        QMetaObject::invokeMethod(saveLifecycle, "clicked");
        QTRY_VERIFY_WITH_TIMEOUT(TestEnv::call(m_backend, u"bucket.getLifecycle"_s, {{u"connectionId"_s, conn}, {u"bucket"_s, bucket}})
                                     .toObject().value(u"rules"_s).toArray().size() == 1, 5000);
        const QJsonArray saved = TestEnv::call(m_backend, u"bucket.getLifecycle"_s, {{u"connectionId"_s, conn}, {u"bucket"_s, bucket}})
                                     .toObject().value(u"rules"_s).toArray();
        QCOMPARE(saved.at(0).toObject().value(u"expirationDays"_s).toInt(), 3);
        QTRY_VERIFY(!lifecycle->property("dirty").toBool());
        QCOMPARE(lifecycle->property("error").toString(), QString());
        QVERIFY(!waitFor(win, u"lifecycleWarnings"_s)->property("visible").toBool());
        screenshot(win, u"bucket-settings-lifecycle"_s);

        // the rule editor: the backend checks the rule; RustFS can abort uploads by rule
        QMetaObject::invokeMethod(waitFor(win, u"addRule"_s), "clicked");
        QObject *ruleDialog = waitFor(win, u"ruleDialog"_s);
        QTRY_VERIFY(ruleDialog->property("opened").toBool());
        QVERIFY(waitFor(win, u"ruleAbort"_s)->property("visible").toBool());
        QCOMPARE(waitFor(win, u"ruleExpiration"_s)->property("to").toInt(), 36500);
        waitFor(win, u"ruleId"_s)->setProperty("text", u"both"_s);
        waitFor(win, u"ruleExpiration"_s)->setProperty("value", 2);
        waitFor(win, u"ruleMarkers"_s)->setProperty("checked", true);
        QTRY_COMPARE_WITH_TIMEOUT(ruleDialog->property("problemCode").toString(), u"ruleExpirationWithMarkers"_s, 3000);
        QVERIFY(waitFor(win, u"ruleProblem"_s)->property("visible").toBool());
        QVERIFY(!ruleDialog->property("valid").toBool());
        screenshot(win, u"bucket-settings-rule-dialog"_s);
        waitFor(win, u"ruleMarkers"_s)->setProperty("checked", false);
        QTRY_VERIFY_WITH_TIMEOUT(ruleDialog->property("valid").toBool(), 3000);
        QMetaObject::invokeMethod(ruleDialog, "close");

        // a rule with settings the editor does not show is marked
        const QVariantList sized{QVariantMap{{u"id"_s, u"sized"_s}, {u"enabled"_s, true}, {u"prefix"_s, u"logs/"_s},
                                             {u"expirationDays"_s, 1}, {u"extra"_s, QVariantList{u"objectSize"_s}}}};
        QMetaObject::invokeMethod(lifecycle, "setRules", Q_ARG(QVariant, sized));
        QTRY_VERIFY(waitFor(win, u"ruleExtra"_s) && waitFor(win, u"ruleExtra"_s)->property("visible").toBool());
        lifecycle->setProperty("dirty", false);
        lifecycle->setProperty("emptySince", u"2026-11-20T10:00:00Z"_s);
        lifecycle->setProperty("emptyExpected", u"2026-11-23T10:00:00Z"_s);
        QTRY_VERIFY(waitFor(win, u"emptyingBanner"_s)->property("visible").toBool());
        screenshot(win, u"bucket-settings-lifecycle-emptying"_s);

        // policy: invalid JSON blocks saving; a valid one is stored
        QMetaObject::invokeMethod(waitFor(win, u"tab-policies"_s), "clicked");
        QObject *editor = waitFor(win, u"policyEditor"_s);
        QObject *savePolicy = waitFor(win, u"savePolicy"_s);
        // the templates come from the backend with the bucket's ARN (the partition depends on
        // the provider), and the server accepts them; RustFS applies changes at once
        QObject *policyTab = waitFor(win, u"policyTab"_s);
        const QString arn = u"arn:aws:s3:::"_s + bucket;
        QTRY_COMPARE(policyTab->property("templates").toList().size(), 3);
        // the SSE-C template is offered only where a policy can tell uploads with a key
        // apart; RustFS evaluates that condition
        QStringList templateIds;
        for (const QVariant &t : policyTab->property("templates").toList())
            templateIds << t.toMap().value(u"id"_s).toString();
        QVERIFY(templateIds.contains(u"requireSseC"_s));
        QMetaObject::invokeMethod(policyTab, "template", Q_ARG(QVariant, u"denyHttp"_s));
        QVERIFY(editor->property("text").toString().contains(u"aws:SecureTransport"_s));
        QVERIFY(editor->property("text").toString().contains(arn + u"/*"_s));
        QTRY_VERIFY_WITH_TIMEOUT(savePolicy->property("enabled").toBool(), 3000);
        // denying everyone may lock the user out: saved only after typing the bucket name
        QMetaObject::invokeMethod(savePolicy, "clicked");
        QObject *riskConfirm = waitFor(win, u"policyRiskConfirm"_s);
        QTRY_VERIFY(riskConfirm->property("opened").toBool());
        QCOMPARE(riskConfirm->property("confirmText").toString(), bucket);
        waitFor(riskConfirm, u"confirmField"_s)->setProperty("text", bucket);
        QMetaObject::invokeMethod(riskConfirm->property("primaryAction").value<QObject *>(), "trigger");
        QTRY_VERIFY_WITH_TIMEOUT(TestEnv::call(m_backend, u"bucket.getPolicy"_s, {{u"connectionId"_s, conn}, {u"bucket"_s, bucket}})
                                     .toObject().value(u"policy"_s).toString().contains(u"DenyInsecureTransport"_s), 5000);
        QVERIFY(!waitFor(win, u"policyChangePending"_s)->property("visible").toBool());
        // the backend judges the document: broken JSON names the line, and an empty
        // statement list (valid JSON, refused on saving) blocks saving as well
        editor->setProperty("text", u"{\n \"Statement\": [ oops ] }"_s);
        QVERIFY(!savePolicy->property("enabled").toBool());
        QTRY_COMPARE_WITH_TIMEOUT(policyTab->property("problemCode").toString(), u"policyJsonSyntax"_s, 3000);
        QCOMPARE(policyTab->property("problemParams").toMap().value(u"line"_s).toInt(), 2);
        QVERIFY(waitFor(win, u"policyProblem"_s)->property("visible").toBool());
        editor->setProperty("text", u"{\"Statement\": []}"_s);
        QTRY_COMPARE_WITH_TIMEOUT(policyTab->property("problemCode").toString(), u"policyStatementEmpty"_s, 3000);
        QVERIFY(!savePolicy->property("enabled").toBool());
        // (no slash-star inside a literal: moc would take it for a comment)
        const QString resource = u"arn:aws:s3:::"_s + bucket + u"/public/"_s + u'*';
        const QString policy = QString::fromUtf8(R"({"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":["*"]},"Action":["s3:GetObject"],"Resource":["%1"]}]})").arg(resource);
        editor->setProperty("text", policy);
        QTRY_VERIFY(savePolicy->property("enabled").toBool());
        // a provider that takes a while to apply a change (Hetzner) says so after saving
        policyTab->setProperty("delaySeconds", 30);
        QMetaObject::invokeMethod(savePolicy, "clicked");
        QTRY_VERIFY(riskConfirm->property("opened").toBool());
        QCOMPARE(riskConfirm->property("confirmText").toString(), QString()); // public access: a plain confirm
        QMetaObject::invokeMethod(riskConfirm->property("primaryAction").value<QObject *>(), "trigger");
        QTRY_VERIFY_WITH_TIMEOUT(TestEnv::call(m_backend, u"bucket.getPolicy"_s, {{u"connectionId"_s, conn}, {u"bucket"_s, bucket}})
                                     .toObject().value(u"policy"_s).toString().contains(u"public/"_s), 5000);
        QTRY_VERIFY(waitFor(win, u"policyChangePending"_s)->property("visible").toBool());
        screenshot(win, u"bucket-settings-policy-pending"_s);

        // Object Lock tab explains that the bucket has no lock
        QMetaObject::invokeMethod(waitFor(win, u"tab-objectLock"_s), "clicked");
        QTRY_VERIFY_WITH_TIMEOUT(waitFor(win, u"lockDisabled"_s)->property("visible").toBool(), 5000);
        screenshot(win, u"bucket-settings-lock-disabled"_s);

        // Unfinished uploads: nothing is left over
        QMetaObject::invokeMethod(waitFor(win, u"tab-multipartUploads"_s), "clicked");
        QTRY_VERIFY(waitFor(win, u"uploadList"_s));
        QTest::qWait(500);
        screenshot(win, u"bucket-settings-uploads-empty"_s);
    }

    // A policy that locks everyone out or opens the bucket to everyone shows what it does
    // before saving and is saved only after the confirmation; cancelling saves nothing,
    // and a policy without such statements saves at once.
    void policyRiskConfirmation()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        const QString bucket = TestEnv::versionedFixture(m_backend, conn, {});
        QVERIFY(!bucket.isEmpty());
        auto cleanup = qScopeGuard([&] { TestEnv::dropBucket(m_backend, conn, bucket); });
        QQmlEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        auto win = load(engine, QString::fromUtf8(R"(
            import QtQuick
            import org.kde.kirigami as Kirigami
            import org.octobucket.app
            Kirigami.ApplicationWindow {
                visible: true; width: 1000; height: 800
                PolicyTab { objectName: "policyTab"; anchors.fill: parent; connectionId: "%1"; bucket: "%2" }
            })").arg(conn, bucket).toUtf8());
        QVERIFY(win);
        QObject *tab = waitFor(win.get(), u"policyTab"_s);
        QTRY_VERIFY_WITH_TIMEOUT(tab->property("loaded").toBool(), 5000);
        QObject *editor = waitFor(win.get(), u"policyEditor"_s);
        QObject *save = waitFor(win.get(), u"savePolicy"_s);
        QObject *banner = waitFor(win.get(), u"policyRisks"_s);
        QObject *confirm = waitFor(win.get(), u"policyRiskConfirm"_s);
        const QJsonObject ref{{u"connectionId"_s, conn}, {u"bucket"_s, bucket}};
        auto stored = [&] { return TestEnv::call(m_backend, u"bucket.getPolicy"_s, ref).toObject().value(u"policy"_s).toString(); };

        const QString arn = u"arn:aws:s3:::"_s + bucket;
        editor->setProperty("text", QString::fromUtf8(R"({"Version":"2012-10-17","Statement":[{"Sid":"NoOne","Effect":"Deny","Principal":"*","Action":"s3:*","Resource":["%1"]}]})").arg(arn));
        QTRY_VERIFY_WITH_TIMEOUT(save->property("enabled").toBool(), 3000);
        QCOMPARE(tab->property("risks").toList().size(), 1);
        QCOMPARE(tab->property("risks").toList().at(0).toMap().value(u"code"_s).toString(), u"policyLockout"_s);
        QVERIFY(banner->property("visible").toBool());
        QVERIFY(banner->property("text").toString().contains(u"NoOne"_s));
        screenshot(win.get(), u"bucket-settings-policy-risks"_s);
        QMetaObject::invokeMethod(save, "clicked");
        QTRY_VERIFY(confirm->property("opened").toBool());
        QVERIFY(confirm->property("message").toString().contains(u"NoOne"_s));
        QVERIFY(!confirm->property("canConfirm").toBool());
        screenshot(win.get(), u"bucket-settings-policy-lockout-confirm"_s);
        QMetaObject::invokeMethod(confirm, "close");
        QTRY_VERIFY(!confirm->property("opened").toBool());
        QTest::qWait(200);
        QCOMPARE(stored(), QString());

        // the plain text without risks saves without a dialog
        editor->setProperty("text", QString::fromUtf8(R"({"Version":"2012-10-17","Statement":[{"Sid":"NoTagReads","Effect":"Deny","Principal":"*","Action":"s3:GetObjectTagging","Resource":["%1/x"]}]})").arg(arn));
        QTRY_VERIFY_WITH_TIMEOUT(save->property("enabled").toBool(), 3000);
        QCOMPARE(tab->property("risks").toList().size(), 0);
        QVERIFY(!banner->property("visible").toBool());
        QMetaObject::invokeMethod(save, "clicked");
        QVERIFY(!confirm->property("opened").toBool());
        QTRY_VERIFY_WITH_TIMEOUT(stored().contains(u"NoTagReads"_s), 5000);
    }

    // Quitting: with nothing running the application quits at once; with operations running
    // the guard lists them and what quitting does, "Keep Running" is the default, and
    // "Quit Anyway" waits in a visible stopping state until the backend has exited.
    void quitConfirmation()
    {
        QQmlEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        auto win = load(engine, R"(
            import QtQuick
            import org.kde.kirigami as Kirigami
            import org.octobucket.app
            Kirigami.ApplicationWindow {
                width: 900; height: 700; visible: true
                property int quits: 0
                QuitGuard { objectName: "guard"; onQuitReady: quits++ }
            })");
        QVERIFY(win);
        QObject *guard = waitFor(win.get(), u"guard"_s);
        QVERIFY(guard);
        QTRY_VERIFY(m_backend.isReady());

        // nothing runs: no question
        QMetaObject::invokeMethod(guard, "request");
        QTRY_COMPARE(win->property("quits").toInt(), 1);
        QVERIFY(!guard->property("opened").toBool());

        // what app.activity reports is listed with the consequences
        const QVariantMap activity{{u"active"_s, true}, {u"uploads"_s, 2}, {u"downloads"_s, 0}, {u"copies"_s, 0},
                                   {u"moves"_s, 1}, {u"scans"_s, 0}, {u"queued"_s, 1}, {u"deletions"_s, 1}, {u"restores"_s, 3},
                                   {u"jobs"_s, QVariantList{QVariantMap{{u"name"_s, u"nightly"_s}}}}};
        guard->setProperty("activity", activity);
        QMetaObject::invokeMethod(guard, "open");
        QTRY_VERIFY(guard->property("opened").toBool());
        const QString listed = waitFor(win.get(), u"quitActivity"_s)->property("text").toString();
        QVERIFY2(listed.contains(u"2 uploads"_s) && listed.contains(u"1 move"_s) && listed.contains(u"nightly"_s), qPrintable(listed));
        QVERIFY2(listed.contains(u"1 deletion"_s) && listed.contains(u"3 restores"_s), qPrintable(listed));
        const QString consequences = waitFor(win.get(), u"quitConsequences"_s)->property("text").toString();
        QVERIFY2(consequences.contains(u"beginning"_s) && consequences.contains(u"both places"_s), qPrintable(consequences));
        QVERIFY2(consequences.contains(u"stops part-way"_s), qPrintable(consequences));
        QObject *keep = waitFor(guard, u"dialogCancel"_s);
        QCOMPARE(keep->property("text").toString(), u"Keep Running"_s);
        QTRY_VERIFY(keep->property("activeFocus").toBool());
        screenshot(win.get(), u"quit-confirm"_s);
        QMetaObject::invokeMethod(keep, "clicked");
        QTRY_VERIFY(!guard->property("opened").toBool());
        QCOMPARE(win->property("quits").toInt(), 1);
        QCOMPARE(m_backend.stateName(), u"ready"_s);

        // quitting anyway: stopping until the backend has exited, then the guard lets go
        QMetaObject::invokeMethod(guard, "open");
        QTRY_VERIFY(guard->property("opened").toBool());
        QMetaObject::invokeMethod(guard->property("primaryAction").value<QObject *>(), "trigger");
        QVERIFY(guard->property("stopping").toBool());
        QVERIFY(guard->property("title").toString().startsWith(u"Stopping"_s));
        QTRY_COMPARE_WITH_TIMEOUT(m_backend.stateName(), u"stopped"_s, 10000);
        QTRY_COMPARE(win->property("quits").toInt(), 2);

        // later tests need the backend again
        m_backend.start();
        QTRY_VERIFY_WITH_TIMEOUT(m_backend.isReady(), 10000);
    }

    // Aborting unfinished uploads asks first with what the backend plans to abort (count,
    // dates, parts, the warning about uploads of other programs); the abort carries the
    // plan, and a plan that no longer matches is planned again instead of aborting.
    void abortUploadsConfirmation()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        const QString bucket = TestEnv::versionedFixture(m_backend, conn, {});
        QVERIFY(!bucket.isEmpty());
        auto cleanup = qScopeGuard([&] { TestEnv::dropBucket(m_backend, conn, bucket); });
        QQmlEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        auto win = load(engine, QString::fromUtf8(R"(
            import QtQuick
            import org.kde.kirigami as Kirigami
            import org.octobucket.app
            Kirigami.ApplicationWindow {
                visible: true; width: 1000; height: 800
                UploadsTab { objectName: "uploadsTab"; anchors.fill: parent; connectionId: "%1"; bucket: "%2" }
            })").arg(conn, bucket).toUtf8());
        QVERIFY(win);
        QObject *tab = waitFor(win.get(), u"uploadsTab"_s);
        QObject *confirm = waitFor(win.get(), u"abortConfirm"_s);
        QTRY_VERIFY_WITH_TIMEOUT(!tab->property("loading").toBool(), 5000);

        // nothing matches: nothing to confirm
        const QVariantMap olderThanADay{{u"olderThanDays"_s, 1}};
        QMetaObject::invokeMethod(tab, "requestAbort", Q_ARG(QVariant, olderThanADay), Q_ARG(QVariant, false));
        QTRY_VERIFY_WITH_TIMEOUT(!tab->property("loading").toBool(), 5000);
        QVERIFY(!confirm->property("opened").toBool());

        // a plan is shown as the backend gave it
        const QVariantMap plan{{u"count"_s, 3}, {u"oldest"_s, u"2026-11-01T10:00:00Z"_s}, {u"newest"_s, u"2026-11-10T10:00:00Z"_s},
                               {u"parts"_s, 12}, {u"size"_s, 60 * 1024 * 1024}, {u"plan"_s, u"not-the-current-one"_s}};
        tab->setProperty("plan", plan);
        tab->setProperty("planParams", olderThanADay);
        QMetaObject::invokeMethod(confirm, "open");
        QTRY_VERIFY(confirm->property("opened").toBool());
        const QString message = confirm->property("message").toString();
        QVERIFY2(message.contains(u"Abort 3 unfinished uploads?"_s), qPrintable(message));
        QVERIFY2(message.contains(u"12 parts"_s), qPrintable(message));
        QVERIFY2(message.contains(u"another program"_s), qPrintable(message));
        QCOMPARE(confirm->property("actionText").toString(), u"Abort 3 Uploads"_s);
        screenshot(win.get(), u"bucket-settings-abort-confirm"_s);

        // the listing is not that of the plan: refused by the backend, planned again (now
        // nothing matches, so no dialog), nothing aborted
        QMetaObject::invokeMethod(confirm->property("primaryAction").value<QObject *>(), "trigger");
        QTRY_VERIFY(!confirm->property("opened").toBool());
        QTRY_VERIFY_WITH_TIMEOUT(!tab->property("loading").toBool() && tab->property("plan").toMap().value(u"count"_s).toInt() != 3, 5000);
        QCOMPARE(tab->property("error").toString(), QString());
    }

    // A plain-http endpoint is shown with what travels unencrypted; one to a host not known
    // to be local is saved only once the user acknowledged it, a loopback one (the local stand)
    // needs no acknowledgement.
    void connectionFormPlainHttp()
    {
        QQmlEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        auto win = load(engine, R"(
            import QtQuick
            import org.kde.kirigami as Kirigami
            import org.octobucket.app
            Kirigami.ApplicationWindow {
                width: 1200; height: 900; visible: true
                pageStack.initialPage: ConnectionPage { objectName: "connectionPage" }
            })");
        QVERIFY(win);
        QObject *page = waitFor(win.get(), u"connectionPage"_s);
        QTRY_VERIFY_WITH_TIMEOUT(page->property("loaded").toBool(), 5000);
        QMetaObject::invokeMethod(waitFor(win.get(), u"provider-rustfs"_s), "clicked");
        QObject *endpoint = waitFor(win.get(), u"field-endpoint"_s);
        QObject *save = waitFor(win.get(), u"saveButton"_s);
        QObject *warnings = waitFor(win.get(), u"connectionWarnings"_s);
        QObject *ack = waitFor(win.get(), u"acknowledgeWarnings"_s);
        QVERIFY(endpoint && save && warnings && ack);
        waitFor(win.get(), u"nameField"_s)->setProperty("text", u"plain"_s);
        waitFor(win.get(), u"field-accessKeyId"_s)->setProperty("text", u"AK"_s);
        waitFor(win.get(), u"field-secretAccessKey"_s)->setProperty("text", u"secret"_s);

        endpoint->setProperty("text", u"https://s3.example.com"_s);
        QTRY_VERIFY(save->property("enabled").toBool());
        QVERIFY(!warnings->property("visible").toBool());

        endpoint->setProperty("text", u"http://s3.example.com:9000"_s);
        QTRY_VERIFY(warnings->property("visible").toBool());
        QVERIFY2(warnings->property("text").toString().contains(u"plain HTTP"_s), qPrintable(warnings->property("text").toString()));
        QVERIFY(ack->property("visible").toBool());
        QVERIFY(!save->property("enabled").toBool());
        screenshot(win.get(), u"connection-form-plain-http"_s);

        // a loopback address: still warned, saved without the acknowledgement
        endpoint->setProperty("text", TestEnv::endpoint());
        QTRY_VERIFY(!ack->property("visible").toBool());
        QVERIFY(warnings->property("visible").toBool());
        QTRY_VERIFY(save->property("enabled").toBool());

        endpoint->setProperty("text", u"http://s3.example.com:9000"_s);
        QTRY_VERIFY(ack->property("visible").toBool());
        QTRY_VERIFY(!save->property("enabled").toBool());
        ack->setProperty("checked", true);
        QMetaObject::invokeMethod(ack, "toggled");
        QTRY_VERIFY(save->property("enabled").toBool());
        QMetaObject::invokeMethod(save, "clicked");
        QTRY_VERIFY_WITH_TIMEOUT([&] {
            const QJsonArray items = TestEnv::call(m_backend, u"connection.list"_s, {}).toObject().value(u"items"_s).toArray();
            for (const QJsonValue &c : items) {
                if (c.toObject().value(u"name"_s).toString() == u"plain"_s)
                    return true;
            }
            return false;
        }(), 5000);
    }

    // Lifecycle rules and a policy that could not be loaded are not shown as "none" and
    // cannot be saved over; a save over rules changed elsewhere is refused and keeps the edit.
    void bucketSettingsNotLoaded()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        const QString bucket = TestEnv::versionedFixture(m_backend, conn, {});
        QVERIFY(!bucket.isEmpty());
        auto cleanup = qScopeGuard([&] { TestEnv::dropBucket(m_backend, conn, bucket); });
        QQmlEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        auto win = load(engine, R"(
            import QtQuick
            import QtQuick.Layouts
            import org.kde.kirigami as Kirigami
            import org.octobucket.app
            Kirigami.ApplicationWindow {
                visible: true; width: 900; height: 900
                property alias lifecycle: lifecycleLoader
                property alias policy: policyLoader
                ColumnLayout {
                    anchors.fill: parent
                    Loader { id: lifecycleLoader; active: false; Layout.fillWidth: true; Layout.fillHeight: true
                             sourceComponent: LifecycleTab { objectName: "lifecycleTab"; connectionId: lifecycleLoader.conn; bucket: lifecycleLoader.bucket }
                             property string conn; property string bucket }
                    Loader { id: policyLoader; active: false; Layout.fillWidth: true; Layout.fillHeight: true
                             sourceComponent: PolicyTab { objectName: "policyTab"; connectionId: policyLoader.conn; bucket: policyLoader.bucket }
                             property string conn; property string bucket }
                }
            })");
        QVERIFY(win);
        auto open = [&](const char *loader, const QString &name) {
            QObject *l = win->property(loader).value<QObject *>();
            l->setProperty("active", false);
            QCoreApplication::sendPostedEvents(nullptr, QEvent::DeferredDelete);
            l->setProperty("conn", conn);
            l->setProperty("bucket", name);
            l->setProperty("active", true);
            return l->property("item").value<QObject *>();
        };

        // a bucket that cannot be read: the error and a reload, no editing, no saving
        QObject *lifecycle = open("lifecycle", u"no-such-bucket-"_s + bucket);
        QVERIFY(lifecycle);
        QTRY_VERIFY_WITH_TIMEOUT(!lifecycle->property("error").toString().isEmpty(), 5000);
        QVERIFY(!lifecycle->property("loaded").toBool());
        QVERIFY(waitFor(lifecycle, u"reloadLifecycle"_s)->property("visible").toBool());
        QVERIFY(!waitFor(lifecycle, u"addRule"_s)->property("enabled").toBool());
        const QVariantList rules{QVariantMap{{u"id"_s, u"tmp"_s}, {u"enabled"_s, true}, {u"prefix"_s, u"tmp/"_s},
                                             {u"expirationDays"_s, 3}}};
        QMetaObject::invokeMethod(lifecycle, "setRules", Q_ARG(QVariant, rules));
        QVERIFY(!waitFor(lifecycle, u"saveLifecycle"_s)->property("enabled").toBool());

        QObject *policyTab = open("policy", u"no-such-bucket-"_s + bucket);
        QVERIFY(policyTab);
        QTRY_VERIFY_WITH_TIMEOUT(!policyTab->property("error").toString().isEmpty(), 5000);
        QVERIFY(!policyTab->property("loaded").toBool());
        QVERIFY(waitFor(policyTab, u"reloadPolicy"_s)->property("visible").toBool());
        QObject *editor = waitFor(policyTab, u"policyEditor"_s);
        QVERIFY(editor->property("readOnly").toBool());
        editor->setProperty("text", QString::fromUtf8(R"({"Statement":[{"Effect":"Deny","Principal":"*","Action":"s3:GetObject"}]})"));
        QTRY_VERIFY_WITH_TIMEOUT(policyTab->property("valid").toBool(), 3000);
        QVERIFY(!waitFor(policyTab, u"savePolicy"_s)->property("enabled").toBool());

        // rules stored by someone else after loading: the save is refused, the edit stays
        lifecycle = open("lifecycle", bucket);
        QVERIFY(lifecycle);
        QTRY_VERIFY_WITH_TIMEOUT(lifecycle->property("loaded").toBool(), 5000);
        const QJsonObject ref{{u"connectionId"_s, conn}, {u"bucket"_s, bucket}};
        QJsonObject other = ref;
        other[u"revision"_s] = TestEnv::call(m_backend, u"bucket.getLifecycle"_s, ref).toObject().value(u"revision"_s);
        other[u"rules"_s] = QJsonArray{QJsonObject{{u"id"_s, u"other"_s}, {u"enabled"_s, true}, {u"prefix"_s, u"other/"_s},
                                                   {u"expirationDays"_s, 5}}};
        RpcError err;
        TestEnv::call(m_backend, u"bucket.putLifecycle"_s, other, &err);
        QVERIFY2(!err.isError(), qPrintable(err.message));
        QMetaObject::invokeMethod(lifecycle, "setRules", Q_ARG(QVariant, rules));
        QObject *save = waitFor(lifecycle, u"saveLifecycle"_s);
        QVERIFY(save->property("enabled").toBool());
        QMetaObject::invokeMethod(save, "clicked");
        QTRY_VERIFY_WITH_TIMEOUT(lifecycle->property("stale").toBool(), 5000);
        QVERIFY(!lifecycle->property("error").toString().isEmpty());
        QVERIFY(lifecycle->property("dirty").toBool());
        QCOMPARE(lifecycle->property("rules").toList().size(), 1);
        QVERIFY(!save->property("enabled").toBool());
        QVERIFY(waitFor(lifecycle, u"reloadLifecycle"_s)->property("visible").toBool());
        const QJsonArray stored = TestEnv::call(m_backend, u"bucket.getLifecycle"_s, ref).toObject().value(u"rules"_s).toArray();
        QCOMPARE(stored.size(), 1);
        QCOMPARE(stored.at(0).toObject().value(u"id"_s).toString(), u"other"_s);
        // reloading shows the stored rules and allows saving again
        QMetaObject::invokeMethod(lifecycle, "load");
        QTRY_VERIFY_WITH_TIMEOUT(!lifecycle->property("stale").toBool() && lifecycle->property("loaded").toBool(), 5000);
        QCOMPARE(lifecycle->property("rules").toList().value(0).toMap().value(u"id"_s).toString(), u"other"_s);
    }

    // Object Lock default retention: switching days ↔ years converts the
    // number, and COMPLIANCE is only saved after typing the bucket name.
    void objectLockGuards()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        const QString bucket = TestEnv::lockedFixture(m_backend, conn, u"k.txt"_s).first;
        QVERIFY(!bucket.isEmpty());
        auto cleanup = qScopeGuard([&] { TestEnv::dropBucket(m_backend, conn, bucket); });

        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QObject *win = engine.rootObjects().first();
        QMetaObject::invokeMethod(win, "showBucketSettings", Q_ARG(QVariant, conn), Q_ARG(QVariant, bucket), Q_ARG(QVariant, QString()));
        QTRY_VERIFY(waitFor(win, u"tab-objectLock"_s));
        QMetaObject::invokeMethod(waitFor(win, u"tab-objectLock"_s), "clicked");
        QObject *tab = waitFor(win, u"objectLockTab"_s);
        QVERIFY(tab);
        QObject *period = waitFor(win, u"lockPeriod"_s);
        QTRY_VERIFY(tab->property("config").isValid() && !tab->property("config").isNull());

        // The other unit's number comes from the backend's answer (bucket.checkObjectLockDefault).
        auto planOf = [&] { return tab->property("plan").toMap(); };
        waitFor(win, u"lockMode"_s)->setProperty("currentIndex", 1); // GOVERNANCE
        period->setProperty("value", 365);
        QMetaObject::invokeMethod(tab, "changed");
        QTRY_COMPARE(planOf().value(u"years"_s).toInt(), 1);
        QVERIFY(!planOf().value(u"requiresConfirmation"_s).toBool());
        QMetaObject::invokeMethod(tab, "changeUnit", Q_ARG(QVariant, 1));
        QCOMPARE(period->property("value").toInt(), 1);
        QCOMPARE(period->property("to").toInt(), 100);
        QTRY_COMPARE(planOf().value(u"days"_s).toInt(), 365);
        QMetaObject::invokeMethod(tab, "changeUnit", Q_ARG(QVariant, 0));
        QCOMPARE(period->property("value").toInt(), 365);

        waitFor(win, u"lockMode"_s)->setProperty("currentIndex", 2); // COMPLIANCE
        QMetaObject::invokeMethod(tab, "changed");
        QTRY_VERIFY(planOf().value(u"requiresConfirmation"_s).toBool());
        screenshot(win, u"bucket-settings-object-lock"_s);
        QMetaObject::invokeMethod(waitFor(win, u"saveLock"_s), "clicked");
        QObject *confirm = waitFor(win, u"complianceConfirm"_s);
        QTRY_VERIFY(confirm->property("opened").toBool());
        QVERIFY(!confirm->property("canConfirm").toBool()); // bucket name not typed
        screenshot(win, u"object-lock-compliance-confirm"_s);
        QMetaObject::invokeMethod(confirm, "close");
        QTest::qWait(300);
        const QJsonObject cfg = TestEnv::call(m_backend, u"bucket.getObjectLock"_s, {{u"connectionId"_s, conn}, {u"bucket"_s, bucket}}).toObject();
        QCOMPARE(cfg.value(u"mode"_s).toString(), QString()); // nothing saved
    }

    void lockActionsKeepTheirVersion()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        const QString key = u"same.txt"_s;
        auto fixture = [&] {
            const auto [bucket, version] = TestEnv::lockedFixture(m_backend, conn, key);
            return QJsonObject{{u"connectionId"_s, conn}, {u"bucket"_s, bucket}, {u"key"_s, key}, {u"versionId"_s, version}};
        };
        const QJsonObject a = fixture(), b = fixture();
        auto cleanup = qScopeGuard([&] {
            for (auto ref : {a, b}) {
                if (ref.value(u"bucket"_s).toString().isEmpty())
                    continue;
                ref.insert(u"on"_s, false);
                TestEnv::call(m_backend, u"object.setLegalHold"_s, ref);
                ref.insert(u"mode"_s, QString());
                ref.insert(u"bypassGovernance"_s, true);
                TestEnv::call(m_backend, u"object.putRetention"_s, ref);
                TestEnv::dropBucket(m_backend, conn, ref.value(u"bucket"_s).toString());
            }
            TestEnv::call(m_backend, u"connection.delete"_s, {{u"id"_s, conn}});
        });
        QVERIFY(!a.value(u"versionId"_s).toString().isEmpty());
        QVERIFY(!b.value(u"versionId"_s).toString().isEmpty());
        QQmlEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        auto win = load(engine, R"(
            import QtQuick
            import org.kde.kirigami as Kirigami
            import org.octobucket.app
            Kirigami.ApplicationWindow {
                width: 800; height: 700; visible: true
                PropertiesPanel {
                    objectName: "props"; anchors.fill: parent; objectLock: true
                    lockLimits: ({ modes: ["GOVERNANCE", "COMPLIANCE"], maxDays: 36500, maxYears: 100 })
                }
            })");
        QVERIFY(win);
        QObject *panel = waitFor(win.get(), u"props"_s);
        panel->setProperty("connectionId", conn);
        panel->setProperty("bucket", a.value(u"bucket"_s).toString());
        panel->setProperty("item", QVariantMap{{u"key"_s, key}});
        auto shownVersion = [&] { return panel->property("info").toMap().value(u"versionId"_s).toString(); };
        QTRY_COMPARE(shownVersion(), a.value(u"versionId"_s).toString());
        QVERIFY(QMetaObject::invokeMethod(waitFor(win.get(), u"editRetention"_s), "clicked"));
        QObject *dialog = waitFor(win.get(), u"selectionRetention"_s);
        QTRY_VERIFY(!dialog->property("plan").toMap().isEmpty());
        panel->setProperty("bucket", b.value(u"bucket"_s).toString());
        QTRY_COMPARE(shownVersion(), b.value(u"versionId"_s).toString());
        QVERIFY(QMetaObject::invokeMethod(dialog, "save"));
        QTRY_VERIFY(!dialog->property("visible").toBool());
        QCOMPARE(TestEnv::call(m_backend, u"object.getRetention"_s, a).toObject().value(u"mode"_s).toString(), u"GOVERNANCE"_s);
        QVERIFY(TestEnv::call(m_backend, u"object.getRetention"_s, b).toObject().value(u"mode"_s).toString().isEmpty());

        QTRY_COMPARE(shownVersion(), b.value(u"versionId"_s).toString());
        QObject *hold = waitFor(win.get(), u"legalHold"_s);
        QVERIFY(QMetaObject::invokeMethod(hold, "click"));
        QTRY_VERIFY(TestEnv::call(m_backend, u"object.head"_s, b).toObject().value(u"legalHold"_s).toBool());
        QVERIFY(!TestEnv::call(m_backend, u"object.head"_s, a).toObject().value(u"legalHold"_s).toBool());
        QTRY_VERIFY(panel->property("info").toMap().value(u"legalHold"_s).toBool());
        screenshot(win.get(), u"properties-lock"_s);
    }

    // Object retention: the dialog shows what object.checkRetention answers
    // for the version (the date by the backend's clock, a bypass to shorten
    // GOVERNANCE, a confirmation for COMPLIANCE) and decides nothing itself.
    void retentionDialog()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        const auto [bucket, version] = TestEnv::lockedFixture(m_backend, conn, u"k.txt"_s);
        QVERIFY(!bucket.isEmpty() && !version.isEmpty());
        const QJsonObject ref{{u"connectionId"_s, conn}, {u"bucket"_s, bucket}, {u"key"_s, u"k.txt"_s}, {u"versionId"_s, version}};
        auto with = [&](QJsonObject extra) {
            for (auto it = ref.begin(); it != ref.end(); ++it) {
                extra.insert(it.key(), it.value());
            }
            return extra;
        };
        RpcError err;
        TestEnv::call(m_backend, u"object.putRetention"_s, with({{u"mode"_s, u"GOVERNANCE"_s}, {u"days"_s, 2}}), &err);
        QVERIFY2(!err.isError(), qPrintable(err.message));
        auto cleanup = qScopeGuard([&] {
            TestEnv::call(m_backend, u"object.putRetention"_s, with({{u"mode"_s, QString()}, {u"bypassGovernance"_s, true}}));
            TestEnv::dropBucket(m_backend, conn, bucket);
            TestEnv::call(m_backend, u"connection.delete"_s, {{u"id"_s, conn}});
        });
        const QJsonObject current = TestEnv::call(m_backend, u"object.getRetention"_s, ref).toObject();

        QQmlEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        auto win = load(engine, QStringLiteral(R"(
            import QtQuick
            import org.kde.kirigami as Kirigami
            import org.octobucket.app
            Kirigami.ApplicationWindow {
                width: 800; height: 700; visible: true
                RetentionDialog {
                    objectName: "retention"
                    connectionId: "%1"; bucket: "%2"
                    limits: ({ modes: ["GOVERNANCE", "COMPLIANCE"], maxDays: 36500, maxYears: 100 })
                }
            })").arg(conn, bucket).toUtf8());
        QVERIFY(win);
        QObject *dialog = waitFor(win.get(), u"retention"_s);
        QVERIFY(dialog);
        auto planOf = [&] { return dialog->property("plan").toMap(); };
        auto recheck = [&] {
            QMetaObject::invokeMethod(dialog, "changed");
            QTRY_VERIFY(!planOf().isEmpty());
        };
        const QVariantMap info{{u"key"_s, u"k.txt"_s}, {u"versionId"_s, version},
                               {u"lockMode"_s, current.value(u"mode"_s).toString()},
                               {u"retainUntil"_s, current.value(u"retainUntil"_s).toString()}};
        QMetaObject::invokeMethod(dialog, "edit", Q_ARG(QVariant, info));

        // 30 days (the default) extend the retention: the date is the backend's.
        QTRY_VERIFY(!planOf().isEmpty());
        const QDateTime until = QDateTime::fromString(planOf().value(u"retainUntil"_s).toString(), Qt::ISODate);
        QVERIFY(qAbs(until.secsTo(QDateTime::currentDateTimeUtc().addDays(30))) < 120);
        QVERIFY(planOf().value(u"reason"_s).toString().isEmpty());
        QVERIFY(!waitFor(win.get(), u"retentionBypass"_s)->property("visible").toBool());

        // One day shortens GOVERNANCE: only with the bypass.
        waitFor(win.get(), u"retentionPeriod"_s)->setProperty("value", 1);
        recheck();
        QCOMPARE(planOf().value(u"reason"_s).toString(), u"retentionNeedsBypass"_s);
        QVERIFY(waitFor(win.get(), u"retentionBypass"_s)->property("visible").toBool());
        QVERIFY(waitFor(win.get(), u"retentionProblem"_s)->property("visible").toBool());
        waitFor(win.get(), u"retentionBypass"_s)->setProperty("checked", true);
        recheck();
        QVERIFY(planOf().value(u"reason"_s).toString().isEmpty());
        QVERIFY(dialog->property("confirmed").toBool());

        // COMPLIANCE cannot be undone: the backend asks for a confirmation.
        QObject *mode = waitFor(win.get(), u"retentionMode"_s);
        QVERIFY(mode);
        QVERIFY(mode->property("enabled").toBool());
        waitFor(win.get(), u"retentionPeriod"_s)->setProperty("value", 30);
        mode->setProperty("currentIndex", 1);
        recheck();
        QVERIFY(planOf().value(u"requiresConfirmation"_s).toBool());
        QVERIFY(waitFor(win.get(), u"complianceConfirmName"_s)->property("visible").toBool());
        QVERIFY(!dialog->property("confirmed").toBool());
        QMetaObject::invokeMethod(dialog, "close");
    }

    // The Encryption column: answers the backend remembers are shown at
    // once, the other visible rows are checked, and the result follows the
    // keys of the bucket.
    // The file list of a bucket is exported from a toolbar button, which a full
    // table cannot hide (the menu of its empty area can be out of reach).
    void exportFileList()
    {
        RpcError err;
        const QString conn = TestEnv::call(m_backend, u"connection.create"_s, TestEnv::standTlsConnection(), &err).toObject().value(u"id"_s).toString();
        QVERIFY2(!err.isError(), qPrintable(err.message));
        const QString bucket = u"itest-qtexport-%1"_s.arg(QDateTime::currentMSecsSinceEpoch());
        TestEnv::call(m_backend, u"bucket.create"_s, {{u"connectionId"_s, conn}, {u"name"_s, bucket}}, &err);
        QVERIFY2(!err.isError(), qPrintable(err.message));
        auto cleanup = qScopeGuard([&] {
            TestEnv::dropBucket(m_backend, conn, bucket);
            TestEnv::call(m_backend, u"connection.delete"_s, {{u"id"_s, conn}});
        });
        QTemporaryDir tmp;
        QVERIFY(TestEnv::uploadText(m_backend, conn, bucket, {u"README.md"_s, u"notes, draft.txt"_s}, tmp));

        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QObject *win = engine.rootObjects().first();
        QObject *page = waitFor(win, u"browserPage"_s);
        QVERIFY(page);
        QMetaObject::invokeMethod(page, "openBucket", Q_ARG(QVariant, conn), Q_ARG(QVariant, u"rustfs-tls"_s),
                                  Q_ARG(QVariant, QString()), Q_ARG(QVariant, bucket), Q_ARG(QVariant, QString()));
        auto *model = qobject_cast<ObjectModel *>(waitFor(win, u"objectModel"_s));
        QVERIFY(model);
        QTRY_COMPARE_WITH_TIMEOUT(model->rowCount(), 2, 5000);

        QObject *button = waitFor(win, u"exportListButton"_s);
        QVERIFY(button);
        QTRY_VERIFY(button->property("visible").toBool() && button->property("enabled").toBool());
        screenshot(win, u"export-list-button"_s);

        QTemporaryDir out;
        const QString path = out.filePath(u"list.csv"_s);
        QObject *dialog = waitFor(win, u"exportDialog"_s);
        QVERIFY(dialog);
        QMetaObject::invokeMethod(dialog, "start", Q_ARG(QVariant, conn), Q_ARG(QVariant, bucket),
                                  Q_ARG(QVariant, QString()), Q_ARG(QVariant, path));
        QTRY_VERIFY_WITH_TIMEOUT(!dialog->property("busy").toBool(), 10000);
        QCOMPARE(dialog->property("error").toString(), QString());
        QCOMPARE(dialog->property("outcome").toMap().value(u"objects"_s).toInt(), 2);
        QObject *status = waitFor(win, u"exportStatus"_s);
        QVERIFY(status);
        QVERIFY(status->property("text").toString().contains(path));
        QTRY_VERIFY(dialog->property("opened").toBool());
        screenshot(win, u"export-list-done"_s);

        QFile f(path);
        QVERIFY(f.open(QIODevice::ReadOnly));
        const QStringList lines = QString::fromUtf8(f.readAll()).split(u'\n', Qt::SkipEmptyParts);
        QCOMPARE(lines.size(), 3);
        QCOMPARE(lines[0], u"key,size,lastModified,etag,storageClass"_s);
        QVERIFY2(lines[1].startsWith(u"README.md,"_s), qPrintable(lines[1]));
        QVERIFY2(lines[2].startsWith(u"\"notes, draft.txt\","_s), qPrintable(lines[2]));
    }

    void encryptionColumn()
    {
        RpcError err;
        const QString conn = TestEnv::call(m_backend, u"connection.create"_s, TestEnv::standTlsConnection(), &err).toObject().value(u"id"_s).toString();
        QVERIFY2(!err.isError(), qPrintable(err.message));
        const QString bucket = u"itest-qtenc-%1"_s.arg(QDateTime::currentMSecsSinceEpoch());
        TestEnv::call(m_backend, u"bucket.create"_s, {{u"connectionId"_s, conn}, {u"name"_s, bucket}}, &err);
        QVERIFY2(!err.isError(), qPrintable(err.message));
        auto cleanup = qScopeGuard([&] {
            TestEnv::dropBucket(m_backend, conn, bucket);
            TestEnv::call(m_backend, u"connection.delete"_s, {{u"id"_s, conn}});
        });
        auto importKey = [&](const QString &name, const QString &hexByte) {
            return TestEnv::call(m_backend, u"key.import"_s, {{u"name"_s, name}, {u"key"_s, hexByte.repeated(32)}}).toObject().value(u"id"_s).toString();
        };
        const QString backups = importKey(u"Backups 2026"_s, u"a1"_s);
        const QString legacy = importKey(u"Legacy"_s, u"b2"_s);
        QVERIFY(!backups.isEmpty() && !legacy.isEmpty());
        auto removeKeys = qScopeGuard([&] {
            TestEnv::call(m_backend, u"key.clearDefault"_s, {{u"connectionId"_s, conn}, {u"bucket"_s, bucket}});
            TestEnv::deleteKey(m_backend, backups);
        });
        QTemporaryDir tmp;
        QVERIFY(TestEnv::uploadText(m_backend, conn, bucket, {u"README.md"_s}, tmp));
        QVERIFY(TestEnv::uploadText(m_backend, conn, bucket, {u"app.yaml"_s, u"secrets.yaml"_s}, tmp, backups));
        QVERIFY(TestEnv::uploadText(m_backend, conn, bucket, {u"nginx-legacy.conf"_s}, tmp, legacy));
        // The upload is known under the key: deleting it needs that loss confirmed.
        TestEnv::call(m_backend, u"key.delete"_s, {{u"id"_s, legacy}}, &err);
        QCOMPARE(err.detail, u"keyKnownObjects"_s);
        QCOMPARE(err.params.value(u"objects"_s).toInt(), 1);
        // Confirmed: the backend still knows that the object needs a key, one it no longer has.
        TestEnv::deleteKey(m_backend, legacy, &err);
        QVERIFY2(!err.isError(), qPrintable(err.message));

        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QObject *win = engine.rootObjects().first();
        QObject *page = waitFor(win, u"browserPage"_s);
        QVERIFY(page);
        QMetaObject::invokeMethod(page, "openBucket", Q_ARG(QVariant, conn), Q_ARG(QVariant, u"rustfs-tls"_s),
                                  Q_ARG(QVariant, QString()), Q_ARG(QVariant, bucket), Q_ARG(QVariant, QString()));
        auto *model = qobject_cast<ObjectModel *>(waitFor(win, u"objectModel"_s));
        QVERIFY(model);
        auto mode = [&](const QString &key) {
            return model->get(model->rowOfKey(key)).value(u"encryption"_s).toString();
        };
        QTRY_COMPARE_WITH_TIMEOUT(model->rowCount(), 4, 5000);
        // Uploaded with a saved key by this backend: known without a request.
        QCOMPARE(mode(u"app.yaml"_s), u"sseC"_s);
        QCOMPARE(model->get(model->rowOfKey(u"app.yaml"_s)).value(u"encryptionKeyId"_s).toString(), backups);

        // So is the object of the deleted key; the other row is in view and gets checked.
        QTRY_COMPARE_WITH_TIMEOUT(model->encryptionKnown(), 4, 5000);
        QCOMPARE(mode(u"README.md"_s), u"notDetected"_s);
        QCOMPARE(mode(u"nginx-legacy.conf"_s), u"sseCNoKey"_s);
        QCOMPARE(model->encryptionRequests(), 1);
        QCOMPARE(model->visibleObjects(), 4);
        QCOMPARE(model->visibleKnown(), 4);
        QVERIFY(waitFor(win, u"encryptionBar"_s)->property("visible").toBool());
        screenshot(win, u"encryption-column"_s);

        // A read key that does not fit the legacy object.
        TestEnv::call(m_backend, u"key.setDefault"_s, {{u"connectionId"_s, conn}, {u"bucket"_s, bucket}, {u"keyId"_s, backups}});
        QMetaObject::invokeMethod(page, "loadKeys");
        QTRY_COMPARE_WITH_TIMEOUT(mode(u"nginx-legacy.conf"_s), u"sseCKeyMismatch"_s, 5000);
        QTRY_VERIFY(waitFor(win, u"bucketKeyButton"_s)->property("text").toString().contains(u"Backups 2026"_s));
        screenshot(win, u"encryption-column-mismatch"_s);

        // An object under a key that is not the bucket's: the properties panel
        // offers to pick the key, and remembers the one that fits.
        const QString other = importKey(u"Other"_s, u"e5"_s);
        QVERIFY(TestEnv::uploadText(m_backend, conn, bucket, {u"other.bin"_s}, tmp, other));
        TestEnv::deleteKey(m_backend, other); // forget what the upload noted
        const QString otherAgain = importKey(u"Other"_s, u"e5"_s);
        model->reload();
        QTRY_COMPARE_WITH_TIMEOUT(model->rowCount(), 5, 5000);
        QMetaObject::invokeMethod(page, "loadKeys");
        model->select(model->rowOfKey(u"other.bin"_s));
        QObject *props = waitFor(win, u"propertiesPanel"_s);
        QVERIFY(props);
        QTRY_VERIFY_WITH_TIMEOUT(props->property("needsKey").toBool(), 5000);
        QCOMPARE(props->property("triedKeyId").toString(), backups);
        screenshot(win, u"properties-need-key"_s);
        QMetaObject::invokeMethod(props, "verify", Q_ARG(QVariant, backups), Q_ARG(QVariant, true));
        QTRY_VERIFY_WITH_TIMEOUT(!props->property("keyError").toString().isEmpty(), 5000);
        QMetaObject::invokeMethod(props, "verify", Q_ARG(QVariant, otherAgain), Q_ARG(QVariant, true));
        QTRY_VERIFY_WITH_TIMEOUT(!props->property("needsKey").toBool(), 5000);
        QCOMPARE(props->property("info").toMap().value(u"encryption"_s).toMap().value(u"keyId"_s).toString(), otherAgain);
        QTRY_COMPARE_WITH_TIMEOUT(mode(u"other.bin"_s), u"sseC"_s, 5000); // the listing was asked again
        TestEnv::call(m_backend, u"object.delete"_s, {{u"connectionId"_s, conn}, {u"bucket"_s, bucket}, {u"keys"_s, QJsonArray{u"other.bin"_s}}});
        TestEnv::deleteKey(m_backend, otherAgain);
        model->reload();
        QTRY_COMPARE_WITH_TIMEOUT(model->rowCount(), 4, 5000);
        QTRY_COMPARE_WITH_TIMEOUT(model->encryptionKnown(), 4, 5000);

        // Checking the whole folder: an estimate first, then a summary by status.
        QObject *scan = waitFor(win, u"scanDialog"_s);
        QVERIFY(scan);
        QMetaObject::invokeMethod(scan, "start", Q_ARG(QVariant, conn), Q_ARG(QVariant, bucket), Q_ARG(QVariant, QString()));
        QTRY_COMPARE_WITH_TIMEOUT(scan->property("objectCount").toInt(), 4, 5000);
        // other.bin is gone, but its record (needs a key) stays until the scan's listing drops it.
        QTRY_COMPARE_WITH_TIMEOUT(scan->property("knownCount").toInt(), 5, 5000);
        QMetaObject::invokeMethod(scan, "run");
        QTRY_COMPARE_WITH_TIMEOUT(scan->property("phase").toString(), u"done"_s, 10000);
        const QVariantMap outcome = scan->property("scan").toMap();
        QCOMPARE(outcome.value(u"state"_s).toString(), u"done"_s);
        QCOMPARE(outcome.value(u"checked"_s).toInt(), 4);
        QCOMPARE(outcome.value(u"requests"_s).toInt(), 0); // everything was already known
        QCOMPARE(outcome.value(u"counts"_s).toMap().value(u"sseC"_s).toInt(), 2);
        QMetaObject::invokeMethod(scan, "list", Q_ARG(QVariant, u"sseCKeyMismatch"_s), Q_ARG(QVariant, false));
        QTRY_COMPARE_WITH_TIMEOUT(scan->property("listed").toList().size(), 1, 5000);
        QCOMPARE(scan->property("listed").toList().at(0).toMap().value(u"key"_s).toString(), u"nginx-legacy.conf"_s);
        screenshot(win, u"encryption-scan-done"_s);
        QMetaObject::invokeMethod(scan, "close");

        // Stopping pauses the checks until resumed.
        model->pauseEncryptionCheck();
        model->reload();
        QVERIFY(!model->encryptionPaused()); // a reload starts afresh

        // No longer the bucket's key, the key still has objects: the keys page
        // says how many, and a delete with an outdated number is refused.
        TestEnv::call(m_backend, u"key.clearDefault"_s, {{u"connectionId"_s, conn}, {u"bucket"_s, bucket}});
        QMetaObject::invokeMethod(win, "showKeys");
        QObject *keysPage = waitFor(win, u"keysPage"_s);
        QVERIFY(keysPage);
        QMetaObject::invokeMethod(keysPage, "load");
        QTRY_VERIFY_WITH_TIMEOUT(!keysPage->property("keys").toList().isEmpty(), 5000);
        keysPage->setProperty("selectedId", backups);
        QTRY_COMPARE_WITH_TIMEOUT(keysPage->property("selected").toMap().value(u"uses"_s).toList().size(), 0, 5000);
        QCOMPARE(keysPage->property("selected").toMap().value(u"knownObjects"_s).toInt(), 2);
        QVERIFY(waitFor(win, u"keyDetailObjects"_s)->property("text").toString().contains(u"2 known objects"_s));
        const qsizetype keyCount = keysPage->property("keys").toList().size();
        QMetaObject::invokeMethod(keysPage, "remove", Q_ARG(QVariant, backups), Q_ARG(QVariant, 1), Q_ARG(QVariant, 1));
        QTRY_VERIFY_WITH_TIMEOUT(keysPage->property("error").toString().contains(u"2 known objects"_s), 5000);
        QCOMPARE(keysPage->property("keys").toList().size(), keyCount);
        QMetaObject::invokeMethod(keysPage, "remove", Q_ARG(QVariant, backups), Q_ARG(QVariant, 2), Q_ARG(QVariant, 1));
        QTRY_COMPARE_WITH_TIMEOUT(keysPage->property("keys").toList().size(), keyCount - 1, 5000);
        QVERIFY(keysPage->property("error").toString().isEmpty());
    }

    // A removed connection leaves its objects with the key: the removal dialog
    // says so, and the keys page still counts them under the connection's name.
    void keysOfRemovedConnection()
    {
        RpcError err;
        const QString conn = TestEnv::call(m_backend, u"connection.create"_s, TestEnv::standTlsConnection(), &err).toObject().value(u"id"_s).toString();
        QVERIFY2(!err.isError(), qPrintable(err.message));
        const QString bucket = u"itest-qtgone-%1"_s.arg(QDateTime::currentMSecsSinceEpoch());
        TestEnv::call(m_backend, u"bucket.create"_s, {{u"connectionId"_s, conn}, {u"name"_s, bucket}}, &err);
        QVERIFY2(!err.isError(), qPrintable(err.message));
        const QString key = TestEnv::call(m_backend, u"key.import"_s, {{u"name"_s, u"Archive key"_s}, {u"key"_s, u"f6"_s.repeated(32)}}).toObject().value(u"id"_s).toString();
        QVERIFY(!key.isEmpty());
        QString again;
        auto cleanup = qScopeGuard([&] {
            again = TestEnv::call(m_backend, u"connection.create"_s, TestEnv::standTlsConnection()).toObject().value(u"id"_s).toString();
            TestEnv::dropBucket(m_backend, again, bucket);
            TestEnv::call(m_backend, u"connection.delete"_s, {{u"id"_s, again}});
            TestEnv::deleteKey(m_backend, key);
        });
        QTemporaryDir tmp;
        QVERIFY(TestEnv::uploadText(m_backend, conn, bucket, {u"a.txt"_s}, tmp, key));

        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QObject *win = engine.rootObjects().first();
        QObject *dialog = waitFor(win, u"removeConnectionDialog"_s);
        QVERIFY(dialog);
        dialog->setProperty("connectionId", conn);
        dialog->setProperty("connectionName", u"rustfs-tls"_s);
        QMetaObject::invokeMethod(dialog, "open");
        QTRY_VERIFY_WITH_TIMEOUT(dialog->property("message").toString().contains(u"1 known object in it is encrypted with a saved key (Archive key)"_s), 5000);
        screenshot(win, u"connection-remove-keyed"_s);
        QMetaObject::invokeMethod(dialog, "close");

        TestEnv::call(m_backend, u"connection.delete"_s, {{u"id"_s, conn}}, &err);
        QVERIFY2(!err.isError(), qPrintable(err.message));
        QMetaObject::invokeMethod(win, "showKeys");
        QObject *keysPage = waitFor(win, u"keysPage"_s);
        QVERIFY(keysPage);
        QMetaObject::invokeMethod(keysPage, "load");
        QTRY_VERIFY_WITH_TIMEOUT(!keysPage->property("keys").toList().isEmpty(), 5000);
        keysPage->setProperty("selectedId", key);
        QTRY_COMPARE_WITH_TIMEOUT(keysPage->property("selected").toMap().value(u"knownObjects"_s).toInt(), 1, 5000);
        const QVariantList places = keysPage->property("selected").toMap().value(u"places"_s).toList();
        QCOMPARE(places.size(), 1);
        QVariant text;
        QMetaObject::invokeMethod(keysPage, "placeText", Q_RETURN_ARG(QVariant, text), Q_ARG(QVariant, places.at(0)));
        QVERIFY2(text.toString().startsWith(u"1 object in rustfs-tls › %1 (connection removed, "_s.arg(bucket)), qPrintable(text.toString()));
        QVERIFY(waitFor(win, u"keyDetailObjects"_s)->property("text").toString().contains(u"1 known object"_s));
        screenshot(win, u"keys-removed-connection"_s);
    }

    // An object written with a key and then replaced without one: no object
    // is known under the key any more, though elsewhere an old version may
    // still need it (versions the catalog never saw). The keys page says where
    // the key was used, and a delete needs that confirmed.
    void keysOfReplacedObjects()
    {
        RpcError err;
        const QString conn = TestEnv::call(m_backend, u"connection.create"_s, TestEnv::standTlsConnection(), &err).toObject().value(u"id"_s).toString();
        QVERIFY2(!err.isError(), qPrintable(err.message));
        const QString bucket = u"itest-qtrepl-%1"_s.arg(QDateTime::currentMSecsSinceEpoch());
        TestEnv::call(m_backend, u"bucket.create"_s, {{u"connectionId"_s, conn}, {u"name"_s, bucket}}, &err);
        QVERIFY2(!err.isError(), qPrintable(err.message));
        const QString key = TestEnv::call(m_backend, u"key.import"_s, {{u"name"_s, u"Replaced key"_s}, {u"key"_s, u"a7"_s.repeated(32)}}).toObject().value(u"id"_s).toString();
        QVERIFY(!key.isEmpty());
        auto cleanup = qScopeGuard([&] {
            TestEnv::dropBucket(m_backend, conn, bucket);
            TestEnv::call(m_backend, u"connection.delete"_s, {{u"id"_s, conn}});
            TestEnv::deleteKey(m_backend, key);
        });
        QTemporaryDir tmp;
        QVERIFY(TestEnv::uploadText(m_backend, conn, bucket, {u"doc.txt"_s}, tmp, key));
        QVERIFY(TestEnv::uploadText(m_backend, conn, bucket, {u"doc.txt"_s}, tmp)); // the bucket has no key

        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QObject *win = engine.rootObjects().first();
        QMetaObject::invokeMethod(win, "showKeys");
        QObject *keysPage = waitFor(win, u"keysPage"_s);
        QVERIFY(keysPage);
        QMetaObject::invokeMethod(keysPage, "load");
        QTRY_VERIFY_WITH_TIMEOUT(!keysPage->property("keys").toList().isEmpty(), 5000);
        keysPage->setProperty("selectedId", key);
        QTRY_COMPARE_WITH_TIMEOUT(keysPage->property("selected").toMap().value(u"places"_s).toList().size(), 1, 5000);
        const QVariant selected = keysPage->property("selected");
        QCOMPARE(selected.toMap().value(u"knownObjects"_s).toInt(), 0);
        QVariant text;
        QMetaObject::invokeMethod(keysPage, "objectsText", Q_RETURN_ARG(QVariant, text), Q_ARG(QVariant, selected));
        QCOMPARE(text.toString(), u"Used in 1 bucket"_s);
        QVERIFY(waitFor(win, u"keyDetailObjects"_s)->property("text").toString().contains(u"older versions may still need it"_s));
        screenshot(win, u"keys-replaced-objects"_s);

        const qsizetype keyCount = keysPage->property("keys").toList().size();
        QMetaObject::invokeMethod(keysPage, "remove", Q_ARG(QVariant, key), Q_ARG(QVariant, 0), Q_ARG(QVariant, 0));
        QTRY_VERIFY_WITH_TIMEOUT(keysPage->property("error").toString().contains(u"objects in 1 bucket were encrypted with it"_s), 5000);
        QCOMPARE(keysPage->property("keys").toList().size(), keyCount);
        QMetaObject::invokeMethod(keysPage, "remove", Q_ARG(QVariant, key), Q_ARG(QVariant, 0), Q_ARG(QVariant, 1));
        QTRY_COMPARE_WITH_TIMEOUT(keysPage->property("keys").toList().size(), keyCount - 1, 5000);
        QVERIFY(keysPage->property("error").toString().isEmpty());
    }

    // Versions and keys: an old version under a key the backend no longer has
    // is reported as such; the user picks the key and it is remembered.
    void versionKeys()
    {
        RpcError err;
        const QString conn = TestEnv::call(m_backend, u"connection.create"_s, TestEnv::standTlsConnection(), &err).toObject().value(u"id"_s).toString();
        QVERIFY2(!err.isError(), qPrintable(err.message));
        const QString bucket = u"itest-qtenc-%1"_s.arg(QDateTime::currentMSecsSinceEpoch());
        TestEnv::call(m_backend, u"bucket.create"_s, {{u"connectionId"_s, conn}, {u"name"_s, bucket}}, &err);
        TestEnv::call(m_backend, u"bucket.setVersioning"_s, {{u"connectionId"_s, conn}, {u"bucket"_s, bucket}, {u"status"_s, u"Enabled"_s}}, &err);
        QVERIFY2(!err.isError(), qPrintable(err.message));
        auto importKey = [&](const QString &name, const QString &hexByte) {
            return TestEnv::call(m_backend, u"key.import"_s, {{u"name"_s, name}, {u"key"_s, hexByte.repeated(32)}}).toObject().value(u"id"_s).toString();
        };
        const QString oldKey = importKey(u"Backups 2024"_s, u"c3"_s);
        const QString newKey = importKey(u"Backups 2026"_s, u"d4"_s);
        QString oldAgain;
        auto cleanup = qScopeGuard([&] {
            TestEnv::dropBucket(m_backend, conn, bucket);
            TestEnv::call(m_backend, u"connection.delete"_s, {{u"id"_s, conn}});
            TestEnv::deleteKey(m_backend, oldAgain);
            TestEnv::deleteKey(m_backend, newKey);
        });
        QTemporaryDir tmp;
        QVERIFY(TestEnv::uploadText(m_backend, conn, bucket, {u"app.yaml"_s}, tmp, oldKey));
        TestEnv::call(m_backend, u"key.setDefault"_s, {{u"connectionId"_s, conn}, {u"bucket"_s, bucket}, {u"keyId"_s, newKey}});
        QVERIFY(TestEnv::uploadText(m_backend, conn, bucket, {u"app.yaml"_s}, tmp)); // a second version, under the bucket's key
        auto listVersions = [&] {
            return TestEnv::call(m_backend, u"object.listVersions"_s, {{u"connectionId"_s, conn}, {u"bucket"_s, bucket}, {u"key"_s, u"app.yaml"_s}})
                .toObject().value(u"versions"_s).toArray();
        };
        const QJsonArray versions = listVersions();
        QCOMPARE(versions.size(), 2);
        const QString current = versions.at(0).toObject().value(u"versionId"_s).toString();
        const QString old = versions.at(1).toObject().value(u"versionId"_s).toString();
        auto listedKey = [&](int row) {
            return listVersions().at(row).toObject().value(u"encryption"_s).toObject().value(u"keyId"_s).toString();
        };
        // Each write is known under the key it used, version by version.
        QCOMPARE(listedKey(0), newKey);
        QCOMPARE(listedKey(1), oldKey);
        // Without the old version's key, what was noted for it is worth another look
        // with the bucket's key: the listing no longer answers for it.
        RpcError delErr;
        TestEnv::deleteKey(m_backend, oldKey, &delErr);
        QVERIFY2(!delErr.isError(), qPrintable(delErr.message));
        QVERIFY(listVersions().at(1).toObject().value(u"encryption"_s).toObject().isEmpty());
        oldAgain = importKey(u"Backups 2024"_s, u"c3"_s);

        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QObject *win = engine.rootObjects().first();
        QObject *page = waitFor(win, u"browserPage"_s);
        QVERIFY(page);
        QMetaObject::invokeMethod(page, "openBucket", Q_ARG(QVariant, conn), Q_ARG(QVariant, u"rustfs-tls"_s),
                                  Q_ARG(QVariant, QString()), Q_ARG(QVariant, bucket), Q_ARG(QVariant, u"Enabled"_s));
        QMetaObject::invokeMethod(page, "showHistory", Q_ARG(QVariant, u"app.yaml"_s));
        QObject *panel = waitFor(win, u"historyPanel"_s);
        QVERIFY(panel);
        auto found = [&](const QString &version) {
            return panel->property("found").toMap().value(version).toMap();
        };
        // The old version is checked unasked and needs another key; the current one is known.
        QTRY_COMPARE_WITH_TIMEOUT(found(old).value(u"mode"_s).toString(), u"sseCKeyMismatch"_s, 5000);
        QCOMPARE(found(old).value(u"keyId"_s).toString(), newKey);
        auto *history = qobject_cast<VersionModel *>(waitFor(win, u"historyModel"_s));
        QVERIFY(history);
        QCOMPARE(history->get(0).value(u"encryption"_s).toString(), u"sseC"_s);
        QCOMPARE(history->get(0).value(u"encryptionKeyId"_s).toString(), newKey);
        QVERIFY(found(current).isEmpty());
        screenshot(win, u"versions-need-key"_s);

        // The same key again does not fit; the right one does and is remembered.
        QMetaObject::invokeMethod(panel, "verify", Q_ARG(QVariant, old), Q_ARG(QVariant, newKey), Q_ARG(QVariant, true));
        QTRY_VERIFY_WITH_TIMEOUT(panel->property("keyErrors").toMap().contains(old), 5000);
        QMetaObject::invokeMethod(panel, "verify", Q_ARG(QVariant, old), Q_ARG(QVariant, oldAgain), Q_ARG(QVariant, true));
        QTRY_COMPARE_WITH_TIMEOUT(found(old).value(u"mode"_s).toString(), u"sseC"_s, 5000);
        QCOMPARE(found(old).value(u"keyId"_s).toString(), oldAgain);
        QVERIFY(!panel->property("keyErrors").toMap().contains(old));
        screenshot(win, u"versions-key-remembered"_s);

        // Remembered by the backend: a fresh listing already says so.
        QCOMPARE(listedKey(1), oldAgain);
        QCOMPARE(listedKey(0), newKey);
    }

    // Encryption keys: the import dialog examines the key before importing
    // (incomplete, duplicate, no backup confirmed); the keys page shows where
    // a key is used; a bucket gets its own keys in the settings.
    void encryptionKeys()
    {
        // Over TLS: customer keys go over HTTPS only (over HTTP there is no Encryption tab).
        RpcError cerr;
        const QString conn = TestEnv::call(m_backend, u"connection.create"_s, TestEnv::standTlsConnection(), &cerr).toObject().value(u"id"_s).toString();
        QVERIFY2(!cerr.isError(), qPrintable(cerr.message));
        const QString bucket = TestEnv::versionedFixture(m_backend, conn, {});
        QVERIFY(!bucket.isEmpty());
        auto cleanup = qScopeGuard([&] {
            TestEnv::dropBucket(m_backend, conn, bucket);
            TestEnv::call(m_backend, u"connection.delete"_s, {{u"id"_s, conn}});
        });

        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QObject *win = engine.rootObjects().first();
        QMetaObject::invokeMethod(win, "showKeys");
        QObject *list = waitFor(win, u"keyList"_s);
        QVERIFY(list);
        QObject *dialog = waitFor(win, u"keyImportDialog"_s);
        QVERIFY(dialog);

        const QString material = u"11"_s.repeated(32); // 256 bits as hex
        auto fill = [&](const QString &name, const QString &key, bool haveCopy) {
            QMetaObject::invokeMethod(dialog, "open");
            QTRY_VERIFY(dialog->property("opened").toBool());
            waitFor(win, u"keyNameField"_s)->setProperty("text", name);
            waitFor(win, u"keyMaterialField"_s)->setProperty("text", key);
            waitFor(win, u"keyHaveCopy"_s)->setProperty("checked", haveCopy);
        };

        // A key that was not copied whole is recognized as such: the backend's
        // key.check answers with the bits it found.
        fill(u"Backups"_s, u"11"_s.repeated(24), true);
        QTRY_COMPARE(dialog->property("inspection").toMap().value(u"bits"_s).toInt(), 192);
        QTRY_VERIFY(waitFor(win, u"keyProblem"_s)->property("visible").toBool());
        QVERIFY(waitFor(win, u"keyProblem"_s)->property("text").toString().contains(u"256"_s));
        QVERIFY(!waitFor(win, u"keyRecognized"_s)->property("visible").toBool());
        QVERIFY(!dialog->property("valid").toBool());
        screenshot(win, u"keys-import-invalid"_s);
        QMetaObject::invokeMethod(dialog, "close");

        // Whole key, but no backup confirmed: still not importable.
        fill(u"Backups"_s, material.left(30) + u"\n  "_s + material.mid(30), false);
        QTRY_VERIFY(waitFor(win, u"keyRecognized"_s)->property("visible").toBool());
        QVERIFY(!waitFor(win, u"keyProblem"_s)->property("visible").toBool());
        QVERIFY(!dialog->property("valid").toBool());
        waitFor(win, u"keyHaveCopy"_s)->setProperty("checked", true);
        QVERIFY(dialog->property("valid").toBool());
        screenshot(win, u"keys-import-valid"_s);
        const QString shownFingerprint = dialog->property("inspection").toMap().value(u"fingerprint"_s).toString();
        QCOMPARE(shownFingerprint.size(), 16);
        QMetaObject::invokeMethod(dialog, "submit");
        QTRY_COMPARE_WITH_TIMEOUT(list->property("count").toInt(), 1, 5000);

        // The fingerprint shown before the import is the one the backend stores.
        const QJsonArray keys = TestEnv::call(m_backend, u"key.list"_s, {}).toObject().value(u"items"_s).toArray();
        QCOMPARE(keys.size(), 1);
        const QString keyId = keys.at(0).toObject().value(u"id"_s).toString();
        QCOMPARE(keys.at(0).toObject().value(u"fingerprint"_s).toString(), shownFingerprint);
        auto removeKey = qScopeGuard([&] {
            TestEnv::call(m_backend, u"key.clearDefault"_s, {{u"connectionId"_s, conn}, {u"bucket"_s, bucket}});
            TestEnv::call(m_backend, u"key.delete"_s, {{u"id"_s, keyId}});
        });

        // The same key again, under a name that is taken: refused before anything is sent.
        fill(u"Backups"_s, material, true);
        QTRY_VERIFY(waitFor(win, u"keyProblem"_s)->property("visible").toBool());
        QVERIFY(waitFor(win, u"keyProblem"_s)->property("text").toString().contains(u"Backups"_s));
        QVERIFY(waitFor(win, u"keyNameProblem"_s)->property("visible").toBool());
        QVERIFY(!dialog->property("valid").toBool());
        screenshot(win, u"keys-import-duplicate"_s);
        QMetaObject::invokeMethod(dialog, "close");
        QCOMPARE(list->property("count").toInt(), 1);

        // Bucket settings: the bucket follows its connection until it gets its own key.
        QMetaObject::invokeMethod(win, "showBucketSettings", Q_ARG(QVariant, conn), Q_ARG(QVariant, bucket), Q_ARG(QVariant, QString()));
        QObject *tabButton = waitFor(win, u"tab-sseC"_s);
        QVERIFY(tabButton);
        QMetaObject::invokeMethod(tabButton, "clicked");
        QObject *tab = waitFor(win, u"encryptionTab"_s);
        QVERIFY(tab);
        QTRY_VERIFY(!tab->property("loading").toBool());
        QVERIFY(tab->property("inherits").toBool());
        QVERIFY(!waitFor(win, u"encryptionWarning"_s)->property("visible").toBool());

        QMetaObject::invokeMethod(tab, "setKey", Q_ARG(QVariant, bucket), Q_ARG(QVariant, keyId));
        QTRY_VERIFY_WITH_TIMEOUT(!tab->property("inherits").toBool(), 5000);
        QTRY_COMPARE(waitFor(win, u"bucketKey"_s)->property("currentIndex").toInt(), 1);
        QCOMPARE(waitFor(win, u"bucketKey"_s)->property("currentText").toString(), u"Backups"_s);
        QCOMPARE(waitFor(win, u"connectionKey"_s)->property("currentIndex").toInt(), 0);
        QVERIFY(waitFor(win, u"encryptionWarning"_s)->property("visible").toBool());
        screenshot(win, u"bucket-settings-encryption"_s);

        // A bucket whose encryption settings block SSE-C (Amazon S3's default for
        // new buckets) keeps the tab and says why keys will not work there.
        QVERIFY(!waitFor(win, u"sseCBlocked"_s)->property("visible").toBool());
        QVariantMap blocked = profile(conn, bucket);
        setFeature(blocked, u"sseC"_s, u"disabled"_s, u"sseCBlockedByBucket"_s);
        prime(engine, conn, bucket, blocked);
        QVERIFY(waitFor(win, u"tab-sseC"_s));
        QTRY_VERIFY(waitFor(win, u"sseCBlocked"_s)->property("visible").toBool());
        QVERIFY(waitFor(win, u"sseCBlocked"_s)->property("text").toString().contains(u"encryption settings block customer keys"_s));
        screenshot(win, u"bucket-settings-sseC-blocked"_s);
        const QJsonArray defaults = TestEnv::call(m_backend, u"key.defaults"_s, {{u"connectionId"_s, conn}}).toObject().value(u"items"_s).toArray();
        QCOMPARE(defaults.size(), 1);
        QCOMPARE(defaults.at(0).toObject().value(u"bucket"_s).toString(), bucket);
        QCOMPARE(defaults.at(0).toObject().value(u"keyId"_s).toString(), keyId);

        // Back on the keys page the key shows where it is used and cannot be deleted.
        QObject *keysPage = waitFor(win, u"keysPage"_s);
        QVERIFY(keysPage);
        QMetaObject::invokeMethod(keysPage, "load");
        QTRY_COMPARE_WITH_TIMEOUT(keysPage->property("selected").toMap().value(u"uses"_s).toList().size(), 1, 5000);
        QVERIFY(!waitFor(win, u"keyDelete"_s)->property("enabled").toBool());
        QMetaObject::invokeMethod(win, "showKeys"); // on top again, for the screenshot
        screenshot(win, u"keys-page"_s);

        QMetaObject::invokeMethod(tab, "followConnection");
        QTRY_VERIFY_WITH_TIMEOUT(tab->property("inherits").toBool(), 5000);
        QCOMPARE(waitFor(win, u"bucketKey"_s)->property("currentIndex").toInt(), 0);
    }

    // AWS opens regions faster than the preset list grows: a region typed in
    // is kept, also when an existing connection is opened again.
    void connectionFormTypedRegion()
    {
        QQmlEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        auto win = load(engine, R"(
            import QtQuick
            import org.kde.kirigami as Kirigami
            import org.octobucket.app
            Kirigami.ApplicationWindow {
                width: 1200; height: 900; visible: true
                pageStack.initialPage: ConnectionPage { objectName: "connectionPage" }
            })");
        QVERIFY(win);
        QObject *page = waitFor(win.get(), u"connectionPage"_s);
        QTRY_VERIFY_WITH_TIMEOUT(page->property("loaded").toBool(), 5000);
        QMetaObject::invokeMethod(waitFor(win.get(), u"provider-aws"_s), "clicked");
        QObject *region = waitFor(win.get(), u"field-region"_s);
        QObject *form = waitFor(win.get(), u"schemaSettings"_s);
        QVERIFY(form && region);
        auto current = [&] { return form->property("settings").toMap().value(u"region"_s).toString(); };
        QCOMPARE(current(), u"eu-central-1"_s); // the preset's default, from the list

        region->setProperty("editText", u"ap-east-2"_s);
        QMetaObject::invokeMethod(region, "accepted");
        QCOMPARE(current(), u"ap-east-2"_s);

        const QVariantMap settings{{u"region"_s, u"ap-east-2"_s}, {u"accessKeyId"_s, u"AK"_s}, {u"endpoint"_s, QString()},
                                   {u"pathStyle"_s, false}};
        const QVariantMap stored{{u"provider"_s, u"aws"_s}, {u"kind"_s, u"s3"_s}, {u"name"_s, u"sovereign"_s},
                                 {u"settings"_s, settings}, {u"secrets"_s, QStringList{u"secretAccessKey"_s}}};
        QMetaObject::invokeMethod(page, "fill", Q_ARG(QVariant, stored));
        QCOMPARE(current(), u"ap-east-2"_s);
        QVariantMap listed = stored;
        QVariantMap listedSettings = settings;
        listedSettings.insert(u"region"_s, u"eusc-de-east-1"_s);
        listed.insert(u"settings"_s, listedSettings);
        QMetaObject::invokeMethod(page, "fill", Q_ARG(QVariant, listed));
        QCOMPARE(current(), u"eusc-de-east-1"_s);
        QVERIFY(region->property("currentIndex").toInt() >= 0);
    }

    // A saved connection keeps an endpoint of its own, editable, where the
    // preset would derive another; the stored secret is not asked again.
    void connectionFormEditKeepsOwnEndpoint()
    {
        QJsonObject draft{{u"name"_s, u"own-endpoint"_s}, {u"provider"_s, u"hetzner"_s},
                          {u"settings"_s, QJsonObject{{u"endpoint"_s, u"https://own.example.com"_s}, {u"region"_s, u"nbg1"_s},
                                                      {u"accessKeyId"_s, u"AK"_s}}},
                          {u"secrets"_s, QJsonObject{{u"secretAccessKey"_s, u"s"_s}}}};
        RpcError err;
        const QString id = TestEnv::call(m_backend, u"connection.create"_s, draft, &err).toObject().value(u"id"_s).toString();
        QVERIFY2(!err.isError(), qPrintable(err.message));
        auto cleanup = qScopeGuard([&] { TestEnv::call(m_backend, u"connection.delete"_s, {{u"id"_s, id}}); });

        QQmlEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        const QString qml = QString::fromUtf8(R"(
            import QtQuick
            import org.kde.kirigami as Kirigami
            import org.octobucket.app
            Kirigami.ApplicationWindow {
                width: 1200; height: 900; visible: true
                pageStack.initialPage: ConnectionPage { objectName: "connectionPage"; connectionId: "%1" }
            })").arg(id);
        auto win = load(engine, qml.toUtf8());
        QObject *page = waitFor(win.get(), u"connectionPage"_s);
        QTRY_VERIFY_WITH_TIMEOUT(page->property("loaded").toBool(), 5000);
        QObject *endpoint = waitFor(win.get(), u"field-endpoint"_s);
        QTRY_VERIFY(!page->property("resolving").toBool());
        QCOMPARE(endpoint->property("text").toString(), u"https://own.example.com"_s);
        QTRY_VERIFY(!endpoint->property("readOnly").toBool());
        QTRY_VERIFY(waitFor(win.get(), u"saveButton"_s)->property("enabled").toBool());
    }

    // Connections of an earlier version are not carried over, and the
    // connection list says so.
    void legacyConnectionsReported()
    {
        QTemporaryDir dir;
        QVERIFY(dir.isValid());
        QFile v1(dir.filePath(u"connections.json"_s));
        QVERIFY(v1.open(QIODevice::WriteOnly));
        v1.write("{\"version\":1,\"connections\":[{\"id\":\"old\",\"name\":\"old\",\"provider\":\"minio\"}]}");
        v1.close();
        BackendProcess other{nullptr};
        const bool started = TestEnv::startBackend(other, dir);
        qputenv("OCTOD_CONFIG_DIR", m_cfg.path().toUtf8());
        QVERIFY(started);
        ConnectionModel model;
        model.setBackend(&other);
        model.reload();
        QTRY_VERIFY(model.legacyIgnored());
        QCOMPARE(model.count(), 0);
        QVERIFY(QFile::exists(dir.filePath(u"connections.v1.json"_s)));
    }

    // R2 preset: account ID builds the endpoint; the capability card shows
    // features R2 does not offer (they are hidden elsewhere).
    void connectionFormR2()
    {
        QQmlEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        auto win = load(engine, R"(
            import QtQuick
            import org.kde.kirigami as Kirigami
            import org.octobucket.app
            Kirigami.ApplicationWindow {
                width: 1400; height: 900; visible: true
                pageStack.initialPage: ConnectionPage { objectName: "connectionPage" }
            })");
        QObject *page = waitFor(win.get(), u"connectionPage"_s);
        QTRY_VERIFY(page->property("loaded").toBool());
        QObject *r2 = waitFor(win.get(), u"provider-r2"_s);
        QVERIFY(r2);
        QMetaObject::invokeMethod(r2, "clicked");
        QObject *account = waitFor(win.get(), u"field-params.accountId"_s);
        QVERIFY(account->property("visible").toBool());
        QCOMPARE(waitFor(win.get(), u"field-endpoint"_s)->property("text").toString(), QString());
        // a value that would move the endpoint to another host derives none
        account->setProperty("text", u"evil.example/"_s);
        QMetaObject::invokeMethod(account, "textEdited");
        QTRY_COMPARE(waitFor(win.get(), u"hint-params.accountId"_s)->property("text").toString(),
                     u"An account ID is 32 characters: digits 0–9 and letters a–f."_s);
        QCOMPARE(waitFor(win.get(), u"field-endpoint"_s)->property("text").toString(), QString());
        account->setProperty("text", u"0123456789abcdef0123456789abcdef"_s);
        QMetaObject::invokeMethod(account, "textEdited");
        QTRY_COMPARE(waitFor(win.get(), u"field-endpoint"_s)->property("text").toString(), u"https://0123456789abcdef0123456789abcdef.r2.cloudflarestorage.com"_s);
        // the jurisdiction picks the endpoint of its own buckets
        QObject *jurisdiction = waitFor(win.get(), u"field-params.jurisdiction"_s);
        QVERIFY(jurisdiction->property("visible").toBool());
        QCOMPARE(jurisdiction->property("currentIndex").toInt(), 0);
        jurisdiction->setProperty("currentIndex", 1);
        QMetaObject::invokeMethod(jurisdiction, "activated", Q_ARG(int, 1));
        QTRY_COMPARE(waitFor(win.get(), u"field-endpoint"_s)->property("text").toString(), u"https://0123456789abcdef0123456789abcdef.eu.r2.cloudflarestorage.com"_s);
        // capabilities load asynchronously and replace the previous provider's rows
        auto capStatus = [&](const QString &id) {
            QObject *o = findByName(win.get(), u"cap-"_s + id);
            return o ? o->property("status").toString() : QString();
        };
        QTRY_COMPARE_WITH_TIMEOUT(capStatus(u"versioning"_s), u"unsupported"_s, 5000);
        QCOMPARE(capStatus(u"policies"_s), u"unsupported"_s);
        QCOMPARE(capStatus(u"buckets"_s), u"supported"_s);
        screenshot(win.get(), u"connection-r2"_s);
    }

    // The S3 form is the schema form: what sets providers apart is data of
    // their descriptors (a list of regions or a text, the SDK's endpoint or
    // one to enter), and "Advanced" is a section folded for a new connection.
    void connectionFormSchemaS3()
    {
        QQmlEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        auto win = load(engine, R"(
            import QtQuick
            import org.kde.kirigami as Kirigami
            import org.octobucket.app
            Kirigami.ApplicationWindow {
                width: 1200; height: 900; visible: true
                pageStack.initialPage: ConnectionPage { objectName: "connectionPage" }
            })");
        QObject *page = waitFor(win.get(), u"connectionPage"_s);
        QTRY_VERIFY(page->property("loaded").toBool());

        QMetaObject::invokeMethod(waitFor(win.get(), u"provider-aws"_s), "clicked");
        QObject *region = waitFor(win.get(), u"field-region"_s);
        QVERIFY(region && region->property("editable").toBool());
        QObject *endpoint = waitFor(win.get(), u"field-endpoint"_s);
        QCOMPARE(endpoint->property("placeholderText").toString(), u"Default for the region"_s);
        QVERIFY(!endpoint->property("readOnly").toBool());
        QVERIFY(!findByName(win.get(), u"edit-endpoint"_s));
        QVERIFY(waitFor(win.get(), u"secretsNote"_s));
        QObject *advanced = waitFor(win.get(), u"section-advanced"_s);
        QVERIFY(advanced && !advanced->property("checked").toBool());
        QObject *insecure = waitFor(win.get(), u"field-insecureTls"_s);
        QVERIFY(!insecure->property("visible").toBool());
        QVERIFY(!waitFor(win.get(), u"field-pathStyle"_s)->property("checked").toBool());
        advanced->setProperty("checked", true);
        QMetaObject::invokeMethod(advanced, "toggled");
        QTRY_VERIFY(insecure->property("visible").toBool());
        QVERIFY(!findByName(win.get(), u"warning-insecureTls"_s));
        insecure->setProperty("checked", true);
        QMetaObject::invokeMethod(insecure, "toggled");
        QTRY_VERIFY(findByName(win.get(), u"warning-insecureTls"_s));

        // Other S3-compatible: the endpoint is the user's to enter; its problem
        // shows once the field was touched.
        QMetaObject::invokeMethod(waitFor(win.get(), u"provider-custom"_s), "clicked");
        endpoint = waitFor(win.get(), u"field-endpoint"_s);
        QCOMPARE(endpoint->property("placeholderText").toString(), u"https://s3.example.com"_s);
        QCOMPARE(waitFor(win.get(), u"field-region"_s)->property("text").toString(), u"us-east-1"_s);
        QVERIFY(waitFor(win.get(), u"field-pathStyle"_s)->property("checked").toBool());
        waitFor(win.get(), u"nameField"_s)->setProperty("text", u"custom"_s);
        waitFor(win.get(), u"field-accessKeyId"_s)->setProperty("text", TestEnv::rootKey());
        waitFor(win.get(), u"field-secretAccessKey"_s)->setProperty("text", TestEnv::rootSecret());
        QTRY_VERIFY(!page->property("resolving").toBool());
        QVERIFY(!page->property("canSave").toBool());
        QVERIFY(!page->property("canTest").toBool());
        QVERIFY(!findByName(win.get(), u"hint-endpoint"_s));
        endpoint->setProperty("text", u"x"_s);
        endpoint->setProperty("text", QString());
        QTRY_COMPARE(waitFor(win.get(), u"hint-endpoint"_s)->property("text").toString(), u"Enter the endpoint."_s);
        endpoint->setProperty("text", TestEnv::endpoint());
        QTRY_VERIFY(page->property("canSave").toBool());
        QVERIFY(page->property("canTest").toBool());
        // Without a name a draft can be tested, not saved.
        waitFor(win.get(), u"nameField"_s)->setProperty("text", QString());
        QTRY_VERIFY(!page->property("resolving").toBool());
        QVERIFY(!page->property("canSave").toBool());
        QVERIFY(page->property("canTest").toBool());
    }

    // Editing an R2 connection: its params and the derived endpoint come
    // back, the stored secret is kept without asking for it again.
    void connectionFormEditR2KeepsSecret()
    {
        QJsonObject draft{{u"name"_s, u"r2-eu"_s}, {u"provider"_s, u"r2"_s},
                          {u"settings"_s, QJsonObject{{u"params"_s, QJsonObject{{u"accountId"_s, u"0123456789abcdef0123456789abcdef"_s},
                                                                                  {u"jurisdiction"_s, u"eu"_s}}},
                                                      {u"accessKeyId"_s, u"AK"_s}}},
                          {u"secrets"_s, QJsonObject{{u"secretAccessKey"_s, u"kept-secret"_s}}}};
        RpcError err;
        const QString id = TestEnv::call(m_backend, u"connection.create"_s, draft, &err).toObject().value(u"id"_s).toString();
        QVERIFY2(!err.isError(), qPrintable(err.message));
        auto cleanup = qScopeGuard([&] { TestEnv::call(m_backend, u"connection.delete"_s, {{u"id"_s, id}}); });

        QQmlEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        const QString qml = QString::fromUtf8(R"(
            import QtQuick
            import org.kde.kirigami as Kirigami
            import org.octobucket.app
            Kirigami.ApplicationWindow {
                width: 1200; height: 900; visible: true
                pageStack.initialPage: ConnectionPage { objectName: "connectionPage"; connectionId: "%1" }
            })").arg(id);
        auto win = load(engine, qml.toUtf8());
        QObject *page = waitFor(win.get(), u"connectionPage"_s);
        QTRY_VERIFY_WITH_TIMEOUT(page->property("loaded").toBool(), 5000);
        QTRY_VERIFY(!page->property("resolving").toBool());
        QCOMPARE(waitFor(win.get(), u"field-params.accountId"_s)->property("text").toString(), u"0123456789abcdef0123456789abcdef"_s);
        QCOMPARE(waitFor(win.get(), u"field-params.jurisdiction"_s)->property("currentIndex").toInt(), 1);
        QObject *endpoint = waitFor(win.get(), u"field-endpoint"_s);
        QTRY_VERIFY(endpoint->property("readOnly").toBool());
        QCOMPARE(endpoint->property("text").toString(), u"https://0123456789abcdef0123456789abcdef.eu.r2.cloudflarestorage.com"_s);
        QCOMPARE(waitFor(win.get(), u"hint-endpoint"_s)->property("text").toString(), u"Filled in from the account ID."_s);
        QCOMPARE(waitFor(win.get(), u"field-secretAccessKey"_s)->property("placeholderText").toString(), u"Unchanged"_s);
        QObject *advanced = waitFor(win.get(), u"section-advanced"_s);
        QVERIFY(advanced && !advanced->property("checked").toBool());

        QObject *save = waitFor(win.get(), u"saveButton"_s);
        QTRY_VERIFY(save->property("enabled").toBool());
        QMetaObject::invokeMethod(save, "clicked");
        QTRY_VERIFY_WITH_TIMEOUT(!page->property("saving").toBool(), 5000);
        QCOMPARE(page->property("saveError").toString(), QString());
        const QJsonObject saved = TestEnv::call(m_backend, u"connection.get"_s, {{u"id"_s, id}}).toObject();
        QCOMPARE(saved.value(u"settings"_s).toObject().value(u"params"_s).toObject().value(u"jurisdiction"_s).toString(), u"eu"_s);
        QCOMPARE(saved.value(u"settings"_s).toObject().value(u"endpoint"_s).toString(), u"https://0123456789abcdef0123456789abcdef.eu.r2.cloudflarestorage.com"_s);
        const QJsonObject dump = TestEnv::call(m_backend, u"debug.keyringDump"_s, {}).toObject();
        QCOMPARE(dump.value(id + u"/secretAccessKey"_s).toString(), u"kept-secret"_s);
    }

    // A stored session token opens "Advanced" by itself and can be removed.
    void connectionFormClearsSessionToken()
    {
        QJsonObject draft{{u"name"_s, u"with-token"_s}, {u"provider"_s, u"rustfs"_s},
                          {u"settings"_s, QJsonObject{{u"endpoint"_s, TestEnv::endpoint()}, {u"accessKeyId"_s, TestEnv::rootKey()}}},
                          {u"secrets"_s, QJsonObject{{u"secretAccessKey"_s, TestEnv::rootSecret()}, {u"sessionToken"_s, u"tok"_s}}}};
        RpcError err;
        const QString id = TestEnv::call(m_backend, u"connection.create"_s, draft, &err).toObject().value(u"id"_s).toString();
        QVERIFY2(!err.isError(), qPrintable(err.message));
        auto cleanup = qScopeGuard([&] { TestEnv::call(m_backend, u"connection.delete"_s, {{u"id"_s, id}}); });

        QQmlEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        const QString qml = QString::fromUtf8(R"(
            import QtQuick
            import org.kde.kirigami as Kirigami
            import org.octobucket.app
            Kirigami.ApplicationWindow {
                width: 1200; height: 900; visible: true
                pageStack.initialPage: ConnectionPage { objectName: "connectionPage"; connectionId: "%1" }
            })").arg(id);
        auto win = load(engine, qml.toUtf8());
        QObject *page = waitFor(win.get(), u"connectionPage"_s);
        QTRY_VERIFY_WITH_TIMEOUT(page->property("loaded").toBool(), 5000);
        QObject *advanced = waitFor(win.get(), u"section-advanced"_s);
        QVERIFY(advanced && advanced->property("checked").toBool());
        QObject *token = waitFor(win.get(), u"field-sessionToken"_s);
        QVERIFY(token->property("visible").toBool());
        QCOMPARE(token->property("placeholderText").toString(), u"Unchanged"_s);
        QObject *clear = waitFor(win.get(), u"clear-sessionToken"_s);
        QVERIFY(clear && clear->property("visible").toBool());
        QCOMPARE(clear->property("text").toString(), u"Remove the stored session token"_s);
        clear->setProperty("checked", true);
        QMetaObject::invokeMethod(clear, "toggled");

        QObject *save = waitFor(win.get(), u"saveButton"_s);
        QTRY_VERIFY(save->property("enabled").toBool());
        QMetaObject::invokeMethod(save, "clicked");
        QTRY_VERIFY_WITH_TIMEOUT(!page->property("saving").toBool(), 5000);
        QCOMPARE(page->property("saveError").toString(), QString());
        const QJsonObject saved = TestEnv::call(m_backend, u"connection.get"_s, {{u"id"_s, id}}).toObject();
        QCOMPARE(saved.value(u"secrets"_s).toArray(), QJsonArray{u"secretAccessKey"_s});
    }

    // Governance-retained version: plain delete is refused, bypass with a
    // typed confirmation deletes it.
    void governanceBypassFromHistory()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        const QPair<QString, QString> fixture = TestEnv::lockedFixture(m_backend, conn, u"wal/0001.bin"_s);
        const QString bucket = fixture.first;
        const QString versionId = fixture.second;
        QVERIFY(!bucket.isEmpty() && !versionId.isEmpty());
        auto cleanup = qScopeGuard([&] { TestEnv::dropBucket(m_backend, conn, bucket); });
        RpcError err;
        TestEnv::call(m_backend, u"object.putRetention"_s, {{u"connectionId"_s, conn}, {u"bucket"_s, bucket}, {u"key"_s, u"wal/0001.bin"_s},
            {u"versionId"_s, versionId}, {u"mode"_s, u"GOVERNANCE"_s}, {u"retainUntil"_s, QDateTime::currentDateTimeUtc().addSecs(3600).toString(Qt::ISODate)}}, &err);
        QVERIFY2(!err.isError(), qPrintable(err.message));

        QQmlEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        const QString qml = QString::fromUtf8(R"(
            import QtQuick
            import org.kde.kirigami as Kirigami
            import org.octobucket.app
            Kirigami.ApplicationWindow {
                width: 900; height: 800; visible: true
                VersionHistoryPanel { objectName: "history"; anchors.fill: parent; connectionId: "%1"; bucket: "%2"; key: "wal/0001.bin"; objectLock: true }
            })").arg(conn, bucket);
        auto win = load(engine, qml.toUtf8());
        QObject *panel = waitFor(win.get(), u"history"_s);
        QVERIFY(panel);
        QTRY_COMPARE_WITH_TIMEOUT(waitFor(win.get(), u"historyList"_s)->property("count").toInt(), 1, 5000);
        // the version says what keeps it from being deleted
        QTRY_VERIFY_WITH_TIMEOUT(waitFor(win.get(), u"versionLockText"_s)->property("text").toString().startsWith(u"GOVERNANCE until"_s), 5000);
        screenshot(win.get(), u"history-retention"_s);
        QMetaObject::invokeMethod(panel, "deleteVersion", Q_ARG(QVariant, versionId));
        QTRY_COMPARE_WITH_TIMEOUT(panel->property("governanceVersion").toString(), versionId, 5000);
        // the panel offers the bypass because of the backend's detail, not the message text
        RpcError locked;
        TestEnv::call(m_backend, u"object.deleteVersion"_s, {{u"connectionId"_s, conn}, {u"bucket"_s, bucket}, {u"key"_s, u"wal/0001.bin"_s},
            {u"versionId"_s, versionId}}, &locked);
        QCOMPARE(locked.kind, u"locked"_s);
        QCOMPARE(locked.detail, u"governanceRetention"_s);
        screenshot(win.get(), u"governance-locked"_s);

        QObject *confirm = waitFor(win.get(), u"confirmBypass"_s);
        QMetaObject::invokeMethod(confirm, "open");
        QTRY_VERIFY(confirm->property("opened").toBool());
        QVERIFY(!confirm->property("canConfirm").toBool());
        QObject *field = nullptr;
        for (QObject *o : confirm->findChildren<QObject *>()) {
            if (o->objectName() == u"confirmField"_s) {
                field = o;
            }
        }
        QVERIFY(field);
        field->setProperty("text", u"wal/0001.bin"_s);
        QVERIFY(confirm->property("canConfirm").toBool());
        QMetaObject::invokeMethod(field, "accepted");
        QTRY_COMPARE_WITH_TIMEOUT(waitFor(win.get(), u"historyList"_s)->property("count").toInt(), 0, 5000);
        QCOMPARE(panel->property("governanceVersion").toString(), QString());
    }

    // The code editor of the policy tab: indentation follows the brackets as
    // you type, Tab indents, search counts and selects the matches, and a
    // line can be marked as wrong.
    void codeEditor()
    {
        QQmlEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        auto root = load(engine, R"(
            import QtQuick
            import org.kde.kirigami as Kirigami
            import org.octobucket.app
            Kirigami.ApplicationWindow {
                width: 700; height: 420; visible: true
                CodeEditor { objectName: "ed"; anchors.fill: parent; anchors.margins: 12; syntax: "JSON" }
            })");
        QVERIFY(root);
        auto *win = qobject_cast<QQuickWindow *>(root.get());
        QVERIFY(win);
        QObject *ed = waitFor(win, u"ed"_s);
        QObject *area = waitFor(win, u"codeEditorArea"_s);
        win->requestActivate();
        QVERIFY(QTest::qWaitForWindowActive(win));
        QMetaObject::invokeMethod(area, "forceActiveFocus");
        QTRY_VERIFY(area->property("activeFocus").toBool());
        auto type = [&](const QString &text) {
            for (const QChar c : text)
                QTest::keyClick(win, c.toLatin1());
        };

        type(u"{"_s);
        QTest::keyClick(win, Qt::Key_Return);
        type(u"\"a\": ["_s);
        QTest::keyClick(win, Qt::Key_Return);
        type(u"1"_s);
        QTest::keyClick(win, Qt::Key_Return);
        type(u"]"_s);
        QTest::keyClick(win, Qt::Key_Return);
        type(u"}"_s);
        QCOMPARE(ed->property("text").toString(), u"{\n  \"a\": [\n    1\n  ]\n}"_s);

        // Enter between brackets opens an indented line between them
        ed->setProperty("text", u"{}"_s);
        area->setProperty("cursorPosition", 1);
        QTest::keyClick(win, Qt::Key_Return);
        QCOMPARE(ed->property("text").toString(), u"{\n  \n}"_s);
        QCOMPARE(area->property("cursorPosition").toInt(), 4);

        // Tab indents the selected lines, Shift+Tab takes the indent back
        ed->setProperty("text", u"a\nb"_s);
        QMetaObject::invokeMethod(area, "selectAll");
        QTest::keyClick(win, Qt::Key_Tab);
        QCOMPARE(ed->property("text").toString(), u"  a\n  b"_s);
        QTest::keyClick(win, Qt::Key_Backtab, Qt::ShiftModifier);
        QCOMPARE(ed->property("text").toString(), u"a\nb"_s);

        // search: Ctrl+F, the count, Enter goes to the next match
        QMetaObject::invokeMethod(area, "deselect");
        ed->setProperty("text", u"{\n  \"Action\": \"s3:GetObject\",\n  \"Other\": \"s3:PutObject\"\n}"_s);
        area->setProperty("cursorPosition", 0);
        QTest::keyClick(win, Qt::Key_F, Qt::ControlModifier);
        QTRY_VERIFY(ed->property("searching").toBool());
        QObject *field = waitFor(win, u"editorSearchField"_s);
        QTRY_VERIFY(field->property("activeFocus").toBool());
        type(u"OBJECT"_s);
        QTRY_COMPARE(ed->property("matches").toList().size(), 2);
        QCOMPARE(area->property("selectedText").toString(), u"Object"_s);
        QCOMPARE(ed->property("currentMatch").toInt(), 0);
        QTest::keyClick(win, Qt::Key_Return);
        QCOMPARE(ed->property("currentMatch").toInt(), 1);
        QCOMPARE(waitFor(win, u"editorSearchCount"_s)->property("text").toString(), u"2 of 2"_s);
        ed->setProperty("errorLine", 3);
        QTest::qWait(200);
        screenshot(win, u"code-editor"_s);
        QTest::keyClick(win, Qt::Key_Escape);
        QTRY_VERIFY(!ed->property("searching").toBool());
        QTRY_VERIFY(area->property("activeFocus").toBool());
    }

    // Deleting a non-empty bucket: "Let the provider empty it" adds lifecycle
    // rules, the dialog then shows the running emptying and can stop it;
    // "Delete everything now" empties and deletes; an empty bucket is deleted directly.
    void bucketDeleteDialog()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        const QString bucket = TestEnv::versionedFixture(m_backend, conn, {u"gone.txt"_s}, {u"a.txt"_s});
        QVERIFY(!bucket.isEmpty());
        auto cleanup = qScopeGuard([&] { TestEnv::dropBucket(m_backend, conn, bucket); });

        QQmlEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        auto win = load(engine, R"(
            import QtQuick
            import org.kde.kirigami as Kirigami
            import org.octobucket.app
            Kirigami.ApplicationWindow {
                id: w
                width: 900; height: 800; visible: true
                property int deletedCount: 0
                BucketDeleteDialog { objectName: "dlg"; onDeleted: w.deletedCount++ }
            })");
        QVERIFY(win);
        QObject *dlg = waitFor(win.get(), u"dlg"_s);
        QObject *field = waitFor(win.get(), u"confirmField"_s);
        auto ask = [&](const QString &name) {
            QMetaObject::invokeMethod(dlg, "ask", Q_ARG(QVariant, conn), Q_ARG(QVariant, name), Q_ARG(QVariant, false));
            QTRY_VERIFY_WITH_TIMEOUT(dlg->property("phase").toString() != u"loading"_s, 5000);
        };

        ask(bucket);
        QCOMPARE(dlg->property("phase").toString(), u"full"_s);
        QMetaObject::invokeMethod(waitFor(win.get(), u"choice-lifecycle"_s), "clicked");
        QCOMPARE(dlg->property("choice").toString(), u"lifecycle"_s);
        QVERIFY(!dlg->property("canConfirm").toBool());
        field->setProperty("text", bucket);
        QVERIFY(dlg->property("canConfirm").toBool());
        screenshot(win.get(), u"bucket-delete-choice"_s);
        QMetaObject::invokeMethod(dlg, "confirm");
        QTRY_VERIFY2_WITH_TIMEOUT(dlg->property("phase").toString() == u"scheduled"_s, qPrintable(dlg->property("error").toString()), 5000);
        QCOMPARE(dlg->property("warnings").toStringList(), QStringList()); // RustFS keeps every emptying rule
        QTest::qWait(300);
        screenshot(win.get(), u"bucket-delete-scheduled"_s);
        QMetaObject::invokeMethod(dlg, "close");

        // reopened: emptying is running, scheduling again is not offered
        ask(bucket);
        QCOMPARE(dlg->property("phase").toString(), u"full"_s);
        QVERIFY(dlg->property("emptyState").toMap().value(u"scheduled"_s).toBool());
        QVERIFY(waitFor(win.get(), u"emptyingRunning"_s)->property("visible").toBool());
        QVERIFY(!waitFor(win.get(), u"choice-lifecycle"_s)->property("enabled").toBool());
        QMetaObject::invokeMethod(dlg, "stopEmptying");
        QTRY_VERIFY_WITH_TIMEOUT(!dlg->property("emptyState").toMap().value(u"scheduled"_s).toBool(), 5000);
        const QJsonArray rules = TestEnv::call(m_backend, u"bucket.getLifecycle"_s, {{u"connectionId"_s, conn}, {u"bucket"_s, bucket}})
                                     .toObject().value(u"rules"_s).toArray();
        QVERIFY2(rules.isEmpty(), "stop emptying removes the rules");

        // delete everything now
        QMetaObject::invokeMethod(waitFor(win.get(), u"choice-now"_s), "clicked");
        field->setProperty("text", bucket);
        QMetaObject::invokeMethod(dlg, "confirm");
        QTRY_COMPARE_WITH_TIMEOUT(win->property("deletedCount").toInt(), 1, 10000);
        RpcError err;
        TestEnv::call(m_backend, u"bucket.info"_s, {{u"connectionId"_s, conn}, {u"bucket"_s, bucket}}, &err);
        QVERIFY(err.isError()); // gone

        // an empty bucket: plain delete
        const QString empty = TestEnv::versionedFixture(m_backend, conn, {});
        auto cleanup2 = qScopeGuard([&] { TestEnv::dropBucket(m_backend, conn, empty); });
        ask(empty);
        QCOMPARE(dlg->property("phase").toString(), u"empty"_s);
        field->setProperty("text", empty);
        QMetaObject::invokeMethod(dlg, "confirm");
        QTRY_COMPARE_WITH_TIMEOUT(win->property("deletedCount").toInt(), 2, 10000);
    }

    // The bucket delete dialog shows only what belongs to the bucket it was
    // opened for, says why a delete did not happen and what was removed
    // before, takes a bucket as gone only when the backend confirms it, and
    // does not call an emptying scheduled that the provider did not confirm.
    void bucketDeleteDialogReplies()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        const QString full = TestEnv::versionedFixture(m_backend, conn, {}, {u"a.txt"_s});
        QVERIFY(!full.isEmpty());
        auto cleanup = qScopeGuard([&] { TestEnv::dropBucket(m_backend, conn, full); });
        const QString empty = TestEnv::versionedFixture(m_backend, conn, {});
        QVERIFY(!empty.isEmpty());
        auto cleanup2 = qScopeGuard([&] { TestEnv::dropBucket(m_backend, conn, empty); });

        QQmlEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        auto win = load(engine, R"(
            import QtQuick
            import org.kde.kirigami as Kirigami
            import org.octobucket.app
            Kirigami.ApplicationWindow {
                id: w
                width: 900; height: 800; visible: true
                property int deletedCount: 0
                property var phases: []
                BucketDeleteDialog {
                    objectName: "dlg"
                    onDeleted: w.deletedCount++
                    onPhaseChanged: w.phases = w.phases.concat([phase])
                }
            })");
        QVERIFY(win);
        QObject *dlg = waitFor(win.get(), u"dlg"_s);
        auto ask = [&](const QString &name) {
            QMetaObject::invokeMethod(dlg, "ask", Q_ARG(QVariant, conn), Q_ARG(QVariant, name), Q_ARG(QVariant, false));
        };
        auto phases = [&] { return win->property("phases").toStringList(); };

        // reopened for another bucket before the first answer: that answer is dropped
        ask(full);
        ask(empty);
        QTRY_VERIFY_WITH_TIMEOUT(dlg->property("phase").toString() != u"loading"_s, 5000);
        QTest::qWait(500);
        QCOMPARE(phases(), QStringList{u"empty"_s});

        // refused because the bucket was written to: why, and what was removed before
        const int seq = dlg->property("openSeq").toInt();
        dlg->setProperty("removed", 42);
        const QVariantMap notEmpty{{u"kind"_s, u"conflict"_s}, {u"detail"_s, u"bucketNotEmpty"_s}, {u"message"_s, u"BucketNotEmpty"_s}};
        QMetaObject::invokeMethod(dlg, "deleteDone", Q_ARG(QVariant, seq - 1), Q_ARG(QVariant, notEmpty));
        QCOMPARE(dlg->property("error").toString(), QString());
        QMetaObject::invokeMethod(dlg, "deleteDone", Q_ARG(QVariant, seq), Q_ARG(QVariant, notEmpty));
        const QString why = dlg->property("error").toString();
        QVERIFY2(why.startsWith(u"The bucket was not deleted: it is not empty."_s), qPrintable(why));
        QVERIFY2(why.contains(u"42 items were removed before that"_s), qPrintable(why));

        // "no such bucket" the backend did not confirm: not reported as deleted
        const QVariantMap unconfirmed{{u"kind"_s, u"conflict"_s}, {u"detail"_s, u"bucketGoneUnconfirmed"_s}, {u"message"_s, u"x"_s}};
        dlg->setProperty("removed", -1);
        QMetaObject::invokeMethod(dlg, "deleteDone", Q_ARG(QVariant, seq), Q_ARG(QVariant, unconfirmed));
        QVERIFY(dlg->property("error").toString().startsWith(u"The provider answered that the bucket does not exist, but did not confirm it"_s));
        QCOMPARE(win->property("deletedCount").toInt(), 0);
        QVERIFY(dlg->property("visible").toBool());

        // a bucket that is really gone: confirmed by the backend, the list drops it
        const QString gone = u"octo-gone-%1"_s.arg(QDateTime::currentMSecsSinceEpoch());
        ask(gone);
        QTRY_VERIFY_WITH_TIMEOUT(dlg->property("phase").toString() != u"loading"_s, 5000);
        waitFor(win.get(), u"confirmField"_s)->setProperty("text", gone);
        QMetaObject::invokeMethod(dlg, "confirm");
        QTRY_COMPARE_WITH_TIMEOUT(win->property("deletedCount").toInt(), 1, 10000);

        // emptying whose rules the provider did not show: not called scheduled
        ask(full);
        QTRY_VERIFY_WITH_TIMEOUT(dlg->property("phase").toString() != u"loading"_s, 5000);
        dlg->setProperty("warnings", QStringList{u"unconfirmed"_s});
        dlg->setProperty("phase", u"scheduled"_s);
        QCOMPARE(dlg->property("title").toString(), u"Emptying Not Confirmed"_s);
        QVERIFY(!waitFor(win.get(), u"emptyingScheduled"_s)->property("visible").toBool());
        QObject *warning = waitFor(win.get(), u"emptyWarning-unconfirmed"_s);
        QVERIFY(warning);
        QVERIFY(warning->property("text").toString().startsWith(u"The provider accepted the emptying rules"_s));
        screenshot(win.get(), u"bucket-delete-unconfirmed"_s);
    }

    // The delete dialog shows the real counts: every failure, not only the
    // listed ones, and what was deleted before an error stopped it.
    void deleteObjectsDialogCounts()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        const QString bucket = TestEnv::versionedFixture(m_backend, conn, {}, {u"a.txt"_s, u"b.txt"_s});
        QVERIFY(!bucket.isEmpty());
        auto cleanup = qScopeGuard([&] { TestEnv::dropBucket(m_backend, conn, bucket); });

        QQmlEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        auto win = load(engine, R"(
            import QtQuick
            import org.kde.kirigami as Kirigami
            import org.octobucket.app
            Kirigami.ApplicationWindow {
                id: w
                width: 900; height: 800; visible: true
                property int finishedCount: 0
                DeleteObjectsDialog { objectName: "dlg"; onFinished: w.finishedCount++ }
            })");
        QVERIFY(win);
        QObject *dlg = waitFor(win.get(), u"dlg"_s);
        dlg->setProperty("connectionId", conn);
        dlg->setProperty("bucket", bucket);
        const QVariantList none;

        // all deleted: the dialog closes, the listing behind it is refreshed
        const QVariantList both{u"a.txt"_s, u"b.txt"_s};
        QMetaObject::invokeMethod(dlg, "start", Q_ARG(QVariant, both), Q_ARG(QVariant, none));
        QMetaObject::invokeMethod(dlg, "run");
        QTRY_COMPARE_WITH_TIMEOUT(win->property("finishedCount").toInt(), 1, 10000);
        QTRY_VERIFY(!dlg->property("visible").toBool());
        QCOMPARE(dlg->property("outcome").toMap().value(u"failed"_s).toInt(), 0);

        // 5000 refused, 100 of them listed
        QMetaObject::invokeMethod(dlg, "start", Q_ARG(QVariant, QVariantList{u"x"_s}), Q_ARG(QVariant, none));
        QVariantList errors;
        for (int i = 0; i < 100; ++i) {
            errors.append(QVariantMap{{u"key"_s, u"k%1"_s.arg(i)}, {u"code"_s, u"AccessDenied"_s}, {u"message"_s, u"Access Denied"_s}});
        }
        const QVariantMap many{{u"deleted"_s, 2}, {u"failed"_s, 5000}, {u"errors"_s, errors}, {u"errorsTruncated"_s, true}};
        QMetaObject::invokeMethod(dlg, "showResult", Q_ARG(QVariant, many), Q_ARG(QVariant, QVariant()));
        QTRY_VERIFY(dlg->property("visible").toBool());
        // without the group separators of the locale
        auto text = [&](const QString &name) {
            QString t = waitFor(win.get(), name)->property("text").toString();
            return t.remove(QChar(0x00A0)).remove(QChar(0x202F)).remove(u',');
        };
        QCOMPARE(text(u"deleteOutcome"_s), u"2 objects deleted. 5000 could not be deleted:"_s);
        QVERIFY(waitFor(win.get(), u"deleteMoreFailures"_s)->property("visible").toBool());
        QCOMPARE(text(u"deleteMoreFailures"_s), u"…and 4990 more."_s);

        // stopped by an error: what was deleted before is shown with it
        QMetaObject::invokeMethod(dlg, "start", Q_ARG(QVariant, QVariantList{u"x"_s}), Q_ARG(QVariant, none));
        const QVariantMap partial{{u"deleted"_s, 7}, {u"failed"_s, 1}, {u"errors"_s, QVariantList{errors.first()}}};
        const QVariantMap err{{u"kind"_s, u"network"_s}, {u"message"_s, u"connection reset"_s}, {u"partial"_s, partial}};
        QMetaObject::invokeMethod(dlg, "showResult", Q_ARG(QVariant, QVariant()), Q_ARG(QVariant, err));
        QCOMPARE(dlg->property("error").toString(), u"connection reset"_s);
        QCOMPARE(waitFor(win.get(), u"deleteOutcome"_s)->property("text").toString(),
                 u"Before that, 7 objects were deleted. 1 could not be deleted:"_s);
        QVERIFY(!waitFor(win.get(), u"deleteMoreFailures"_s)->property("visible").toBool());
        screenshot(win.get(), u"delete-objects-stopped"_s);
    }

    // Smoke test of the main window: sidebar lists the connection, opening a
    // bucket fills the table and breadcrumbs, folder navigation works.
    void browserSmoke()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        QVERIFY(!conn.isEmpty());
        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QCOMPARE(engine.rootObjects().size(), 1);
        QObject *win = engine.rootObjects().first();

        QVERIFY(waitFor(win, u"connection-rustfs"_s));
        QObject *page = waitFor(win, u"browserPage"_s);
        QVERIFY(page);
        QMetaObject::invokeMethod(page, "openBucket", Q_ARG(QVariant, conn), Q_ARG(QVariant, u"rustfs"_s),
                                  Q_ARG(QVariant, TestEnv::endpoint()), Q_ARG(QVariant, u"seed-plain"_s), Q_ARG(QVariant, QString()));
        auto *model = qobject_cast<ObjectModel *>(waitFor(win, u"objectModel"_s));
        QVERIFY(model);
        QObject *list = waitFor(win, u"objectList"_s);
        QVERIFY(list);
        QTRY_COMPARE_WITH_TIMEOUT(list->property("count").toInt(), 6, 5000);
        QVERIFY(waitFor(win, u"bucket-seed-plain"_s)); // sidebar expanded with buckets
        model->select(model->rowOfKey(u"empty.bin"_s));
        // The open bucket in view in the sidebar (other tests leave buckets before it).
        auto *bucketRow = qobject_cast<QQuickItem *>(waitFor(win, u"bucket-seed-plain"_s));
        QObject *connList = waitFor(win, u"connectionList"_s);
        QVERIFY(bucketRow && connList);
        QTRY_VERIFY(bucketRow->property("highlighted").toBool());
        auto *flick = qobject_cast<QQuickItem *>(connList);
        QTRY_VERIFY(bucketRow->y() > 0);
        const qreal rowY = bucketRow->mapToItem(flick->property("contentItem").value<QQuickItem *>(), QPointF()).y();
        connList->setProperty("contentY", std::max(0.0, rowY - flick->height() / 2));
        screenshot(win, u"browser-root"_s);

        // The main menu (the app bar's button) and the About page it opens.
        QObject *menuButton = waitFor(win, u"appMenuButton"_s);
        QVERIFY(menuButton);
        QMetaObject::invokeMethod(menuButton, "clicked");
        QObject *menu = waitFor(win, u"appMenu"_s);
        QTRY_VERIFY(menu->property("opened").toBool());
        screenshot(win, u"app-menu"_s);
        QMetaObject::invokeMethod(menu, "close");
        QTRY_VERIFY(!menu->property("opened").toBool());
        QMetaObject::invokeMethod(waitFor(win, u"aboutAction"_s), "trigger");
        QVERIFY(waitFor(win, u"aboutCard"_s));
        screenshot(win, u"about"_s);
        QObject *layers = win->property("pageStack").value<QObject *>()->property("layers").value<QObject *>();
        QMetaObject::invokeMethod(waitFor(win, u"pageBack"_s), "clicked");
        QTRY_COMPARE(layers->property("depth").toInt(), 1);

        QVERIFY(model->enter(model->rowOfKey(u"nested/"_s)));
        QTRY_COMPARE_WITH_TIMEOUT(list->property("count").toInt(), 2, 5000);
        QCOMPARE(model->breadcrumbs().size(), 2);
        QVERIFY(waitFor(win, u"breadcrumbs"_s));
    }

    // The application lock: the settings page turns it on, Ctrl+L locks, the
    // lock screen covers the pages and unlocks through the backend's check
    // (debug.setUnlockResult stands in for polkit), and offers to turn the
    // lock off only when nothing can check the user.
    void appLock()
    {
        auto unlockResult = [this](const QString &result) {
            RpcError err;
            TestEnv::call(m_backend, u"debug.setUnlockResult"_s, {{u"result"_s, result}}, &err);
            QVERIFY2(!err.isError(), qPrintable(err.message));
        };
        // Later tests need an unlocked backend with the lock off.
        auto restore = qScopeGuard([&] {
            unlockResult(u"allow"_s);
            TestEnv::call(m_backend, u"lock.unlock"_s, {});
            const QJsonObject s = TestEnv::call(m_backend, u"lock.state"_s, {}).toObject().value(u"settings"_s).toObject();
            QJsonObject off = s;
            off[u"enabled"_s] = false;
            TestEnv::call(m_backend, u"lock.setSettings"_s, {{u"settings"_s, off}});
        });
        unlockResult(u"allow"_s);

        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QObject *win = engine.rootObjects().first();
        QVERIFY(waitFor(win, u"browserPage"_s));

        QMetaObject::invokeMethod(waitFor(win, u"settingsAction"_s), "trigger");
        QObject *lockSwitch = waitFor(win, u"lockSwitch"_s);
        QVERIFY(lockSwitch);
        QTRY_VERIFY(lockSwitch->property("enabled").toBool());
        QVERIFY(!lockSwitch->property("checked").toBool());
        lockSwitch->setProperty("checked", true);
        QMetaObject::invokeMethod(lockSwitch, "toggled");
        QTRY_VERIFY(TestEnv::call(m_backend, u"lock.state"_s, {}).toObject().value(u"settings"_s).toObject().value(u"enabled"_s).toBool());
        QTRY_VERIFY(lockSwitch->property("checked").toBool());
        QObject *idle = waitFor(win, u"lockOnIdle"_s);
        QTRY_VERIFY(idle->property("checked").toBool());
        screenshot(win, u"settings-lock"_s);

        QObject *lockAction = waitFor(win, u"lockAction"_s);
        QTRY_VERIFY(lockAction->property("enabled").toBool());
        QMetaObject::invokeMethod(lockAction, "trigger");
        auto *backend = BackendProcess::instance();
        QTRY_VERIFY(backend->isLocked());
        QObject *lockScreen = waitFor(win, u"lockScreen"_s);
        QVERIFY(lockScreen);
        QTRY_VERIFY(lockScreen->property("opened").toBool());
        QObject *pageStack = win->property("pageStack").value<QObject *>();
        QVERIFY(!pageStack->property("visible").toBool());
        screenshot(win, u"lock-screen"_s);

        // Refused while locked.
        RpcError refused;
        TestEnv::call(m_backend, u"connection.list"_s, {}, &refused);
        QCOMPARE(refused.kind, u"appLocked"_s);

        unlockResult(u"deny"_s);
        QObject *unlockButton = waitFor(win, u"unlockButton"_s);
        QMetaObject::invokeMethod(unlockButton, "clicked");
        QObject *lockError = waitFor(win, u"lockError"_s);
        QTRY_VERIFY(lockError->property("visible").toBool());
        QVERIFY2(lockError->property("text").toString().contains(u"not authenticated"_s),
                 qPrintable(lockError->property("text").toString()));
        QVERIFY(backend->isLocked());

        unlockResult(u"allow"_s);
        QMetaObject::invokeMethod(unlockButton, "clicked");
        QTRY_VERIFY(!backend->isLocked());
        QTRY_VERIFY(!lockScreen->property("opened").toBool());
        QVERIFY(pageStack->property("visible").toBool());

        // The policy is gone: the lock screen says why and turns the lock off.
        QMetaObject::invokeMethod(lockAction, "trigger");
        QTRY_VERIFY(lockScreen->property("opened").toBool());
        unlockResult(u"unavailable"_s);
        QMetaObject::invokeMethod(unlockButton, "clicked");
        QObject *unavailable = waitFor(win, u"lockUnavailable"_s);
        QTRY_VERIFY(unavailable->property("visible").toBool());
        QVERIFY2(unavailable->property("text").toString().contains(u"policy"_s),
                 qPrintable(unavailable->property("text").toString()));
        screenshot(win, u"lock-screen-unavailable"_s);
        QMetaObject::invokeMethod(waitFor(win, u"turnLockOff"_s), "clicked");
        QTRY_VERIFY(!backend->isLocked());
        QTRY_VERIFY(!lockSwitch->property("checked").toBool());
        QTRY_VERIFY(!lockAction->property("enabled").toBool());
    }

    // Back/Forward over visited folders: mouse side buttons, Alt+Left/Right,
    // a new step drops the forward list, a search is not a step, another
    // bucket starts over.
    void folderHistory()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        QVERIFY(!conn.isEmpty());
        auto drop = qScopeGuard([&] { TestEnv::call(m_backend, u"connection.delete"_s, {{u"id"_s, conn}}); });
        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QCOMPARE(engine.rootObjects().size(), 1);
        auto *win = qobject_cast<QQuickWindow *>(engine.rootObjects().first());
        QVERIFY(win);
        QVERIFY(QTest::qWaitForWindowExposed(win));
        QObject *page = waitFor(win, u"browserPage"_s);
        QVERIFY(page);
        QMetaObject::invokeMethod(page, "openBucket", Q_ARG(QVariant, conn), Q_ARG(QVariant, u"rustfs"_s),
                                  Q_ARG(QVariant, TestEnv::endpoint()), Q_ARG(QVariant, u"seed-plain"_s), Q_ARG(QVariant, QString()));
        auto *model = qobject_cast<ObjectModel *>(waitFor(win, u"objectModel"_s));
        QVERIFY(model);
        QObject *list = waitFor(win, u"objectList"_s);
        QTRY_COMPARE_WITH_TIMEOUT(list->property("count").toInt(), 6, 5000);
        QObject *back = waitFor(win, u"backButton"_s);
        QObject *forward = waitFor(win, u"forwardButton"_s);
        QVERIFY(back && forward);
        QVERIFY(!back->property("enabled").toBool());

        QVERIFY(model->enter(model->rowOfKey(u"nested/"_s)));
        QCOMPARE(model->prefix(), u"nested/"_s);
        model->setSearchText(u"a"_s);
        QVERIFY(back->property("enabled").toBool());

        const QPoint mid(win->width() / 2, win->height() / 2);
        QTest::mouseClick(win, Qt::BackButton, {}, mid);
        QCOMPARE(model->prefix(), QString());
        QVERIFY(!back->property("enabled").toBool()); // the search was not a step
        QVERIFY(forward->property("enabled").toBool());
        QTest::mouseClick(win, Qt::ForwardButton, {}, mid);
        QCOMPARE(model->prefix(), u"nested/"_s);
        win->requestActivate();
        QVERIFY(QTest::qWaitForWindowActive(win));
        qobject_cast<QQuickItem *>(list)->forceActiveFocus();
        QTest::keyClick(win, Qt::Key_Left, Qt::AltModifier);
        QCOMPARE(model->prefix(), QString());
        QTest::keyClick(win, Qt::Key_Right, Qt::AltModifier);
        QCOMPARE(model->prefix(), u"nested/"_s);

        QMetaObject::invokeMethod(page, "goBack");
        model->setPrefix(u"other/"_s);
        QVERIFY(!forward->property("enabled").toBool());
        QMetaObject::invokeMethod(page, "goBack");
        QCOMPARE(model->prefix(), QString());

        model->setPrefix(u"nested/"_s);
        QTest::keyClick(win, Qt::Key_Up, Qt::AltModifier);
        QCOMPARE(model->prefix(), QString());
        // A thumb on a side button moves the mouse: the press is what counts.
        QTest::mousePress(win, Qt::BackButton, {}, mid);
        QCOMPARE(model->prefix(), u"nested/"_s);
        QTest::mouseRelease(win, Qt::BackButton, {}, mid + QPoint(40, 25));
        QCOMPARE(model->prefix(), u"nested/"_s);
        QTest::mouseClick(win, Qt::ForwardButton, {}, QPoint(mid.x(), 5)); // over the header
        QCOMPARE(model->prefix(), QString());
        // Not behind an open dialog.
        QObject *dialog = waitFor(win, u"newFolderDialog"_s);
        QVERIFY(dialog);
        QMetaObject::invokeMethod(dialog, "open");
        QTRY_VERIFY(dialog->property("opened").toBool());
        QTest::mouseClick(win, Qt::BackButton, {}, mid);
        QCOMPARE(model->prefix(), QString());
        // The backend judges the folder name; the dialog only shows its answer.
        QObject *nameField = waitFor(win, u"folderNameField"_s);
        nameField->setProperty("text", u"a/b"_s);
        QTRY_COMPARE_WITH_TIMEOUT(dialog->property("problemCode").toString(), u"folderNameSlash"_s, 3000);
        QVERIFY(!dialog->property("valid").toBool());
        QVERIFY(waitFor(win, u"folderNameProblem"_s)->property("visible").toBool());
        nameField->setProperty("text", u"reports"_s);
        QTRY_VERIFY_WITH_TIMEOUT(dialog->property("valid").toBool(), 3000);
        QMetaObject::invokeMethod(dialog, "close");
        QTRY_VERIFY(!dialog->property("visible").toBool());

        model->setPrefix(u"nested/"_s);
        QMetaObject::invokeMethod(page, "openBucket", Q_ARG(QVariant, conn), Q_ARG(QVariant, u"rustfs"_s),
                                  Q_ARG(QVariant, TestEnv::endpoint()), Q_ARG(QVariant, u"seed-plain"_s), Q_ARG(QVariant, QString()));
        QVERIFY(!back->property("enabled").toBool());
        QVERIFY(!forward->property("enabled").toBool());
    }

    // A key list shows its objects from the root, loaded whole, and what it
    // found nothing for; the backend judges the list, the dialog shows it.
    void findByList()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        QVERIFY(!conn.isEmpty());
        auto drop = qScopeGuard([&] { TestEnv::call(m_backend, u"connection.delete"_s, {{u"id"_s, conn}}); });
        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        auto *win = qobject_cast<QQuickWindow *>(engine.rootObjects().first());
        QVERIFY(win);
        QVERIFY(QTest::qWaitForWindowExposed(win));
        QObject *page = waitFor(win, u"browserPage"_s);
        QVERIFY(page);
        QMetaObject::invokeMethod(page, "openBucket", Q_ARG(QVariant, conn), Q_ARG(QVariant, u"rustfs"_s),
                                  Q_ARG(QVariant, TestEnv::endpoint()), Q_ARG(QVariant, u"seed-plain"_s), Q_ARG(QVariant, QString()));
        auto *model = qobject_cast<ObjectModel *>(waitFor(win, u"objectModel"_s));
        QVERIFY(model);
        QObject *list = waitFor(win, u"objectList"_s);
        QTRY_COMPARE_WITH_TIMEOUT(list->property("count").toInt(), 6, 5000);
        QVERIFY(model->enter(model->rowOfKey(u"nested/"_s)));

        QMetaObject::invokeMethod(page, "openKeyList");
        QObject *dialog = waitFor(win, u"findByListDialog"_s);
        QTRY_VERIFY(dialog->property("opened").toBool());
        QObject *field = waitFor(win, u"keyListField"_s);
        field->setProperty("text", u"nested/a/top.txt\n*\n"_s);
        QTRY_COMPARE_WITH_TIMEOUT(dialog->property("problemCode").toString(), u"keyListBarePrefix"_s, 3000);
        QVERIFY(!dialog->property("valid").toBool());
        QVERIFY(waitFor(win, u"keyListProblem"_s)->property("visible").toBool());
        // Keys from the root although the folder is nested/; the folder
        // marker of folder/ is left out.
        field->setProperty("text", u"nested/a/top.txt\nnested/x/\nnope.txt\nmany/obj-1*\nfolder/\n"_s);
        QTRY_VERIFY_WITH_TIMEOUT(dialog->property("valid").toBool(), 3000);
        screenshot(win, u"find-by-list-dialog"_s);
        QMetaObject::invokeMethod(dialog, "submit");
        QTRY_VERIFY(!dialog->property("visible").toBool());

        QTRY_VERIFY_WITH_TIMEOUT(!model->hasMore() && !model->isLoading() && model->objectCount() > 0, 10000);
        QCOMPARE(model->objectCount(), 1003);
        QCOMPARE(model->folderCount(), 0);
        QCOMPARE(model->missingKeys(), QStringList{u"nope.txt"_s});
        QVERIFY(model->rowOfKey(u"nested/x/other.txt"_s) >= 0);
        QVERIFY(model->rowOfKey(u"folder/inside.txt"_s) >= 0);
        QVERIFY(model->rowOfKey(u"folder/"_s) < 0);
        QVERIFY(waitFor(win, u"keyListBanner"_s)->property("visible").toBool());
        screenshot(win, u"find-by-list-result"_s);

        QMetaObject::invokeMethod(waitFor(win, u"keyListClear"_s), "clicked");
        QCOMPARE(model->keyList(), QString());
        QCOMPARE(model->prefix(), u"nested/"_s);
        QTRY_VERIFY(model->missingKeys().isEmpty());
        QTRY_COMPARE_WITH_TIMEOUT(model->folderCount(), 2, 5000);
    }

    // A header grip resizes its column (rows follow), double-click restores it.
    void resizeColumn()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        QVERIFY(!conn.isEmpty());
        auto drop = qScopeGuard([&] { TestEnv::call(m_backend, u"connection.delete"_s, {{u"id"_s, conn}}); });
        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        auto *win = qobject_cast<QQuickWindow *>(engine.rootObjects().first());
        QVERIFY(win);
        QVERIFY(QTest::qWaitForWindowExposed(win));
        QObject *page = waitFor(win, u"browserPage"_s);
        QMetaObject::invokeMethod(page, "openBucket", Q_ARG(QVariant, conn), Q_ARG(QVariant, u"rustfs"_s),
                                  Q_ARG(QVariant, TestEnv::endpoint()), Q_ARG(QVariant, u"seed-plain"_s), Q_ARG(QVariant, QString()));
        QObject *table = waitFor(win, u"objectTable"_s);
        auto *grip = qobject_cast<QQuickItem *>(waitFor(win, u"sizeGrip"_s));
        QVERIFY(table && grip);
        QObject *list = waitFor(win, u"objectList"_s);
        QTRY_COMPARE_WITH_TIMEOUT(list->property("count").toInt(), 6, 5000);
        QTRY_VERIFY(grip->isVisible() && grip->height() > 0);
        // RustFS's profile has storage classes and customer keys: both columns.
        QVERIFY(table->property("classColumn").toBool());
        QVERIFY(table->property("encryptionColumn").toBool());
        QTest::qWait(100);
        const qreal before = table->property("sizeWidth").toReal();

        const QPoint at = grip->mapToScene(QPointF(grip->width() / 2, grip->height() / 2)).toPoint();
        QTest::mousePress(win, Qt::LeftButton, {}, at);
        for (int dx = 10; dx <= 40; dx += 10) {
            QTest::mouseMove(win, at - QPoint(dx, 0));
        }
        QTest::mouseRelease(win, Qt::LeftButton, {}, at - QPoint(40, 0));
        QCOMPARE(table->property("sizeWidth").toReal(), before + 40);

        // Only x follows the column: a bar shown above the table later moves the grip down.
        auto gripCenter = [&] {
            return grip->mapToScene(QPointF(grip->width() / 2, grip->height() / 2)).toPoint();
        };
        QTRY_COMPARE(gripCenter().x(), at.x() - 40);
        QTest::mouseDClick(win, Qt::LeftButton, {}, gripCenter());
        QCOMPARE(table->property("sizeWidth").toReal(), before);
    }

    // A bucket an agent (octod mcp) created shows without a refresh.
    void bucketOfAnAgentAppears()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        QVERIFY(!conn.isEmpty());
        const QString bucket = u"itest-qt-agent-%1"_s.arg(QDateTime::currentMSecsSinceEpoch());
        auto drop = qScopeGuard([&] { TestEnv::dropBucket(m_backend, conn, bucket); });

        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QObject *win = engine.rootObjects().first();
        QObject *page = waitFor(win, u"browserPage"_s);
        QVERIFY(page);
        QMetaObject::invokeMethod(page, "openBucket", Q_ARG(QVariant, conn), Q_ARG(QVariant, u"rustfs"_s),
                                  Q_ARG(QVariant, TestEnv::endpoint()), Q_ARG(QVariant, u"seed-plain"_s), Q_ARG(QVariant, QString()));
        QVERIFY(waitFor(win, u"bucket-seed-plain"_s));

        RpcError err;
        TestEnv::call(m_backend, u"bucket.create"_s, {{u"connectionId"_s, conn}, {u"name"_s, bucket}}, &err);
        QVERIFY(!err.isError());
        QTest::qWait(300);
        QVERIFY(!findByName(win, u"bucket-"_s + bucket));
        Q_EMIT m_backend.notificationReceived(u"buckets.changed"_s, QVariantMap{{u"connectionId"_s, conn}});
        QVERIFY(waitFor(win, u"bucket-"_s + bucket));
        QCOMPARE(page->property("bucket").toString(), u"seed-plain"_s);
    }

    // Buckets created and deleted outside the sidebar: Refresh (F5) lists them
    // again and keeps the open bucket; one that is gone is dropped from the
    // list with a message, whether it is opened or refreshed.
    void bucketListFollowsChangesElsewhere()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        QVERIFY(!conn.isEmpty());
        const QString stem = u"itest-qt-elsewhere-%1"_s.arg(QDateTime::currentMSecsSinceEpoch());
        const QString opened = stem + u"-a"_s, refreshed = stem + u"-b"_s;
        auto drop = qScopeGuard([&] {
            TestEnv::dropBucket(m_backend, conn, opened);
            TestEnv::dropBucket(m_backend, conn, refreshed);
        });
        auto createElsewhere = [&](const QString &name) {
            RpcError err;
            TestEnv::call(m_backend, u"bucket.create"_s, {{u"connectionId"_s, conn}, {u"name"_s, name}}, &err);
            return !err.isError();
        };
        auto deleteElsewhere = [&](const QString &name) {
            RpcError err;
            TestEnv::call(m_backend, u"bucket.delete"_s, {{u"connectionId"_s, conn}, {u"name"_s, name}}, &err);
            return !err.isError();
        };

        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        auto *win = qobject_cast<QQuickWindow *>(engine.rootObjects().first());
        QVERIFY(win);
        QObject *page = waitFor(win, u"browserPage"_s);
        QVERIFY(page);
        QMetaObject::invokeMethod(page, "openBucket", Q_ARG(QVariant, conn), Q_ARG(QVariant, u"rustfs"_s),
                                  Q_ARG(QVariant, TestEnv::endpoint()), Q_ARG(QVariant, u"seed-plain"_s), Q_ARG(QVariant, QString()));
        QVERIFY(waitFor(win, u"bucket-seed-plain"_s));
        QObject *banner = waitFor(win, u"errorBanner"_s);
        QVERIFY(banner);

        QVERIFY(createElsewhere(opened));
        QVERIFY(createElsewhere(refreshed));
        QTest::qWait(300);
        QVERIFY(!findByName(win, u"bucket-"_s + opened));

        win->requestActivate();
        QVERIFY(QTest::qWaitForWindowActive(win));
        QTest::keyClick(win, Qt::Key_F5);
        QVERIFY(waitFor(win, u"bucket-"_s + opened));
        QVERIFY(waitFor(win, u"bucket-"_s + refreshed));
        QCOMPARE(page->property("bucket").toString(), u"seed-plain"_s);
        QVERIFY(waitFor(win, u"bucket-seed-plain"_s)->property("highlighted").toBool());
        QVERIFY(!banner->property("visible").toBool());

        // The stale entry is clicked.
        QVERIFY(deleteElsewhere(opened));
        QMetaObject::invokeMethod(waitFor(win, u"bucket-"_s + opened), "clicked");
        QTRY_VERIFY_WITH_TIMEOUT(banner->property("visible").toBool(), 5000);
        QCOMPARE(banner->property("text").toString(), u"The bucket “%1” no longer exists."_s.arg(opened));
        QTRY_VERIFY_WITH_TIMEOUT(!findByName(win, u"bucket-"_s + opened), 5000);
        QCOMPARE(page->property("bucket").toString(), QString());
        QCOMPARE(page->property("connectionId").toString(), conn); // the connection stays expanded
        QVERIFY(waitFor(win, u"bucket-"_s + refreshed));
        banner->setProperty("visible", false);

        // The open bucket is deleted and the view refreshed.
        QMetaObject::invokeMethod(waitFor(win, u"bucket-"_s + refreshed), "clicked");
        QTRY_COMPARE(page->property("bucket").toString(), refreshed);
        QVERIFY(deleteElsewhere(refreshed));
        QObject *refresh = waitFor(win, u"refreshAction"_s);
        QVERIFY(refresh);
        QMetaObject::invokeMethod(refresh, "trigger");
        QTRY_VERIFY_WITH_TIMEOUT(banner->property("visible").toBool(), 5000);
        QCOMPARE(banner->property("text").toString(), u"The bucket “%1” no longer exists."_s.arg(refreshed));
        QTRY_VERIFY_WITH_TIMEOUT(!findByName(win, u"bucket-"_s + refreshed), 5000);
        QCOMPARE(page->property("bucket").toString(), QString());
        QVERIFY(waitFor(win, u"bucket-seed-plain"_s));
        drop.dismiss();
    }

    // Two versions of one key (or equal names under different prefixes) are
    // downloaded side by side, never into one file and never over a file on
    // disk: the backend picks "name (1)", "name (2)" and reports the path.
    void downloadNamesAreUnique()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        const QString bucket = TestEnv::versionedFixture(m_backend, conn, {}, {u"dir/v.txt"_s});
        QVERIFY(!bucket.isEmpty());
        auto cleanup = qScopeGuard([&] { TestEnv::dropBucket(m_backend, conn, bucket); });
        // a second version (replace: uploads ask before overwriting)
        QTemporaryDir src;
        QFile f(src.filePath(u"v.txt"_s));
        QVERIFY(f.open(QIODevice::WriteOnly));
        f.write("second version");
        f.close();
        TestEnv::call(m_backend, u"transfer.upload"_s, {{u"connectionId"_s, conn}, {u"bucket"_s, bucket}, {u"prefix"_s, u"dir/"_s},
                                                         {u"localPath"_s, f.fileName()}, {u"onConflict"_s, u"replace"_s}});
        QJsonArray versions;
        QTRY_VERIFY_WITH_TIMEOUT((versions = TestEnv::call(m_backend, u"object.listVersions"_s,
                                                           {{u"connectionId"_s, conn}, {u"bucket"_s, bucket}, {u"key"_s, u"dir/v.txt"_s}})
                                                 .toObject().value(u"versions"_s).toArray()).size() == 2, 10000);

        TransferModel model; // talks to the test backend (BackendProcess::instance())
        TransferModel *transfers = &model;
        QSignalSpy failed(transfers, &TransferModel::requestFailed);
        QTemporaryDir dst;
        QFile mine(dst.filePath(u"v.txt"_s));
        QVERIFY(mine.open(QIODevice::WriteOnly));
        mine.write("mine");
        mine.close();
        QVariantList items;
        for (const QJsonValue &v : versions) {
            items.append(QVariantMap{{u"key"_s, u"dir/v.txt"_s}, {u"versionId"_s, v.toObject().value(u"versionId"_s).toString()}});
        }
        transfers->downloadVersions(conn, bucket, items, QUrl::fromLocalFile(dst.path()));
        QTRY_VERIFY_WITH_TIMEOUT(QFileInfo::exists(dst.filePath(u"v (1).txt"_s)) && QFileInfo::exists(dst.filePath(u"v (2).txt"_s)), 10000);
        QCOMPARE(failed.size(), 0);
        QTRY_COMPARE(transfers->activeCount(), 0);
        QSet<QString> paths;
        for (int i = 0; i < transfers->rowCount(); ++i) {
            paths.insert(transfers->data(transfers->index(i), TransferModel::LocalPathRole).toString());
        }
        QCOMPARE(paths, (QSet<QString>{dst.filePath(u"v (1).txt"_s), dst.filePath(u"v (2).txt"_s)}));
        QSet<QByteArray> contents;
        for (const QString &n : {u"v (1).txt"_s, u"v (2).txt"_s}) {
            QFile in(dst.filePath(n));
            QVERIFY(in.open(QIODevice::ReadOnly));
            contents.insert(in.readAll());
        }
        QCOMPARE(contents.size(), 2); // each file holds its own version
        QVERIFY(mine.open(QIODevice::ReadOnly));
        QCOMPARE(mine.readAll(), QByteArray("mine"));
    }

    // Dropping files onto existing keys asks first; "Upload Only New" keeps
    // the existing object and uploads the rest.
    void uploadConflictsAsk()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        const QString bucket = TestEnv::versionedFixture(m_backend, conn, {}, {u"a.txt"_s});
        QVERIFY(!bucket.isEmpty());
        auto cleanup = qScopeGuard([&] { TestEnv::dropBucket(m_backend, conn, bucket); });
        QTemporaryDir tmp;
        for (const QString &name : {u"a.txt"_s, u"b.txt"_s}) {
            QFile f(tmp.filePath(name));
            QVERIFY(f.open(QIODevice::WriteOnly));
            f.write("new local content");
        }
        const QList<QUrl> urls{QUrl::fromLocalFile(tmp.filePath(u"a.txt"_s)), QUrl::fromLocalFile(tmp.filePath(u"b.txt"_s))};
        auto size = [&](const QString &key) {
            RpcError err;
            const QJsonValue r = TestEnv::call(m_backend, u"object.head"_s, {{u"connectionId"_s, conn}, {u"bucket"_s, bucket}, {u"key"_s, key}}, &err);
            return err.isError() ? -1 : r.toObject().value(u"size"_s).toInt();
        };
        const int oldSize = size(u"a.txt"_s);

        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QObject *win = engine.rootObjects().first();
        auto *transfers = engine.singletonInstance<TransferModel *>("org.octobucket.app", "Transfers");
        QVERIFY(transfers);
        QSignalSpy conflicts(transfers, &TransferModel::uploadConflicts);
        QObject *dialog = waitFor(win, u"uploadConflictDialog"_s);
        QVERIFY(dialog);

        transfers->upload(conn, bucket, QString(), urls);
        QTRY_COMPARE_WITH_TIMEOUT(conflicts.size(), 1, 5000);
        QCOMPARE(conflicts.at(0).at(3).value<QList<QUrl>>(), QList<QUrl>{urls.at(0)}); // b.txt was new: already queued
        QCOMPARE(conflicts.at(0).at(4).toStringList(), QStringList{u"a.txt"_s});
        QTRY_VERIFY(dialog->property("opened").toBool());
        screenshot(win, u"upload-conflicts"_s);
        QTRY_VERIFY_WITH_TIMEOUT(size(u"b.txt"_s) == 17, 5000);
        QCOMPARE(size(u"a.txt"_s), oldSize); // nothing replaced while asking

        QMetaObject::invokeMethod(dialog, "resolve", Q_ARG(QVariant, u"skip"_s));
        QTRY_VERIFY(!dialog->property("opened").toBool());
        QTest::qWait(500);
        QCOMPARE(size(u"a.txt"_s), oldSize);

        QMetaObject::invokeMethod(dialog, "ask", Q_ARG(QVariant, conn), Q_ARG(QVariant, bucket), Q_ARG(QVariant, QString()),
                                  Q_ARG(QVariant, QVariant::fromValue(QList<QUrl>{urls.at(0)})), Q_ARG(QVariant, QStringList{u"a.txt"_s}),
                                  Q_ARG(QVariant, false), Q_ARG(QVariant, false));
        QMetaObject::invokeMethod(dialog, "resolve", Q_ARG(QVariant, u"replace"_s));
        QTRY_VERIFY_WITH_TIMEOUT(size(u"a.txt"_s) == 17, 5000);
    }

    // What an upload left out (a link inside the folder, an empty folder) is
    // shown with its paths; a folder with nothing to upload is an error.
    void uploadSkippedShown()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        const QString bucket = TestEnv::versionedFixture(m_backend, conn, {});
        QVERIFY(!bucket.isEmpty());
        auto cleanup = qScopeGuard([&] { TestEnv::dropBucket(m_backend, conn, bucket); });
        QTemporaryDir tmp;
        const QString folder = tmp.filePath(u"folder"_s);
        QVERIFY(QDir().mkpath(folder + u"/empty"_s));
        QVERIFY(QDir().mkpath(tmp.filePath(u"bare"_s)));
        QFile f(folder + u"/a.txt"_s);
        QVERIFY(f.open(QIODevice::WriteOnly));
        f.write("a");
        f.close();
        if (!QFile::link(f.fileName(), folder + u"/link"_s)) {
            QSKIP("cannot create a symbolic link here");
        }

        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QObject *win = engine.rootObjects().first();
        auto *transfers = engine.singletonInstance<TransferModel *>("org.octobucket.app", "Transfers");
        QVERIFY(transfers);
        QSignalSpy skipped(transfers, &TransferModel::uploadSkipped);
        QSignalSpy failed(transfers, &TransferModel::requestFailed);
        QObject *banner = waitFor(win, u"skippedBanner"_s);
        QVERIFY(banner);
        QObject *dialog = waitFor(win, u"skippedDialog"_s);
        QVERIFY(dialog);

        transfers->upload(conn, bucket, QString(), {QUrl::fromLocalFile(folder), QUrl::fromLocalFile(tmp.filePath(u"bare"_s))});
        QTRY_COMPARE_WITH_TIMEOUT(skipped.size(), 1, 5000);
        const QVariantMap counts = skipped.at(0).at(1).toMap();
        QCOMPARE(counts.value(u"symlink"_s).toInt(), 1);
        QCOMPARE(counts.value(u"emptyFolder"_s).toInt(), 2);
        QCOMPARE(skipped.at(0).at(0).toList().size(), 3);
        QTRY_VERIFY(banner->property("visible").toBool());
        const QString text = banner->property("text").toString();
        QVERIFY2(text.contains(u"1 symbolic link"_s) && text.contains(u"2 empty folders"_s), qPrintable(text));
        QCOMPARE(dialog->property("lines").toList().size(), 3);
        QObject *list = findByName(dialog, u"skippedPaths"_s);
        QVERIFY(list);
        QVERIFY2(list->property("text").toString().contains(folder + u"/link — symbolic link"_s), qPrintable(list->property("text").toString()));

        QTRY_COMPARE_WITH_TIMEOUT(failed.size(), 1, 5000);
        QCOMPARE(failed.at(0).at(3).toString(), u"nothingToUpload"_s);
        QObject *errors = findByName(win, u"errorBanner"_s);
        QVERIFY(errors);
        QVERIFY(errors->property("visible").toBool());
        QVERIFY2(errors->property("text").toString().contains(u"Nothing was uploaded"_s), qPrintable(errors->property("text").toString()));
    }

    // A folder download recreates the folder in a new local one, one
    // transfer per object; the reasons it skips objects are the backend's
    // (transfer tests).
    void downloadFolderRecreatesTree()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        const QString bucket = TestEnv::versionedFixture(m_backend, conn, {});
        QVERIFY(!bucket.isEmpty());
        auto cleanup = qScopeGuard([&] { TestEnv::dropBucket(m_backend, conn, bucket); });
        QTemporaryDir tmp;
        QVERIFY(TestEnv::uploadText(m_backend, conn, bucket, {u"d/a.txt"_s, u"d/sub/b.txt"_s}, tmp));
        QTemporaryDir dest;
        QVERIFY(QDir().mkpath(dest.filePath(u"d"_s)));

        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        auto *transfers = engine.singletonInstance<TransferModel *>("org.octobucket.app", "Transfers");
        QVERIFY(transfers);
        QSignalSpy skipped(transfers, &TransferModel::downloadSkipped);
        QSignalSpy failed(transfers, &TransferModel::requestFailed);

        transfers->downloadFolders(conn, bucket, {u"d/"_s}, QUrl::fromLocalFile(dest.path()));
        // "d" is taken on disk: the download gets a folder of its own.
        for (const QString &rel : {u"a.txt"_s, u"sub/b.txt"_s}) {
            QTRY_VERIFY_WITH_TIMEOUT(QFile::exists(dest.filePath(u"d (1)/"_s + rel)), 10000);
        }
        QCOMPARE(skipped.size(), 0);
        QCOMPARE(failed.size(), 0);
        // The window asked for the jobs on start: its answer must not
        // outlive the engine.
        QObject *jobs = engine.singletonInstance<QObject *>("org.octobucket.app", "Jobs");
        QVERIFY(jobs);
        QTRY_VERIFY(!jobs->property("loading").toBool());
    }

    // Every item a request refused is kept: one shows as before, several are counted
    // and listed in a dialog; closing the banner starts a new list.
    void notStartedListed()
    {
        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QObject *win = engine.rootObjects().first();
        auto *transfers = engine.singletonInstance<TransferModel *>("org.octobucket.app", "Transfers");
        QVERIFY(transfers);
        QObject *banner = waitFor(win, u"errorBanner"_s);
        QVERIFY(banner);
        QObject *show = findByName(banner, u"notStartedShow"_s);
        QVERIFY(show);

        Q_EMIT transfers->requestFailed(u"/tmp/one"_s, u"first reason"_s, u"conflict"_s, QString(), {});
        QTRY_VERIFY(banner->property("visible").toBool());
        QCOMPARE(banner->property("text").toString(), u"/tmp/one: first reason"_s);
        QVERIFY(!show->property("visible").toBool());

        Q_EMIT transfers->requestFailed(u"/tmp/two"_s, u"second reason"_s, u"conflict"_s, QString(), {});
        QTRY_VERIFY(show->property("visible").toBool());
        QCOMPARE(banner->property("text").toString(), u"2 items were not started."_s);
        QObject *dialog = waitFor(win, u"notStartedDialog"_s);
        QVERIFY(dialog);
        QMetaObject::invokeMethod(show, "clicked");
        QTRY_VERIFY(dialog->property("opened").toBool());
        const QString items = waitFor(dialog, u"notStartedItems"_s)->property("text").toString();
        QVERIFY2(items.contains(u"/tmp/one: first reason"_s) && items.contains(u"/tmp/two: second reason"_s), qPrintable(items));
        screenshot(win, u"not-started"_s);
        QMetaObject::invokeMethod(dialog, "close");

        QMetaObject::invokeMethod(banner, "closeRequested");
        QTRY_VERIFY(!banner->property("visible").toBool());
        Q_EMIT transfers->requestFailed(u"/tmp/three"_s, u"third reason"_s, u"conflict"_s, QString(), {});
        QTRY_VERIFY(banner->property("visible").toBool());
        QCOMPARE(banner->property("text").toString(), u"/tmp/three: third reason"_s);
    }

    // What a job leaves out of its source is told by reason, with the paths; a report
    // of nothing shows nothing.
    void jobSkippedBanner()
    {
        QQmlEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        auto win = load(engine, R"(
            import QtQuick
            import org.kde.kirigami as Kirigami
            import org.octobucket.app
            Kirigami.ApplicationWindow {
                width: 700; height: 300; visible: true
                JobSkippedBanner { objectName: "none"; width: parent.width; report: ({ paths: [], counts: {} }) }
                JobSkippedBanner {
                    objectName: "ran"
                    width: parent.width
                    report: ({ paths: [{ path: "docs/link", reason: "symlink" }, { path: "run/pipe", reason: "special" }],
                               counts: { symlink: 2, special: 1 }, truncated: true })
                }
                JobSkippedBanner { objectName: "planned"; width: parent.width; planned: true; report: ({ paths: [], counts: { symlink: 1 } }) }
            })");
        QVERIFY(win);
        QVERIFY(!waitFor(win.get(), u"none"_s)->property("visible").toBool());
        QObject *ran = waitFor(win.get(), u"ran"_s);
        QVERIFY(ran->property("visible").toBool());
        const QString text = ran->property("text").toString();
        QVERIFY2(text.startsWith(u"Not copied: "_s) && text.contains(u"2 symbolic links"_s) && text.contains(u"1 special file"_s), qPrintable(text));
        const QString paths = findByName(ran, u"jobSkippedPaths"_s)->property("text").toString();
        QVERIFY2(paths.contains(u"docs/link — symbolic link"_s) && paths.contains(u"run/pipe — special file"_s) && paths.endsWith(u"…"_s),
                 qPrintable(paths));
        const QString planned = waitFor(win.get(), u"planned"_s)->property("text").toString();
        QVERIFY2(planned.startsWith(u"Will not be copied: 1 symbolic link"_s), qPrintable(planned));
    }

    // A bucket the provider empties says so in the browser; an upload into
    // it is refused with the translated reason; the banner stops the emptying.
    void browserEmptyingBanner()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        const QString bucket = TestEnv::versionedFixture(m_backend, conn, {}, {u"a.txt"_s});
        QVERIFY(!bucket.isEmpty());
        auto cleanup = qScopeGuard([&] { TestEnv::dropBucket(m_backend, conn, bucket); });
        const QJsonObject ref{{u"connectionId"_s, conn}, {u"bucket"_s, bucket}};
        RpcError err;
        TestEnv::call(m_backend, u"bucket.scheduleEmpty"_s, ref, &err);
        QVERIFY2(!err.isError(), qPrintable(err.message));
        QTemporaryDir tmp;
        QFile f(tmp.filePath(u"new.txt"_s));
        QVERIFY(f.open(QIODevice::WriteOnly));
        f.write("new");
        f.close();

        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QObject *win = engine.rootObjects().first();
        QObject *page = waitFor(win, u"browserPage"_s);
        QVERIFY(page);
        QMetaObject::invokeMethod(page, "openBucket", Q_ARG(QVariant, conn), Q_ARG(QVariant, u"rustfs"_s),
                                  Q_ARG(QVariant, TestEnv::endpoint()), Q_ARG(QVariant, bucket), Q_ARG(QVariant, QString()));
        QObject *banner = waitFor(win, u"browserEmptyingBanner"_s);
        QVERIFY(banner);
        const QString today = QDateTime::currentDateTimeUtc().date().toString(Qt::ISODate);
        QTRY_COMPARE_WITH_TIMEOUT(page->property("bucketEmptySince").toString(), today, 5000);
        QVERIFY(!page->property("bucketEmptyExpected").toString().isEmpty());
        QVERIFY(banner->property("visible").toBool());
        QVERIFY2(banner->property("text").toString().contains(u"does not come back"_s), qPrintable(banner->property("text").toString()));
        // What bucket.info says is refused is not offered: the table refuses
        // drops and paste with the backend's text.
        QTRY_VERIFY(page->property("writesRefused").toString().contains(u"Stop the emptying first"_s));
        QObject *table = waitFor(win, u"objectTable"_s);
        QCOMPARE(table->property("writesRefused").toString(), page->property("writesRefused").toString());
        QTest::qWait(300);
        screenshot(win, u"browser-emptying"_s);

        auto *transfers = engine.singletonInstance<TransferModel *>("org.octobucket.app", "Transfers");
        QVERIFY(transfers);
        QSignalSpy failed(transfers, &TransferModel::requestFailed);
        transfers->upload(conn, bucket, QString(), {QUrl::fromLocalFile(f.fileName())});
        QTRY_COMPARE_WITH_TIMEOUT(failed.size(), 1, 5000);
        QCOMPARE(failed.at(0).at(3).toString(), u"bucketEmptying"_s);
        QCOMPARE(failed.at(0).at(4).toMap().value(u"since"_s).toString(), today);
        QObject *errorBanner = waitFor(win, u"errorBanner"_s);
        QTRY_VERIFY(errorBanner->property("text").toString().contains(u"Stop the emptying first"_s));

        QMetaObject::invokeMethod(page, "stopEmptying");
        QTRY_COMPARE_WITH_TIMEOUT(page->property("bucketEmptySince").toString(), QString(), 5000);
        QVERIFY(!banner->property("visible").toBool());
        QCOMPARE(page->property("writesRefused").toString(), QString());
        QCOMPARE(table->property("writesRefused").toString(), QString());
        const QJsonArray rules = TestEnv::call(m_backend, u"bucket.getLifecycle"_s, ref).toObject().value(u"rules"_s).toArray();
        QVERIFY2(rules.isEmpty(), "the banner stops the emptying");
        transfers->upload(conn, bucket, QString(), {QUrl::fromLocalFile(f.fileName())});
        auto uploaded = [&] {
            RpcError headErr;
            TestEnv::call(m_backend, u"object.head"_s, QJsonObject{{u"connectionId"_s, conn}, {u"bucket"_s, bucket}, {u"key"_s, u"new.txt"_s}},
                          &headErr);
            return !headErr.isError();
        };
        QTRY_VERIFY2_WITH_TIMEOUT(uploaded(), "uploads work again once the emptying is stopped", 5000);
        QCOMPARE(failed.size(), 1);
    }

    // Whether a transfer is active or ended is the backend's word; rows the
    // backend no longer knows are kept as lost; clearing takes the backend's
    // answer (lost rows go too).
    void transferStatesAndClearing()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        const QString bucket = TestEnv::versionedFixture(m_backend, conn, {});
        QVERIFY(!bucket.isEmpty());
        auto cleanup = qScopeGuard([&] {
            TestEnv::dropBucket(m_backend, conn, bucket);
            TestEnv::call(m_backend, u"connection.delete"_s, {{u"id"_s, conn}});
        });
        TestEnv::call(m_backend, u"transfer.clearFinished"_s, {});
        QTemporaryDir tmp;
        QFile f(tmp.filePath(u"s.txt"_s));
        QVERIFY(f.open(QIODevice::WriteOnly));
        f.write("state");
        f.close();

        TransferModel model;
        QSignalSpy finished(&model, &TransferModel::finished);
        model.upload(conn, bucket, QString(), {QUrl::fromLocalFile(f.fileName())});
        QTRY_COMPARE_WITH_TIMEOUT(model.rowCount(), 1, 5000);
        QTRY_COMPARE_WITH_TIMEOUT(finished.size(), 1, 10000);
        QCOMPARE(finished.at(0).at(1).toString(), u"done"_s);
        const QModelIndex row = model.index(0);
        QCOMPARE(model.activeCount(), 0);
        QVERIFY(model.data(row, TransferModel::EndedRole).toBool());
        QVERIFY(!model.data(row, TransferModel::ActiveRole).toBool());
        QCOMPARE(model.failedCount(), 0);

        // The backend forgets it behind the model's back, as a restarted one would.
        TestEnv::call(m_backend, u"transfer.clearFinished"_s, {});
        model.resync();
        QTest::qWait(300);
        QCOMPARE(model.rowCount(), 1);
        QVERIFY(!model.data(model.index(0), TransferModel::InterruptedRole).toBool()); // it had ended
        QCOMPARE(model.activeCount(), 0);

        model.clearFinished();
        QTRY_COMPARE_WITH_TIMEOUT(model.rowCount(), 0, 5000);
    }

    // A storage that asks to wait (a rate limit): the transfer says until
    // when, by the time the backend sent, and goes back to its progress once
    // the wait is over. The notifications are the backend's shape, sent
    // through the backend process as it would.
    void transferWaitShown()
    {
        QQmlEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        auto win = load(engine, R"(
            import QtQuick
            import org.kde.kirigami as Kirigami
            import org.octobucket.app
            Kirigami.ApplicationWindow {
                width: 900; height: 600; visible: true
                pageStack.initialPage: TransfersPage {}
            })");
        QVERIFY(win);
        QVERIFY(engine.singletonInstance<TransferModel *>("org.octobucket.app", "Transfers"));
        const QDateTime until(QDate(2026, 11, 22), QTime(14, 5), QTimeZone::UTC);
        QVariantMap view{{u"id"_s, u"t-wait"_s},         {u"kind"_s, u"upload"_s},   {u"connectionId"_s, u"c"_s},
                         {u"bucket"_s, QString()},        {u"key"_s, u"a.txt"_s},     {u"localPath"_s, u"/tmp/a.txt"_s},
                         {u"state"_s, u"running"_s},      {u"bytes"_s, 1024},         {u"total"_s, 4096},
                         {u"started"_s, u"2026-11-22T14:04:00Z"_s},                  {u"active"_s, true},
                         {u"ended"_s, false},             {u"waitingUntil"_s, until.toString(Qt::ISODate)}};
        Q_EMIT m_backend.notificationReceived(u"transfer.progress"_s, view);
        QObject *status = waitFor(win.get(), u"transferStatus-t-wait"_s);
        QVERIFY(status);
        const QString time = QLocale().toString(until.toLocalTime().time(), QLocale::ShortFormat);
        QTRY_VERIFY2(status->property("text").toString().endsWith(u"the service asks to wait until "_s + time),
                     qPrintable(status->property("text").toString()));
        screenshot(win.get(), u"transfer-waiting"_s);

        view.remove(u"waitingUntil"_s);
        Q_EMIT m_backend.notificationReceived(u"transfer.progress"_s, view);
        QTRY_VERIFY2(!status->property("text").toString().contains(u"wait"_s), qPrintable(status->property("text").toString()));
        view.insert(u"state"_s, u"done"_s);
        view.insert(u"active"_s, false);
        view.insert(u"ended"_s, true);
        Q_EMIT m_backend.notificationReceived(u"transfer.progress"_s, view);
        engine.singletonInstance<TransferModel *>("org.octobucket.app", "Transfers")->clearFinished();
        QTRY_VERIFY(!findByName(win.get(), u"transferStatus-t-wait"_s));
    }

    // A dropped folder keeps its name and tree under the open folder: the model
    // sends the folder and the local path, the backend names the objects.
    void uploadFolderKeys()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        const QString bucket = TestEnv::versionedFixture(m_backend, conn, {});
        QVERIFY(!bucket.isEmpty());
        auto cleanup = qScopeGuard([&] {
            TestEnv::dropBucket(m_backend, conn, bucket);
            TestEnv::call(m_backend, u"connection.delete"_s, {{u"id"_s, conn}});
        });
        QTemporaryDir tmp;
        const QString photos = tmp.filePath(u"photos"_s);
        QVERIFY(QDir().mkpath(photos + u"/2026"_s));
        for (const QString &name : {u"a.jpg"_s, u"2026/b.jpg"_s}) {
            QFile f(photos + u'/' + name);
            QVERIFY(f.open(QIODevice::WriteOnly));
            f.write("jpg");
        }
        TransferModel model;
        QSignalSpy failed(&model, &TransferModel::requestFailed);
        model.upload(conn, bucket, u"in/"_s, {QUrl::fromLocalFile(photos)});
        QTRY_COMPARE_WITH_TIMEOUT(model.rowCount(), 2, 5000);
        QTRY_COMPARE_WITH_TIMEOUT(model.activeCount(), 0, 10000);
        QCOMPARE(failed.size(), 0);
        QSet<QString> keys;
        for (int i = 0; i < model.rowCount(); ++i) {
            keys.insert(model.data(model.index(i), TransferModel::KeyRole).toString());
        }
        QCOMPARE(keys, (QSet<QString>{u"in/photos/a.jpg"_s, u"in/photos/2026/b.jpg"_s}));
    }

    // Server-side copies (copy.*) from the browser: the dialog checks the
    // destination as it is chosen, asks about existing objects, reports
    // progress and the outcome; a move without safe source removal preserves both addresses.
    void copyMoveDialog()
    {
        // As MinIO: conditional writes, but deletes without a condition, so its profile has
        // no move (RustFS does all MinIO's provider relies on).
        const QString conn = TestEnv::createConnectionAs(m_backend, u"minio"_s);
        const QString bucket = TestEnv::versionedFixture(m_backend, conn, {},
                                                         {u"src/a.txt"_s, u"src/b.txt"_s, u"src/sub/c.txt"_s, u"dst/a.txt"_s});
        QVERIFY(!bucket.isEmpty());
        const QString other = bucket + u"-other"_s;
        auto cleanup = qScopeGuard([&] {
            TestEnv::dropBucket(m_backend, conn, bucket);
            TestEnv::dropBucket(m_backend, conn, other);
        });
        TestEnv::call(m_backend, u"bucket.create"_s, {{u"connectionId"_s, conn}, {u"name"_s, other}});
        auto head = [&](const QString &b, const QString &key) {
            RpcError err;
            const QJsonValue r = TestEnv::call(m_backend, u"object.head"_s, {{u"connectionId"_s, conn}, {u"bucket"_s, b}, {u"key"_s, key}}, &err);
            return err.isError() ? QString() : r.toObject().value(u"etag"_s).toString();
        };
        const QString oldEtag = head(bucket, u"dst/a.txt"_s);
        QVERIFY(!oldEtag.isEmpty());

        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QObject *win = engine.rootObjects().first();
        QObject *page = waitFor(win, u"browserPage"_s);
        QVERIFY(page);
        QMetaObject::invokeMethod(page, "openBucket", Q_ARG(QVariant, conn), Q_ARG(QVariant, u"rustfs"_s),
                                  Q_ARG(QVariant, TestEnv::endpoint()), Q_ARG(QVariant, bucket), Q_ARG(QVariant, u"Enabled"_s));
        auto *model = qobject_cast<ObjectModel *>(waitFor(win, u"objectModel"_s));
        QVERIFY(model);
        QTRY_VERIFY_WITH_TIMEOUT(model->rowOfKey(u"src/"_s) >= 0, 5000);
        QVERIFY(model->enter(model->rowOfKey(u"src/"_s)));
        QTRY_COMPARE_WITH_TIMEOUT(model->rowCount(), 3, 5000);
        model->select(model->rowOfKey(u"src/a.txt"_s));
        model->select(model->rowOfKey(u"src/b.txt"_s), ObjectModel::Toggle);
        model->select(model->rowOfKey(u"src/sub/"_s), ObjectModel::Toggle);
        QObject *copyTo = waitFor(win, u"copyToAction"_s);
        QVERIFY(copyTo);
        QTRY_VERIFY(copyTo->property("visible").toBool());
        QVERIFY(copyTo->property("enabled").toBool());

        QObject *dialog = waitFor(win, u"copyDialog"_s);
        QVERIFY(dialog);
        QObject *reason = waitFor(win, u"copyReason"_s);
        QVERIFY(reason);
        auto settled = [&] {
            QTRY_VERIFY_WITH_TIMEOUT(!dialog->property("checking").toBool(), 5000);
        };
        auto done = [&] {
            QTRY_VERIFY2_WITH_TIMEOUT(dialog->property("phase").toString() == u"done"_s, qPrintable(dialog->property("error").toString()), 15000);
        };

        // Opened on the folder of the selection: the backend refuses it.
        QMetaObject::invokeMethod(copyTo, "trigger");
        QTRY_VERIFY(dialog->property("opened").toBool());
        settled();
        QCOMPARE(dialog->property("reason").toString(), u"copySameFolder"_s);
        QVERIFY(reason->property("visible").toBool());
        QCOMPARE(reason->property("text").toString(), u"The objects are already in this folder."_s);
        QVERIFY(!dialog->property("canStart").toBool());
        screenshot(win, u"copy-same-folder"_s);

        // Typed into the path field; the subfolder list follows.
        QObject *field = waitFor(win, u"destPrefixField"_s);
        QVERIFY(field);
        field->setProperty("text", u"dst/"_s);
        QMetaObject::invokeMethod(field, "textEdited");
        QCOMPARE(dialog->property("destPrefix").toString(), u"dst/"_s);
        settled();
        QCOMPARE(dialog->property("reason").toString(), QString());
        QVERIFY(dialog->property("canStart").toBool());
        screenshot(win, u"copy-dialog"_s);

        // dst/a.txt exists: asked first, then only the new ones are copied.
        QObject *conflicts = waitFor(win, u"copyConflictDialog"_s);
        QVERIFY(conflicts);
        QMetaObject::invokeMethod(dialog, "begin", Q_ARG(QVariant, u"ask"_s));
        QTRY_VERIFY_WITH_TIMEOUT(conflicts->property("opened").toBool(), 10000);
        QCOMPARE(conflicts->property("conflicts").toStringList(), QStringList{u"dst/a.txt"_s});
        screenshot(win, u"copy-conflicts"_s);
        QMetaObject::invokeMethod(conflicts, "resolve", Q_ARG(QVariant, u"skip"_s));
        done();
        QVariantMap outcome = dialog->property("outcome").toMap();
        QCOMPARE(outcome.value(u"state"_s).toString(), u"done"_s);
        QCOMPARE(outcome.value(u"copied"_s).toInt(), 2);
        QCOMPARE(outcome.value(u"skipped"_s).toInt(), 1);
        QVERIFY(!head(bucket, u"dst/b.txt"_s).isEmpty());
        QVERIFY(!head(bucket, u"dst/sub/c.txt"_s).isEmpty());
        QCOMPARE(head(bucket, u"dst/a.txt"_s), oldEtag);
        QVERIFY(dialog->property("opened").toBool()); // the outcome stays shown
        screenshot(win, u"copy-done"_s);
        QMetaObject::invokeMethod(dialog, "close");

        // Another bucket of the connection, its root.
        QTRY_COMPARE_WITH_TIMEOUT(model->rowCount(), 3, 5000);
        model->select(model->rowOfKey(u"src/a.txt"_s));
        model->select(model->rowOfKey(u"src/b.txt"_s), ObjectModel::Toggle);
        model->select(model->rowOfKey(u"src/sub/"_s), ObjectModel::Toggle);
        QMetaObject::invokeMethod(copyTo, "trigger");
        QTRY_VERIFY(dialog->property("opened").toBool());
        QTRY_VERIFY_WITH_TIMEOUT(dialog->property("buckets").toStringList().contains(other), 5000);
        dialog->setProperty("destBucket", other);
        dialog->setProperty("destPrefix", QString());
        settled();
        QVERIFY(dialog->property("canStart").toBool());
        QMetaObject::invokeMethod(dialog, "begin", Q_ARG(QVariant, u"ask"_s));
        done();
        outcome = dialog->property("outcome").toMap();
        QCOMPARE(outcome.value(u"copied"_s).toInt(), 3);
        for (const QString &key : {u"a.txt"_s, u"b.txt"_s, u"sub/c.txt"_s}) {
            QVERIFY2(!head(other, key).isEmpty(), qPrintable(key));
        }
        QMetaObject::invokeMethod(dialog, "close");

        // MinIO cannot condition removal on the copied object: its profile has
        // no move, so Move To… is not offered, and says why.
        model->select(model->rowOfKey(u"src/a.txt"_s));
        QObject *moveTo = waitFor(win, u"moveToAction"_s);
        QVERIFY(moveTo->property("visible").toBool());
        QVERIFY(!moveTo->property("enabled").toBool());
        QVERIFY(!waitFor(win, u"moveToItem"_s)->property("enabled").toBool());
        QVERIFY(moveTo->property("tooltip").toString().startsWith(u"the provider cannot delete the original"_s));
        // A move asked for anyway: copy.check refuses it, Move stays disabled.
        QMetaObject::invokeMethod(page, "copySelection", Q_ARG(QVariant, u"move"_s));
        QTRY_VERIFY(dialog->property("opened").toBool());
        QCOMPARE(dialog->property("mode").toString(), u"move"_s);
        dialog->setProperty("destPrefix", u"moved/"_s);
        settled();
        QCOMPARE(dialog->property("reason").toString(), u"copyMoveUnsupported"_s);
        QVERIFY(reason->property("visible").toBool());
        QVERIFY(reason->property("text").toString().startsWith(u"This provider cannot move objects safely"_s));
        QVERIFY(!waitFor(win, u"moveWarning"_s)->property("visible").toBool());
        QVERIFY(!dialog->property("canStart").toBool());
        screenshot(win, u"move-unsupported"_s);
        QMetaObject::invokeMethod(dialog, "begin", Q_ARG(QVariant, u"ask"_s));
        QCOMPARE(dialog->property("phase").toString(), u"choose"_s);
        QVERIFY(dialog->property("copyId").toString().isEmpty());
        QVERIFY(dialog->property("error").toString().isEmpty());
        QVERIFY(dialog->property("opened").toBool());
        QVERIFY(head(bucket, u"moved/a.txt"_s).isEmpty());
        QVERIFY(!head(bucket, u"src/a.txt"_s).isEmpty());
        const QJsonArray versions = TestEnv::call(m_backend, u"object.listVersions"_s,
                                                  {{u"connectionId"_s, conn}, {u"bucket"_s, bucket}, {u"key"_s, u"src/a.txt"_s}})
                                        .toObject().value(u"versions"_s).toArray();
        QCOMPARE(versions.size(), 1);
        QVERIFY(!versions.at(0).toObject().value(u"isDeleteMarker"_s).toBool());
        QMetaObject::invokeMethod(dialog, "close");
    }

    // The dialog picks a bucket of another connection; the objects pass
    // through this computer.
    void copyAcrossConnections()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        const QString conn2 = TestEnv::createConnection(m_backend);
        const QString bucket = TestEnv::versionedFixture(m_backend, conn, {}, {u"src/a.txt"_s, u"src/sub/c.txt"_s});
        QVERIFY(!bucket.isEmpty());
        const QString other = bucket + u"-across"_s;
        auto cleanup = qScopeGuard([&] {
            TestEnv::dropBucket(m_backend, conn, bucket);
            TestEnv::dropBucket(m_backend, conn, other);
        });
        TestEnv::call(m_backend, u"bucket.create"_s, {{u"connectionId"_s, conn}, {u"name"_s, other}});
        auto exists = [&](const QString &key) {
            RpcError err;
            TestEnv::call(m_backend, u"object.head"_s, {{u"connectionId"_s, conn2}, {u"bucket"_s, other}, {u"key"_s, key}}, &err);
            return !err.isError();
        };

        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QObject *win = engine.rootObjects().first();
        QObject *page = waitFor(win, u"browserPage"_s);
        QVERIFY(page);
        QMetaObject::invokeMethod(page, "openBucket", Q_ARG(QVariant, conn), Q_ARG(QVariant, u"rustfs"_s),
                                  Q_ARG(QVariant, TestEnv::endpoint()), Q_ARG(QVariant, bucket), Q_ARG(QVariant, u"Enabled"_s));
        auto *model = qobject_cast<ObjectModel *>(waitFor(win, u"objectModel"_s));
        QVERIFY(model);
        QTRY_VERIFY_WITH_TIMEOUT(model->rowOfKey(u"src/"_s) >= 0, 5000);
        QVERIFY(model->enter(model->rowOfKey(u"src/"_s)));
        QTRY_COMPARE_WITH_TIMEOUT(model->rowCount(), 2, 5000);
        model->select(model->rowOfKey(u"src/a.txt"_s));
        model->select(model->rowOfKey(u"src/sub/"_s), ObjectModel::Toggle);
        QObject *copyTo = waitFor(win, u"copyToAction"_s);
        QVERIFY(copyTo);
        QTRY_VERIFY(copyTo->property("enabled").toBool());

        QObject *dialog = waitFor(win, u"copyDialog"_s);
        QVERIFY(dialog);
        QMetaObject::invokeMethod(copyTo, "trigger");
        QTRY_VERIFY(dialog->property("opened").toBool());
        QObject *box = waitFor(win, u"destConnectionBox"_s);
        QVERIFY(box);
        QTRY_VERIFY_WITH_TIMEOUT(box->property("visible").toBool(), 5000);
        QObject *note = waitFor(win, u"acrossNote"_s);
        QVERIFY(note);
        QVERIFY(!note->property("visible").toBool());

        // Another connection: no bucket is chosen for the user.
        QMetaObject::invokeMethod(dialog, "chooseConnection", Q_ARG(QVariant, conn2));
        QCOMPARE(dialog->property("destConnectionId").toString(), conn2);
        QCOMPARE(dialog->property("destBucket").toString(), QString());
        QVERIFY(dialog->property("across").toBool());
        QVERIFY(note->property("visible").toBool());
        QVERIFY(!dialog->property("canStart").toBool());
        QTRY_VERIFY_WITH_TIMEOUT(dialog->property("buckets").toStringList().contains(other), 5000);
        dialog->setProperty("destBucket", other);
        dialog->setProperty("destPrefix", u"in/"_s);
        QTRY_VERIFY_WITH_TIMEOUT(!dialog->property("checking").toBool(), 5000);
        QCOMPARE(dialog->property("reason").toString(), QString());
        QTRY_VERIFY_WITH_TIMEOUT(dialog->property("canStart").toBool(), 5000);
        screenshot(win, u"copy-across"_s);

        QMetaObject::invokeMethod(dialog, "begin", Q_ARG(QVariant, u"ask"_s));
        QTRY_VERIFY2_WITH_TIMEOUT(dialog->property("phase").toString() == u"done"_s, qPrintable(dialog->property("error").toString()), 15000);
        const QVariantMap outcome = dialog->property("outcome").toMap();
        QCOMPARE(outcome.value(u"state"_s).toString(), u"done"_s);
        QCOMPARE(outcome.value(u"copied"_s).toInt(), 2);
        QCOMPARE(outcome.value(u"failed"_s).toInt(), 0);
        QCOMPARE(outcome.value(u"destConnectionId"_s).toString(), conn2);
        QVERIFY(exists(u"in/a.txt"_s));
        QVERIFY(exists(u"in/sub/c.txt"_s));
        QMetaObject::invokeMethod(dialog, "close");
    }

    // Ctrl+X / Ctrl+V in the table move objects between folders through
    // ObjectClipboard; the backend decides where a paste is possible.
    void clipboardCutPaste()
    {
        // As MinIO: conditional writes, but deletes without a condition, so its profile has
        // no move (RustFS does all MinIO's provider relies on).
        const QString conn = TestEnv::createConnectionAs(m_backend, u"minio"_s);
        const QString conn2 = TestEnv::createConnectionAs(m_backend, u"minio"_s);
        const QString bucket = TestEnv::versionedFixture(m_backend, conn, {}, {u"one/x.txt"_s, u"two/keep.txt"_s});
        QVERIFY(!bucket.isEmpty());
        auto cleanup = qScopeGuard([&] { TestEnv::dropBucket(m_backend, conn, bucket); });
        auto exists = [&](const QString &key) {
            RpcError err;
            TestEnv::call(m_backend, u"object.head"_s, {{u"connectionId"_s, conn}, {u"bucket"_s, bucket}, {u"key"_s, key}}, &err);
            return !err.isError();
        };

        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        auto *win = qobject_cast<QQuickWindow *>(engine.rootObjects().first());
        QObject *page = waitFor(win, u"browserPage"_s);
        QVERIFY(page);
        auto *clipboard = engine.singletonInstance<QObject *>("org.octobucket.app", "ObjectClipboard");
        QVERIFY(clipboard);
        auto open = [&](const QString &c) {
            QMetaObject::invokeMethod(page, "openBucket", Q_ARG(QVariant, c), Q_ARG(QVariant, u"rustfs"_s),
                                      Q_ARG(QVariant, TestEnv::endpoint()), Q_ARG(QVariant, bucket), Q_ARG(QVariant, u"Enabled"_s));
        };
        open(conn);
        auto *model = qobject_cast<ObjectModel *>(waitFor(win, u"objectModel"_s));
        QTRY_VERIFY_WITH_TIMEOUT(model->rowOfKey(u"one/"_s) >= 0, 5000);
        QVERIFY(model->enter(model->rowOfKey(u"one/"_s)));
        QTRY_COMPARE_WITH_TIMEOUT(model->rowCount(), 1, 5000);
        model->select(0);

        QObject *list = waitFor(win, u"objectList"_s);
        win->requestActivate();
        QVERIFY(QTest::qWaitForWindowActive(win));
        QMetaObject::invokeMethod(list, "forceActiveFocus");
        QTRY_VERIFY(list->property("activeFocus").toBool());
        // MinIO cannot remove a copied source conditionally: its profile has
        // no move, so Ctrl+X cuts nothing.
        QTRY_VERIFY(!page->property("canMove").toBool());
        QTest::keyClick(win, Qt::Key_X, Qt::ControlModifier);
        QCOMPARE(clipboard->property("count").toInt(), 0);
        QTest::keyClick(win, Qt::Key_C, Qt::ControlModifier);
        QCOMPARE(clipboard->property("count").toInt(), 1);
        QVERIFY(!clipboard->property("cut").toBool());

        // Pasting where the objects are: the paste action says why not.
        QObject *paste = waitFor(win, u"pasteAction"_s);
        QVERIFY(paste);
        QTRY_COMPARE_WITH_TIMEOUT(page->property("pasteReason").toString(), u"copySameFolder"_s, 5000);
        QVERIFY(!paste->property("enabled").toBool());

        // Another connection: the objects pass through this computer.
        open(conn2);
        QTRY_VERIFY_WITH_TIMEOUT(paste->property("enabled").toBool(), 5000);
        QCOMPARE(page->property("pasteReason").toString(), QString());

        // A cut that reached the clipboard anyway (put there directly): the
        // backend's check refuses pasting it before anything is copied.
        const QVariantMap src{{u"connectionId"_s, conn}, {u"bucket"_s, bucket}, {u"prefix"_s, u"one/"_s},
                              {u"keys"_s, QStringList{u"one/x.txt"_s}}, {u"prefixes"_s, QStringList{}}};
        QMetaObject::invokeMethod(clipboard, "put", Q_ARG(QVariant, src), Q_ARG(QVariant, true));
        QVERIFY(clipboard->property("cut").toBool());
        QVariant cut;
        QMetaObject::invokeMethod(clipboard, "isCut", qReturnArg(cut), QVariant(conn), QVariant(bucket), QVariant(u"one/x.txt"_s));
        QVERIFY(cut.toBool()); // the row is shown dimmed
        screenshot(win, u"clipboard-cut"_s);

        // The same bucket through conn2 lists "two/" too: wait for this connection's own listing.
        open(conn);
        QTRY_VERIFY_WITH_TIMEOUT(!model->isStale() && model->rowOfKey(u"two/"_s) >= 0, 5000);
        QVERIFY(model->enter(model->rowOfKey(u"two/"_s)));
        QTRY_COMPARE_WITH_TIMEOUT(model->rowCount(), 1, 5000);
        QTRY_COMPARE_WITH_TIMEOUT(page->property("pasteReason").toString(), u"copyMoveUnsupported"_s, 5000);
        QVERIFY(!paste->property("enabled").toBool());
        QVERIFY(paste->property("tooltip").toString().startsWith(u"This provider cannot move objects safely"_s));
        QMetaObject::invokeMethod(list, "forceActiveFocus");
        QTest::keyClick(win, Qt::Key_V, Qt::ControlModifier);
        // Ctrl+V asks the dialog, which shows the same reason and starts nothing.
        QObject *dialog = waitFor(win, u"copyDialog"_s);
        QTRY_VERIFY(dialog->property("opened").toBool());
        QTRY_COMPARE_WITH_TIMEOUT(dialog->property("reason").toString(), u"copyMoveUnsupported"_s, 5000);
        QVERIFY(!dialog->property("canStart").toBool());
        QCOMPARE(dialog->property("phase").toString(), u"choose"_s);
        QVERIFY(dialog->property("copyId").toString().isEmpty());
        QCOMPARE(clipboard->property("count").toInt(), 1);
        QVERIFY(!exists(u"two/x.txt"_s));
        QVERIFY(exists(u"one/x.txt"_s));
        QMetaObject::invokeMethod(dialog, "close");
        QTRY_VERIFY(!dialog->property("opened").toBool());

        // Ctrl+C keeps the clipboard after a paste.
        model->select(model->rowOfKey(u"two/keep.txt"_s));
        QMetaObject::invokeMethod(list, "forceActiveFocus");
        QTest::keyClick(win, Qt::Key_C, Qt::ControlModifier);
        QCOMPARE(clipboard->property("count").toInt(), 1);
        QVERIFY(!clipboard->property("cut").toBool());
        model->up();
        QTRY_VERIFY_WITH_TIMEOUT(model->rowOfKey(u"one/"_s) >= 0, 5000);
        QVERIFY(model->enter(model->rowOfKey(u"one/"_s)));
        QTRY_COMPARE_WITH_TIMEOUT(page->property("pasteReason").toString(), QString(), 5000);
        QMetaObject::invokeMethod(paste, "trigger");
        QTRY_VERIFY_WITH_TIMEOUT(dialog->property("phase").toString() == u"done"_s, 15000);
        QTRY_VERIFY(exists(u"one/keep.txt"_s));
        QVERIFY(exists(u"two/keep.txt"_s));
        QCOMPARE(clipboard->property("count").toInt(), 1);
    }

    // Rows dropped on a folder row or on a bucket of the sidebar: the drop
    // asks with a short summary (move by default, copy with Ctrl).
    void dropObjectsOnFolder()
    {
        // As MinIO: conditional writes, but deletes without a condition, so its profile has
        // no move (RustFS does all MinIO's provider relies on).
        const QString conn = TestEnv::createConnectionAs(m_backend, u"minio"_s);
        const QString bucket = TestEnv::versionedFixture(m_backend, conn, {}, {u"x.txt"_s, u"y.txt"_s, u"into/keep.txt"_s});
        QVERIFY(!bucket.isEmpty());
        auto cleanup = qScopeGuard([&] { TestEnv::dropBucket(m_backend, conn, bucket); });
        auto exists = [&](const QString &key) {
            RpcError err;
            TestEnv::call(m_backend, u"object.head"_s, {{u"connectionId"_s, conn}, {u"bucket"_s, bucket}, {u"key"_s, key}}, &err);
            return !err.isError();
        };

        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QObject *win = engine.rootObjects().first();
        QObject *page = waitFor(win, u"browserPage"_s);
        QMetaObject::invokeMethod(page, "openBucket", Q_ARG(QVariant, conn), Q_ARG(QVariant, u"rustfs"_s),
                                  Q_ARG(QVariant, TestEnv::endpoint()), Q_ARG(QVariant, bucket), Q_ARG(QVariant, u"Enabled"_s));
        auto *model = qobject_cast<ObjectModel *>(waitFor(win, u"objectModel"_s));
        QTRY_COMPARE_WITH_TIMEOUT(model->rowCount(), 3, 5000);
        model->select(model->rowOfKey(u"x.txt"_s));
        QObject *table = waitFor(win, u"objectTable"_s);
        QVERIFY(table);
        QObject *dialog = waitFor(win, u"copyDialog"_s);
        QVariant json;
        QMetaObject::invokeMethod(table, "dragData", qReturnArg(json));

        // MinIO has no move in its profile: rows are dragged as copies only.
        QTRY_VERIFY(!table->property("canMove").toBool());
        // A drop that proposes a move anyway: the backend's check refuses it,
        // and the dialog shows why without offering to start.
        QMetaObject::invokeMethod(table, "handleObjectsDrop", Q_ARG(QVariant, json.toString()), Q_ARG(QVariant, u"into/"_s),
                                  Q_ARG(QVariant, int(Qt::MoveAction)));
        QTRY_VERIFY(dialog->property("opened").toBool());
        QVERIFY(dialog->property("compact").toBool());
        QCOMPARE(dialog->property("mode").toString(), u"move"_s);
        QTRY_COMPARE_WITH_TIMEOUT(dialog->property("reason").toString(), u"copyMoveUnsupported"_s, 5000);
        QVERIFY(!dialog->property("checking").toBool());
        QVERIFY(!dialog->property("canStart").toBool());
        QCOMPARE(waitFor(win, u"copySummary"_s)->property("text").toString(), u"Move 1 object to “%1/into/”?"_s.arg(bucket));
        QVERIFY(waitFor(win, u"copyReason"_s)->property("visible").toBool());
        screenshot(win, u"drop-move-refused"_s);
        QMetaObject::invokeMethod(dialog, "begin", Q_ARG(QVariant, u"ask"_s));
        QCOMPARE(dialog->property("phase").toString(), u"choose"_s);
        QVERIFY(dialog->property("copyId").toString().isEmpty());
        QVERIFY(!exists(u"into/x.txt"_s));
        QVERIFY(exists(u"x.txt"_s));
        QMetaObject::invokeMethod(dialog, "close");
        QTRY_VERIFY(!dialog->property("opened").toBool());

        // A copy dropped on the folder asks before it runs.
        QMetaObject::invokeMethod(table, "handleObjectsDrop", Q_ARG(QVariant, json.toString()), Q_ARG(QVariant, u"into/"_s),
                                  Q_ARG(QVariant, int(Qt::CopyAction)));
        QTRY_VERIFY(dialog->property("opened").toBool());
        QCOMPARE(dialog->property("mode").toString(), u"copy"_s);
        QTRY_VERIFY_WITH_TIMEOUT(dialog->property("canStart").toBool(), 5000);
        QCOMPARE(waitFor(win, u"copySummary"_s)->property("text").toString(), u"Copy 1 object to “%1/into/”?"_s.arg(bucket));
        QCOMPARE(dialog->property("phase").toString(), u"choose"_s);
        screenshot(win, u"drop-confirm"_s);
        QMetaObject::invokeMethod(dialog, "close");
        QTRY_VERIFY(!dialog->property("opened").toBool());
        QVERIFY(!exists(u"into/x.txt"_s));

        // A folder dropped onto itself: the backend's reason.
        QTRY_VERIFY_WITH_TIMEOUT(model->rowOfKey(u"into/"_s) >= 0 && model->rowOfKey(u"x.txt"_s) >= 0, 5000);
        model->select(model->rowOfKey(u"into/"_s));
        QMetaObject::invokeMethod(table, "dragData", qReturnArg(json));
        QMetaObject::invokeMethod(table, "handleObjectsDrop", Q_ARG(QVariant, json.toString()), Q_ARG(QVariant, u"into/"_s),
                                  Q_ARG(QVariant, int(Qt::CopyAction)));
        QTRY_COMPARE_WITH_TIMEOUT(dialog->property("reason").toString(), u"copyIntoItself"_s, 5000);
        QVERIFY(!dialog->property("canStart").toBool());
        QMetaObject::invokeMethod(dialog, "close");

        // Copy (Ctrl) onto a bucket in the sidebar: its root.
        model->select(model->rowOfKey(u"y.txt"_s));
        QMetaObject::invokeMethod(table, "dragData", qReturnArg(json));
        QObject *sidebar = waitFor(win, u"connectionsSidebar"_s);
        QVERIFY(sidebar);
        model->up();
        QMetaObject::invokeMethod(sidebar, "handleObjectsDrop", Q_ARG(QVariant, json.toString()), Q_ARG(QVariant, conn), Q_ARG(QVariant, bucket),
                                  Q_ARG(QVariant, int(Qt::CopyAction)));
        QTRY_VERIFY(dialog->property("opened").toBool());
        QCOMPARE(dialog->property("mode").toString(), u"copy"_s);
        QTRY_COMPARE_WITH_TIMEOUT(dialog->property("reason").toString(), u"copySameFolder"_s, 5000);
        QMetaObject::invokeMethod(dialog, "close");
    }

    // A running copy keeps its dialog until it ends or is stopped; one the
    // dialog lets go of anyway, or one no dialog owns, shows on the page; a
    // backend crash makes the outcome unknown, and the dialog says so.
    void copyRunningDialog()
    {
        // Slow copies, seen running; a keyring that outlives the crash below.
        qputenv("OCTOD_DEBUG_COPY_DELAY_MS", "1500");
        qputenv("OCTOD_KEYRING", QByteArray(QByteArray("file:") + m_cfg.filePath(u"copy-keyring"_s).toUtf8()));
        auto restart = [&] {
            QSignalSpy ready(&m_backend, &BackendProcess::ready);
            m_backend.restart();
            QVERIFY(ready.wait(5000));
        };
        auto restore = qScopeGuard([&] {
            qunsetenv("OCTOD_DEBUG_COPY_DELAY_MS");
            qputenv("OCTOD_KEYRING", "memory");
            restart();
        });
        restart();
        QStringList keys;
        for (int i = 0; i < 12; ++i) {
            keys << u"src/k%1.txt"_s.arg(i);
        }
        const QString conn = TestEnv::createConnection(m_backend);
        const QString bucket = TestEnv::versionedFixture(m_backend, conn, {}, keys);
        QVERIFY(!bucket.isEmpty());
        auto cleanup = qScopeGuard([&] { TestEnv::dropBucket(m_backend, conn, bucket); });

        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        auto *win = qobject_cast<QQuickWindow *>(engine.rootObjects().first());
        QObject *page = waitFor(win, u"browserPage"_s);
        QMetaObject::invokeMethod(page, "openBucket", Q_ARG(QVariant, conn), Q_ARG(QVariant, u"rustfs"_s),
                                  Q_ARG(QVariant, TestEnv::endpoint()), Q_ARG(QVariant, bucket), Q_ARG(QVariant, u"Enabled"_s));
        auto *model = qobject_cast<ObjectModel *>(waitFor(win, u"objectModel"_s));
        QTRY_VERIFY_WITH_TIMEOUT(model->rowOfKey(u"src/"_s) >= 0, 5000);
        QVERIFY(model->enter(model->rowOfKey(u"src/"_s)));
        QTRY_COMPARE_WITH_TIMEOUT(model->rowCount(), 12, 5000);
        QObject *dialog = waitFor(win, u"copyDialog"_s);
        auto run = [&] {
            for (int i = 0; i < 12; ++i) {
                model->select(model->rowOfKey(keys.at(i)), i == 0 ? ObjectModel::Replace : ObjectModel::Toggle);
            }
            QMetaObject::invokeMethod(page, "copySelection", Q_ARG(QVariant, u"copy"_s));
            QTRY_VERIFY(dialog->property("opened").toBool());
            dialog->setProperty("destPrefix", u"dst/"_s);
            QTRY_VERIFY_WITH_TIMEOUT(dialog->property("canStart").toBool(), 5000);
            QMetaObject::invokeMethod(dialog, "begin", Q_ARG(QVariant, u"replace"_s));
            QTRY_COMPARE_WITH_TIMEOUT(dialog->property("phase").toString(), u"running"_s, 10000);
        };

        // Neither Esc nor the close buttons dismiss it; Stop shows the outcome.
        run();
        QVERIFY(!dialog->property("cancelEnabled").toBool());
        QVERIFY(!dialog->property("showCancel").toBool());
        QTest::keyClick(win, Qt::Key_Escape);
        QTest::qWait(100);
        QVERIFY(dialog->property("opened").toBool());
        QCOMPARE(dialog->property("phase").toString(), u"running"_s);
        screenshot(win, u"copy-running"_s);
        QMetaObject::invokeMethod(dialog, "stop");
        QTRY_COMPARE_WITH_TIMEOUT(dialog->property("phase").toString(), u"done"_s, 15000);
        QCOMPARE(dialog->property("outcome").toMap().value(u"state"_s).toString(), u"canceled"_s);
        QVERIFY(dialog->property("opened").toBool());
        QVERIFY(waitFor(win, u"copyResult"_s)->property("text").toString().startsWith(u"Stopped. What was copied before that stays copied."_s));
        QVERIFY(dialog->property("cancelEnabled").toBool());
        QMetaObject::invokeMethod(dialog, "close");
        QTRY_VERIFY(!dialog->property("opened").toBool());

        // Closed anyway (by the program): stopped, and its outcome stays on the page.
        run();
        const QString detachedId = dialog->property("copyId").toString();
        QMetaObject::invokeMethod(dialog, "close");
        QTRY_VERIFY(!dialog->property("opened").toBool());
        // Each update of the page's list makes its banners anew: looked up every time.
        auto banner = [&](const char *name) {
            QObject *b = waitFor(win, u"backgroundCopyBanner"_s, 100);
            return b ? b->property(name) : QVariant();
        };
        QTRY_COMPARE_WITH_TIMEOUT(banner("copy").toMap().value(u"id"_s).toString(), detachedId, 5000);
        QTRY_COMPARE_WITH_TIMEOUT(banner("copy").toMap().value(u"state"_s).toString(), u"canceled"_s, 15000);
        QVERIFY(banner("text").toString().startsWith(u"Stopped. What was copied before that stays copied."_s));
        QCOMPARE(banner("title").toString(), u"Copy from “%1/src/” to “%1/dst/”"_s.arg(bucket));
        QMetaObject::invokeMethod(page, "closeBackgroundCopy", Q_ARG(QVariant, detachedId));
        QTRY_VERIFY(!waitFor(win, u"backgroundCopyBanner"_s, 100));

        // A copy no dialog owns (started elsewhere through the API) is shown.
        QJsonObject params{{u"connectionId"_s, conn}, {u"bucket"_s, bucket},     {u"prefix"_s, u"src/"_s},
                           {u"keys"_s, QJsonArray{keys.at(0)}}, {u"destBucket"_s, bucket}, {u"destPrefix"_s, u"other/"_s},
                           {u"mode"_s, u"copy"_s}};
        const QString orphan = TestEnv::call(m_backend, u"copy.start"_s, params).toObject().value(u"copy"_s).toObject().value(u"id"_s).toString();
        QVERIFY(!orphan.isEmpty());
        QMetaObject::invokeMethod(page, "findBackgroundCopies");
        QTRY_COMPARE_WITH_TIMEOUT(banner("copy").toMap().value(u"id"_s).toString(), orphan, 5000);
        QTRY_COMPARE_WITH_TIMEOUT(banner("copy").toMap().value(u"state"_s).toString(), u"done"_s, 15000);
        QCOMPARE(banner("tone").toString(), u"positive"_s);
        QMetaObject::invokeMethod(page, "closeBackgroundCopy", Q_ARG(QVariant, orphan));

        // The backend dies while it copies: the result is unknown.
        run();
        QSignalSpy ready(&m_backend, &BackendProcess::ready);
        ::kill(pid_t(m_backend.pid()), SIGKILL);
        QTRY_COMPARE_WITH_TIMEOUT(dialog->property("phase").toString(), u"interrupted"_s, 5000);
        QObject *interrupted = waitFor(win, u"copyInterrupted"_s);
        QVERIFY(interrupted->property("visible").toBool());
        QVERIFY(interrupted->property("text").toString().startsWith(
            u"The backend stopped while the objects were being copied, so the result is unknown"_s));
        QVERIFY(interrupted->property("text").toString().contains(u"Check “%1/dst/”"_s.arg(bucket)));
        QVERIFY(dialog->property("cancelEnabled").toBool());
        QVERIFY(dialog->property("showCancel").toBool());
        screenshot(win, u"copy-interrupted"_s);
        QVERIFY(ready.wait(5000));
        QCOMPARE(dialog->property("phase").toString(), u"interrupted"_s);
        QMetaObject::invokeMethod(dialog, "close");
        QTRY_VERIFY(!dialog->property("opened").toBool());
        QVERIFY(!waitFor(win, u"backgroundCopyBanner"_s, 100));
    }

    // A typed destination folder the backend would have to guess at is
    // refused with its reason; a folder picked from the list is taken as it is.
    void copyTypedDestination()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        const QString bucket = TestEnv::versionedFixture(m_backend, conn, {}, {u"src/a.txt"_s, u"dst/x.txt"_s});
        QVERIFY(!bucket.isEmpty());
        auto cleanup = qScopeGuard([&] { TestEnv::dropBucket(m_backend, conn, bucket); });

        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QObject *win = engine.rootObjects().first();
        QObject *page = waitFor(win, u"browserPage"_s);
        QMetaObject::invokeMethod(page, "openBucket", Q_ARG(QVariant, conn), Q_ARG(QVariant, u"rustfs"_s),
                                  Q_ARG(QVariant, TestEnv::endpoint()), Q_ARG(QVariant, bucket), Q_ARG(QVariant, u"Enabled"_s));
        auto *model = qobject_cast<ObjectModel *>(waitFor(win, u"objectModel"_s));
        QTRY_VERIFY_WITH_TIMEOUT(model->rowOfKey(u"src/"_s) >= 0, 5000);
        QVERIFY(model->enter(model->rowOfKey(u"src/"_s)));
        QTRY_COMPARE_WITH_TIMEOUT(model->rowCount(), 1, 5000);
        model->select(model->rowOfKey(u"src/a.txt"_s));
        QObject *dialog = waitFor(win, u"copyDialog"_s);
        QMetaObject::invokeMethod(page, "copySelection", Q_ARG(QVariant, u"copy"_s));
        QTRY_VERIFY(dialog->property("opened").toBool());
        QObject *field = waitFor(win, u"destPrefixField"_s);
        QObject *reason = waitFor(win, u"copyReason"_s);
        auto type = [&](const QString &text) {
            field->setProperty("text", text);
            QMetaObject::invokeMethod(field, "textEdited");
            QVERIFY(dialog->property("destTyped").toBool());
            QTRY_VERIFY_WITH_TIMEOUT(!dialog->property("checking").toBool(), 5000);
        };

        type(u"/dst"_s);
        QCOMPARE(dialog->property("reason").toString(), u"copyDestLeadingSlash"_s);
        QVERIFY(reason->property("visible").toBool());
        QCOMPARE(reason->property("text").toString(),
                 u"Type the folder without the leading “/”: it is counted from the root already. A folder whose name really begins with “/” can be chosen in the list instead."_s);
        QVERIFY(!dialog->property("canStart").toBool());
        screenshot(win, u"copy-typed-slash"_s);
        type(u"dst//x"_s);
        QCOMPARE(dialog->property("reason").toString(), u"copyDestEmptyElement"_s);
        type(u"dst/../x"_s);
        QCOMPARE(dialog->property("reason").toString(), u"copyDestDotElement"_s);
        QVERIFY(!dialog->property("canStart").toBool());
        type(u"dst"_s);
        QCOMPARE(dialog->property("reason").toString(), QString());
        QVERIFY(dialog->property("canStart").toBool());

        // Picked from the list of the root: no longer typed.
        type(QString());
        QObject *list = waitFor(win, u"destFolderList"_s);
        QTRY_COMPARE_WITH_TIMEOUT(dialog->property("folders").toStringList(), (QStringList{u"dst/"_s, u"src/"_s}), 5000);
        QQuickItem *row = nullptr;
        QTRY_VERIFY((row = qobject_cast<QQuickItem *>(list)->property("contentItem").value<QQuickItem *>()->childItems().value(0)));
        QMetaObject::invokeMethod(row, "clicked");
        QCOMPARE(dialog->property("destPrefix").toString(), u"dst/"_s);
        QVERIFY(!dialog->property("destTyped").toBool());
        QTRY_VERIFY_WITH_TIMEOUT(dialog->property("canStart").toBool(), 5000);
        QMetaObject::invokeMethod(dialog, "close");
    }

    // Two dropped files with the same name collide inside the upload: the
    // page says so, and the rest of the drop is uploaded.
    void uploadBatchCollisionShown()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        const QString bucket = TestEnv::versionedFixture(m_backend, conn, {});
        QVERIFY(!bucket.isEmpty());
        auto cleanup = qScopeGuard([&] { TestEnv::dropBucket(m_backend, conn, bucket); });
        QTemporaryDir tmp;
        const QString a = tmp.filePath(u"a/report.pdf"_s);
        const QString b = tmp.filePath(u"b/report.pdf"_s);
        const QString other = tmp.filePath(u"other.txt"_s);
        for (const QString &path : {a, b, other}) {
            QVERIFY(QDir().mkpath(QFileInfo(path).path()));
            QFile f(path);
            QVERIFY(f.open(QIODevice::WriteOnly));
            f.write("x");
        }

        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QObject *win = engine.rootObjects().first();
        auto *transfers = engine.singletonInstance<TransferModel *>("org.octobucket.app", "Transfers");
        QSignalSpy failed(transfers, &TransferModel::requestFailed);
        QSignalSpy conflicts(transfers, &TransferModel::uploadConflicts);
        transfers->upload(conn, bucket, u"up/"_s, {QUrl::fromLocalFile(a), QUrl::fromLocalFile(other), QUrl::fromLocalFile(b)});
        QTRY_COMPARE_WITH_TIMEOUT(failed.size(), 2, 5000);
        for (const auto &args : std::as_const(failed)) {
            QCOMPARE(args.at(3).toString(), u"uploadBatchCollision"_s);
        }
        QObject *errors = findByName(win, u"errorBanner"_s);
        QVERIFY(errors->property("visible").toBool());
        // both refused paths are told, not only the last one
        QCOMPARE(errors->property("text").toString(), u"2 items were not started."_s);
        const QString why =
            u"Not uploaded: these files and folders would all be stored as “up/report.pdf”, one over the other: %1, %2. Upload them one at a time, or rename them first."_s
                .arg(a, b);
        const QString listed = findByName(win, u"notStartedItems"_s)->property("text").toString();
        QVERIFY2(listed.contains(a + u": "_s + why) && listed.contains(b + u": "_s + why), qPrintable(listed));
        screenshot(win, u"upload-batch-collision"_s);
        auto exists = [&](const QString &key) {
            RpcError err;
            TestEnv::call(m_backend, u"object.head"_s, {{u"connectionId"_s, conn}, {u"bucket"_s, bucket}, {u"key"_s, key}}, &err);
            return !err.isError();
        };
        QTRY_VERIFY_WITH_TIMEOUT(exists(u"up/other.txt"_s), 5000);
        QVERIFY(!exists(u"up/report.pdf"_s));
        QCOMPARE(conflicts.size(), 0);
    }

    // No serverCopy in the profile: nothing of copying is offered.
    void copyHiddenWhenUnsupported()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        auto *win = qobject_cast<QQuickWindow *>(engine.rootObjects().first());
        QObject *page = waitFor(win, u"browserPage"_s);
        QVariantMap p = profile(conn, u"seed-plain"_s);
        setFeature(p, u"serverCopy"_s, u"unsupported"_s);
        prime(engine, conn, u"seed-plain"_s, p);
        QMetaObject::invokeMethod(page, "openBucket", Q_ARG(QVariant, conn), Q_ARG(QVariant, u"rustfs"_s),
                                  Q_ARG(QVariant, TestEnv::endpoint()), Q_ARG(QVariant, u"seed-plain"_s), Q_ARG(QVariant, QString()));
        auto *model = qobject_cast<ObjectModel *>(waitFor(win, u"objectModel"_s));
        QTRY_VERIFY_WITH_TIMEOUT(model->rowCount() > 0, 5000);
        model->select(0);
        QVERIFY(!page->property("serverCopy").toBool());
        for (const QString &name : {u"copyToAction"_s, u"moveToAction"_s, u"pasteAction"_s, u"copyToItem"_s, u"moveToItem"_s}) {
            QObject *o = waitFor(win, name);
            QVERIFY2(o, qPrintable(name));
            QVERIFY2(!o->property("visible").toBool(), qPrintable(name));
        }
        QVERIFY(!waitFor(win, u"objectTable"_s)->property("serverCopy").toBool());

        auto *clipboard = engine.singletonInstance<QObject *>("org.octobucket.app", "ObjectClipboard");
        QObject *list = waitFor(win, u"objectList"_s);
        win->requestActivate();
        QVERIFY(QTest::qWaitForWindowActive(win));
        QMetaObject::invokeMethod(list, "forceActiveFocus");
        QTest::keyClick(win, Qt::Key_X, Qt::ControlModifier);
        QCOMPARE(clipboard->property("count").toInt(), 0);
    }

    // A bucket whose profile refuses moves (it has or had versioning) offers
    // no Move To…, cut or drag-as-move, and says why; copies stay.
    void moveHiddenInVersionedBucket()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        auto *win = qobject_cast<QQuickWindow *>(engine.rootObjects().first());
        QObject *page = waitFor(win, u"browserPage"_s);
        QVariantMap p = profile(conn, u"seed-versioned"_s);
        setFeature(p, u"serverCopy"_s, u"supported"_s);
        setFeature(p, u"move"_s, u"unsupported"_s, u"moveVersionedBucket"_s);
        prime(engine, conn, u"seed-versioned"_s, p);
        QMetaObject::invokeMethod(page, "openBucket", Q_ARG(QVariant, conn), Q_ARG(QVariant, u"rustfs"_s),
                                  Q_ARG(QVariant, TestEnv::endpoint()), Q_ARG(QVariant, u"seed-versioned"_s), Q_ARG(QVariant, u"Enabled"_s));
        auto *model = qobject_cast<ObjectModel *>(waitFor(win, u"objectModel"_s));
        QTRY_VERIFY_WITH_TIMEOUT(model->rowCount() > 0, 5000);
        model->select(0);
        QVERIFY(page->property("serverCopy").toBool());
        QVERIFY(!page->property("canMove").toBool());
        QVERIFY2(page->property("moveReason").toString().contains(u"versioning"_s), qPrintable(page->property("moveReason").toString()));
        QObject *moveTo = waitFor(win, u"moveToAction"_s);
        QVERIFY(moveTo->property("visible").toBool());
        QVERIFY(!moveTo->property("enabled").toBool());
        QVERIFY(waitFor(win, u"copyToAction"_s)->property("enabled").toBool());
        QVERIFY(!waitFor(win, u"objectTable"_s)->property("canMove").toBool());

        auto *clipboard = engine.singletonInstance<QObject *>("org.octobucket.app", "ObjectClipboard");
        QObject *list = waitFor(win, u"objectList"_s);
        win->requestActivate();
        QVERIFY(QTest::qWaitForWindowActive(win));
        QMetaObject::invokeMethod(list, "forceActiveFocus");
        QTest::keyClick(win, Qt::Key_X, Qt::ControlModifier);
        QCOMPARE(clipboard->property("count").toInt(), 0);
        QTest::keyClick(win, Qt::Key_C, Qt::ControlModifier);
        QCOMPARE(clipboard->property("count").toInt(), 1);
        QMetaObject::invokeMethod(clipboard, "clear");
    }

    // The id of an edited or removed connection may point to another storage
    // afterwards: what was cut or copied from it is forgotten, a selection of
    // another connection stays.
    void clipboardForgetsEditedConnection()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        auto cleanup = qScopeGuard([&] { TestEnv::call(m_backend, u"connection.delete"_s, {{u"id"_s, conn}}); });
        QQmlEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        const QString qml = QString::fromUtf8(R"(
            import QtQuick
            import org.kde.kirigami as Kirigami
            import org.octobucket.app
            Kirigami.ApplicationWindow {
                width: 1200; height: 900; visible: true
                pageStack.initialPage: ConnectionPage { objectName: "connectionPage"; connectionId: "%1" }
            })").arg(conn);
        auto win = load(engine, qml.toUtf8());
        QObject *page = waitFor(win.get(), u"connectionPage"_s);
        QTRY_VERIFY_WITH_TIMEOUT(page->property("loaded").toBool(), 5000);
        auto *clipboard = engine.singletonInstance<QObject *>("org.octobucket.app", "ObjectClipboard");
        QVERIFY(clipboard);
        auto put = [&](const QString &c) {
            const QVariantMap src{{u"connectionId"_s, c}, {u"bucket"_s, u"b"_s}, {u"prefix"_s, QString()},
                                  {u"keys"_s, QVariantList{u"a.txt"_s}}, {u"prefixes"_s, QVariantList()}};
            QMetaObject::invokeMethod(clipboard, "put", Q_ARG(QVariant, src), Q_ARG(QVariant, true));
        };
        QSignalSpy edited(page, SIGNAL(edited(QString)));

        put(u"other-connection"_s);
        QObject *save = waitFor(win.get(), u"saveButton"_s);
        QTRY_VERIFY(save->property("enabled").toBool());
        QMetaObject::invokeMethod(save, "clicked");
        QTRY_COMPARE_WITH_TIMEOUT(edited.count(), 1, 5000);
        QCOMPARE(clipboard->property("count").toInt(), 1);
        QCOMPARE(edited.first().first().toString(), conn);

        put(conn);
        QCOMPARE(clipboard->property("count").toInt(), 1);
        QTRY_VERIFY(!page->property("saving").toBool());
        QTRY_VERIFY(save->property("enabled").toBool());
        QMetaObject::invokeMethod(save, "clicked");
        QTRY_COMPARE_WITH_TIMEOUT(clipboard->property("count").toInt(), 0, 5000);
        QVERIFY(!clipboard->property("cut").toBool());
    }

    // Saving a connection closes the browser view of that connection only.
    void editClosesBrowserView()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        const QString other = TestEnv::createConnection(m_backend);
        auto cleanup = qScopeGuard([&] {
            TestEnv::call(m_backend, u"connection.delete"_s, {{u"id"_s, conn}});
            TestEnv::call(m_backend, u"connection.delete"_s, {{u"id"_s, other}});
        });
        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QObject *win = engine.rootObjects().first();
        QObject *page = waitFor(win, u"browserPage"_s);
        QVERIFY(page);
        QMetaObject::invokeMethod(page, "openBucket", Q_ARG(QVariant, conn), Q_ARG(QVariant, u"rustfs"_s),
                                  Q_ARG(QVariant, TestEnv::endpoint()), Q_ARG(QVariant, u"seed-plain"_s), Q_ARG(QVariant, QString()));
        QTRY_COMPARE_WITH_TIMEOUT(page->property("connectionId").toString(), conn, 5000);

        auto saveEdit = [&](const QString &id) {
            QVERIFY(QMetaObject::invokeMethod(win, "editConnection", Q_ARG(QVariant, id)));
            QObject *editor = nullptr;
            QTRY_VERIFY_WITH_TIMEOUT((editor = win->findChild<QObject *>(u"saveButton"_s)) != nullptr, 5000);
            QTRY_VERIFY_WITH_TIMEOUT(editor->property("enabled").toBool(), 5000);
            QMetaObject::invokeMethod(editor, "clicked");
        };
        saveEdit(other);
        QTest::qWait(1000);
        QCOMPARE(page->property("connectionId").toString(), conn);

        saveEdit(conn);
        QTRY_COMPARE_WITH_TIMEOUT(page->property("connectionId").toString(), QString(), 5000);
        QCOMPARE(page->property("bucket").toString(), QString());
    }

    void clipboardForgetsRemovedConnection()
    {
        const QString conn = TestEnv::createConnection(m_backend);
        QString conn2;
        auto cleanup = qScopeGuard([&] {
            for (const QString &id : {conn, conn2}) {
                if (!id.isEmpty())
                    TestEnv::call(m_backend, u"connection.delete"_s, {{u"id"_s, id}});
            }
        });
        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QObject *win = engine.rootObjects().first();
        QObject *dialog = waitFor(win, u"removeConnectionDialog"_s);
        QVERIFY(dialog);
        auto *clipboard = engine.singletonInstance<QObject *>("org.octobucket.app", "ObjectClipboard");
        QVERIFY(clipboard);
        auto put = [&](const QString &c) {
            const QVariantMap src{{u"connectionId"_s, c}, {u"bucket"_s, u"b"_s}, {u"prefix"_s, QString()},
                                  {u"keys"_s, QVariantList{u"a.txt"_s}}, {u"prefixes"_s, QVariantList()}};
            QMetaObject::invokeMethod(clipboard, "put", Q_ARG(QVariant, src), Q_ARG(QVariant, true));
        };
        put(u"other-connection"_s);
        dialog->setProperty("connectionId", conn);
        QMetaObject::invokeMethod(dialog, "confirmed");
        QTRY_VERIFY_WITH_TIMEOUT(TestEnv::call(m_backend, u"connection.get"_s, {{u"id"_s, conn}}).toObject().isEmpty(), 5000);
        QCOMPARE(clipboard->property("count").toInt(), 1);

        conn2 = TestEnv::createConnection(m_backend);
        put(conn2);
        dialog->setProperty("connectionId", conn2);
        QMetaObject::invokeMethod(dialog, "confirmed");
        QTRY_COMPARE_WITH_TIMEOUT(clipboard->property("count").toInt(), 0, 5000);
        QMetaObject::invokeMethod(clipboard, "clear");
    }

    // Trust on first use (testtrust): the test is refused with the identity
    // to trust; the page asks, puts the backend's pin into the field the
    // backend names and tests again; the form shows the fingerprint.
    void trustPrompt()
    {
        QTemporaryDir root;
        QVERIFY(root.isValid());
        QQmlEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        auto win = load(engine, R"(
            import QtQuick
            import org.kde.kirigami as Kirigami
            import org.octobucket.app
            Kirigami.ApplicationWindow {
                width: 1200; height: 900; visible: true
                pageStack.initialPage: ConnectionPage { objectName: "connectionPage" }
            })");
        QVERIFY(win);
        QObject *page = waitFor(win.get(), u"connectionPage"_s);
        QTRY_VERIFY_WITH_TIMEOUT(page->property("loaded").toBool(), 5000);
        QObject *provider = waitFor(win.get(), u"provider-testtrust"_s);
        QVERIFY(provider);
        QMetaObject::invokeMethod(provider, "clicked");
        waitFor(win.get(), u"field-root"_s)->setProperty("text", root.path());
        QObject *pin = waitFor(win.get(), u"field-hostKey"_s);
        QVERIFY(pin);
        QTRY_VERIFY(pin->property("text").toString().startsWith(u"None yet"_s));
        QVERIFY(!findByName(win.get(), u"forget-hostKey"_s));

        QObject *test = waitFor(win.get(), u"testButton"_s);
        QTRY_VERIFY(test->property("enabled").toBool());
        QMetaObject::invokeMethod(test, "clicked");
        QObject *dialog = waitFor(win.get(), u"trustDialog"_s);
        QVERIFY(dialog);
        QTRY_VERIFY_WITH_TIMEOUT(dialog->property("opened").toBool(), 5000);
        QCOMPARE(page->property("testState").toString(), u"error"_s);
        const QString fingerprint = waitFor(win.get(), u"trustFingerprint"_s)->property("text").toString();
        QVERIFY2(fingerprint.startsWith(u"SHA256:"_s), qPrintable(fingerprint));
        QVERIFY(waitFor(win.get(), u"trustMessage"_s)->property("text").toString().contains(u"does not trust yet"_s));
        screenshot(win.get(), u"trust-prompt"_s);

        QMetaObject::invokeMethod(dialog, "trust");
        QTRY_COMPARE_WITH_TIMEOUT(page->property("testState").toString(), u"ok"_s, 5000);
        QTRY_COMPARE(pin->property("text").toString(), fingerprint);
        QObject *forget = waitFor(win.get(), u"forget-hostKey"_s);
        QVERIFY(forget && forget->property("visible").toBool());
        QCOMPARE(forget->property("text").toString(), u"Forget the identity"_s);
        screenshot(win.get(), u"trust-pinned"_s);
        QMetaObject::invokeMethod(forget, "clicked");
        QTRY_VERIFY(pin->property("text").toString().startsWith(u"None yet"_s));
    }

    // Outside the connection page an untrusted server is refused with the
    // text of its code, which sends the user to the connection's settings.
    void untrustedBrowseShowsText()
    {
        QTemporaryDir root;
        QVERIFY(root.isValid());
        RpcError err;
        const QJsonObject created = TestEnv::call(m_backend, u"connection.create"_s,
                                                  {{u"name"_s, u"untrusted"_s}, {u"provider"_s, u"testtrust"_s},
                                                   {u"settings"_s, QJsonObject{{u"root"_s, root.path()}}}}, &err)
                                        .toObject();
        QVERIFY2(!err.isError(), qPrintable(err.message));
        const QString conn = created.value(u"id"_s).toString();
        auto drop = qScopeGuard([&] { TestEnv::call(m_backend, u"connection.delete"_s, {{u"id"_s, conn}}); });

        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QObject *win = engine.rootObjects().first();
        auto *header = qobject_cast<QQuickItem *>(waitFor(win, u"connection-untrusted"_s));
        QVERIFY(header);
        QTRY_VERIFY(header->parentItem()->property("filesAvailable").toBool());
        QMetaObject::invokeMethod(header, "clicked");
        QObject *banner = waitFor(win, u"errorBanner"_s);
        QVERIFY(banner);
        QTRY_VERIFY_WITH_TIMEOUT(banner->property("visible").toBool(), 5000);
        QVERIFY2(banner->property("text").toString().contains(u"does not trust yet"_s), qPrintable(banner->property("text").toString()));
        screenshot(win, u"untrusted-browse"_s);
    }

    // A multi-line secret taken from a file (testpaths' key, pem + secret +
    // fromFile): the form sends the path, the backend reads the file and
    // says what is wrong with it; the editor then shows the secret as stored.
    void secretFromFile()
    {
        QTemporaryDir dir;
        QVERIFY(dir.isValid());
        const QString keyPath = dir.filePath(u"id_test"_s);
        const QString largePath = dir.filePath(u"large"_s);
        const QByteArray key = "-----BEGIN PRIVATE KEY-----\nZ3VpLWtleS0wMDAx\n-----END PRIVATE KEY-----\n";
        for (const auto &[path, content] : {std::pair{keyPath, key}, std::pair{largePath, QByteArray(64 * 1024 + 1, 'x')}}) {
            QFile f(path);
            QVERIFY(f.open(QIODevice::WriteOnly));
            f.write(content);
        }
        QVERIFY(QDir(dir.path()).mkpath(u"root"_s));

        QString id;
        {
            QQmlEngine engine;
            KLocalization::setupLocalizedContext(&engine);
            auto win = load(engine, R"(
                import QtQuick
                import org.kde.kirigami as Kirigami
                import org.octobucket.app
                Kirigami.ApplicationWindow {
                    width: 1200; height: 900; visible: true
                    pageStack.initialPage: ConnectionPage { objectName: "connectionPage" }
                })");
            QVERIFY(win);
            QObject *page = waitFor(win.get(), u"connectionPage"_s);
            QTRY_VERIFY_WITH_TIMEOUT(page->property("loaded").toBool(), 5000);
            QObject *provider = waitFor(win.get(), u"provider-testpaths"_s);
            QVERIFY(provider);
            QMetaObject::invokeMethod(provider, "clicked");
            QObject *form = waitFor(win.get(), u"schemaSettings"_s);
            QObject *keyField = waitFor(win.get(), u"field-key"_s);
            QObject *fromFile = waitFor(win.get(), u"fromFile-key"_s);
            QVERIFY(form && keyField && fromFile);
            QCOMPARE(fromFile->property("text").toString(), u"From file…"_s);
            QCOMPARE(keyField->property("placeholderText").toString(), u"-----BEGIN PRIVATE KEY-----"_s);
            waitFor(win.get(), u"nameField"_s)->setProperty("text", u"keyed"_s);
            waitFor(win.get(), u"field-root"_s)->setProperty("text", dir.filePath(u"root"_s));
            QObject *save = waitFor(win.get(), u"saveButton"_s);
            QTRY_VERIFY(save->property("enabled").toBool());

            // The file dialog's choice, as the dialog hands it over.
            QMetaObject::invokeMethod(form, "setFile", Q_ARG(QVariant, u"key"_s), Q_ARG(QVariant, largePath));
            QTRY_COMPARE(waitFor(win.get(), u"hint-key"_s)->property("text").toString(), u"The file is larger than 64 KiB."_s);
            QVERIFY(!save->property("enabled").toBool());
            // Typing a value instead drops the file.
            keyField->setProperty("text", QString::fromLatin1(key));
            QTRY_VERIFY(!findByName(win.get(), u"file-key"_s));
            QTRY_VERIFY(save->property("enabled").toBool());
            QMetaObject::invokeMethod(form, "setFile", Q_ARG(QVariant, u"key"_s), Q_ARG(QVariant, keyPath));
            QCOMPARE(keyField->property("text").toString(), QString());
            QObject *chosen = waitFor(win.get(), u"file-key"_s);
            QVERIFY(chosen && chosen->property("text").toString().contains(keyPath));
            QTRY_VERIFY(save->property("enabled").toBool());
            screenshot(win.get(), u"secret-from-file"_s);
            QMetaObject::invokeMethod(save, "clicked");
            QTRY_VERIFY_WITH_TIMEOUT(!page->property("saving").toBool(), 5000);
            QCOMPARE(page->property("saveError").toString(), QString());

            for (const QJsonValue &v : TestEnv::call(m_backend, u"connection.list"_s, {}).toObject().value(u"items"_s).toArray()) {
                if (v.toObject().value(u"name"_s).toString() == u"keyed"_s) {
                    id = v.toObject().value(u"id"_s).toString();
                }
            }
            QVERIFY(!id.isEmpty());
        }
        auto drop = qScopeGuard([&] { TestEnv::call(m_backend, u"connection.delete"_s, {{u"id"_s, id}}); });
        const QJsonObject dump = TestEnv::call(m_backend, u"debug.keyringDump"_s, {}).toObject();
        QCOMPARE(dump.value(id + u"/key"_s).toString(), QString::fromLatin1(key));

        // Editing: the key is stored, it can be replaced or removed.
        QQmlEngine editEngine;
        KLocalization::setupLocalizedContext(&editEngine);
        const QString qml = QString::fromUtf8(R"(
            import QtQuick
            import org.kde.kirigami as Kirigami
            import org.octobucket.app
            Kirigami.ApplicationWindow {
                width: 1200; height: 900; visible: true
                pageStack.initialPage: ConnectionPage { objectName: "connectionPage"; connectionId: "%1" }
            })").arg(id);
        auto edit = load(editEngine, qml.toUtf8());
        QObject *editPage = waitFor(edit.get(), u"connectionPage"_s);
        QTRY_VERIFY_WITH_TIMEOUT(editPage->property("loaded").toBool(), 5000);
        QObject *stored = waitFor(edit.get(), u"field-key"_s);
        QVERIFY(stored);
        QTRY_COMPARE(stored->property("placeholderText").toString(), u"Stored – paste a new one to replace it"_s);
        QObject *clear = waitFor(edit.get(), u"clear-key"_s);
        QVERIFY(clear && clear->property("visible").toBool());
        QCOMPARE(clear->property("text").toString(), u"Remove the stored key"_s);
    }

    // Signing in (testsignin, against the fake authorization server of the
    // backend): the button opens the browser at the backend's URL, the page
    // waits for the sign-in and shows the account, and the connection is
    // saved with the token the backend keeps; the client sees no token.
    void signInFlow()
    {
        QTemporaryDir root;
        QVERIFY(root.isValid());
        FakeBrowser browser;
        QDesktopServices::setUrlHandler(u"http"_s, &browser, "remember");
        auto unset = qScopeGuard([] { QDesktopServices::unsetUrlHandler(u"http"_s); });
        QString id;
        {
            QQmlEngine engine;
            KLocalization::setupLocalizedContext(&engine);
            auto win = load(engine, R"(
                import QtQuick
                import org.kde.kirigami as Kirigami
                import org.octobucket.app
                Kirigami.ApplicationWindow {
                    width: 1200; height: 900; visible: true
                    pageStack.initialPage: ConnectionPage { objectName: "connectionPage" }
                })");
            QVERIFY(win);
            QObject *page = waitFor(win.get(), u"connectionPage"_s);
            QTRY_VERIFY_WITH_TIMEOUT(page->property("loaded").toBool(), 5000);
            QObject *provider = waitFor(win.get(), u"provider-testsignin"_s);
            QVERIFY(provider);
            QMetaObject::invokeMethod(provider, "clicked");
            waitFor(win.get(), u"nameField"_s)->setProperty("text", u"signed"_s);
            waitFor(win.get(), u"field-root"_s)->setProperty("text", root.path());
            QObject *account = waitFor(win.get(), u"field-account"_s);
            QObject *signIn = waitFor(win.get(), u"signIn-account"_s);
            QObject *save = waitFor(win.get(), u"saveButton"_s);
            QVERIFY(account && signIn && save);
            QCOMPARE(account->property("text").toString(), u"Not signed in"_s);
            QCOMPARE(signIn->property("text").toString(), u"Sign In…"_s);
            QTest::qWait(300);
            QVERIFY(!save->property("enabled").toBool());

            QMetaObject::invokeMethod(signIn, "clicked");
            QTRY_VERIFY_WITH_TIMEOUT(!browser.opened.isEmpty(), 5000);
            QObject *url = waitFor(win.get(), u"signInUrl"_s);
            QVERIFY(url);
            QCOMPARE(url->property("text").toString(), browser.opened);
            QVERIFY(waitFor(win.get(), u"signInCode"_s));
            screenshot(win.get(), u"sign-in-waiting"_s);
            // The user signs in at the service.
            browser.openUrl(QUrl(browser.opened));
            QTRY_VERIFY_WITH_TIMEOUT(browser.page.contains(u"Signed in"_s), 5000);
            QTRY_COMPARE_WITH_TIMEOUT(account->property("text").toString(), u"ann <ann@example.com>"_s, 5000);
            QCOMPARE(signIn->property("text").toString(), u"Sign In Again"_s);
            QVERIFY(!findByName(win.get(), u"signInUrl"_s));
            QTRY_VERIFY(save->property("enabled").toBool());
            screenshot(win.get(), u"sign-in-done"_s);

            QMetaObject::invokeMethod(save, "clicked");
            QTRY_VERIFY_WITH_TIMEOUT(!page->property("saving").toBool(), 5000);
            QCOMPARE(page->property("saveError").toString(), QString());
            for (const QJsonValue &v : TestEnv::call(m_backend, u"connection.list"_s, {}).toObject().value(u"items"_s).toArray()) {
                if (v.toObject().value(u"name"_s).toString() == u"signed"_s) {
                    id = v.toObject().value(u"id"_s).toString();
                }
            }
            QVERIFY(!id.isEmpty());
        }
        auto drop = qScopeGuard([&] { TestEnv::call(m_backend, u"connection.delete"_s, {{u"id"_s, id}}); });
        const QJsonObject dump = TestEnv::call(m_backend, u"debug.keyringDump"_s, {}).toObject();
        QVERIFY(dump.value(id + u"/token"_s).toString().contains(u"access_token"_s));

        // Editing: the account shows, signing in again is offered, and a
        // canceled sign-in changes nothing.
        QQmlEngine editEngine;
        KLocalization::setupLocalizedContext(&editEngine);
        const QString qml = QString::fromUtf8(R"(
            import QtQuick
            import org.kde.kirigami as Kirigami
            import org.octobucket.app
            Kirigami.ApplicationWindow {
                width: 1200; height: 900; visible: true
                pageStack.initialPage: ConnectionPage { objectName: "connectionPage"; connectionId: "%1" }
            })").arg(id);
        auto edit = load(editEngine, qml.toUtf8());
        QObject *editPage = waitFor(edit.get(), u"connectionPage"_s);
        QTRY_VERIFY_WITH_TIMEOUT(editPage->property("loaded").toBool(), 5000);
        QObject *account = waitFor(edit.get(), u"field-account"_s);
        QTRY_COMPARE(account->property("text").toString(), u"ann <ann@example.com>"_s);
        QDesktopServices::unsetUrlHandler(u"http"_s);
        FakeBrowser idle;
        QDesktopServices::setUrlHandler(u"http"_s, &idle, "remember");
        QMetaObject::invokeMethod(waitFor(edit.get(), u"signIn-account"_s), "clicked");
        QObject *cancel = waitFor(edit.get(), u"signInCancel"_s);
        QVERIFY(cancel);
        QMetaObject::invokeMethod(cancel, "clicked");
        QTRY_VERIFY(!findByName(edit.get(), u"signInUrl"_s));
        QCOMPARE(account->property("text").toString(), u"ann <ann@example.com>"_s);
        QVERIFY(!findByName(edit.get(), u"signInError"_s));
    }

    // A connection of a kind other than S3 (the backend's testdir kind,
    // offered with -debug-api): the UI hides everything of S3 by the
    // connection's profile and builds the editor from the descriptor's form,
    // with no code of its own for the kind.
    // A connection without buckets (FTP, deploy/ftp): the sidebar opens it
    // directly, the browser lists its folders from its root and shows nothing
    // of buckets; its form is the one of the descriptor's schema.
    void ftpConnectionBrowses()
    {
        const QByteArray addr = qEnvironmentVariableIsSet("OCTO_TEST_FTP_A_ADDR") ? qgetenv("OCTO_TEST_FTP_A_ADDR")
                                                                                  : QByteArray("127.0.0.1:19021");
        const qsizetype colon = addr.lastIndexOf(':');
        const QJsonObject draft{{u"name"_s, u"ftp"_s}, {u"provider"_s, u"ftpserver"_s},
                                {u"settings"_s, QJsonObject{{u"host"_s, QString::fromLatin1(addr.left(colon))},
                                                            {u"port"_s, addr.mid(colon + 1).toInt()},
                                                            {u"user"_s, u"octo"_s},
                                                            {u"tls"_s, u"none"_s}}},
                                {u"secrets"_s, QJsonObject{{u"password"_s, u"octo-ftp-secret-0001"_s}}}};
        RpcError err;
        TestEnv::call(m_backend, u"connection.test"_s, {{u"draft"_s, draft}}, &err);
        if (err.isError()) {
            QSKIP(qPrintable(u"FTP test environment not reachable (make ftp-up): "_s + err.message));
        }
        const QJsonObject created = TestEnv::call(m_backend, u"connection.create"_s, draft, &err).toObject();
        QVERIFY2(!err.isError(), qPrintable(err.message));
        const QString conn = created.value(u"id"_s).toString();
        const QString scratch = u"uitest-"_s + QString::number(QDateTime::currentMSecsSinceEpoch()) + u'/';
        TestEnv::call(m_backend, u"object.createFolder"_s,
                      {{u"connectionId"_s, conn}, {u"prefix"_s, scratch}, {u"name"_s, u"inner"_s}}, &err);
        QVERIFY2(!err.isError(), qPrintable(err.message));
        auto drop = qScopeGuard([&] {
            TestEnv::call(m_backend, u"object.delete"_s,
                          {{u"connectionId"_s, conn}, {u"prefixes"_s, QJsonArray{scratch}}});
            TestEnv::call(m_backend, u"connection.delete"_s, {{u"id"_s, conn}});
        });

        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QObject *win = engine.rootObjects().first();

        auto *header = qobject_cast<QQuickItem *>(waitFor(win, u"connection-ftp"_s));
        QVERIFY(header);
        QQuickItem *delegate = header->parentItem();
        QTRY_VERIFY(delegate->property("filesAvailable").toBool());
        QVERIFY(!delegate->property("bucketsAvailable").toBool());
        QMetaObject::invokeMethod(header, "clicked");

        QObject *page = waitFor(win, u"browserPage"_s);
        QVERIFY(page);
        QTRY_COMPARE(page->property("connectionId").toString(), conn);
        QCOMPARE(page->property("bucket").toString(), QString());
        QTRY_VERIFY(page->property("bucketless").toBool());
        QVERIFY(page->property("hasLocation").toBool());
        QTRY_VERIFY(header->property("highlighted").toBool());
        QObject *placeholder = findByName(win, u"browseUnavailable"_s);
        QVERIFY(!placeholder || !placeholder->property("visible").toBool());

        auto *model = qobject_cast<ObjectModel *>(waitFor(win, u"objectModel"_s));
        QVERIFY(model);
        QTRY_VERIFY_WITH_TIMEOUT(model->rowOfKey(scratch) >= 0, 5000);
        QCOMPARE(model->breadcrumbs().first().toMap().value(u"name"_s).toString(), u"ftp"_s);
        QVERIFY(model->errorString().isEmpty());
        QVERIFY(!model->encryptionChecks());
        // Neither storage classes nor customer keys in the FTP profile: no columns for them.
        QObject *table = waitFor(win, u"objectTable"_s);
        QVERIFY(!table->property("classColumn").toBool());
        QVERIFY(!table->property("encryptionColumn").toBool());
        QVERIFY(model->enter(model->rowOfKey(scratch)));
        QTRY_VERIFY_WITH_TIMEOUT(model->rowOfKey(QString(scratch + u"inner/"_s)) >= 0, 5000);
        QCOMPARE(model->breadcrumbs().size(), 2);

        // No method of S3 was called on the way.
        QObject *banner = findByName(win, u"errorBanner"_s);
        QVERIFY2(banner && !banner->property("visible").toBool(), qPrintable(banner ? banner->property("text").toString() : QString()));

        // Nothing of buckets: no encryption bar, no versions, no bucket settings.
        QObject *encBar = findByName(win, u"encryptionBar"_s);
        QVERIFY(encBar && !encBar->property("visible").toBool());
        for (const QString &mode : {u"modeVersions"_s, u"modeDeleted"_s}) {
            QObject *o = findByName(win, mode);
            QVERIFY2(o && !o->property("visible").toBool(), qPrintable(mode));
        }
        screenshot(win, u"ftp-browser"_s);

        // FTP neither moves onto nor writes over an existing file: asked to
        // allow replacing, the dialog says what happens instead (the reasons
        // of the FTP profile), not that files get replaced.
        QObject *conflict = waitFor(win, u"copyConflictDialog"_s);
        QObject *warning = findByName(conflict, u"conditionalWriteWarning"_s);
        QObject *replace = findByName(conflict, u"replaceExisting"_s);
        QVERIFY(warning && replace);
        QMetaObject::invokeMethod(conflict, "askCopy", Q_ARG(QVariant, u"move"_s), Q_ARG(QVariant, conn), Q_ARG(QVariant, QString()),
                                  Q_ARG(QVariant, scratch), Q_ARG(QVariant, QStringList{QString(scratch + u"x.txt"_s)}), Q_ARG(QVariant, false),
                                  Q_ARG(QVariant, true));
        QTRY_VERIFY(conflict->property("opened").toBool());
        QTRY_VERIFY(warning->property("text").toString().startsWith(u"On this storage a move does not replace existing files"_s));
        QCOMPARE(replace->property("text").toString(), u"Continue"_s);
        QMetaObject::invokeMethod(conflict, "close");
        QTRY_VERIFY(!conflict->property("opened").toBool());
        QMetaObject::invokeMethod(conflict, "askCopy", Q_ARG(QVariant, u"copy"_s), Q_ARG(QVariant, conn), Q_ARG(QVariant, QString()),
                                  Q_ARG(QVariant, scratch), Q_ARG(QVariant, QStringList{QString(scratch + u"x.txt"_s)}), Q_ARG(QVariant, false),
                                  Q_ARG(QVariant, true));
        QTRY_VERIFY(conflict->property("opened").toBool());
        QVERIFY(warning->property("text").toString().startsWith(u"On this storage existing files are not written over"_s));
        screenshot(win, u"ftp-copy-no-replace"_s);
        QMetaObject::invokeMethod(conflict, "close");
        QTRY_VERIFY(!conflict->property("opened").toBool());

        // Editor: the schema form of the kind.
        QMetaObject::invokeMethod(win, "editConnection", Q_ARG(QVariant, conn));
        QVERIFY(waitFor(win, u"schemaSettings"_s));
        QObject *host = waitFor(win, u"field-host"_s);
        QVERIFY(host);
        QTRY_COMPARE(host->property("text").toString(), QString::fromLatin1(addr.left(colon)));
        QObject *port = waitFor(win, u"field-port"_s);
        QVERIFY(port);
        QTRY_COMPARE(port->property("text").toString(), QString::fromLatin1(addr.mid(colon + 1)));
        QVERIFY(waitFor(win, u"field-tls"_s));
        QVERIFY(waitFor(win, u"field-password"_s));
        QVERIFY(!findByName(win, u"field-endpoint"_s));
        screenshot(win, u"ftp-connection-form"_s);

        // A job side in the connection: its root is the one place to choose.
        const QVariantMap dest{{u"type"_s, u"connection"_s}, {u"connectionId"_s, conn}, {u"bucket"_s, QString()},
                               {u"prefix"_s, scratch}};
        const QVariant preset = QVariantMap{{u"name"_s, u"to ftp"_s}, {u"dest"_s, dest}};
        QMetaObject::invokeMethod(win, "showSync", Q_ARG(QVariant, preset));
        QObject *card = waitFor(win, u"dst"_s);
        QVERIFY(card);
        QTRY_VERIFY_WITH_TIMEOUT(card->property("valid").toBool(), 5000);
        QCOMPARE(card->property("label").toString(), u"ftp"_s);
        QObject *place = waitFor(win, u"dstBucket"_s);
        QVERIFY(place);
        QTRY_COMPARE(place->property("displayText").toString(), u"ftp"_s);
        QObject *prefix = waitFor(win, u"dstPrefix"_s);
        QCOMPARE(prefix->property("text").toString(), scratch);
        screenshot(win, u"ftp-job-dialog"_s);

        // The folder the browser gave is sent as it is; only a path typed into
        // the field is marked as typed text for the backend to read.
        auto destInput = [win] {
            QVariant input;
            QMetaObject::invokeMethod(findByName(win, u"jobDialog"_s), "input", Q_RETURN_ARG(QVariant, input));
            if (input.canConvert<QJSValue>())
                input = input.value<QJSValue>().toVariant();
            return input.toMap().value(u"dest"_s).toMap();
        };
        QCOMPARE(destInput().value(u"prefix"_s).toString(), scratch);
        QCOMPARE(destInput().value(u"prefixTyped"_s).toBool(), false);
        const QString typed = scratch + u"typed"_s;
        prefix->setProperty("text", typed);
        QMetaObject::invokeMethod(prefix, "textEdited");
        QCOMPARE(destInput().value(u"prefix"_s).toString(), typed);
        QCOMPARE(destInput().value(u"prefixTyped"_s).toBool(), true);
    }

    // An SFTP connection (deploy/sftp) made in the connection form of its
    // schema: the first test asks whether to trust the server's host key and
    // shows the fingerprint ssh-keygen prints for it; trusted and saved, the
    // sidebar opens it like any connection with paths.
    void sftpConnectionTrustsAndBrowses()
    {
        const QByteArray addr = qEnvironmentVariableIsSet("OCTO_TEST_SFTP_A_ADDR") ? qgetenv("OCTO_TEST_SFTP_A_ADDR")
                                                                                   : QByteArray("127.0.0.1:19222");
        const qsizetype colon = addr.lastIndexOf(':');
        const QString host = QString::fromLatin1(addr.left(colon));
        const QString port = QString::fromLatin1(addr.mid(colon + 1));
        const QString password = TestEnv::env("OCTO_TEST_SFTP_PASS", u"octo-sftp-secret-0001"_s);
        const QJsonObject draft{{u"name"_s, u"sftp-gui"_s}, {u"provider"_s, u"sftpserver"_s},
                                {u"settings"_s, QJsonObject{{u"host"_s, host}, {u"port"_s, port.toInt()},
                                                            {u"user"_s, u"octo"_s}}},
                                {u"secrets"_s, QJsonObject{{u"password"_s, password}}}};
        RpcError err;
        TestEnv::call(m_backend, u"connection.test"_s, {{u"draft"_s, draft}}, &err);
        if (err.kind != u"untrusted"_s) {
            QSKIP(qPrintable(u"SFTP test environment not reachable (make sftp-up): "_s + err.message));
        }
        // The fingerprint of the host key, as ssh-keygen -l prints it.
        QFile pub(TestEnv::env("OCTO_TEST_SFTP_KEYS", QStringLiteral(OCTO_TEST_SFTP_KEYS)) + u"/host_a_ed25519.pub"_s);
        QVERIFY2(pub.open(QIODevice::ReadOnly), qPrintable(pub.fileName()));
        const QByteArray blob = QByteArray::fromBase64(pub.readAll().split(' ').value(1));
        const QString wantFingerprint =
            u"SHA256:"_s + QString::fromLatin1(QCryptographicHash::hash(blob, QCryptographicHash::Sha256)
                                                   .toBase64(QByteArray::OmitTrailingEquals));

        QString conn;
        {
            QQmlEngine engine;
            KLocalization::setupLocalizedContext(&engine);
            auto win = load(engine, R"(
                import QtQuick
                import org.kde.kirigami as Kirigami
                import org.octobucket.app
                Kirigami.ApplicationWindow {
                    width: 1200; height: 900; visible: true
                    pageStack.initialPage: ConnectionPage { objectName: "connectionPage" }
                })");
            QVERIFY(win);
            QObject *page = waitFor(win.get(), u"connectionPage"_s);
            QTRY_VERIFY_WITH_TIMEOUT(page->property("loaded").toBool(), 5000);
            QObject *provider = waitFor(win.get(), u"provider-sftpserver"_s);
            QVERIFY(provider);
            QMetaObject::invokeMethod(provider, "clicked");
            QObject *keyField = waitFor(win.get(), u"field-privateKey"_s);
            QVERIFY(keyField && waitFor(win.get(), u"fromFile-privateKey"_s) && waitFor(win.get(), u"field-passphrase"_s));
            waitFor(win.get(), u"nameField"_s)->setProperty("text", u"sftp-gui"_s);
            waitFor(win.get(), u"field-host"_s)->setProperty("text", host);
            QObject *portField = waitFor(win.get(), u"field-port"_s);
            portField->setProperty("text", port);
            QMetaObject::invokeMethod(portField, "textEdited");
            waitFor(win.get(), u"field-user"_s)->setProperty("text", u"octo"_s);
            waitFor(win.get(), u"field-password"_s)->setProperty("text", password);
            QObject *pin = waitFor(win.get(), u"field-hostKey"_s);
            QTRY_VERIFY(pin->property("text").toString().startsWith(u"None yet"_s));

            QObject *test = waitFor(win.get(), u"testButton"_s);
            QTRY_VERIFY(test->property("enabled").toBool());
            QMetaObject::invokeMethod(test, "clicked");
            QObject *dialog = waitFor(win.get(), u"trustDialog"_s);
            QTRY_VERIFY_WITH_TIMEOUT(dialog->property("opened").toBool(), 10000);
            QCOMPARE(waitFor(win.get(), u"trustFingerprint"_s)->property("text").toString(), wantFingerprint);
            screenshot(win.get(), u"sftp-trust-prompt"_s);
            QMetaObject::invokeMethod(dialog, "trust");
            QTRY_COMPARE_WITH_TIMEOUT(page->property("testState").toString(), u"ok"_s, 10000);
            QTRY_COMPARE(pin->property("text").toString(), wantFingerprint);
            QCOMPARE(waitFor(win.get(), u"forget-hostKey"_s)->property("text").toString(), u"Forget the host key"_s);
            screenshot(win.get(), u"sftp-connection-form"_s);

            QObject *save = waitFor(win.get(), u"saveButton"_s);
            QTRY_VERIFY(save->property("enabled").toBool());
            QMetaObject::invokeMethod(save, "clicked");
            QTRY_VERIFY_WITH_TIMEOUT(!page->property("saving").toBool(), 5000);
            QCOMPARE(page->property("saveError").toString(), QString());
            for (const QJsonValue &v : TestEnv::call(m_backend, u"connection.list"_s, {}).toObject().value(u"items"_s).toArray()) {
                if (v.toObject().value(u"name"_s).toString() == u"sftp-gui"_s) {
                    conn = v.toObject().value(u"id"_s).toString();
                }
            }
            QVERIFY(!conn.isEmpty());
        }
        const QString scratch = u"uitest-"_s + QString::number(QDateTime::currentMSecsSinceEpoch()) + u'/';
        TestEnv::call(m_backend, u"object.createFolder"_s,
                      {{u"connectionId"_s, conn}, {u"prefix"_s, scratch}, {u"name"_s, u"inner"_s}}, &err);
        QVERIFY2(!err.isError(), qPrintable(err.message));
        auto drop = qScopeGuard([&] {
            // SFTP deletes only empty folders: the inner one first.
            TestEnv::call(m_backend, u"object.delete"_s,
                          {{u"connectionId"_s, conn}, {u"prefixes"_s, QJsonArray{QString(scratch + u"inner/"_s)}}});
            TestEnv::call(m_backend, u"object.delete"_s,
                          {{u"connectionId"_s, conn}, {u"prefixes"_s, QJsonArray{scratch}}});
            TestEnv::call(m_backend, u"connection.delete"_s, {{u"id"_s, conn}});
        });

        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QObject *win = engine.rootObjects().first();
        auto *header = qobject_cast<QQuickItem *>(waitFor(win, u"connection-sftp-gui"_s));
        QVERIFY(header);
        QTRY_VERIFY(header->parentItem()->property("filesAvailable").toBool());
        QVERIFY(!header->parentItem()->property("bucketsAvailable").toBool());
        QMetaObject::invokeMethod(header, "clicked");
        QObject *browser = waitFor(win, u"browserPage"_s);
        QVERIFY(browser);
        QTRY_COMPARE(browser->property("connectionId").toString(), conn);
        QTRY_VERIFY(browser->property("bucketless").toBool());
        auto *model = qobject_cast<ObjectModel *>(waitFor(win, u"objectModel"_s));
        QVERIFY(model);
        QTRY_VERIFY_WITH_TIMEOUT(model->rowOfKey(scratch) >= 0, 5000);
        QVERIFY(model->errorString().isEmpty());
        QVERIFY(model->enter(model->rowOfKey(scratch)));
        QTRY_VERIFY_WITH_TIMEOUT(model->rowOfKey(QString(scratch + u"inner/"_s)) >= 0, 5000);
        QObject *banner = findByName(win, u"errorBanner"_s);
        QVERIFY2(banner && !banner->property("visible").toBool(), qPrintable(banner ? banner->property("text").toString() : QString()));
        screenshot(win, u"sftp-browser"_s);

        // SFTP deletes only empty folders: the dialog says so instead of
        // offering to delete the folder with what is in it.
        QObject *deleteDialog = waitFor(win, u"deleteDialog"_s);
        model->up();
        QTRY_VERIFY_WITH_TIMEOUT(!model->isStale() && model->rowOfKey(scratch) >= 0, 5000);
        model->select(model->rowOfKey(scratch));
        QMetaObject::invokeMethod(browser, "deleteSelection");
        QTRY_VERIFY(deleteDialog->property("opened").toBool());
        QTRY_COMPARE_WITH_TIMEOUT(deleteDialog->property("refusal").toString(), u"folderNotEmpty"_s, 5000);
        QVERIFY(waitFor(win, u"deleteRefusal"_s)->property("visible").toBool());
        QVERIFY(!waitFor(win, u"deleteSummary"_s)->property("visible").toBool());
        screenshot(win, u"sftp-delete-not-empty"_s);
        QMetaObject::invokeMethod(deleteDialog, "close");
        QTRY_VERIFY(!deleteDialog->property("opened").toBool());

        // An empty folder is offered as usual.
        QVERIFY(model->enter(model->rowOfKey(scratch)));
        QTRY_VERIFY_WITH_TIMEOUT(!model->isStale() && model->rowOfKey(QString(scratch + u"inner/"_s)) >= 0, 5000);
        model->select(model->rowOfKey(QString(scratch + u"inner/"_s)));
        QMetaObject::invokeMethod(browser, "deleteSelection");
        QTRY_VERIFY(deleteDialog->property("opened").toBool());
        QTRY_COMPARE_WITH_TIMEOUT(deleteDialog->property("counted").toInt(), 0, 5000);
        QCOMPARE(deleteDialog->property("refusal").toString(), QString());
        QVERIFY(waitFor(win, u"deleteSummary"_s)->property("visible").toBool());
        QMetaObject::invokeMethod(deleteDialog, "close");
    }

    // A kind addressed by paths without a server (the backend's testpaths,
    // offered with -debug-api): the same route as FTP, from the profile alone.
    void pathConnectionBrowses()
    {
        QTemporaryDir root;
        QVERIFY(root.isValid());
        QVERIFY(QDir(root.path()).mkpath(u"outer/inner"_s));
        QFile file(root.filePath(u"outer/a.txt"_s));
        QVERIFY(file.open(QIODevice::WriteOnly));
        file.write("alpha");
        file.close();
        RpcError err;
        const QJsonObject created = TestEnv::call(m_backend, u"connection.create"_s,
                                                  {{u"name"_s, u"paths"_s}, {u"provider"_s, u"testpaths"_s},
                                                   {u"settings"_s, QJsonObject{{u"root"_s, root.path()}}}}, &err)
                                        .toObject();
        QVERIFY2(!err.isError(), qPrintable(err.message));
        const QString conn = created.value(u"id"_s).toString();
        auto drop = qScopeGuard([&] { TestEnv::call(m_backend, u"connection.delete"_s, {{u"id"_s, conn}}); });

        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QObject *win = engine.rootObjects().first();

        auto *header = qobject_cast<QQuickItem *>(waitFor(win, u"connection-paths"_s));
        QVERIFY(header);
        QQuickItem *delegate = header->parentItem();
        QTRY_VERIFY(delegate->property("filesAvailable").toBool());
        QVERIFY(!delegate->property("bucketsAvailable").toBool());
        QMetaObject::invokeMethod(header, "clicked");

        QObject *page = waitFor(win, u"browserPage"_s);
        QVERIFY(page);
        QTRY_COMPARE(page->property("connectionId").toString(), conn);
        QCOMPARE(page->property("bucket").toString(), QString());
        QTRY_VERIFY(page->property("bucketless").toBool());
        QObject *placeholder = findByName(win, u"browseUnavailable"_s);
        QVERIFY(!placeholder || !placeholder->property("visible").toBool());

        auto *model = qobject_cast<ObjectModel *>(waitFor(win, u"objectModel"_s));
        QVERIFY(model);
        QTRY_VERIFY_WITH_TIMEOUT(model->rowOfKey(u"outer/"_s) >= 0, 5000);
        QCOMPARE(model->breadcrumbs().first().toMap().value(u"name"_s).toString(), u"paths"_s);
        QVERIFY(model->errorString().isEmpty());
        QVERIFY(model->enter(model->rowOfKey(u"outer/"_s)));
        QTRY_VERIFY_WITH_TIMEOUT(model->rowOfKey(u"outer/inner/"_s) >= 0, 5000);
        QVERIFY(model->rowOfKey(u"outer/a.txt"_s) >= 0);
        const int fileRow = model->rowOfKey(u"outer/a.txt"_s);
        const int dirRow = model->rowOfKey(u"outer/inner/"_s);
        model->select(fileRow);
        model->select(dirRow, ObjectModel::Toggle);
        model->select(dirRow, ObjectModel::Toggle);
        QCOMPARE(model->selectedKeys(), QStringList{u"outer/a.txt"_s});
        QCOMPARE(model->currentRow(), fileRow);
        QCOMPARE(waitFor(win, u"propertiesTitle"_s)->property("text").toString(), u"a.txt"_s);

        // Close before processing the copy.check reply for the paste.
        QObject *dialog = waitFor(win, u"copyDialog"_s);
        const QVariantMap src{{u"connectionId"_s, conn}, {u"bucket"_s, QString()}, {u"prefix"_s, u"outer/"_s},
                              {u"keys"_s, QStringList{u"outer/a.txt"_s}}, {u"prefixes"_s, QStringList{}}};
        const QVariantMap dst{{u"connectionId"_s, conn}, {u"bucket"_s, QString()}, {u"prefix"_s, u"outer/inner/"_s}};
        QVERIFY(QMetaObject::invokeMethod(dialog, "confirm", Q_ARG(QVariant, src), Q_ARG(QVariant, u"move"_s),
                                          Q_ARG(QVariant, dst), Q_ARG(QVariant, true)));
        QVERIFY(dialog->property("checking").toBool());
        QVERIFY(QMetaObject::invokeMethod(dialog, "close"));
        QTRY_COMPARE_WITH_TIMEOUT(m_backend.rpc()->pendingCount(), 0, 5000);
        QCOMPARE(dialog->property("phase").toString(), u"choose"_s);
        QVERIFY(file.exists());
        QVERIFY(!QFile::exists(root.filePath(u"outer/inner/a.txt"_s)));

        QCOMPARE(model->breadcrumbs().size(), 2);
        QObject *banner = findByName(win, u"errorBanner"_s);
        QVERIFY2(banner && !banner->property("visible").toBool(), qPrintable(banner ? banner->property("text").toString() : QString()));
        for (const QString &mode : {u"modeVersions"_s, u"modeDeleted"_s}) {
            QObject *o = findByName(win, mode);
            QVERIFY2(o && !o->property("visible").toBool(), qPrintable(mode));
        }
        screenshot(win, u"paths-browser"_s);
        QVERIFY(model->enter(dirRow));
        QVERIFY(model->isStale());
        model->selectAll();
        model->select(fileRow);
        QVERIFY(model->get(fileRow).isEmpty());
        QVERIFY(!model->enter(dirRow));
        QCOMPARE(model->selectedCount(), 0);
        QVERIFY(model->selectedKeys().isEmpty());
        QVERIFY(model->selectedPrefixes().isEmpty());
        QTRY_VERIFY(!model->isStale());

        // Two overlapping upload requests must preserve the first confirmation's target.
        QTemporaryDir upload;
        QFile local(upload.filePath(u"a.txt"_s));
        QVERIFY(local.open(QIODevice::WriteOnly));
        QCOMPARE(local.write("replacement"), 11);
        local.close();
        QFile neighbor(root.filePath(u"outer/inner/a.txt"_s));
        QVERIFY(neighbor.open(QIODevice::WriteOnly));
        QCOMPARE(neighbor.write("untouched"), 9);
        neighbor.close();
        QObject *conflict = waitFor(win, u"uploadConflictDialog"_s);
        auto ask = [&](const QString &prefix, bool needsReplace) {
            return QMetaObject::invokeMethod(conflict, "ask", Q_ARG(QVariant, conn), Q_ARG(QVariant, QString()), Q_ARG(QVariant, prefix),
                                             Q_ARG(QVariant, QVariant::fromValue(QList<QUrl>{QUrl::fromLocalFile(local.fileName())})),
                                             Q_ARG(QVariant, QStringList{prefix + u"a.txt"_s}), Q_ARG(QVariant, false), Q_ARG(QVariant, needsReplace));
        };
        QVERIFY(ask(u"outer/"_s, true));
        QTRY_VERIFY(conflict->property("opened").toBool());
        QVERIFY(ask(u"outer/inner/"_s, false));
        QVERIFY(conflict->property("requiresReplace").toBool());
        QVERIFY(!waitFor(conflict, u"skipExisting"_s)->property("enabled").toBool());
        QCOMPARE(conflict->property("keyPrefix").toString(), u"outer/"_s);
        QVERIFY(QMetaObject::invokeMethod(conflict, "resolve", Q_ARG(QVariant, u"replace"_s)));
        QTRY_COMPARE(conflict->property("keyPrefix").toString(), u"outer/inner/"_s);
        QTRY_VERIFY(conflict->property("opened").toBool());
        QVERIFY(QMetaObject::invokeMethod(conflict, "close"));
        QTRY_COMPARE(QFileInfo(file).size(), 11);
        QVERIFY(file.open(QIODevice::ReadOnly));
        QCOMPARE(file.readAll(), "replacement");
        QVERIFY(neighbor.open(QIODevice::ReadOnly));
        QCOMPARE(neighbor.readAll(), "untouched");

        file.close();
        QVERIFY(QDir(root.path()).mkpath(u"moved"_s));
        QVariantMap moved = dst;
        moved.insert(u"prefix"_s, u"moved/"_s);
        QVERIFY(QMetaObject::invokeMethod(dialog, "confirm", Q_ARG(QVariant, src), Q_ARG(QVariant, u"move"_s),
                                          Q_ARG(QVariant, moved), Q_ARG(QVariant, true)));
        QTRY_COMPARE_WITH_TIMEOUT(dialog->property("phase").toString(), u"done"_s, 5000);
        QCOMPARE(dialog->property("outcome").toMap().value(u"deleted"_s).toInt(), 1);
        QVERIFY(!file.exists());
        QFile result(root.filePath(u"moved/a.txt"_s));
        QVERIFY(result.open(QIODevice::ReadOnly));
        QCOMPARE(result.readAll(), "replacement");
    }

    void nonS3SourceHidesS3Features()
    {
        QTemporaryDir root;
        QVERIFY(root.isValid());
        const QString s3 = TestEnv::createConnection(m_backend);
        RpcError err;
        const QJsonObject created = TestEnv::call(m_backend, u"connection.create"_s,
                                                  {{u"name"_s, u"folder"_s}, {u"provider"_s, u"testdir"_s},
                                                   {u"settings"_s, QJsonObject{{u"root"_s, root.path()}}},
                                                   {u"secrets"_s, QJsonObject{{u"token"_s, u"dir-token"_s}}}}, &err)
                                        .toObject();
        QVERIFY2(!err.isError(), qPrintable(err.message));
        const QString conn = created.value(u"id"_s).toString();
        auto drop = qScopeGuard([&] { TestEnv::call(m_backend, u"connection.delete"_s, {{u"id"_s, conn}}); });

        QQmlApplicationEngine engine;
        KLocalization::setupLocalizedContext(&engine);
        engine.loadFromModule("org.octobucket.app", "Main");
        QObject *win = engine.rootObjects().first();

        // Sidebar: no bucket list, a placeholder that says why; no bucket actions.
        auto *header = qobject_cast<QQuickItem *>(waitFor(win, u"connection-folder"_s));
        QVERIFY(header);
        QQuickItem *delegate = header->parentItem();
        QTRY_VERIFY(!delegate->property("profile").isNull());
        if (!delegate->property("expanded").toBool()) {
            QMetaObject::invokeMethod(header, "clicked");
        }
        QObject *placeholder = waitFor(win, u"browseUnavailable"_s);
        QVERIFY(placeholder);
        QTRY_VERIFY(placeholder->property("visible").toBool());
        QVERIFY2(placeholder->property("text").toString().contains(u"not available for this kind of storage"_s),
                 qPrintable(placeholder->property("text").toString()));
        QCOMPARE(qobject_cast<QQuickItem *>(placeholder)->parentItem(), delegate);
        QVERIFY(!delegate->property("bucketsAvailable").toBool());
        QTest::qWait(300);
        for (QQuickItem *c : delegate->childItems()) {
            QVERIFY2(!c->objectName().startsWith(u"bucket-"_s), qPrintable(c->objectName()));
            QVERIFY2(!c->objectName().startsWith(u"bucketMenu-"_s), qPrintable(c->objectName()));
        }
        QObject *menu = waitFor(win, u"connMenu-folder"_s);
        QVERIFY(menu);
        QMetaObject::invokeMethod(menu, "open");
        QTRY_VERIFY(menu->property("opened").toBool());
        for (const QString &item : {u"newBucket"_s, u"refreshBuckets"_s}) {
            QObject *o = findByName(menu, item);
            QVERIFY2(o, qPrintable(item));
            QVERIFY2(!o->property("visible").toBool(), qPrintable(item));
        }
        QMetaObject::invokeMethod(menu, "close");
        QTRY_VERIFY(!menu->property("opened").toBool());
        screenshot(win, u"non-s3-sidebar"_s);

        // Editor: the form from the descriptor's schema, not the S3 form.
        QMetaObject::invokeMethod(win, "editConnection", Q_ARG(QVariant, conn));
        QObject *form = waitFor(win, u"schemaSettings"_s);
        QVERIFY(form);
        QObject *page = qobject_cast<QQuickItem *>(form)->parentItem();
        while (page && !page->property("testState").isValid()) {
            page = qobject_cast<QQuickItem *>(page)->parentItem();
        }
        QVERIFY(page);
        QTRY_VERIFY(page->property("loaded").toBool());
        QVERIFY(!findByName(win, u"field-region"_s));
        QVERIFY(!findByName(win, u"field-endpoint"_s));
        QVERIFY(!findByName(win, u"field-accessKeyId"_s));
        QObject *rootField = waitFor(win, u"field-root"_s);
        QVERIFY(rootField);
        QTRY_COMPARE(rootField->property("text").toString(), root.path());
        QObject *token = waitFor(win, u"field-token"_s);
        QVERIFY(token);
        QCOMPARE(token->property("placeholderText").toString(), u"Unchanged"_s);
        QVERIFY(!waitFor(win, u"keysLink"_s)->property("visible").toBool());

        auto capStatus = [&](const QString &id) {
            QObject *o = findByName(win, u"cap-"_s + id);
            return o ? o->property("status").toString() : QString();
        };
        QTRY_COMPARE_WITH_TIMEOUT(capStatus(u"versioning"_s), u"unsupported"_s, 5000);
        for (const QString &id : {u"buckets"_s, u"sync"_s, u"objectLock"_s, u"lifecycle"_s, u"policies"_s, u"sseC"_s}) {
            QCOMPARE(capStatus(id), u"unsupported"_s);
        }

        QObject *test = waitFor(win, u"testButton"_s);
        QTRY_VERIFY(test->property("enabled").toBool());
        QMetaObject::invokeMethod(test, "clicked");
        QTRY_COMPARE_WITH_TIMEOUT(page->property("testState").toString(), u"ok"_s, 5000);
        const QString message = page->property("testMessage").toString();
        QVERIFY2(message.startsWith(u"response in"_s), qPrintable(message));
        QCOMPARE(capStatus(u"objectLock"_s), u"unsupported"_s);
        screenshot(win, u"non-s3-editor"_s);

        // Not a place to synchronize with: the job dialog offers only the S3 buckets.
        const QVariant preset = QVariantMap{{u"name"_s, u"x"_s}};
        QMetaObject::invokeMethod(win, "showSync", Q_ARG(QVariant, preset));
        QObject *dialog = waitFor(win, u"jobDialog"_s);
        QVERIFY(dialog);
        QTRY_VERIFY(dialog->property("opened").toBool());
        QTRY_VERIFY_WITH_TIMEOUT(!dialog->property("bucketsLoading").toBool() && !dialog->property("buckets").toList().isEmpty(), 5000);
        bool s3Listed = false;
        for (const QVariant &b : dialog->property("buckets").toList()) {
            const QString id = b.toMap().value(u"connectionId"_s).toString();
            QVERIFY(id != conn);
            s3Listed = s3Listed || id == s3;
        }
        QVERIFY(s3Listed);
        screenshot(win, u"non-s3-job-dialog"_s);
    }
};

QTEST_MAIN(TestQmlPages)
#include "tst_qmlpages.moc"
