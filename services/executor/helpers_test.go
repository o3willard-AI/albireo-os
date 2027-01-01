package main

// Test launchers: what reaches the launcher is judged, nothing is ever
// started from the test suite.

// recordingLauncher captures the spec and answers a canned result.
type recordingLauncher struct {
	output string
	exit   int
}

func (l recordingLauncher) Launch(spec LaunchSpec) (string, int, error) {
	return l.output, l.exit, nil
}

// failingLauncher simulates a scope that cannot be created.
type failingLauncher struct{}

func (failingLauncher) Launch(LaunchSpec) (string, int, error) {
	return "", -1, errNoScope
}

type errString string

func (e errString) Error() string { return string(e) }

const errNoScope = errString("the scope could not be created")
