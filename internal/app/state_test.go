package app_test

import (
	"testing"

	"github.com/Charg/rotor/internal/app"
	"github.com/Charg/rotor/internal/testutil"
)

func TestState(t *testing.T) {
	root := t.TempDir()
	if st, err := app.LoadState(root); err != nil || st != (app.State{}) {
		t.Fatalf("LoadState with no file = %+v, %v; want zero", st, err)
	}
	if err := app.SaveState(root, app.State{SpaceID: "sp3"}); err != nil {
		t.Fatal(err)
	}
	if st, err := app.LoadState(root); err != nil || st.SpaceID != "sp3" {
		t.Fatalf("LoadState = %+v, %v; want sp3", st, err)
	}
	testutil.WriteFile(t, root, app.StateFile, "{not json")
	if _, err := app.LoadState(root); err == nil {
		t.Fatal("want an error for a corrupt file")
	}
}
