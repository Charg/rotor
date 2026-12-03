package hc

// Labels rotor puts on the terminals it starts.
const (
	LabelProject = "rotor.project"
	LabelRole    = "rotor.role"
	// LabelTicket is the ticket id (NNNNN/NN) of a worker or grader.
	LabelTicket = "rotor.ticket"
)

// Values of LabelRole.
const (
	RoleMgmt   = "mgmt"
	RoleBoard  = "board"
	RoleWorker = "worker"
	RoleGrader = "grader"
)
