package custom

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTemplateParsesEmpty(t *testing.T) {
	sc, err := Check(Template)
	if err != nil {
		t.Fatal(err)
	}
	if !Empty(sc.LayerBody) || !Empty(sc.UserBody) {
		t.Fatalf("template not empty: %+v", sc)
	}
	if Hash(sc.LayerBody) != "" || Hash(sc.UserBody) != "" {
		t.Fatal("an empty body has a hash")
	}
}

func TestParse(t *testing.T) {
	ok := "#!/bin/sh\n# c\n\nrun_layer() {\n\tapt-get install -y tree\n}\n\nrun_user () {\n\tmise install\n}\n"
	sc, err := Parse(ok)
	if err != nil {
		t.Fatal(err)
	}
	if sc.LayerBody != "\tapt-get install -y tree" || sc.UserBody != "\tmise install" {
		t.Fatalf("bodies: %q", sc)
	}
	for _, c := range []struct{ name, text, want string }{
		{"empty", "  \n\n", "empty"},
		{"no user", "run_layer() {\n:\n}\n", "no run_user"},
		{"no layer", "run_user() {\n:\n}\n", "no run_layer"},
		{"outside", "x=1\nrun_layer() {\n:\n}\nrun_user() {\n:\n}\n", "line 1: only comments"},
		{"after", "run_layer() {\n:\n}\nrun_user() {\n:\n}\necho hi\n", "line 7: only comments"},
		{"twice", "run_layer() {\n:\n}\nrun_layer() {\n:\n}\nrun_user() {\n:\n}\n", "line 4: run_layer a second time"},
		{"no end", "run_layer() {\n:\nrun_user() {\n:\n", "no end"},
		{"one line", "run_layer() { :; }\nrun_user() {\n:\n}\n", "line 1: write the function's head alone"},
		{"brace below", "run_layer()\n{\n:\n}\nrun_user() {\n:\n}\n", "line 1: write the function's head alone"},
		{"other function", "helper() {\n:\n}\nrun_layer() {\n:\n}\nrun_user() {\n:\n}\n", "line 1: only comments"},
	} {
		if _, err := Parse(c.text); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err %v, want %q", c.name, err, c.want)
		}
	}
}

func TestCheckSyntax(t *testing.T) {
	bad := "run_layer() {\n\tif true; then\n\t\techo x\n}\nrun_user() {\n:\n}\n"
	if _, err := Check(bad); err == nil || !strings.HasPrefix(err.Error(), "run_layer: ") {
		t.Fatalf("err %v", err)
	}
	// sh -n runs nothing.
	mark := filepath.Join(t.TempDir(), "ran")
	if _, err := Check("run_layer() {\n\ttouch " + mark + "\n}\nrun_user() {\n\ttouch " + mark + "\n}\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(mark); err == nil {
		t.Fatal("Check ran the script")
	}
}

func TestEmptyAndHash(t *testing.T) {
	if !Empty("\t:\n\t# x\n\n") || Empty("\techo") {
		t.Fatal("Empty")
	}
	a := Hash("\techo a\n")
	if a == "" || a != Hash("\n\techo a  \n\n") || a == Hash("\techo b") {
		t.Fatal("Hash")
	}
}

func TestRead(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "x.custom.sh")
	sc, err := Read(p)
	if err != nil || !Empty(sc.LayerBody) {
		t.Fatalf("missing file: %v %+v", err, sc)
	}
	if Edited(p) {
		t.Fatal("missing file edited")
	}
	os.WriteFile(p, []byte(Template), 0o644)
	if Edited(p) {
		t.Fatal("template edited")
	}
	os.WriteFile(p, []byte("nope\n"), 0o644)
	if _, err := Read(p); err == nil || !strings.Contains(err.Error(), "vmchamp setup") {
		t.Fatalf("broken: %v", err)
	}
	if !Edited(p) {
		t.Fatal("not edited")
	}
}
