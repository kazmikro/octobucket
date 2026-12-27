// SPDX-License-Identifier: Apache-2.0
// Bucket administration: lifecycle rules, Object Lock default retention,
// bucket policy, unfinished multipart uploads, encryption keys. Tabs for features the
// profile of the bucket calls unsupported are hidden.
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app
import "BackendTexts.js" as BackendTexts

Kirigami.Page {
    id: page
    objectName: "bucketSettingsPage"

    property string connectionId
    property string bucket
    readonly property var profile: Profiles.get(connectionId, bucket)
    // The tabs wait for the profile: their limits and texts come from it.
    readonly property bool profileLoaded: Profiles.loaded(connectionId, bucket)

    readonly property var tabs: [
        { id: "lifecycle", title: i18nc("@title:tab", "Lifecycle") },
        { id: "objectLock", title: i18nc("@title:tab", "Object Lock") },
        { id: "policies", title: i18nc("@title:tab", "Policy") },
        { id: "multipartUploads", title: i18nc("@title:tab", "Unfinished Uploads") },
        { id: "sseC", title: i18nc("@title:tab", "Encryption") }
    ].filter(t => Profiles.available(profile, t.id))
    property string currentTab: "lifecycle"
    onTabsChanged: if (tabs.length > 0 && !tabs.some(t => t.id === currentTab)) currentTab = tabs[0].id

    title: i18nc("@title %1 bucket", "Settings of “%1”", bucket)
    padding: 0

    // note: why a feature is only partly available or turned off ("" if not).
    function note(id) {
        const f = Profiles.feature(profile, id)
        if (!f)
            return ""
        const reason = BackendTexts.reason(f.reason, f.params)
        if (f.status === "disabled")
            return reason ? i18n("The settings of this bucket turn this off: %1.", reason)
                          : i18n("The settings of this bucket turn this off.")
        if (f.status === "partial" && reason)
            return i18n("This provider supports this only partly: %1.", reason)
        return ""
    }

    property string connectionName: ""
    Component.onCompleted: Api.connectionGet({ id: connectionId }, (c, err) => {
        if (!err)
            connectionName = c.name
    })

    globalToolBarStyle: Kirigami.ApplicationHeaderStyle.None
    Kirigami.Theme.colorSet: Kirigami.Theme.Window
    Kirigami.Theme.inherit: false

    header: ColumnLayout {
        spacing: 0
        PageHeader {
            Layout.fillWidth: true
            title: i18nc("@title", "Bucket Settings")
            path: [page.connectionName, page.bucket].filter(p => p !== "")
        }
        TabNav {
            id: tabBar
            objectName: "settingsTabs"
            Layout.fillWidth: true
            visible: page.profileLoaded
            currentValue: page.currentTab
            model: page.tabs.map(t => ({ value: t.id, text: t.title, objectName: "tab-" + t.id }))
            onActivated: value => page.currentTab = value
        }
    }

    QQC2.BusyIndicator {
        anchors.centerIn: parent
        visible: !page.profileLoaded
        running: visible
    }

    ColumnLayout {
        anchors.fill: parent
        spacing: 0
        visible: page.profileLoaded

        // Without the profile every tab is offered; the tabs report their own errors.
        MessageBanner {
            objectName: "profileError"
            Layout.fillWidth: true
            Layout.margins: Tokens.pageMargin
            visible: Profiles.error(page.connectionId, page.bucket) !== ""
            tone: "warning"
            text: i18n("What this bucket supports could not be checked: %1", Profiles.error(page.connectionId, page.bucket))
        }

        Loader {
            Layout.fillWidth: true
            Layout.fillHeight: true
            active: page.profileLoaded
            sourceComponent: StackLayout {
                currentIndex: ["lifecycle", "objectLock", "policies", "multipartUploads", "sseC"].indexOf(page.currentTab)

                LifecycleTab {
                    objectName: "lifecycleTab"; connectionId: page.connectionId; bucket: page.bucket; partialNote: page.note("lifecycle")
                    limits: Profiles.params(page.profile, "lifecycle")
                }
                ObjectLockTab {
                    connectionId: page.connectionId; bucket: page.bucket; partialNote: page.note("objectLock")
                    limits: Profiles.params(page.profile, "objectLock")
                }
                PolicyTab {
                    objectName: "policyTab"; connectionId: page.connectionId; bucket: page.bucket; partialNote: page.note("policies")
                    delaySeconds: Profiles.params(page.profile, "policies").delaySeconds || 0
                    keyGrantsOffered: Profiles.available(page.profile, "keyGrants")
                    keyGrantParams: Profiles.params(page.profile, "keyGrants")
                    keyGrantsNote: page.note("keyGrants")
                }
                UploadsTab {
                    connectionId: page.connectionId; bucket: page.bucket; partialNote: page.note("multipartUploads")
                    params: Profiles.params(page.profile, "multipartUploads")
                }
                EncryptionTab {
                    objectName: "encryptionTab"; connectionId: page.connectionId; bucket: page.bucket; partialNote: page.note("sseC")
                    sseCBlocked: Profiles.status(page.profile, "sseC") === "disabled"
                    blockedReason: {
                        const f = Profiles.feature(page.profile, "sseC")
                        return f ? BackendTexts.reason(f.reason, f.params) : ""
                    }
                }
            }
        }
    }
}
