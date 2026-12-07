package check

import (
	"bytes"
	"reflect"
	"testing"
)

var renderSections = []Section{
	{Title: "host", Items: []Item{
		{Status: OK, Label: "os", Detail: "linux/amd64", Brief: "linux/amd64"},
		{Status: Fail, Label: "/dev/kvm", Detail: "not writable\nfor you", Hint: "sudo usermod -aG kvm $USER · then log in again"},
		{Status: Info, Label: "cpus", Detail: "16", Brief: "16 cpus"},
	}},
	{Title: "empty"},
	{Title: "tools", Items: []Item{
		{Status: Warn, Label: "zed", Detail: "not found \x1b[31mred", Hint: "install Zed"},
		{Status: Fail, Label: "ssh", Detail: "not found"},
		{Status: Info, Label: "dangling images", Detail: "2 (1.0 GiB)", Hint: "docker image prune"},
	}},
}

// Problems come git-style after a blank line: errors, then warnings,
// each with its fix indented below.
func TestRender(t *testing.T) {
	var b bytes.Buffer
	fails, warns := Render(&b, renderSections, false)
	if fails != 2 || warns != 1 {
		t.Errorf("fails %d, warns %d, want 2, 1", fails, warns)
	}
	want := `
error: /dev/kvm: not writable for you
  sudo usermod -aG kvm $USER · then log in again
error: ssh: not found
warning: zed: not found red
  install Zed
`
	if b.String() != want {
		t.Errorf("got\n%s\nwant\n%s", b.String(), want)
	}
}

// Verbose also the hints, last.
func TestRenderVerbose(t *testing.T) {
	var b bytes.Buffer
	Render(&b, renderSections, true)
	want := `
error: /dev/kvm: not writable for you
  sudo usermod -aG kvm $USER · then log in again
error: ssh: not found
warning: zed: not found red
  install Zed
hint: dangling images: 2 (1.0 GiB)
  docker image prune
`
	if b.String() != want {
		t.Errorf("got\n%s\nwant\n%s", b.String(), want)
	}
}

// All good prints nothing: the report's header says it.
func TestRenderAllGood(t *testing.T) {
	var b bytes.Buffer
	good := []Section{{Title: "host", Items: []Item{{Status: OK, Label: "os", Detail: "x"}, {Status: Info, Label: "cpus"}}}}
	if fails, warns := Render(&b, good, false); fails != 0 || warns != 0 || b.String() != "" {
		t.Errorf("%d %d\n%q", fails, warns, b.String())
	}
	b.Reset()
	Render(&b, nil, true)
	if b.String() != "" {
		t.Errorf("no sections: %q", b.String())
	}
}

// Blocks place the Briefs of what is fine by places; an item without a
// place goes to its section's block, the engine's block takes its name.
func TestBlocks(t *testing.T) {
	sections := []Section{
		{Title: "host", Items: []Item{
			{Status: OK, Label: "os", Brief: "linux/amd64"},
			{Status: Info, Label: "cpus", Brief: "16 cpus"},
			{Status: OK, Label: "/dev/kvm", Brief: "kvm"},
			{Status: Info, Label: "landlock", Brief: "ABI 6"},
			{Status: Warn, Label: "qemu", Brief: "qemu 1", Detail: "old"},
		}},
		{Title: "engine", Items: []Item{{Status: OK, Label: "container engine", Brief: "podman 5.4.2"}, {Status: Info, Label: "container machines", Brief: "the engine runs outside this container"}, {Status: Info, Label: "base images", Brief: "2 base images"}}},
		{Title: "storage", Items: []Item{{Status: Info, Label: "total", Brief: "3.0 GiB"}, {Status: OK, Label: "free space", Brief: "9 GiB"}}},
		{Title: "version", Items: []Item{{Status: Info, Label: "vmchamp", Brief: "dev"}}},
	}
	want := []Block{
		{"host", []Line{{"system", []string{"linux/amd64", "16 cpus"}}, {"landlock", []string{"ABI 6"}}}},
		{"vm", []Line{{"kvm", []string{"kvm"}}}},
		{"podman", []Line{{"engine", []string{"5.4.2"}}, {"machines", []string{"the engine runs outside this container"}}}},
		{"disk", []Line{{"used", []string{"3.0 GiB"}}, {"free", []string{"9 GiB"}}}},
	}
	if got := Blocks(sections); !reflect.DeepEqual(got, want) {
		t.Errorf("got  %+v\nwant %+v", got, want)
	}
	if b := Brief(sections, "container engine"); b != "podman 5.4.2" {
		t.Errorf("Brief: %q", b)
	}
	if b := Brief(sections, "qemu"); b != "" {
		t.Errorf("Brief of a warning: %q", b)
	}
}
