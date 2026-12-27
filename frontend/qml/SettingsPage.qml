// SPDX-License-Identifier: Apache-2.0
// Settings of the application. For now the application lock: on or off
// (the system checks the user's password either way) and when it locks.
// Every change is saved at once (lock.setSettings).
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app
import "BackendTexts.js" as BackendTexts

Kirigami.ScrollablePage {
    id: page
    objectName: "settingsPage"

    property bool saving: false
    property string error: ""
    // The idle minutes to come back to when "After inactivity" is checked again.
    property int lastIdleMinutes: 15

    readonly property var settings: AppLock.settings
    readonly property bool lockOn: AppLock.enabled
    readonly property var unlock: AppLock.profile ? AppLock.profile.unlock : null
    readonly property var screenLock: AppLock.profile ? AppLock.profile.screenLock : null
    readonly property bool unlockAvailable: unlock !== null && unlock.status === "available"
    readonly property int idleMinutes: settings !== null ? settings.idleMinutes : 0

    title: i18nc("@title", "Settings")
    globalToolBarStyle: Kirigami.ApplicationHeaderStyle.None
    Kirigami.Theme.colorSet: Kirigami.Theme.Window
    Kirigami.Theme.inherit: false
    leftPadding: Tokens.pageMarginLarge
    rightPadding: Tokens.pageMarginLarge
    topPadding: Tokens.pageMarginLarge
    bottomPadding: Tokens.pageMarginLarge

    header: PageHeader {
        title: page.title
    }

    Component.onCompleted: {
        AppLock.refresh()
        AppLock.refreshProfile()
    }

    // A control the user toggles loses its binding: bind it back to the
    // settings, which change once the backend saved them (or stay).
    function rebind(control, property, value) {
        control[property] = Qt.binding(value)
    }

    // change(s) saves the settings with s applied; turning the lock on or
    // off shows the system's password dialog first.
    function change(s) {
        if (saving || !settings)
            return
        saving = true
        error = ""
        Api.lockSetSettings({ settings: Object.assign({}, settings, s) }, (r, err) => {
            saving = false
            if (err) {
                if (err.kind !== "canceled")
                    error = BackendTexts.errorText(err)
                return
            }
            AppLock.apply(r)
        })
    }

    ColumnLayout {
        spacing: Tokens.spacingLarge

        Card {
            objectName: "lockCard"
            title: i18nc("@title", "Application Lock")
            subtitle: i18n("Hides your connections and files until you enter the password of your user account.")
            Layout.alignment: Qt.AlignHCenter
            Layout.fillWidth: true
            Layout.maximumWidth: Tokens.px(560)

            headerItems: QQC2.Switch {
                id: lockSwitch
                objectName: "lockSwitch"
                checked: page.lockOn
                // Turning it off stays possible when the system can no longer check.
                enabled: page.settings !== null && !page.saving && (page.lockOn || page.unlockAvailable)
                Accessible.name: i18nc("@option:check", "Application lock")
                onToggled: {
                    const on = checked
                    page.rebind(lockSwitch, "checked", () => page.lockOn)
                    page.change({ enabled: on })
                }
            }

            MessageBanner {
                objectName: "lockUnavailableBanner"
                visible: page.unlock !== null && !page.unlockAvailable
                tone: "warning"
                title: i18n("The lock cannot be used here")
                text: page.unlock ? BackendTexts.lockReason(page.unlock.reason) : ""
                Layout.fillWidth: true
            }

            ColumnLayout {
                enabled: page.lockOn && !page.saving
                spacing: Tokens.spacing
                Layout.fillWidth: true

                SectionLabel { text: i18n("Lock automatically") }

                QQC2.CheckBox {
                    id: screenCheck
                    objectName: "lockOnScreenLock"
                    text: i18nc("@option:check", "When the screen locks")
                    checked: page.settings !== null && page.settings.onScreenLock
                    enabled: page.screenLock === null || page.screenLock.status === "available"
                    onToggled: {
                        const on = checked
                        page.rebind(screenCheck, "checked", () => page.settings !== null && page.settings.onScreenLock)
                        page.change({ onScreenLock: on })
                    }
                }
                HintLabel {
                    visible: page.screenLock !== null && page.screenLock.status !== "available"
                    text: page.screenLock ? BackendTexts.lockReason(page.screenLock.reason) : ""
                    Layout.fillWidth: true
                }
                QQC2.CheckBox {
                    id: minimizeCheck
                    objectName: "lockOnMinimize"
                    text: i18nc("@option:check", "When the window is minimized")
                    checked: page.settings !== null && page.settings.onMinimize
                    onToggled: {
                        const on = checked
                        page.rebind(minimizeCheck, "checked", () => page.settings !== null && page.settings.onMinimize)
                        page.change({ onMinimize: on })
                    }
                }
                RowLayout {
                    spacing: Tokens.spacing

                    QQC2.CheckBox {
                        id: idleCheck
                        objectName: "lockOnIdle"
                        text: i18nc("@option:check", "After inactivity of")
                        checked: page.idleMinutes > 0
                        onToggled: {
                            const on = checked
                            page.rebind(idleCheck, "checked", () => page.idleMinutes > 0)
                            if (!on && page.idleMinutes > 0)
                                page.lastIdleMinutes = page.idleMinutes
                            page.change({ idleMinutes: on ? page.lastIdleMinutes : 0 })
                        }
                    }
                    QQC2.SpinBox {
                        id: idleSpin
                        objectName: "lockIdleMinutes"
                        from: 1
                        to: 720
                        editable: true
                        enabled: idleCheck.checked
                        value: page.idleMinutes > 0 ? page.idleMinutes : page.lastIdleMinutes
                        onValueModified: {
                            const minutes = value
                            page.rebind(idleSpin, "value", () => page.idleMinutes > 0 ? page.idleMinutes : page.lastIdleMinutes)
                            page.change({ idleMinutes: minutes })
                        }
                        Accessible.name: i18n("Minutes of inactivity")
                    }
                    QQC2.Label {
                        text: i18ncp("@label after a number", "minute", "minutes", page.idleMinutes > 0 ? page.idleMinutes : page.lastIdleMinutes)
                    }
                }
                HintLabel {
                    text: i18n("Inactivity counts from your last key press or mouse movement in Octobucket. Synchronization and transfers go on while it is locked.")
                    Layout.fillWidth: true
                }
            }

            MessageBanner {
                objectName: "lockSettingsError"
                visible: page.error !== ""
                tone: "negative"
                text: page.error
                Layout.fillWidth: true
            }
        }
    }
}
