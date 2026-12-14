package dispatch_test

import (
	"testing"

	"github.com/Charg/rotor/internal/dispatch"
	"github.com/Charg/rotor/internal/home"
)

// Agents rotor starts get $ROTOR_PROJECT when rotor has it, so their rotor commands find the same
// data directory; without it they get none.
func TestAgentEnvPassesProject(t *testing.T) {
	t.Setenv(home.ProjectEnv, "")
	if _, ok := dispatch.AgentEnv(nil)[home.ProjectEnv]; ok {
		t.Errorf("%s set while rotor's is empty", home.ProjectEnv)
	}
	t.Setenv(home.ProjectEnv, "proj-2")
	env := dispatch.AgentEnv(map[string]string{dispatch.EnvJob: "00001"})
	if env[home.ProjectEnv] != "proj-2" || env[dispatch.EnvJob] != "00001" {
		t.Errorf("env = %v", env)
	}
}
