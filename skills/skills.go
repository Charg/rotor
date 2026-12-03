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
