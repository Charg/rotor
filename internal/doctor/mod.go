package doctor

import "github.com/Charg/rotor/mod"

// ModFix is how to bring the installed herdr-app mod to this rotor's version.
const ModFix = "run rotor mod install"

// CheckMod is the check of the herdr-app mod in appDir, the app's folder: an installed one that
// differs from the embedded one warns with ModFix, an edited one with --force added. None, a
// symlinked one and a mods/rotor that rotor didn't install pass. It writes nothing.
func CheckMod(appDir string) Result {
	r := Result{Name: "herdr-app mod", Level: Pass}
	st, err := mod.Check(appDir)
	switch {
	case err != nil:
		r.Level, r.Detail, r.Fix = Warn, "can't read the installed mod: "+err.Error(), ModFix
	case st == mod.Current:
		r.Detail = "current"
	case st == mod.Missing:
		r.Detail = "not installed (rotor mod install adds the board to herdr-app)"
	case st == mod.Linked:
		r.Detail = mod.Dir(appDir) + " is a symlink, left alone"
	case st == mod.Foreign:
		r.Detail = mod.Dir(appDir) + " wasn't installed by rotor, left alone"
	case st == mod.Edited:
		r.Level, r.Detail = Warn, mod.Dir(appDir)+" was edited and differs from this rotor's version"
		r.Fix = ModFix + " --force (it keeps a backup)"
	default:
		r.Level, r.Detail, r.Fix = Warn, mod.Dir(appDir)+" differs from this rotor's version", ModFix
	}
	return r
}
