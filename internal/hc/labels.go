package hc

// Labels rotor puts on the terminals it starts.
const (
	LabelProject = "rotor.project" // the project's name from rotor.toml
	LabelRole    = "rotor.role"    // one of the Role* values
	LabelFeature = "rotor.feature" // NNNNN, on a feature's worker and its graders
	LabelGrades  = "rotor.grades"  // NNNNN/NN, on a grader: the ticket it grades; NNNNN for a whole-unit grader
)

// Values of LabelRole.
const (
	RoleMgmt   = "mgmt"
	RoleBoard  = "board"
	RoleWorker = "worker"
	RoleGrader = "grader"
	// RolePlanner is the human's tab for planning features. rotor never types into it.
	RolePlanner = "planner"
)
