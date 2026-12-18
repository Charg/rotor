package role_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Charg/rotor/internal/role"
)

func TestPath(t *testing.T) {
	if got, want := role.Path("/r", "mgmt"), "/r/state/roles/mgmt.json"; got != want {
		t.Errorf("Path = %q, want %q", got, want)
	}
}

func TestLoadMissing(t *testing.T) {
	r, err := role.Load(t.TempDir(), "mgmt")
	if err != nil || r.Session != "" {
		t.Errorf("Load = %+v, %v; want no session, no error", r, err)
	}
}

func TestLoadMalformed(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, role.Dir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(role.Path(root, "mgmt"), []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := role.Load(root, "mgmt"); err == nil {
		t.Error("Load of a malformed record: no error")
	}
}

func TestSaveWritesOnlyChanges(t *testing.T) {
	root := t.TempDir()
	if wrote, err := role.Save(root, "planner", role.Record{Session: "a"}); err != nil || !wrote {
		t.Fatalf("first Save = %v, %v", wrote, err)
	}
	path := role.Path(root, "planner")
	old := time.Unix(1, 0)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if wrote, err := role.Save(root, "planner", role.Record{Session: "a"}); err != nil || wrote {
		t.Errorf("same Save = %v, %v; want no write", wrote, err)
	}
	if st, _ := os.Stat(path); !st.ModTime().Equal(old) {
		t.Errorf("same Save touched the file: %v", st.ModTime())
	}
	if wrote, err := role.Save(root, "planner", role.Record{Session: "b"}); err != nil || !wrote {
		t.Errorf("new Save = %v, %v", wrote, err)
	}
	if r, err := role.Load(root, "planner"); err != nil || r.Session != "b" {
		t.Errorf("Load = %+v, %v; want b", r, err)
	}
}

func TestContext(t *testing.T) {
	for r, want := range map[string][]string{
		"planner":     {"rotor-planner", "ticket", "issue", "bug", "$ROTOR_JOBS", "not in GitHub issues"},
		"mgmt":        {"rotor-mgmt", "rotor: ", "planner tab"},
		role.Director: {"rotor-director", "$ROTOR_GOAL", "$ROTOR_TICK", "$ROTOR_RESULT", "only through rotor commands"},
	} {
		got := role.Context(r, "", "", "")
		for _, w := range want {
			if !strings.Contains(got, w) {
				t.Errorf("Context(%q) lacks %q: %s", r, w, got)
			}
		}
	}
	for _, r := range []string{"", "worker", "board"} {
		if got := role.Context(r, "", "", ""); got != "" {
			t.Errorf("Context(%q) = %q, want empty", r, got)
		}
		if got := role.HookOutput(r, "", "", ""); got != nil {
			t.Errorf("HookOutput(%q) = %q, want nil", r, got)
		}
	}
}

func TestHookOutput(t *testing.T) {
	var o struct {
		HookSpecificOutput struct {
			HookEventName     string `json:"hookEventName"`
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(role.HookOutput("planner", "", "", ""), &o); err != nil {
		t.Fatal(err)
	}
	if o.HookSpecificOutput.HookEventName != "SessionStart" || o.HookSpecificOutput.AdditionalContext != role.Context("planner", "", "", "") {
		t.Errorf("HookOutput = %+v", o)
	}
}

func TestShaper(t *testing.T) {
	if got, want := role.ShaperPath("/r", "00063"), "/r/state/shapers/00063.json"; got != want {
		t.Errorf("ShaperPath = %q, want %q", got, want)
	}
	root := t.TempDir()
	if wrote, err := role.SaveShaper(root, "00063", role.Record{Session: "s"}); err != nil || !wrote {
		t.Fatalf("SaveShaper = %v, %v", wrote, err)
	}
	if r, err := role.LoadShaper(root, "00063"); err != nil || r.Session != "s" {
		t.Errorf("LoadShaper = %+v, %v", r, err)
	}
	if r, err := role.Load(root, "planner"); err != nil || r.Session != "" {
		t.Errorf("the planner's record = %+v, %v; want none", r, err)
	}
	got := role.Context(role.Shaper, "00063", "", "")
	for _, w := range []string{"draft job 00063", "rotor job show 00063", "rotor-planner", "$ROTOR_JOBS", "Ready it only when the human agrees"} {
		if !strings.Contains(got, w) {
			t.Errorf("shaper context lacks %q: %s", w, got)
		}
	}
	if strings.Contains(got, "main checkout") {
		t.Errorf("shaper context of a primary repo's job names a repo: %s", got)
	}
	other := role.Context(role.Shaper, "00063", "api", "/src/api")
	for _, w := range []string{"draft job 00063", "rotor-planner", "api repo", "/src/api"} {
		if !strings.Contains(other, w) {
			t.Errorf("shaper context of another repo's job lacks %q: %s", w, other)
		}
	}
	if got := role.Context(role.Shaper, "", "", ""); got != "" {
		t.Errorf("shaper context without a job = %q, want empty", got)
	}
}

// A done spike's shaping session triages its proposals; the draft wording stays for a draft.
func TestTriageContext(t *testing.T) {
	got := role.TriageContext("00087", "", "", "")
	for _, w := range []string{"triage session for done spike 00087's proposals", "rotor proposal ls 00087",
		"rotor job report 00087", "rotor-planner skill", "some, all or none", "rotor proposal draft",
		"rotor proposal close", "won't do: <reason>"} {
		if !strings.Contains(got, w) {
			t.Errorf("TriageContext lacks %q: %s", w, got)
		}
	}
	if strings.Contains(got, "Start with proposal") || strings.Contains(got, "draft job") {
		t.Errorf("unfocused triage context: %s", got)
	}
	if got := role.TriageContext("00087", "P3", "api", "/src/api"); !strings.Contains(got, "Start with proposal 00087/P3.") ||
		!strings.Contains(got, "api repo") {
		t.Errorf("focused triage context: %s", got)
	}
	if got := role.TriageContext("", "P3", "", ""); got != "" || role.TriageHookOutput("", "", "", "") != nil {
		t.Errorf("no job: %q", got)
	}
	if got := role.Context(role.Shaper, "00063", "", ""); !strings.Contains(got, "draft job 00063") || strings.Contains(got, "triage") {
		t.Errorf("draft wording changed: %s", got)
	}
}
