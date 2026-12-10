package custom

import (
	"strings"
	"testing"
)

// FuzzParse: a custom setup reads or fails, never panics. One that reads
// has bodies without a line that would end the function ("}" alone), so
// Function(name, body) of each, one after the other, reads as the same
// bodies again; Hash ignores trailing blanks.
func FuzzParse(f *testing.F) {
	for _, s := range []string{
		Template,
		"run_layer() {\n:\n}\nrun_user() {\n:\n}\n",
		"run_user() {\necho hi\n}\n# c\nrun_layer() {\n}\n",
		"run_layer() {\n  echo }\n}\nrun_user() {\n}\n",
		"run_layer(){\r\n:\r\n}\r\nrun_user()\t{\n:\n}  \n",
		"echo evil\nrun_layer() {\n}\nrun_user() {\n}\n",
		"run_layer() {\n}\nrun_layer() {\n}\n",
		"run_layer() {\nrun_user() {\n}\n",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		sc, err := Parse(text)
		if err != nil {
			return
		}
		for _, b := range []string{sc.LayerBody, sc.UserBody} {
			for l := range strings.SplitSeq(b, "\n") {
				if strings.TrimRight(l, " \t") == "}" {
					t.Fatalf("%q: a body has the end line: %q", text, b)
				}
			}
		}
		if strings.Contains(sc.LayerBody+sc.UserBody, "\r") {
			// A CR before Function's "\n" makes a CRLF, which Parse reads as
			// a line end ("}\r" in a body would end it); sh reads "}\r" as a
			// command, as Parse did. Function's text is never parsed again.
			return
		}
		again := Function(Layer, sc.LayerBody) + Function(User, sc.UserBody)
		sc2, err := Parse(again)
		if err != nil {
			t.Fatalf("%q reads, %q not: %v", text, again, err)
		}
		if sc2 != sc {
			t.Fatalf("%q: %+v, again %+v", text, sc, sc2)
		}
		if h := Hash(sc.UserBody); h != "" && h != Hash(strings.ReplaceAll(sc.UserBody, "\n", " \n")+"\n\n") {
			t.Fatalf("%q: Hash counts trailing blanks", sc.UserBody)
		}
	})
}
