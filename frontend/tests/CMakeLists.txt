# Labels:
#   unit     — no external processes
#   backend  — drives a real octod (built by `make backend` into build/bin)
#   gui      — runs the real application binary (offscreen)
#   s3       — needs octod and the S3 test server (`make rustfs-up`)

set(OCTOD_TEST_PATH "${CMAKE_BINARY_DIR}/bin/octod")
set(TEST_ENV
    "QT_QPA_PLATFORM=offscreen"
    "QT_FORCE_STDERR_LOGGING=1"
    "QT_LOGGING_RULES=octobucket.*.debug=false"
)

function(octo_test name label)
    add_executable(${name} ${name}.cpp)
    target_link_libraries(${name} PRIVATE octocore Qt6::Test)
    target_compile_definitions(${name} PRIVATE
        OCTOD_TEST_PATH="${OCTOD_TEST_PATH}"
        OCTO_TEST_CA_PATH="${CMAKE_SOURCE_DIR}/../deploy/rustfs/certs/public.crt"
        OCTO_TEST_SFTP_KEYS="${CMAKE_SOURCE_DIR}/../deploy/sftp/keys"
        OCTOBUCKET_APP_PATH="$<TARGET_FILE:octobucket>")
    add_test(NAME ${name} COMMAND ${name})
    set_tests_properties(${name} PROPERTIES LABELS ${label} ENVIRONMENT "${TEST_ENV}" TIMEOUT 120)
endfunction()

octo_test(tst_rpcclient unit)
octo_test(tst_objectmodel s3)
octo_test(tst_versionmodels s3)
octo_test(tst_jobmodel s3)
octo_test(tst_qmlpages s3)
find_package(Qt6 ${QT_MIN_VERSION} REQUIRED COMPONENTS Network)
find_package(Qt6 ${QT_MIN_VERSION} REQUIRED COMPONENTS QuickControls2 Widgets)
# Widgets: QTEST_MAIN then makes a QApplication, which org.kde.desktop (the app's style) needs.
target_link_libraries(tst_qmlpages PRIVATE octocoreplugin Qt6::Quick Qt6::QuickControls2 Qt6::Widgets Qt6::Network KF6::I18n KF6::I18nQml)
octo_test(tst_backendprocess backend)
octo_test(tst_applifecycle gui)
add_dependencies(tst_applifecycle octobucket)
