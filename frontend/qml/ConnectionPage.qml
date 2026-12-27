// SPDX-License-Identifier: Apache-2.0
// Create or edit a connection (design "Подключение · A"): provider list on the
// left, one form card with server, keys and the check result (the provider's
// profile from its matrix, checked against the server after "Test Connection").
import QtQuick
import QtQuick.Controls as QQC2
import QtQuick.Layouts
import org.kde.kirigami as Kirigami
import org.octobucket.app
import "BackendTexts.js" as BackendTexts

Kirigami.ScrollablePage {
    id: page

    // "" = new connection
    property string connectionId: ""
    readonly property bool editing: connectionId !== ""
    signal edited(string connectionId)

    property var providers: []
    property var provider: null // the selected descriptor (provider.list)
    property var features: [] // the features of the provider's profile
    property bool loaded: false

    // Test result
    property string testState: "" // "", "running", "ok", "error"
    property string testMessage: ""
    property string saveError: ""
    property bool saving: false

    // provider.resolve: the backend's word on the draft (derived settings,
    // problems, whether it can be tested), asked again whenever it changes.
    property var fieldErrors: []
    property bool testable: false
    property bool resolving: false
    property int resolveSerial: 0
    // provider.resolve warnings: [{code, field, needsAck}]; those with
    // needsAck are saved only once the user has acknowledged them.
    property var warnings: []
    readonly property var ackCodes: warnings.filter(w => w.needsAck).map(w => w.code)
    property bool acknowledged: false
    onAckCodesChanged: acknowledged = false

    readonly property var form: settingsForm
    readonly property bool canTest: loaded && provider !== null && !!form && !resolving && testState !== "running"
                                    && testable
    readonly property bool canSave: loaded && !saving && provider !== null && !!form && !resolving
                                    && fieldErrors.length === 0 && (ackCodes.length === 0 || acknowledged)

    title: editing ? i18nc("@title", "Edit Connection") : i18nc("@title", "New Connection")
    globalToolBarStyle: Kirigami.ApplicationHeaderStyle.None
    padding: 0

    header: PageHeader { title: page.title }

    Component.onCompleted: {
        Api.providerList({}, (result, error) => {
            if (error) {
                saveError = error.message
                return
            }
            providers = result.items
            if (editing) {
                Api.connectionGet({ id: connectionId }, (c, err) => {
                    if (err) {
                        saveError = err.message
                        return
                    }
                    fill(c)
                    loaded = true
                })
            } else {
                selectProvider(providers[0].id)
                loaded = true
            }
        })
    }

    function providerById(id) {
        for (const p of providers)
            if (p.id === id)
                return p
        return null
    }

    // The profile of the selected provider; replaced by the checked one after a test.
    function loadProfile() {
        if (!provider)
            return
        const id = provider.id
        Api.providerProfile({ provider: id }, (r, err) => {
            if (!err && page.provider && page.provider.id === id && page.testState !== "ok")
                features = r.features
        })
    }

    // Any change of what is tested makes the last result stale.
    function invalidateTest() {
        if (testState === "ok" || testState === "error") {
            testState = ""
            testMessage = ""
            loadProfile()
        }
    }

    function selectProvider(id) {
        provider = providerById(id)
        if (!provider || !form)
            return
        testState = ""
        testMessage = ""
        loadProfile()
        form.resolved = ({})
        form.reset()
        scheduleResolve()
    }

    function fill(c) {
        if (!provider || provider.id !== c.provider)
            provider = providerById(c.provider)
        loadProfile()
        nameField.text = c.name
        if (form) {
            form.resolved = ({})
            form.fill(c)
        }
        scheduleResolve()
    }

    function draft() {
        const d = {
            name: nameField.text.trim(),
            provider: provider.id,
            settings: form.settings,
            secrets: form.secretValues(),
        }
        if (Object.keys(form.files).length > 0)
            d.files = form.files
        if (form.signInId)
            d.signIn = form.signInId
        if (acknowledged && ackCodes.length > 0)
            d.acknowledged = ackCodes
        return d
    }

    // A change makes the answer in flight stale at once.
    function scheduleResolve() {
        resolveSerial++
        resolving = true
        resolveTimer.restart()
    }

    function resolve() {
        if (!provider || !form) {
            resolving = false
            return
        }
        const serial = resolveSerial
        // Secrets only count as there or not: their values stay here.
        const secrets = {}
        for (const name of form.secretsSet)
            secrets[name] = "*"
        const params = { draft: { name: nameField.text, provider: provider.id, settings: form.settings, secrets: secrets } }
        if (Object.keys(form.files).length > 0)
            params.draft.files = form.files
        if (form.signInId)
            params.draft.signIn = form.signInId
        if (editing)
            params.id = connectionId
        Api.providerResolve(params, (r, err) => {
            if (serial !== resolveSerial)
                return
            resolving = false
            if (err) {
                fieldErrors = [{ field: "", reason: "" }]
                testable = false
                saveError = BackendTexts.errorText(err)
                return
            }
            fieldErrors = r.fieldErrors
            testable = r.testable
            if (JSON.stringify(r.warnings || []) !== JSON.stringify(warnings))
                warnings = r.warnings || []
            form.derivedFields = r.derived || []
            form.resolved = r.settings
        })
    }

    Timer {
        id: resolveTimer
        interval: 150
        onTriggered: page.resolve()
    }

    Connections {
        target: page.form
        function onSettingsChanged() { page.scheduleResolve() }
        function onSecretsSetChanged() { page.scheduleResolve() }
        function onFilesChanged() { page.scheduleResolve() }
        function onSignInIdChanged() { page.scheduleResolve() }
        function onEdited() { page.invalidateTest() }
    }

    function errorText(error) {
        switch (error.kind) {
        case "auth": return i18n("Authentication failed: %1", error.message)
        case "accessDenied": return i18n("Access denied: the keys are valid but may not list buckets.")
        case "network": return i18n("Cannot reach the endpoint: %1", error.message)
        case "tls": return i18n("TLS problem: %1", error.message)
        default: return BackendTexts.errorText(error)
        }
    }

    function test() {
        testState = "running"
        const params = { draft: draft() }
        if (editing)
            params.id = connectionId
        Api.connectionTest(params, (r, error) => {
            if (error) {
                testState = "error"
                testMessage = errorText(error)
                loadProfile()
                // The backend offers what to trust; the client only puts it
                // into the field the backend names.
                if (error.kind === "untrusted" && error.field && error.params && error.params.pin)
                    trustDialog.ask(error)
                return
            }
            testState = "ok"
            features = r.profile.features
            const parts = []
            if (r.bucketCount !== undefined)
                parts.push(i18np("%1 bucket · response in %2 ms", "%1 buckets · response in %2 ms", r.bucketCount, r.latencyMs))
            else
                parts.push(i18n("response in %1 ms", r.latencyMs))
            if (r.warnings.indexOf("plainHttp") >= 0)
                parts.push(i18n("unencrypted (HTTP)"))
            if (r.warnings.indexOf("insecureTls") >= 0)
                parts.push(i18n("certificate not verified"))
            if (r.warnings.indexOf("insecureTlsCustomerKeys") >= 0)
                parts.push(i18n("encryption keys would go to an unverified server"))
            testMessage = parts.join(" · ")
        })
    }

    function save() {
        saving = true
        saveError = ""
        const params = draft()
        let call = Api.connectionCreate
        if (editing) {
            call = Api.connectionUpdate
            params.id = connectionId
        }
        call(params, (r, error) => {
            saving = false
            if (error) {
                saveError = errorText(error)
                return
            }
            if (editing) {
                Profiles.invalidate(connectionId)
                // The same id may now point to another storage.
                if (ObjectClipboard.connectionId === connectionId)
                    ObjectClipboard.clear()
                edited(connectionId)
            }
            ConnectionList.reload()
            applicationWindow().pageStack.layers.pop()
        })
    }

    // Trust on first use: the server presented an identity the connection
    // has no pin for; trusted, it goes into the pin field and is tested again.
    AppDialog {
        id: trustDialog
        objectName: "trustDialog"
        property var offer: null

        function ask(error) {
            offer = error
            open()
        }

        function trust() {
            const o = offer
            close()
            page.form.setValue(o.field, o.params.pin)
            page.test()
        }

        title: i18nc("@title:dialog", "Trust This Server?")
        preferredWidth: Kirigami.Units.gridUnit * 28
        primaryAction: Kirigami.Action {
            text: i18nc("@action:button", "Trust")
            icon.name: "dialog-ok"
            onTriggered: trustDialog.trust()
        }

        ColumnLayout {
            spacing: Tokens.spacingLarge
            QQC2.Label {
                objectName: "trustMessage"
                Layout.fillWidth: true
                wrapMode: Text.Wrap
                text: trustDialog.offer ? BackendTexts.errorText(trustDialog.offer) : ""
            }
            HintLabel {
                objectName: "trustFingerprint"
                Layout.fillWidth: true
                mono: true
                wrapMode: Text.WrapAnywhere
                text: trustDialog.offer ? trustDialog.offer.params.pin.fingerprint : ""
            }
        }
    }

    // Label above its field (design: no form-layout column of labels).
    component LabeledField: ColumnLayout {
        property string label
        spacing: Tokens.spacingMedium
        Layout.fillWidth: true
        Layout.preferredWidth: 1 // equal grid columns
        QQC2.Label { text: parent.label; font.weight: Font.Medium }
    }
    component SectionTitle: QQC2.Label {
        font.weight: Font.DemiBold
        color: Tokens.secondaryText(Kirigami.Theme)
    }

    Item {
        implicitHeight: content.implicitHeight + Tokens.pageMarginLarge * 2

        GridLayout {
            id: content
            y: Tokens.pageMarginLarge
            width: Math.min(parent.width - Tokens.pageMarginLarge * 2, Tokens.px(1032))
            anchors.horizontalCenter: parent.horizontalCenter
            columns: width > Kirigami.Units.gridUnit * 40 ? 2 : 1
            columnSpacing: Tokens.pageMarginLarge
            rowSpacing: Tokens.pageMarginLarge

            // --- providers --------------------------------------------------------
            ColumnLayout {
                Layout.alignment: Qt.AlignTop
                Layout.preferredWidth: Tokens.px(240)
                Layout.fillWidth: content.columns === 1
                spacing: Tokens.spacingSmall

                SectionLabel {
                    text: i18nc("@title", "Provider").toUpperCase()
                    Layout.bottomMargin: Tokens.bannerPaddingV - Tokens.spacingSmall
                }
                Repeater {
                    model: page.providers
                    delegate: QQC2.ItemDelegate {
                        id: providerItem
                        required property var modelData
                        readonly property bool isCurrent: !!page.provider && page.provider.id === modelData.id
                        objectName: "provider-" + modelData.id
                        Layout.fillWidth: true
                        implicitHeight: Math.max(Tokens.px(52), implicitContentHeight + topPadding + bottomPadding)
                        enabled: !page.editing || isCurrent
                        checkable: true
                        checked: isCurrent
                        Accessible.role: Accessible.RadioButton
                        Accessible.name: BackendTexts.providerText(modelData.name)
                        onClicked: page.selectProvider(modelData.id)
                        topPadding: Tokens.spacingMedium
                        bottomPadding: Tokens.spacingMedium
                        leftPadding: Tokens.spacingLarge
                        rightPadding: Tokens.spacingLarge
                        background: Rectangle {
                            radius: Tokens.radius
                            color: providerItem.isCurrent ? Tokens.toneBackground(Kirigami.Theme, "accent")
                                 : providerItem.hovered ? Qt.alpha(Kirigami.Theme.textColor, 0.06) : "transparent"
                            border.width: providerItem.visualFocus ? 2 : 1
                            border.color: providerItem.visualFocus ? Kirigami.Theme.focusColor
                                        : providerItem.isCurrent ? Kirigami.Theme.highlightColor : "transparent"
                        }
                        contentItem: RowLayout {
                            spacing: Tokens.spacingLarge
                            opacity: providerItem.enabled ? 1 : 0.6
                            Rectangle {
                                implicitWidth: Tokens.controlHeight
                                implicitHeight: implicitWidth
                                radius: Tokens.radius
                                color: providerItem.isCurrent ? Kirigami.Theme.highlightColor
                                                              : Tokens.toneBackground(Kirigami.Theme, "neutral")
                                QQC2.Label {
                                    anchors.centerIn: parent
                                    text: providerItem.modelData.badge
                                    font.pointSize: Tokens.smallFont.pointSize
                                    font.weight: Font.Bold
                                    color: providerItem.isCurrent ? Kirigami.Theme.highlightedTextColor
                                                                  : Tokens.secondaryText(Kirigami.Theme)
                                }
                            }
                            ColumnLayout {
                                spacing: 0
                                Layout.fillWidth: true
                                QQC2.Label {
                                    text: BackendTexts.providerText(providerItem.modelData.name)
                                    font.weight: Font.DemiBold
                                    color: providerItem.isCurrent ? Tokens.toneText(Kirigami.Theme, "accent") : Kirigami.Theme.textColor
                                    elide: Text.ElideRight
                                    Layout.fillWidth: true
                                }
                                HintLabel {
                                    text: BackendTexts.providerText(providerItem.modelData.hint)
                                    elide: Text.ElideRight
                                    wrapMode: Text.NoWrap
                                    Layout.fillWidth: true
                                }
                            }
                            Kirigami.Icon {
                                visible: providerItem.isCurrent
                                source: "checkmark"
                                color: Kirigami.Theme.highlightColor
                                implicitWidth: Tokens.iconSize
                                implicitHeight: implicitWidth
                            }
                        }
                    }
                }
            }

            // --- form card --------------------------------------------------------
            QQC2.Pane {
                id: card
                Layout.fillWidth: true
                Layout.alignment: Qt.AlignTop
                padding: 1
                Kirigami.Theme.colorSet: Kirigami.Theme.View
                Kirigami.Theme.inherit: false
                background: Rectangle {
                    color: Kirigami.Theme.backgroundColor
                    radius: Tokens.radiusLarge
                    border.color: Tokens.frameColor(Kirigami.Theme)
                }

                contentItem: ColumnLayout {
                    spacing: 0

                    ColumnLayout {
                        id: body
                        Layout.fillWidth: true
                        Layout.topMargin: Tokens.pageMarginLarge - 1
                        Layout.bottomMargin: Tokens.pageMarginLarge - 1
                        Layout.leftMargin: Tokens.px(28) - 1
                        Layout.rightMargin: Tokens.px(28) - 1
                        spacing: Tokens.pageMarginLarge
                        readonly property int columns: card.width > Kirigami.Units.gridUnit * 28 ? 2 : 1

                        // header
                        RowLayout {
                            Layout.fillWidth: true
                            spacing: Tokens.spacingXLarge
                            QQC2.Label {
                                text: page.provider ? BackendTexts.providerText(page.provider.name) : ""
                                font: Tokens.headingFont
                                Layout.fillWidth: true
                                elide: Text.ElideRight
                                Accessible.role: Accessible.Heading
                            }
                            Kirigami.UrlButton {
                                objectName: "keysLink"
                                visible: !!page.provider && !!page.provider.keysUrl
                                url: page.provider && page.provider.keysUrl ? page.provider.keysUrl : ""
                                text: i18nc("@action:button opens a web page", "Where to get access keys ↗")
                                font: Tokens.smallFont
                            }
                        }

                        // server
                        ColumnLayout {
                            Layout.fillWidth: true
                            spacing: Tokens.px(14)
                            SectionTitle { text: i18nc("@title:group", "Server") }
                            LabeledField {
                                label: i18nc("@label:textbox", "Name")
                                QQC2.TextField {
                                    id: nameField
                                    objectName: "nameField"
                                    Layout.fillWidth: true
                                    implicitHeight: Tokens.controlHeightLarge
                                    placeholderText: i18nc("@info:placeholder", "e.g. backups-eu")
                                    onTextChanged: page.scheduleResolve()
                                }
                            }
                            SchemaSettings {
                                id: settingsForm
                                Layout.fillWidth: true
                                visible: !!page.provider
                                descriptor: page.provider
                                editing: page.editing
                                connectionId: page.connectionId
                                columns: body.columns
                                fieldErrors: page.fieldErrors
                            }
                            MessageBanner {
                                objectName: "connectionWarnings"
                                Layout.fillWidth: true
                                visible: page.warnings.length > 0
                                tone: "warning"
                                text: page.warnings.map(w => BackendTexts.connectionWarning(w.code)).filter(t => t !== "").join("\n\n")
                                QQC2.CheckBox {
                                    objectName: "acknowledgeWarnings"
                                    visible: page.ackCodes.length > 0
                                    text: i18nc("@option:check", "I understand: save the connection like this")
                                    checked: page.acknowledged
                                    onToggled: page.acknowledged = checked
                                }
                            }
                        }

                        // check result + capabilities
                        MessageBanner {
                            id: resultBox
                            objectName: "capabilitiesBox"
                            Layout.fillWidth: true
                            bordered: true
                            compact: false
                            topPadding: Tokens.spacingLarge + 2
                            bottomPadding: topPadding
                            leftPadding: Tokens.spacingXLarge
                            rightPadding: Tokens.spacingXLarge
                            tone: page.testState === "ok" ? "positive" : page.testState === "error" ? "negative" : "neutral"
                            showIcon: page.testState !== ""
                            iconName: page.testState === "ok" ? "data-success" : page.testState === "error" ? "data-error" : "view-refresh"
                            title: page.testState === "running" ? i18n("Checking…")
                                 : page.testState === "ok" ? i18n("Connection works")
                                 : page.testState === "error" ? i18n("Could not connect") : ""
                            text: page.testState === "running" ? "" : page.testMessage

                            QQC2.Label {
                                Layout.fillWidth: true
                                wrapMode: Text.Wrap
                                font: Tokens.smallFont
                                color: Tokens.secondaryText(Kirigami.Theme)
                                text: page.testState === "ok"
                                      ? i18n("What this server supports (compatibility matrix, checked against the server):")
                                      : i18n("What %1 supports according to the compatibility matrix. Test the connection to check it against the server; unsupported features are hidden in the app.",
                                             page.provider ? BackendTexts.providerText(page.provider.name) : "")
                            }

                            Flow {
                                Layout.fillWidth: true
                                spacing: Tokens.spacingMedium
                                Repeater {
                                    model: page.features
                                    delegate: Rectangle {
                                        id: chip
                                        required property var modelData
                                        objectName: "cap-" + modelData.id
                                        readonly property string status: modelData.status
                                        readonly property bool probed: modelData.source === "probe"
                                        readonly property string tone: status === "supported" ? "positive"
                                                                     : status === "partial" || status === "disabled" ? "warning" : "neutral"
                                        Kirigami.Theme.colorSet: Kirigami.Theme.View
                                        Kirigami.Theme.inherit: false
                                        implicitWidth: chipRow.implicitWidth + Tokens.bannerPaddingV * 2
                                        implicitHeight: Tokens.px(26)
                                        radius: height / 2
                                        color: tone === "warning" ? Tokens.toneBackground(Kirigami.Theme, "warning")
                                             : tone === "neutral" ? Tokens.mix(Kirigami.Theme.backgroundColor, Kirigami.Theme.textColor, 0.06)
                                             : Kirigami.Theme.backgroundColor
                                        border.color: Tokens.toneBorder(Kirigami.Theme, tone)
                                        Accessible.name: BackendTexts.featureName(modelData.id) + ": " + BackendTexts.statusText(status)
                                        RowLayout {
                                            id: chipRow
                                            anchors.centerIn: parent
                                            spacing: Tokens.spacingMedium
                                            QQC2.Label {
                                                text: chip.status === "supported" ? "✓" : chip.status === "partial" ? "~"
                                                    : chip.status === "disabled" ? "!" : chip.status === "unsupported" ? "–" : "?"
                                                font.pointSize: Tokens.smallFont.pointSize
                                                font.weight: Font.Bold
                                                color: Tokens.toneText(Kirigami.Theme, chip.tone)
                                            }
                                            QQC2.Label {
                                                text: BackendTexts.featureName(chip.modelData.id)
                                                font.pointSize: Tokens.smallFont.pointSize
                                                font.strikeout: chip.status === "unsupported"
                                                color: Tokens.toneText(Kirigami.Theme, chip.tone)
                                            }
                                        }
                                        HoverHandler { id: chipHover }
                                        QQC2.ToolTip.visible: chipHover.hovered
                                        readonly property string reasonText: BackendTexts.reason(modelData.reason, modelData.params)
                                        QQC2.ToolTip.text: BackendTexts.statusText(status)
                                                           + (reasonText ? ": " + reasonText : "")
                                                           + (probed ? " · " + i18n("checked against the server") : "")
                                    }
                                }
                            }
                        }

                        MessageBanner {
                            Layout.fillWidth: true
                            visible: page.saveError !== ""
                            tone: "negative"
                            text: page.saveError
                        }
                    }

                    // footer
                    FooterBar {
                        Layout.fillWidth: true
                        subtle: true
                        radius: Tokens.radiusLarge - 1
                        leftPadding: Tokens.px(28) - 1
                        rightPadding: leftPadding
                        topPadding: Tokens.spacingLarge + 2
                        bottomPadding: topPadding
                        leading: [
                            QQC2.Button {
                                id: testButton
                                objectName: "testButton"
                                implicitHeight: Tokens.controlHeightLarge
                                text: page.testState === "ok" || page.testState === "error"
                                      ? i18nc("@action:button", "Test Again") : i18nc("@action:button", "Test Connection")
                                icon.name: page.testState === "ok" || page.testState === "error" ? "view-refresh" : "network-connect"
                                enabled: page.canTest
                                onClicked: page.test()
                            }
                        ]
                        QQC2.Button {
                            implicitHeight: Tokens.controlHeightLarge
                            text: i18nc("@action:button", "Cancel")
                            flat: true
                            onClicked: applicationWindow().pageStack.layers.pop()
                        }
                        AccentButton {
                            id: saveButton
                            objectName: "saveButton"
                            implicitHeight: Tokens.controlHeightLarge
                            text: page.editing ? i18nc("@action:button", "Save") : i18nc("@action:button", "Save Connection")
                            icon.name: "document-save"
                            enabled: page.canSave
                            onClicked: page.save()
                        }
                    }
                }
            }
        }
    }
}
