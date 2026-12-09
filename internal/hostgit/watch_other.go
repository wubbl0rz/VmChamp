//go:build !linux

package hostgit

// systemNotifier: no inotify here (macOS later: FSEvents or kqueue);
// Watch only rescans every RescanEvery.
func systemNotifier() notifier { return nil }
