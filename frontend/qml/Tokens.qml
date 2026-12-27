// SPDX-License-Identifier: Apache-2.0
// Design tokens of the mockup (drawn for a 13 px font) scaled to the user's
// font through Kirigami.Units.gridUnit, plus the tone colours shared by banners,
// pills and dots. Colours are always derived from the Kirigami.Theme of the
// item that asks (pass its attached Kirigami.Theme), never hard-coded.
pragma Singleton
import QtQuick
import org.kde.kirigami as Kirigami

QtObject {
    id: tokens

    // gridUnit is 18 px with the 13 px (10 pt) font the mockup was drawn for.
    readonly property real scale: Kirigami.Units.gridUnit / 18

    function px(v) {
        return Math.round(v * scale)
    }

    readonly property int controlHeightSmall: px(30)
    readonly property int controlHeight: px(32)
    readonly property int controlHeightMedium: px(34)
    readonly property int controlHeightLarge: px(36)
    readonly property int rowHeight: px(36)
    readonly property int rowHeightLarge: px(40)

    readonly property int radiusSmall: 4
    readonly property int radius: 6
    readonly property int radiusLarge: 8

    readonly property int spacingTiny: 2
    readonly property int spacingSmall: Kirigami.Units.smallSpacing
    readonly property int spacingMedium: Kirigami.Units.mediumSpacing
    readonly property int spacing: Kirigami.Units.largeSpacing
    readonly property int spacingLarge: px(12)
    readonly property int spacingXLarge: px(16)
    readonly property int spacingHuge: px(24)

    readonly property int pageMargin: px(16)
    readonly property int pageMarginLarge: px(24)
    readonly property int cardPadding: px(16)
    readonly property int cardSpacing: px(12)
    readonly property int dialogPaddingH: px(20)
    readonly property int dialogPaddingV: px(16)
    readonly property int bannerPaddingH: px(12)
    readonly property int bannerPaddingV: px(10)
    readonly property int optionPaddingH: px(12)
    readonly property int optionPaddingV: px(10)

    readonly property int iconSize: Kirigami.Units.iconSizes.small
    readonly property int dotSize: 8

    function pointSize(pixels) {
        return Kirigami.Theme.defaultFont.pointSize * pixels / 13
    }

    readonly property font defaultFont: Kirigami.Theme.defaultFont
    readonly property font smallFont: Qt.font({ family: defaultFont.family, pointSize: pointSize(12) })
    readonly property font captionFont: Qt.font({ family: defaultFont.family, pointSize: pointSize(11), weight: Font.DemiBold })
    readonly property font sectionFont: Qt.font({
        family: defaultFont.family, pointSize: pointSize(11), weight: Font.DemiBold,
        capitalization: Font.AllUppercase, letterSpacing: 11 * scale * 0.04
    })
    readonly property font cardTitleFont: Qt.font({ family: defaultFont.family, pointSize: pointSize(14), weight: Font.DemiBold })
    readonly property font panelTitleFont: Qt.font({ family: defaultFont.family, pointSize: pointSize(15), weight: Font.DemiBold })
    readonly property font pageTitleFont: Qt.font({ family: defaultFont.family, pointSize: pointSize(16), weight: Font.DemiBold })
    readonly property font headingFont: Qt.font({ family: defaultFont.family, pointSize: pointSize(18), weight: Font.DemiBold })
    readonly property font headingLargeFont: Qt.font({ family: defaultFont.family, pointSize: pointSize(20), weight: Font.DemiBold })
    readonly property font monoFont: Qt.font({ family: Kirigami.Theme.fixedWidthFont.family, pointSize: pointSize(12) })
    readonly property font monoSmallFont: Qt.font({ family: Kirigami.Theme.fixedWidthFont.family, pointSize: pointSize(11) })

    // Straight RGB mix; Kirigami.ColorUtils.linearInterpolation goes through
    // hue, which turns orange-to-grey into green.
    function mix(from, to, amount) {
        return Qt.rgba(from.r + (to.r - from.r) * amount, from.g + (to.g - from.g) * amount,
                       from.b + (to.b - from.b) * amount, from.a + (to.a - from.a) * amount)
    }

    // Tones: "neutral" | "info" | "accent" | "positive" | "warning" | "negative".
    function toneColor(theme, tone) {
        switch (tone) {
        case "positive": return theme.positiveTextColor
        case "warning": return theme.neutralTextColor
        case "negative": return theme.negativeTextColor
        case "info":
        case "accent": return theme.highlightColor
        default: return theme.disabledTextColor
        }
    }

    function toneBackground(theme, tone) {
        return Kirigami.ColorUtils.tintWithAlpha(theme.backgroundColor, toneColor(theme, tone),
                                                 tone === "accent" ? 0.2 : 0.13)
    }

    // Text on toneBackground: the tone pulled towards the text colour, dark
    // brown on light orange in light schemes, light orange in dark ones.
    function toneText(theme, tone) {
        if (tone === "neutral" || tone === "")
            return secondaryText(theme)
        return mix(toneColor(theme, tone), theme.textColor, 0.55)
    }

    function toneBorder(theme, tone) {
        return Kirigami.ColorUtils.tintWithAlpha(theme.backgroundColor, toneColor(theme, tone), 0.45)
    }

    function secondaryText(theme) {
        return mix(theme.backgroundColor, theme.textColor, 0.8)
    }

    function frameColor(theme) {
        return mix(theme.backgroundColor, theme.textColor, theme.frameContrast)
    }

    function separatorColor(theme) {
        return mix(theme.backgroundColor, theme.textColor, theme.frameContrast * 0.6)
    }

    // The faint strip at the bottom of a card (a shade off the card's white).
    function subtleBackground(theme) {
        return mix(theme.backgroundColor, theme.textColor, 0.02)
    }

    // "connection › bucket"; empty parts are left out.
    function path(parts) {
        return parts.filter(p => p !== undefined && p !== null && p !== "").join(" › ")
    }
}
