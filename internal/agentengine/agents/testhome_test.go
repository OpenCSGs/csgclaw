package agents

import "testing"

// setTestHome points every user-home lookup at dir for the duration of the
// test. config.DefaultDir builds the CSGClaw root from os.UserHomeDir, which
// reads %USERPROFILE% on Windows and $HOME everywhere else, so redirecting HOME
// alone leaves Windows tests writing into the real ~/.csgclaw.
func setTestHome(t *testing.T, dir string) {
	t.Helper()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
}
