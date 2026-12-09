package engine

import "os"

// TestRunEnv names a live test run; images and volumes get it as
// TestRunLabel so the run's cleanup removes only what it made.
const TestRunEnv, TestRunLabel = "VMCHAMP_TEST_RUN", "vmchamp.test-run"

// labelTestRun sets TestRunLabel to this process's run, or drops it: an
// image built FROM a test run's inherits its labels. labels may be nil.
func labelTestRun(labels map[string]string) map[string]string {
	run := os.Getenv(TestRunEnv)
	if labels == nil {
		if run == "" {
			return nil
		}
		labels = map[string]string{}
	}
	delete(labels, TestRunLabel)
	if run != "" {
		labels[TestRunLabel] = run
	}
	return labels
}
