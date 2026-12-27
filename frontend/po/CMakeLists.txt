# Compiles po/<lang>/octobucket.po into the build tree (used by a build-tree
# run, see main.cpp) and installs them.
find_program(MSGFMT msgfmt REQUIRED)
file(GLOB po_files ${CMAKE_CURRENT_SOURCE_DIR}/*/octobucket.po)
set(mo_files)
foreach(po ${po_files})
    get_filename_component(lang_dir ${po} DIRECTORY)
    get_filename_component(lang ${lang_dir} NAME)
    set(mo ${OCTOBUCKET_BUILD_LOCALE_DIR}/${lang}/LC_MESSAGES/octobucket.mo)
    add_custom_command(
        OUTPUT ${mo}
        COMMAND ${CMAKE_COMMAND} -E make_directory ${OCTOBUCKET_BUILD_LOCALE_DIR}/${lang}/LC_MESSAGES
        COMMAND ${MSGFMT} --check -o ${mo} ${po}
        DEPENDS ${po}
        COMMENT "Compiling ${lang} translation"
    )
    list(APPEND mo_files ${mo})
    install(FILES ${mo} DESTINATION ${KDE_INSTALL_LOCALEDIR}/${lang}/LC_MESSAGES)
endforeach()
add_custom_target(translations ALL DEPENDS ${mo_files})
