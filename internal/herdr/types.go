package herdr

// AgentStatus is herdr's lifecycle state for the agent in a pane.
type AgentStatus string

// Agent statuses. idle and done both mean the agent is ready for input; blocked means herdr
// recognised an approval or question UI; unknown means no agent, or one herdr can't classify.
const (
	StatusIdle    AgentStatus = "idle"
	StatusWorking AgentStatus = "working"
	StatusBlocked AgentStatus = "blocked"
	StatusDone    AgentStatus = "done"
	StatusUnknown AgentStatus = "unknown"
)

// Workspace is herdr's WorkspaceInfo. IDs look like "w1".
type Workspace struct {
	ID          string            `json:"workspace_id"`
	Number      int               `json:"number"`
	Label       string            `json:"label"`
	Focused     bool              `json:"focused"`
	PaneCount   int               `json:"pane_count"`
	TabCount    int               `json:"tab_count"`
	ActiveTabID string            `json:"active_tab_id"`
	AgentStatus AgentStatus       `json:"agent_status"`
	Tokens      map[string]string `json:"tokens,omitempty"`
}

// Tab is herdr's TabInfo. IDs look like "w1:t1" and are never reused.
type Tab struct {
	ID          string      `json:"tab_id"`
	WorkspaceID string      `json:"workspace_id"`
	Number      int         `json:"number"`
	Label       string      `json:"label"`
	Focused     bool        `json:"focused"`
	PaneCount   int         `json:"pane_count"`
	AgentStatus AgentStatus `json:"agent_status"`
}

// Pane is herdr's PaneInfo. IDs look like "w1:p1" and are never reused.
type Pane struct {
	ID            string      `json:"pane_id"`
	TerminalID    string      `json:"terminal_id"`
	WorkspaceID   string      `json:"workspace_id"`
	TabID         string      `json:"tab_id"`
	Focused       bool        `json:"focused"`
	Label         string      `json:"label,omitempty"`
	Cwd           string      `json:"cwd,omitempty"`
	ForegroundCwd string      `json:"foreground_cwd,omitempty"`
	Agent         string      `json:"agent,omitempty"`
	AgentStatus   AgentStatus `json:"agent_status"`
	Title         string      `json:"title,omitempty"`
	Revision      uint64      `json:"revision"`
}

// Agent is herdr's AgentInfo: a recognised agent and the pane hosting it. Name is the live agent
// name given at agent.start, empty for agents herdr detected on its own.
type Agent struct {
	Name             string      `json:"name,omitempty"`
	Agent            string      `json:"agent,omitempty"`
	AgentStatus      AgentStatus `json:"agent_status"`
	WorkspaceID      string      `json:"workspace_id"`
	TabID            string      `json:"tab_id"`
	PaneID           string      `json:"pane_id"`
	TerminalID       string      `json:"terminal_id"`
	Focused          bool        `json:"focused"`
	Cwd              string      `json:"cwd,omitempty"`
	ForegroundCwd    string      `json:"foreground_cwd,omitempty"`
	InteractiveReady bool        `json:"interactive_ready,omitempty"`
	LaunchPending    bool        `json:"launch_pending,omitempty"`
	StateChangeSeq   uint64      `json:"state_change_seq"`
	CompletionSeq    *uint64     `json:"completion_seq,omitempty"`
	Revision         uint64      `json:"revision"`
}

// Snapshot is the whole live session (session.snapshot).
type Snapshot struct {
	Version            string      `json:"version"`
	Protocol           int         `json:"protocol"`
	FocusedWorkspaceID string      `json:"focused_workspace_id,omitempty"`
	FocusedTabID       string      `json:"focused_tab_id,omitempty"`
	FocusedPaneID      string      `json:"focused_pane_id,omitempty"`
	Workspaces         []Workspace `json:"workspaces"`
	Tabs               []Tab       `json:"tabs"`
	Panes              []Pane      `json:"panes"`
	Agents             []Agent     `json:"agents"`
}

// Pong is the ping result.
type Pong struct {
	Version  string `json:"version"`
	Protocol int    `json:"protocol"`
}

// Created is what workspace.create and tab.create return. Workspace is empty for tab.create.
type Created struct {
	Workspace Workspace `json:"workspace"`
	Tab       Tab       `json:"tab"`
	RootPane  Pane      `json:"root_pane"`
}

// CreateWorkspaceParams are workspace.create's parameters.
type CreateWorkspaceParams struct {
	Label string            `json:"label,omitempty"`
	Cwd   string            `json:"cwd,omitempty"`
	Env   map[string]string `json:"env,omitempty"`
	Focus bool              `json:"focus,omitempty"`
}

// CreateTabParams are tab.create's parameters. An empty WorkspaceID means the focused workspace.
type CreateTabParams struct {
	WorkspaceID string            `json:"workspace_id,omitempty"`
	Label       string            `json:"label,omitempty"`
	Cwd         string            `json:"cwd,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
	Focus       bool              `json:"focus,omitempty"`
}

// StartAgentParams are agent.start's parameters. The pane must be an idle shell. TimeoutMS, when
// set, must be in (3000, 300000]; herdr defaults to 30s.
type StartAgentParams struct {
	Name      string   `json:"name"`
	Kind      string   `json:"kind"`
	PaneID    string   `json:"pane_id"`
	Args      []string `json:"args,omitempty"`
	TimeoutMS uint64   `json:"timeout_ms,omitempty"`
}

// PromptAgentParams are agent.prompt's parameters. Target is a live agent name or the pane ID
// hosting it. A non-nil Wait makes herdr wait for the agent to settle before replying.
type PromptAgentParams struct {
	Target string       `json:"target"`
	Text   string       `json:"text"`
	Wait   *WaitOptions `json:"wait,omitempty"`
}

// WaitOptions bound an agent wait. Empty Until means herdr's settled defaults (idle, done,
// blocked); zero TimeoutMS waits indefinitely.
type WaitOptions struct {
	Until     []AgentStatus `json:"until,omitempty"`
	TimeoutMS uint64        `json:"timeout_ms,omitempty"`
}

// WaitAgentParams are agent.wait's parameters.
type WaitAgentParams struct {
	Target    string        `json:"target"`
	Until     []AgentStatus `json:"until,omitempty"`
	TimeoutMS uint64        `json:"timeout_ms,omitempty"`
}

// Sound is a notification sound.
type Sound string

// Notification sounds.
const (
	SoundNone    Sound = "none"
	SoundDone    Sound = "done"
	SoundRequest Sound = "request"
)

// NotificationParams are notification.show's parameters.
type NotificationParams struct {
	Title string `json:"title"`
	Body  string `json:"body,omitempty"`
	Sound Sound  `json:"sound,omitempty"`
}

// NotificationResult says whether herdr showed a notification, and why not.
type NotificationResult struct {
	Shown  bool   `json:"shown"`
	Reason string `json:"reason"`
}

// MetadataParams are workspace.report_metadata's parameters: up to 16 sidebar tokens owned by
// Source. A nil token value clears it. TTLMS, when set, expires them (at most 24h).
type MetadataParams struct {
	WorkspaceID string             `json:"workspace_id"`
	Source      string             `json:"source"`
	Tokens      map[string]*string `json:"tokens"`
	Seq         uint64             `json:"seq,omitempty"`
	TTLMS       uint64             `json:"ttl_ms,omitempty"`
}
