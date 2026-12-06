package engine

import "os"

// TestRunEnv (only for tests) names a live test run: the images and
// volumes vmchamp makes in an engine get it as the label TestRunLabel,
// so that the run's cleanup removes what it made and nothing else (not
// what was there before, nor another run's).
const TestRunEnv, TestRunLabel = "VMCHAMP_TEST_RUN", "vmchamp.test-run"

// labelTestRun sets labels' TestRunLabel to this process's run
// (TestRunEnv), or drops it without one: an image built FROM one a test
// run made inherits its labels, and is not that run's. labels may be nil.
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
