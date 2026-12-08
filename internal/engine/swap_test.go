package engine

import "testing"

// swapFake is a vm backend in name and caps only.
type swapFake struct{ Backend }

func (swapFake) Name() string { return BackendVM }
func (swapFake) Caps() Caps   { return Caps{Noun: "fake"} }

// SwapBackend puts a fake in the vm backend's place everywhere a
// backend is found by name or machine, until restore; the container
// backend stays.
func TestSwapBackend(t *testing.T) {
	restore := SwapBackend(swapFake{})
	if b, err := BackendNamed(BackendVM); err != nil || b != (swapFake{}) {
		t.Errorf("BackendNamed = %v, %v", b, err)
	}
	if b := BackendOf(&Machine{Backend: BackendVM}); b != (swapFake{}) {
		t.Errorf("BackendOf = %v", b)
	}
	if CapsOf(BackendVM).Noun != "fake" || Registered()[0] != (swapFake{}) {
		t.Error("caps or registry not the fake's")
	}
	if _, ok := BackendOf(&Machine{Backend: BackendContainer}).(DockerBackend); !ok {
		t.Error("the container backend was swapped too")
	}
	restore()
	if _, ok := BackendOf(&Machine{Backend: BackendVM}).(VMBackend); !ok || len(swapped) != 0 {
		t.Error("not restored")
	}
	if b, _ := BackendNamed(BackendVM); b != (VMBackend{}) {
		t.Errorf("BackendNamed after restore = %v", b)
	}
}
