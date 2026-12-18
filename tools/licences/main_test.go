package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// THIRD-PARTY-GO.txt and the table in THIRD-PARTY.md are those of the
// modules linked now: a go.mod change without go run ./tools/licences
// fails here.
func TestUpToDate(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	// Homebrew's Go keeps its LICENSE outside of GOROOT.
	if std, err := stdlib(root); err == nil {
		if _, err := os.Stat(filepath.Join(std.Dir, "LICENSE")); err != nil {
			t.Skipf("this Go has no LICENSE in GOROOT %s (Homebrew's): the files are made with an upstream Go", std.Dir)
		}
	}
	if err := Check(root); err != nil {
		t.Fatal(err)
	}
}

// A module missing from either file is named, and so is one no longer
// linked.
func TestCompareNamesModules(t *testing.T) {
	root, _ := filepath.Abs("../..")
	for _, name := range []string{TextFile, MarkdownFile} {
		want, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		if msg := compare(name, want, want); msg != "" {
			t.Errorf("%s: same bytes: %q", name, msg)
		}
		lines := strings.Split(string(want), "\n")
		var have []string
		var gone string
		for _, l := range lines {
			if strings.Contains(l, "golang.org/x/sys v") || strings.Contains(l, "golang.org/x/sys | v") {
				gone = "golang.org/x/sys"
				continue
			}
			have = append(have, l)
		}
		if gone == "" {
			t.Fatalf("%s lists no golang.org/x/sys", name)
		}
		msg := compare(name, want, []byte(strings.Join(have, "\n")))
		if !strings.Contains(msg, "missing: golang.org/x/sys v") || strings.Contains(msg, "not linked") {
			t.Errorf("%s without x/sys: %q", name, msg)
		}
		msg = compare(name, []byte(strings.Join(have, "\n")), want)
		if !strings.Contains(msg, "not linked (any more): golang.org/x/sys v") {
			t.Errorf("%s with x/sys too many: %q", name, msg)
		}
	}
}

func TestClassify(t *testing.T) {
	for text, want := range map[string]string{
		"Permission is hereby granted, free of charge, to any person\nobtaining a copy of this software":                             "MIT",
		"Apache License\n Version 2.0, January 2004\nTERMS AND CONDITIONS FOR USE, REPRODUCTION, AND DISTRIBUTION":                   "Apache-2.0",
		"Redistribution and use in source and binary forms, with or without\nmodification... to endorse or promote products derived": "BSD-3-Clause",
		"Redistribution and use in source and binary forms ... THIS SOFTWARE IS PROVIDED BY THE COPYRIGHT HOLDERS":                   "BSD-2-Clause",
		"Mozilla Public License Version 2.0\n==================================":                                                     "MPL-2.0",
		"## COPYING ##\n\n`SPDX-License-Identifier: BSD-3-Clause AND MPL-2.0`\n":                                                     "BSD-3-Clause AND MPL-2.0",
		"Permission to use, copy, modify, and distribute this software for any\npurpose with or without fee is hereby granted":       "ISC",
		"All rights reserved. Do what you want.":                                                                                     "",
	} {
		if got := Classify(text); got != want {
			t.Errorf("Classify(%.40q) = %q, want %q", text, got, want)
		}
	}
}

// THIRD-PARTY.md says where the source of an MPL-2.0 module is (MPL-2.0
// section 3.2), at the version linked, inside the generated part.
func TestTableMPLSource(t *testing.T) {
	md := Table([]Module{
		{Path: "github.com/a/b", Version: "v1.0.0", Licence: "MIT"},
		{Path: "github.com/c/Sj", Version: "v0.8.1", Licence: "BSD-3-Clause AND MPL-2.0"},
	})
	for _, want := range []string{
		"https://proxy.golang.org/github.com/c/!sj/@v/v0.8.1.zip\n",
		"https://github.com/c/Sj/tree/v0.8.1\n",
	} {
		if !strings.Contains(md, want) {
			t.Errorf("Table lacks %q:\n%s", want, md)
		}
	}
	if strings.Contains(md, "github.com/a/b/@v") {
		t.Errorf("Table has a source note for an MIT module:\n%s", md)
	}
	if !strings.HasSuffix(md, End) {
		t.Errorf("Table does not end with the end marker")
	}
}
