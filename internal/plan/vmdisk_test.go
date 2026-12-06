package plan

import "testing"

func TestResolved(t *testing.T) {
	for _, c := range []struct {
		name string
		want bool
	}{{"debian", true}, {"fedora", true}, {"arch", true}, {"cachyos", true}, {"alma9", false}} {
		d := DistroByName(c.name)
		if d == nil {
			t.Fatalf("no %s", c.name)
		}
		if got := d.Resolved(); got != c.want {
			t.Errorf("%s: Resolved %v", c.name, got)
		}
	}
}
