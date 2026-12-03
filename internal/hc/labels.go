package hc

// Labels rotor puts on the terminals it starts.
const (
	LabelProject = "rotor.project" // the project's name from rotor.toml
	LabelRole    = "rotor.role"    // one of the Role* values
	LabelTicket  = "rotor.ticket"  // NNNNN/NN, on workers and graders
	LabelFeature = "rotor.feature" // NNNNN, on a feature's worker
)

// Values of LabelRole.
const (
	RoleMgmt   = "mgmt"
	RoleBoard  = "board"
	RoleWorker = "worker"
	RoleGrader = "grader"
)
