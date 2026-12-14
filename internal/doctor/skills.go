package doctor

import (
	"context"
	"strings"

	"github.com/Charg/rotor/skills"
)

// SkillsFix is how to bring a missing or outdated skill up to date.
const SkillsFix = "run rotor init (rotor also writes it at the next mgmt or planner session start)"

// CheckSkills is the skills check `rotor doctor` reports for the primary repo, root its main
// checkout, where rotor init installs them: one result per skill (skills.All). A current skill
// or a symlinked one (rotor's own repo) passes; a missing or outdated one warns with SkillsFix;
// one git tracks (files, a project from before rotor generated them) warns with the command that
// untracks it (skills.UntrackCommand). It writes nothing.
func CheckSkills(ctx context.Context, root string, files FileLister) []Result {
	cs, err := skills.Check(root)
	if err != nil {
		return []Result{{Name: "skills", Level: Warn, Detail: "can't read the installed skills: " + err.Error(), Fix: SkillsFix}}
	}
	var tracked []string
	var listErr error
	if files != nil {
		tracked, listErr = files(ctx, root)
	}
	var rs []Result
	for _, c := range cs {
		r := Result{Name: "skill " + c.Name, Level: Pass}
		var detail, fix []string
		switch c.State {
		case skills.Linked:
			r.Detail = skills.Dir(c.Name) + " is a symlink, left alone"
			rs = append(rs, r)
			continue
		case skills.Missing:
			detail = append(detail, skills.Path(c.Name)+" is missing")
			fix = append(fix, SkillsFix)
		case skills.Outdated:
			detail = append(detail, skills.Path(c.Name)+" differs from this rotor's version")
			fix = append(fix, SkillsFix)
		}
		switch {
		case listErr != nil:
			detail = append(detail, "can't list the files git tracks: "+listErr.Error())
		case skills.Tracked(tracked, c.Name):
			detail = append(detail, "git tracks it, but rotor generates it")
			fix = append(fix, "untrack it with `"+skills.UntrackCommand([]string{c.Name})+"` and commit that with .gitignore")
		}
		if len(detail) == 0 {
			r.Detail = "current"
		} else {
			r.Level = Warn
			r.Detail = strings.Join(detail, "; ")
			r.Fix = strings.Join(fix, "; ")
		}
		rs = append(rs, r)
	}
	return rs
}
