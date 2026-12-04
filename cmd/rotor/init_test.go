package main

import (
	"strings"
	"testing"
)

func TestInitHelpListsTabsInOrder(t *testing.T) {
	out, _, err := run(t, "init", "--help")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(strings.Fields(out), " "), "the mgmt, planner and board terminals") {
		t.Errorf("init --help does not list the tabs as mgmt, planner and board:\n%s", out)
	}
}
