package preview

import (
	"path/filepath"
	"strconv"

	"github.com/Charg/rotor/internal/config"
	"github.com/Charg/rotor/internal/ticket"
)

// Environment of [preview] commands: [ship]'s (ROTOR_ROOT, ROTOR_REPO, ROTOR_PROJECT,
// ROTOR_ARTIFACTS) with ROTOR_PREVIEW_SHA for ROTOR_SHIP_*, plus the job's.
const (
	EnvRoot      = "ROTOR_ROOT"
	EnvRepo      = "ROTOR_REPO"
	EnvProject   = "ROTOR_PROJECT"
	EnvSHA       = "ROTOR_PREVIEW_SHA"
	EnvArtifacts = "ROTOR_ARTIFACTS"
	EnvJob       = "ROTOR_JOB"
	EnvBranch    = "ROTOR_BRANCH"
	EnvWorktree  = "ROTOR_WORKTREE"
	EnvSlot      = "ROTOR_SLOT"
)

// Target is the job a preview is of: its ID, branch, worktree and the slot the worktree holds
// (0: none).
type Target struct {
	ID       ticket.ID
	Branch   string
	Worktree string
	Slot     int
}

// ArtifactsDir is where job id's preview build is kept: config.PreviewArtifacts/<NNNNN>.
func ArtifactsDir(rc config.Config, id ticket.ID) string {
	return filepath.Join(rc.PreviewArtifacts(), id.String())
}

// StagingDir is where a preview build of job id writes its artifacts ($ROTOR_ARTIFACTS while it
// builds), renamed to ArtifactsDir once the build passed.
func StagingDir(rc config.Config, id ticket.ID) string {
	return filepath.Join(rc.PreviewArtifacts(), ".building-"+id.String())
}

// Env is the environment [preview] commands of repo rc get for target t at sha.
func Env(rc config.Config, t Target, sha string) map[string]string {
	env := map[string]string{
		EnvRoot:      rc.Root,
		EnvRepo:      rc.Repo,
		EnvProject:   rc.DataName(),
		EnvSHA:       sha,
		EnvArtifacts: ArtifactsDir(rc, t.ID),
		EnvJob:       t.ID.String(),
		EnvBranch:    t.Branch,
		EnvWorktree:  t.Worktree,
	}
	if t.Slot > 0 {
		env[EnvSlot] = strconv.Itoa(t.Slot)
	}
	return env
}
