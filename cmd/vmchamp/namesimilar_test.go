package main

import (
	"math"
	"testing"
)

func TestJaroWinkler(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want float64
	}{
		// Reference values (Winkler's usual examples).
		{"MARTHA", "MARHTA", 0.961},
		{"DIXON", "DICKSONX", 0.813},
		{"DWAYNE", "DUANE", 0.840},
		{"JELLYFISH", "SMELLYFISH", 0.896},
		{"CRATE", "TRACE", 0.733},
		{"abc", "abc", 1},
		{"abc", "xyz", 0},
		{"", "", 1},
		{"a", "", 0},
		{"a", "a", 1},
		{"ab", "ba", 0},
	} {
		got := jaroWinkler(c.a, c.b)
		if math.Abs(got-c.want) > 0.0005 {
			t.Errorf("jaroWinkler(%q, %q) = %.4f, want %.3f", c.a, c.b, got, c.want)
		}
		if back := jaroWinkler(c.b, c.a); math.Abs(back-got) > 1e-9 {
			t.Errorf("jaroWinkler(%q, %q) = %.4f, the other way %.4f", c.a, c.b, got, back)
		}
	}
}

func TestNormName(t *testing.T) {
	for in, want := range map[string]string{
		"app3":        "app",
		"My-Shop_old": "myshopold",
		"VmChamp2":    "vmchamp",
		"v1.2":        "v",
		"2024":        "",
		"x.y-z_1a":    "xyz1a",
		"Äpp":         "äpp",
	} {
		if got := normName(in); got != want {
			t.Errorf("normName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSimilarNames(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"app", "app3", true},
		{"app2", "app3", true},
		{"myshop", "my-shop-old", true},
		{"VmChamp", "vmchamp2", true},
		{"backend", "backned", true}, // by Jaro-Winkler
		{"webshop", "webshp", true},
		{"shop", "shoe", true},        // 0.883, near the line
		{"dwayne", "duane", false},    // 0.840, under it
		{"sandbox", "sandpit", false}, // 0.829
		{"app", "shop", false},
		{"app", "notes", false},
		{"frontend", "backend", false},
		{"2023", "2024", false}, // empty when normalised
		{"-", "x", false},
		{"", "", false},
	} {
		if got := similarNames(c.a, c.b); got != c.want {
			t.Errorf("similarNames(%q, %q) = %v, want %v (jw %.3f)", c.a, c.b, got, c.want, jaroWinkler(normName(c.a), normName(c.b)))
		}
		if got := similarNames(c.b, c.a); got != c.want {
			t.Errorf("similarNames(%q, %q) = %v, want %v", c.b, c.a, got, c.want)
		}
	}
}
