package doctor

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/Charg/rotor/internal/config"
)

// CheckGraderIndependence compares the worker's and the grader's commands: a grader judges best
// when it isn't the agent that wrote the work. Two commands run the same agent when their programs
// (after VAR=value words and a leading nix develop -c, by base name) match, and the same model
// when their --model values match (none set counts as the same). It is advice: a match is a Warn,
// never a Fail.
func CheckGraderIndependence(worker, grader []string) Result {
	r := Result{Name: "grader independence"}
	wa, wm := agentModel(worker)
	ga, gm := agentModel(grader)
	switch {
	case wa != ga:
		r.Level, r.Detail = Pass, fmt.Sprintf("worker %s, grader %s", wa, ga)
	case wm != gm:
		r.Level, r.Detail = Pass, fmt.Sprintf("%s: worker model %s, grader model %s", wa, orDefault(wm), orDefault(gm))
	default:
		same := wa
		if wm != "" {
			same += " with model " + wm
		}
		r.Level = Warn
		r.Detail = fmt.Sprintf("worker and grader both run %s: a grader judges best when it isn't the agent that wrote the work", same)
		r.Fix = "set a different agent or --model in [grader].command in " + config.FileName
	}
	return r
}

// agentModel returns the agent argv runs, by base name, and the value of its --model flag, or ""
// when it sets none.
func agentModel(argv []string) (agent, model string) {
	words, _ := unwrap(argv)
	if len(words) == 0 {
		return "", ""
	}
	agent = filepath.Base(words[0])
	for i, w := range words[1:] {
		if v, ok := strings.CutPrefix(w, "--model="); ok {
			model = v
		} else if w == "--model" && i+2 < len(words) {
			model = words[i+2]
		}
	}
	return agent, model
}

func orDefault(model string) string {
	if model == "" {
		return "default"
	}
	return model
}
