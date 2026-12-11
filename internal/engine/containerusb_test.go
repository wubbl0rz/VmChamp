package engine

import (
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/usb"
)

// The machine stops the helper (root in it can): the exec never ends,
// and ContainerSyncUSB gives up after containerUSBWait and stops the
// machine (fail closed: the sweep did not run).
func TestContainerSyncUSBHangs(t *testing.T) {
	old := containerUSBWait
	containerUSBWait = 200 * time.Millisecond
	t.Cleanup(func() { containerUSBWait = old })
	release := make(chan struct{})
	stopped := make(chan struct{}, 1)
	cli := engineClient(t, func(w http.ResponseWriter, r *http.Request) {
		if engineMeta(w, r, dockerVersion, `{}`) {
			return
		}
		switch p := r.URL.Path; {
		case strings.HasSuffix(p, "/exec") && strings.Contains(p, "/containers/"):
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, `{"Id":"x1"}`)
		case strings.HasSuffix(p, "/exec/x1/start"):
			<-release // the helper never ends
		case strings.HasSuffix(p, "/containers/vmchamp-p/stop"):
			stopped <- struct{}{}
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, "unexpected "+p, http.StatusInternalServerError)
		}
	})
	t.Cleanup(func() { close(release) }) // before the server closes
	useDocker(t, cli)
	d := usb.Device{Bus: 1, Addr: 5}
	res := make(chan error, 1)
	go func() {
		_, err := DockerBackend{}.ContainerSyncUSB(context.Background(), "vmchamp-p", []usb.Match{{Device: &d}}, 1000, 1000)
		res <- err
	}()
	select {
	case err := <-res:
		if err == nil || !strings.Contains(err.Error(), "timed out") || !strings.Contains(err.Error(), "stopped") {
			t.Errorf("err %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ContainerSyncUSB still waits")
	}
	select {
	case <-stopped:
	default:
		t.Error("the machine was not stopped")
	}
}

// The helper fails (exit 1: a hostile /dev tree, or killed by root in
// the machine): ContainerSyncUSB stops the machine, fail closed. When
// the caller ends (ctx), it does not.
func TestContainerSyncUSBFailsClosed(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		stops := 0
		cli := engineClient(t, func(w http.ResponseWriter, r *http.Request) {
			if engineMeta(w, r, dockerVersion, `{}`) {
				return
			}
			switch p := r.URL.Path; {
			case strings.HasSuffix(p, "/exec") && strings.Contains(p, "/containers/"):
				w.WriteHeader(http.StatusCreated)
				io.WriteString(w, `{"Id":"x1"}`)
			case strings.HasSuffix(p, "/exec/x1/start"):
				w.WriteHeader(http.StatusOK)
			case strings.HasSuffix(p, "/exec/x1/json"):
				io.WriteString(w, `{"ID":"x1","ExitCode":1}`)
			case strings.HasSuffix(p, "/containers/vmchamp-p/stop"):
				stops++
				w.WriteHeader(http.StatusNoContent)
			default:
				http.Error(w, "unexpected "+p, http.StatusInternalServerError)
			}
		})
		useDocker(t, cli)
		ctx, cancel := context.WithCancel(context.Background())
		if cancelled {
			cancel()
		}
		d := usb.Device{Bus: 1, Addr: 5}
		_, err := DockerBackend{}.ContainerSyncUSB(ctx, "vmchamp-p", []usb.Match{{Device: &d}}, 1000, 1000)
		cancel()
		if err == nil {
			t.Fatalf("cancelled %v: no error", cancelled)
		}
		if want := map[bool]int{false: 1, true: 0}[cancelled]; stops != want {
			t.Errorf("cancelled %v: %d stops, want %d (%v)", cancelled, stops, want, err)
		}
	}
}

// The machine (root in it) keeps a picked device's node by a hard link
// elsewhere in /dev or in a subdir of a bus dir: the sweep removes
// every USB node but the wanted ones at their place, and a wanted one
// that has another name too (ContainerUSB then makes it fresh).
func TestUSBSweepStaleLinks(t *testing.T) {
	node := func(p string, minor uint32, nlink uint64) usbEntry {
		return usbEntry{Path: p, Char: true, Major: 189, Minor: minor, Nlink: nlink}
	}
	entries := []usbEntry{
		{Path: "null", Char: true, Major: 1, Minor: 3, Nlink: 1},
		{Path: "net", Dir: true, Nlink: 2},
		{Path: "net/tun", Char: true, Major: 10, Minor: 200, Nlink: 1},
		node("k005", 4, 2),
		{Path: "hide", Dir: true, Nlink: 2},
		node("hide/k006", 5, 1),
		{Path: "bus", Dir: true, Nlink: 3},
		{Path: "bus/usb", Dir: true, Nlink: 3},
		{Path: "bus/usb/001", Dir: true, Nlink: 3},
		node("bus/usb/001/005", 4, 2),
		node("bus/usb/001/007", 6, 1),
		node("bus/usb/001/009", 6, 1), // wanted, but another device's minor
		{Path: "bus/usb/001/x", Dir: true, Nlink: 2},
		{Path: "bus/usb/001/x/y", Nlink: 1},
		node("bus/usb/001/x/k008", 7, 1),
		{Path: "bus/usb/001/010", Nlink: 1}, // no node at all
		{Path: "bus/usb/002", Dir: true, Nlink: 2},
		node("bus/usb/002/001", 128, 1), // not wanted
	}
	want := map[[2]int]bool{{1, 5}: true, {1, 7}: true, {1, 9}: true, {1, 10}: true}
	got := usbSweep(entries, want)
	slices.Sort(got)
	wantRm := []string{"bus/usb/001/005", "bus/usb/001/009", "bus/usb/001/010", "bus/usb/001/x", "bus/usb/001/x/k008",
		"bus/usb/001/x/y", "bus/usb/002/001", "hide/k006", "k005"}
	if !slices.Equal(got, wantRm) {
		t.Errorf("removes %q, want %q", got, wantRm)
	}
	// Deepest first, so a dir is empty when its turn comes.
	got = usbSweep(entries, want)
	if slices.Index(got, "bus/usb/001/x") < slices.Index(got, "bus/usb/001/x/y") {
		t.Errorf("order %q", got)
	}
	// The only wanted node, at its place, without another name: kept.
	if got := usbSweep([]usbEntry{node("bus/usb/001/005", 4, 1)}, want); len(got) != 0 {
		t.Errorf("removes %q", got)
	}
}
