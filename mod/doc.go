// Package mod holds rotor's herdr-app mod, installs it and uninstalls it.
//
// The mod is the JavaScript in mod/rotor, its tests are in mod/test (see hack/mod-test.sh). Files are
// its files, embedded by the patterns of their go:embed line, never a whole directory: the app and
// `herdr-app check` write type files (gpui-kit.d.ts, jsconfig.json) into a mod's folder. A file of another
// kind needs its own pattern (TestFiles fails without it).
//
// Install writes the mod into the app's folder (AppDir), mods/rotor, and with it ManifestName, which
// records each file's hash. Only `rotor mod install` calls it: not init, not a session start. What it may
// touch follows from the record: a file is rotor's when its content is the recorded one or the
// embedded one. A mods/rotor without a record, or with a shipped or recorded file of any other
// content, is refused (Foreign, Edited), and Force moves it to BackupDir first, outside mods/, where
// the app would load it. Files that are neither recorded nor embedded are the app's or the person's:
// left alone and never a difference. A symlinked mods/rotor is always left alone.
//
// Files are written before the record, so an interrupted Install is finished by the next one.
//
// Uninstall, which only `rotor mod uninstall` calls, never deletes a file of the person's. In an installed
// folder that is any file but the recorded and embedded ones, the record, and the app's two type files
// (typeFiles). It makes the folder refused as an edited one is, and Force moves either to BackupDir. A
// Foreign or symlinked mods/rotor is refused also with Force. The folder leaves mods/ in one rename and
// is deleted outside it, so the app never loads half a mod.
package mod
