// Package skills embeds the Claude Code skills rotor ships, so `rotor init` can install them into
// a project.
package skills

import _ "embed"

// MgmtName is the mgmt agent's skill: how to handle escalations.
const MgmtName = "rotor-mgmt"

// Mgmt is skills/rotor-mgmt/SKILL.md.
//
//go:embed rotor-mgmt/SKILL.md
var Mgmt []byte

// PlannerName is the planner's skill: how to shape, write and ready features with the human.
const PlannerName = "rotor-planner"

// Planner is skills/rotor-planner/SKILL.md.
//
//go:embed rotor-planner/SKILL.md
var Planner []byte
