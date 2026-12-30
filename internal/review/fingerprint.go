package review

import (
	"strconv"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/grade"
)

// reviewerConfig is the fingerprint of what reviewer r judges under: its name, whether it may
// block, its resolved focus text (never the prompt file's path) and its resolved command. It is
// saved on the reviewer's record at launch (Record.Config).
func reviewerConfig(r config.Reviewer) (string, error) {
	focus, err := Focus(r)
	if err != nil {
		return "", err
	}
	return grade.Fingerprint([]string{r.Name, strconv.FormatBool(r.Blocking), focus}, r.Command), nil
}

// judgeConfig is the fingerprint of what the judge, run with command, judges under.
func judgeConfig(command []string) string { return grade.Fingerprint(command) }

// combineConfig is a report's fingerprint (Report.Config) of the judge's (judgeConfig) and those of
// the reviewers it covers (reviewerConfig), in config.Reviewers order.
func combineConfig(judge string, reviewers []string) string {
	return grade.Fingerprint([]string{judge}, reviewers)
}

// currentConfig is the fingerprint a report covering reviewers would have under cfg as it is now.
func currentConfig(cfg config.Config, reviewers []config.Reviewer) (string, error) {
	parts := make([]string, len(reviewers))
	for i, r := range reviewers {
		var err error
		if parts[i], err = reviewerConfig(r); err != nil {
			return "", err
		}
	}
	return combineConfig(judgeConfig(cfg.JudgeCommand()), parts), nil
}
