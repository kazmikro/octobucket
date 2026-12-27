// SPDX-License-Identifier: Apache-2.0
// How an object is encrypted, as a pill: what a check found, or that no
// check was made yet (which is not the same as "not encrypted").
import QtQuick
import org.kde.kirigami as Kirigami

Item {
    id: chip

    // The backend's encryption mode; "" = not checked.
    property string mode: ""
    // Name of the saved key that read the object, or that did not fit.
    property string keyName: ""
    property bool pending: false

    // "key" | "needsKey" | "provider" | "none" | "unchecked"
    readonly property string kind: mode === "sseC" ? "key"
                                 : mode === "sseCNoKey" || mode === "sseCKeyMismatch" ? "needsKey"
                                 : mode === "sseS3" || mode === "sseKms" ? "provider"
                                 : mode === "notDetected" ? "none" : "unchecked"
    readonly property string text: {
        switch (mode) {
        case "sseC": return keyName !== "" ? i18nc("@info encryption, %1 key name", "SSE-C · %1", keyName) : "SSE-C"
        case "sseCKeyMismatch": return i18nc("@info encryption", "SSE-C · key did not fit")
        case "sseCNoKey": return i18nc("@info encryption", "SSE-C · key needed")
        case "sseS3": return "SSE-S3"
        case "sseKms": return "SSE-KMS"
        case "notDetected": return i18nc("@info encryption", "Not detected")
        case "unknown": return i18nc("@info encryption", "Unknown")
        default: return pending ? i18nc("@info encryption", "Checking…") : i18nc("@info encryption", "Not checked")
        }
    }
    readonly property string toneName: kind === "key" ? "positive"
                                      : kind === "needsKey" ? "warning"
                                      : kind === "provider" ? "info" : "neutral"
    readonly property color tone: pill.foreground

    implicitWidth: pill.implicitWidth
    implicitHeight: pill.implicitHeight

    Badge {
        id: pill
        anchors.verticalCenter: parent.verticalCenter
        width: Math.min(implicitWidth, chip.width)
        small: false
        text: chip.text
        tone: chip.toneName
        outlined: chip.kind === "unchecked"
        iconName: chip.kind === "needsKey" ? "data-warning"
                : chip.kind === "key" || chip.kind === "provider" ? "object-locked" : ""
        color: chip.kind === "none" || chip.kind === "unchecked" ? "transparent" : Tokens.toneBackground(Kirigami.Theme, tone)
        horizontalPadding: chip.kind === "none" ? 0 : Tokens.spacing
    }
}
