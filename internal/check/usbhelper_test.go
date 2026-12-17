package check

import "testing"

func TestHelperItems(t *testing.T) {
	if len(helperItems(helperFacts{})) != 0 {
		t.Fatal("rows without a helper")
	}
	it := helperItems(helperFacts{Installed: true, Current: true})
	if len(it) != 1 || it[0].Label != "system files" {
		t.Fatalf("current: %+v", it)
	}
	it = helperItems(helperFacts{Installed: true})
	if len(it) != 2 || it[1].Status != Warn || it[1].Hint != "vmchamp self repair · puts in this vmchamp's" {
		t.Fatalf("old: %+v", it)
	}
	it = helperItems(helperFacts{Installed: true, Unused: true})
	if len(it) != 2 || it[1].Status != Info || it[1].Hint != "vmchamp self repair · removes it" {
		t.Fatalf("unused: %+v", it)
	}
}
