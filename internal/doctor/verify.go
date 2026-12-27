package doctor

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"strings"

	"github.com/Charg/rotor/internal/config"
)

// RecipeLister lists the recipes of the justfile in dir (`just --summary`), through
// `nix develop -c` when nix is true.
type RecipeLister func(ctx context.Context, dir string, nix bool) ([]string, error)

// JustRecipes is the RecipeLister that runs just: `just --summary` in dir, or
// `nix develop -c just --summary` when nix is true.
func JustRecipes(ctx context.Context, dir string, nix bool) ([]string, error) {
	argv := []string{"just", "--summary"}
	if nix {
		argv = append([]string{"nix", "develop", "-c"}, argv...)
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if errors.Is(err, exec.ErrNotFound) {
		return nil, errors.New(argv[0] + " not found on PATH")
	}
	if err != nil {
		msg := firstLine(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("%s: %s", strings.Join(argv, " "), msg)
	}
	return strings.Fields(stdout.String()), nil
}

// VerifyFix is how to set up verify when none is configured.
const VerifyFix = `set verify in ` + config.FileName + `, e.g. verify = ["just lint", "just test"]`

// shellBuiltins are words a verify, setup or teardown command may start with that are not programs on PATH.
var shellBuiltins = []string{"cd", "export", "set", "unset", ".", "eval", "exec", "true", ":"}

// CheckVerify is the verify check `rotor doctor` reports and `rotor init` prints: whether each of
// the project's verify commands (run through sh -c in root) will run. It looks up each command's
// program with lookPath, after unwrapping a leading `nix develop -c` / `nix develop --command`
// (then only nix is looked up), and checks a `just <recipe>` command's recipe is among those
// recipes lists in root. It warns when verify is empty and fails when a command can't run.
func CheckVerify(ctx context.Context, root string, verify []string, lookPath func(string) (string, error), recipes RecipeLister) Result {
	if len(verify) == 0 {
		return Result{Name: "verify", Level: Warn, Detail: "none configured: workers and graders skip verification", Fix: VerifyFix}
	}
	return checkCommands(ctx, "verify", root, verify, lookPath, recipes)
}

// CheckSetup is the setup check `rotor doctor` reports: whether each of the project's setup
// commands will run, as CheckVerify checks verify's. Unlike verify, none configured passes.
func CheckSetup(ctx context.Context, root string, setup []string, lookPath func(string) (string, error), recipes RecipeLister) Result {
	return checkOptional(ctx, "setup", root, setup, lookPath, recipes)
}

// CheckTeardown is the teardown check `rotor doctor` reports, as CheckSetup is for setup.
func CheckTeardown(ctx context.Context, root string, teardown []string, lookPath func(string) (string, error), recipes RecipeLister) Result {
	return checkOptional(ctx, "teardown", root, teardown, lookPath, recipes)
}

// CheckShipBuild is the "ship build" check: [ship] build's commands, as CheckSetup is for setup;
// passing when ship is off.
func CheckShipBuild(ctx context.Context, root string, build []string, lookPath func(string) (string, error), recipes RecipeLister) Result {
	return checkOptional(ctx, "ship build", root, build, lookPath, recipes)
}

// CheckShipDeliver is the "ship deliver" check: [ship] deliver's commands, as CheckSetup is for
// setup; passing when there are none.
func CheckShipDeliver(ctx context.Context, root string, deliver []string, lookPath func(string) (string, error), recipes RecipeLister) Result {
	return checkOptional(ctx, "ship deliver", root, deliver, lookPath, recipes)
}

// CheckPreviewBuild is the "preview build" check: [preview] build's commands, as CheckSetup is
// for setup; passing when previews are off.
func CheckPreviewBuild(ctx context.Context, root string, build []string, lookPath func(string) (string, error), recipes RecipeLister) Result {
	return checkOptional(ctx, "preview build", root, build, lookPath, recipes)
}

// CheckPreviewDeliver is the "preview deliver" check: [preview] deliver's commands, as CheckSetup
// is for setup; passing when there are none.
func CheckPreviewDeliver(ctx context.Context, root string, deliver []string, lookPath func(string) (string, error), recipes RecipeLister) Result {
	return checkOptional(ctx, "preview deliver", root, deliver, lookPath, recipes)
}

// CheckPreviewTeardown is the "preview teardown" check: [preview] teardown's commands, as
// CheckSetup is for setup; passing when there are none.
func CheckPreviewTeardown(ctx context.Context, root string, teardown []string, lookPath func(string) (string, error), recipes RecipeLister) Result {
	return checkOptional(ctx, "preview teardown", root, teardown, lookPath, recipes)
}

// checkOptional checks the commands of the optional setting name, passing when there are none.
func checkOptional(ctx context.Context, name, root string, cmds []string, lookPath func(string) (string, error), recipes RecipeLister) Result {
	if len(cmds) == 0 {
		return Result{Name: name, Level: Pass, Detail: "none configured"}
	}
	return checkCommands(ctx, name, root, cmds, lookPath, recipes)
}

// checkCommands checks that each of the commands of setting name (run through sh -c in root) will
// run, as CheckVerify describes. cmds is not empty.
func checkCommands(ctx context.Context, name, root string, cmds []string, lookPath func(string) (string, error), recipes RecipeLister) Result {
	r := Result{Name: name}
	type listing struct {
		names []string
		err   error
	}
	listed := map[bool]listing{}
	list := func(nix bool) ([]string, error) {
		l, ok := listed[nix]
		if !ok {
			l.names, l.err = recipes(ctx, root, nix)
			listed[nix] = l
		}
		return l.names, l.err
	}

	var problems []string
	for _, c := range cmds {
		if p := commandProblem(c, lookPath, list); p != "" {
			problems = append(problems, p)
		}
	}
	if len(problems) > 0 {
		r.Level, r.Detail = Fail, strings.Join(problems, "; ")
		r.Fix = "install what is missing or add the recipe, or change " + name + " in " + config.FileName
		return r
	}
	r.Level, r.Detail = Pass, strings.Join(cmds, ", ")
	return r
}

// commandProblem says why command c won't run, or "" when it will.
func commandProblem(c string, lookPath func(string) (string, error), list func(nix bool) ([]string, error)) string {
	words, nix := unwrap(strings.Fields(c))
	if nix {
		if _, err := lookPath("nix"); err != nil {
			return fmt.Sprintf("%q: nix not found on PATH", c)
		}
		if len(words) == 0 {
			return fmt.Sprintf("%q: nothing to run after nix develop", c)
		}
	}
	if len(words) == 0 {
		return fmt.Sprintf("%q: empty command", c)
	}
	prog := words[0]
	if slices.Contains(shellBuiltins, prog) {
		return ""
	}
	if !nix {
		if _, err := lookPath(prog); err != nil {
			return fmt.Sprintf("%q: %s not found on PATH", c, prog)
		}
	}
	if prog != "just" || len(words) < 2 || strings.HasPrefix(words[1], "-") {
		return ""
	}
	recipe := words[1]
	names, err := list(nix)
	if err != nil {
		return fmt.Sprintf("%q: can't list just recipes: %s", c, err)
	}
	if !slices.Contains(names, recipe) {
		return fmt.Sprintf("%q: the justfile has no %s recipe", c, recipe)
	}
	return ""
}

// unwrap returns the words of the program a command runs, with its arguments: it skips leading
// VAR=value assignments and unwraps a leading `nix develop -c` (or `--command`), reporting whether
// it did. After nix develop the words may be empty.
func unwrap(words []string) (prog []string, nix bool) {
	for len(words) > 0 && strings.Contains(words[0], "=") {
		words = words[1:] // VAR=value assignments
	}
	if len(words) >= 3 && words[0] == "nix" && words[1] == "develop" && (words[2] == "-c" || words[2] == "--command") {
		return words[3:], true
	}
	return words, false
}
