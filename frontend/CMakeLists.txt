cmake_minimum_required(VERSION 3.25)
project(octobucket LANGUAGES CXX)

# Releases take it from the git tag (.github/workflows/release.yml).
if(DEFINED ENV{OCTOBUCKET_VERSION})
    set(default_version "$ENV{OCTOBUCKET_VERSION}")
else()
    set(default_version "0.0.0-dev")
endif()
set(OCTOBUCKET_VERSION "${default_version}" CACHE STRING "Application version")
string(TIMESTAMP OCTOBUCKET_BUILD_DATE "%Y-%m-%d" UTC)

set(QT_MIN_VERSION 6.9)
set(KF_MIN_VERSION 6.0)

find_package(ECM ${KF_MIN_VERSION} REQUIRED NO_MODULE)
set(CMAKE_MODULE_PATH ${ECM_MODULE_PATH})

include(KDEInstallDirs)
include(KDECMakeSettings) # binaries go to ${CMAKE_BINARY_DIR}/bin
include(KDECompilerSettings NO_POLICY_SCOPE)

find_package(Qt6 ${QT_MIN_VERSION} REQUIRED COMPONENTS Core DBus Gui Qml Quick QuickControls2 Widgets Test QuickTest)
find_package(KF6 ${KF_MIN_VERSION} REQUIRED COMPONENTS Kirigami CoreAddons I18n)

set(CMAKE_CXX_STANDARD 20)
set(CMAKE_CXX_STANDARD_REQUIRED ON)
qt_policy(SET QTP0001 NEW) # resource prefix /qt/qml
qt_policy(SET QTP0004 NEW)

# Desktop/AppStream id, the same as in flatpak/. Installed copies keep their data
# under it: a new id is a new application for them.
set(OCTOBUCKET_APP_ID "io.github.kazmikro.octobucket" CACHE STRING "Application id (reverse DNS)")

# Where `make install` / Flatpak puts the Go backend.
set(OCTOD_INSTALL_PATH "${KDE_INSTALL_FULL_LIBEXECDIR}/octobucket/octod" CACHE FILEPATH "Installed location of the octod backend")
# Compiled translations of a build-tree run (see po/ and main.cpp).
set(OCTOBUCKET_BUILD_LOCALE_DIR "${CMAKE_BINARY_DIR}/locale")
configure_file(src/octobucket_config.h.in ${CMAKE_CURRENT_BINARY_DIR}/octobucket_config.h)

