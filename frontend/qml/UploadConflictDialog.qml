// SPDX-License-Identifier: Apache-2.0
// Asked when an upload (or a copy, see askCopy) would overwrite existing
// objects: replace them, upload only the new files, or cancel. Nothing was
// uploaded for these urls yet.
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app
import "BackendTexts.js" as BackendTexts

AppDialog {
    id: dialog

    property string connectionId
    property string bucket
    property string keyPrefix
    property var urls: []
    property var conflicts: []
    property var pendingUploads: []
    property bool truncated: false
    property bool requiresReplace: false
    // Versioned bucket: replaced objects keep their old version.
    property string versioning: ""
    property int infoSeq: 0
    // "upload", or "copy"/"move": then resolved() answers and nothing is uploaded.
    property string action: "upload"

    signal resolved(string policy)

    readonly property int shown: 20
    // What the storage does instead of replacing (the reason of its profile's
    // move or replaceFiles), "" where it replaces.
    readonly property string replaceRefusal: {
        const f = Profiles.feature(Profiles.get(connectionId, ""), action === "move" ? "move" : "replaceFiles")
        return f && (f.status === "partial" || f.status === "unsupported") ? BackendTexts.reason(f.reason) : ""
    }

    title: requiresReplace ? i18nc("@title:dialog", "Allow Replacing Objects?") : i18nc("@title:dialog", "Replace Existing Objects?")
    preferredWidth: Kirigami.Units.gridUnit * 28
    // Where the storage keeps existing files, continuing replaces nothing.
    destructive: dialog.replaceRefusal === "" && dialog.versioning !== "Enabled"
    primaryAction: Kirigami.Action {
        objectName: "replaceExisting"
        text: dialog.replaceRefusal !== "" ? i18nc("@action:button", "Continue") : i18nc("@action:button", "Replace")
        onTriggered: dialog.resolve("replace")
    }
    secondaryActions: [
        Kirigami.Action {
            objectName: "skipExisting"
            visible: !dialog.requiresReplace
            enabled: !dialog.requiresReplace
            text: dialog.action === "copy" ? i18nc("@action:button", "Copy Only New")
                  : dialog.action === "move" ? i18nc("@action:button", "Move Only New")
                  : i18nc("@action:button", "Upload Only New")
            onTriggered: dialog.resolve("skip")
        }
    ]

    function ask(connId, bucketName, prefix, urlList, keys, more, needsReplace) {
        if (visible) {
            pendingUploads.push([connId, bucketName, prefix, urlList, keys, more, needsReplace])
            return
        }
        action = "upload"
        connectionId = connId
        bucket = bucketName
        keyPrefix = prefix
        urls = urlList
        conflicts = keys || []
        requiresReplace = !!needsReplace
        truncated = more
        checkVersioning()
        open()
    }

    onClosed: {
        if (pendingUploads.length > 0) {
            const next = pendingUploads.shift()
            ask(...next)
        }
    }

    function askCopy(mode, connId, bucketName, prefix, keys, more, needsReplace) {
        action = mode
        connectionId = connId
        bucket = bucketName
        keyPrefix = prefix
        urls = []
        conflicts = keys || []
        requiresReplace = !!needsReplace
        truncated = more
        checkVersioning()
        open()
    }

    function checkVersioning() {
        const seq = ++infoSeq
        versioning = ""
        if (bucket !== "") {
            Api.bucketInfo({ connectionId: connectionId, bucket: bucket }, (r, err) => {
                if (!err && seq === dialog.infoSeq)
                    dialog.versioning = r.versioning
            })
        }
    }

    function resolve(policy) {
        if (requiresReplace && policy !== "replace")
            return
        if (action === "upload")
            Transfers.upload(connectionId, bucket, keyPrefix, urls, policy)
        close()
        resolved(policy)
    }

    ColumnLayout {
        spacing: Tokens.spacingLarge

        HintLabel {
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            wrapMode: Text.WrapAnywhere
            textFormat: Text.PlainText
            mono: true
            text: dialog.connectionId + " · " + dialog.bucket + "/" + dialog.keyPrefix
        }
        QQC2.Label {
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            wrapMode: Text.Wrap
            visible: dialog.conflicts.length > 0
            text: dialog.truncated ? i18n("More than %1 objects with these names already exist in “%2”.", dialog.conflicts.length, dialog.bucket)
                                   : i18np("An object with this name already exists in “%2”.", "%1 objects with these names already exist in “%2”.",
                                           dialog.conflicts.length, dialog.bucket)
        }
        QQC2.Label {
            objectName: "conflictKeys"
            visible: dialog.conflicts.length > 0
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            Layout.maximumHeight: Kirigami.Units.gridUnit * 10
            elide: Text.ElideRight
            font: Tokens.monoFont
            text: dialog.conflicts.slice(0, dialog.shown).join("\n")
                  + (dialog.conflicts.length > dialog.shown || dialog.truncated ? "\n…" : "")
        }
        MessageBanner {
            objectName: "conditionalWriteWarning"
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            visible: dialog.requiresReplace || dialog.replaceRefusal !== ""
            tone: "warning"
            text: dialog.replaceRefusal !== ""
                  ? i18nc("@info %1 = a capability note", "On this storage %1.", dialog.replaceRefusal)
                  : i18n("This storage cannot guarantee that a new file will be created without replacing an existing one. Continuing allows replacement of files that exist now or appear during the operation.")
        }
        MessageBanner {
            Layout.fillWidth: true
            Layout.preferredWidth: 1
            visible: dialog.replaceRefusal === ""
            tone: dialog.versioning === "Enabled" ? "info" : "warning"
            text: dialog.versioning === "Enabled" ? i18n("Versioning is on: replaced objects stay available as older versions.")
                                   : i18n("Replacing these objects may permanently remove their current contents.")
        }
    }
}
