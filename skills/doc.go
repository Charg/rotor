// Package skills embeds the Claude Code skills rotor ships and installs them into a project. The
// installed copies are rotor's, like review's frame.md: generated, gitignored and always the
// version the running binary embeds. Install writes them (rotor init and `rotor role session`);
// Check only reads (rotor doctor).
//
// The installed skills (.claude/skills/rotor-mgmt and rotor-planner in the primary repo's main
// checkout, gitignored through setup.Ignored) are written only by Install: a missing or differing
// one; a symlinked skill directory, or any directory on the way, is Linked and left alone, so
// rotor's own repo keeps linking them to skills/. init and `rotor role session` (for mgmt, planner
// and shaper sessions; a failure goes to stderr, never stdout) call it. Check reads the same states
// without writing; doctor.CheckSkills reports them for the primary repo only. A skill git still
// tracks gets UntrackCommand printed (init) or reported; rotor never stages or commits. Project
// rules for mgmt and the planner go in the project's AGENTS.md, never in the installed copies.
//
// TestPlannerSkill and TestMgmtSkill pin phrases of the embedded SKILL.md bodies with
// strings.Contains, on the wrapped markdown, so keep a pinned phrase on one line;
// TestPlannerSkillDescription checks the frontmatter description.
package skills