# The C++ types and QML of the app form one static QML module, linked into the
# application and into the tests (which can then load the real pages).
add_library(octocore STATIC)
set_source_files_properties(qml/Api.qml qml/AppLock.qml qml/Profiles.qml qml/ObjectClipboard.qml qml/Tokens.qml PROPERTIES QT_QML_SINGLETON_TYPE TRUE)
qt_add_qml_module(octocore
    URI org.octobucket.app
    VERSION 1.0
    OUTPUT_DIRECTORY ${CMAKE_BINARY_DIR}/qml/org/octobucket/app
    SOURCES
        src/rpcclient.cpp src/rpcclient.h
        src/backendprocess.cpp src/backendprocess.h
        src/objectmodel.cpp src/objectmodel.h
        src/listmodels.cpp src/listmodels.h
        src/transfermodel.cpp src/transfermodel.h
        src/versionmodels.cpp src/versionmodels.h
        src/jobmodel.cpp src/jobmodel.h
        src/keyinspector.cpp src/keyinspector.h
        src/historybuttons.cpp src/historybuttons.h
        src/idlewatcher.cpp src/idlewatcher.h
    QML_FILES
        qml/Main.qml
        qml/AppLock.qml
        qml/LockScreen.qml
        qml/SettingsPage.qml
        qml/BrowserPage.qml
        qml/ConnectionsSidebar.qml
        qml/ObjectTable.qml
        qml/PropertiesPanel.qml
        qml/StatusFooter.qml
        qml/ThinProgress.qml
        qml/FrameButton.qml
        qml/ConnectionPage.qml
        qml/forms/SchemaSettings.qml
        qml/TransfersPage.qml
        qml/AboutPage.qml
        qml/DangerConfirm.qml
        qml/BucketDeleteDialog.qml
        qml/NewBucketDialog.qml
        qml/NewFolderDialog.qml
        qml/DeleteObjectsDialog.qml
        qml/ExportListDialog.qml
        qml/FindByListDialog.qml
        qml/VersionTable.qml
        qml/DeletedTable.qml
        qml/VersionHistoryPanel.qml
        qml/DangerConfirmInline.qml
        qml/Badge.qml
        qml/ColumnTitle.qml
        qml/ColumnHandle.qml
        qml/SyncPage.qml
        qml/JobDialog.qml
        qml/JobFilters.qml
        qml/EndpointCard.qml
        qml/SyncEmptyState.qml
        qml/BucketSettingsPage.qml
        qml/LifecycleTab.qml
        qml/LifecycleRuleDialog.qml
        qml/ObjectLockTab.qml
        qml/CodeEditor.qml
        qml/PolicyTab.qml
        qml/KeyGrantDialog.qml
        qml/UploadsTab.qml
        qml/EncryptionTab.qml
        qml/EncryptionChip.qml
        qml/KeyPickCard.qml
        qml/EncryptionScanDialog.qml
        qml/KeysPage.qml
        qml/KeyImportDialog.qml
        qml/RetentionDialog.qml
        qml/UploadConflictDialog.qml
        qml/JobSkippedBanner.qml
        qml/SkippedDialog.qml
        qml/QuitGuard.qml
        qml/Api.qml
        qml/Profiles.qml
        qml/CopyMoveDialog.qml
        qml/ObjectClipboard.qml
        qml/Tokens.qml
        qml/SectionLabel.qml
        qml/HintLabel.qml
        qml/StatusDot.qml
        qml/MessageBanner.qml
        qml/SegmentedControl.qml
        qml/AccentButton.qml
        qml/FooterBar.qml
        qml/Card.qml
        qml/OptionCard.qml
        qml/PageHeader.qml
        qml/TabNav.qml
        qml/PropertyGrid.qml
        qml/TimelineItem.qml
        qml/AppDialog.qml
        qml/Format.js
        qml/BackendTexts.js
    RESOURCES
        data/octobucket.svg
        data/octobucket-micro.svg
)
target_include_directories(octocore PUBLIC src ${CMAKE_CURRENT_BINARY_DIR})
target_link_libraries(octocore PUBLIC Qt6::Core Qt6::DBus Qt6::Qml Qt6::Quick KF6::I18n)

add_executable(octobucket src/main.cpp)
target_link_libraries(octobucket PRIVATE
    octocore octocoreplugin
    Qt6::Gui Qt6::Qml Qt6::Quick Qt6::QuickControls2 Qt6::Widgets
    KF6::CoreAddons KF6::I18n KF6::I18nQml
)
install(TARGETS octobucket ${KDE_INSTALL_TARGETS_DEFAULT_ARGS})

configure_file(data/octobucket.desktop.in ${CMAKE_CURRENT_BINARY_DIR}/${OCTOBUCKET_APP_ID}.desktop @ONLY)
configure_file(data/octobucket.metainfo.xml.in ${CMAKE_CURRENT_BINARY_DIR}/${OCTOBUCKET_APP_ID}.metainfo.xml @ONLY)
install(FILES ${CMAKE_CURRENT_BINARY_DIR}/${OCTOBUCKET_APP_ID}.desktop DESTINATION ${KDE_INSTALL_APPDIR})
install(FILES ${CMAKE_CURRENT_BINARY_DIR}/${OCTOBUCKET_APP_ID}.metainfo.xml DESTINATION ${KDE_INSTALL_METAINFODIR})
install(FILES data/octobucket.svg DESTINATION ${KDE_INSTALL_FULL_ICONDIR}/hicolor/scalable/apps RENAME ${OCTOBUCKET_APP_ID}.svg)
# Hand-drawn small-size mark; from 48 px the loader falls back to the scalable full one.
foreach(size 16 22 24 32)
    install(FILES data/octobucket-micro-${size}.png
            DESTINATION ${KDE_INSTALL_FULL_ICONDIR}/hicolor/${size}x${size}/apps
            RENAME ${OCTOBUCKET_APP_ID}.png)
endforeach()

# Unlocking the application lock asks polkit for this action
# (backend/internal/applock/polkit).
install(FILES data/org.octobucket.Octobucket.unlock.policy DESTINATION ${KDE_INSTALL_DATADIR}/polkit-1/actions)

add_subdirectory(po)

if(BUILD_TESTING)
    add_subdirectory(tests)
endif()
