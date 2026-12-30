package ui

// blankRunes are letters and marks outside Cf (format) that show as nothing,
// or as a blank, in a terminal and most fonts. A command with one looks like
// another (audit VV-3), and a name padded with them pushes what follows it
// out of sight; no text needs them. Variation selectors stay (emoji).
var blankRunes = map[rune]bool{0x3164: true, 0x115F: true, 0x1160: true, 0xFFA0: true, 0x2800: true, 0x034F: true}

// Blank tells whether r is a letter or mark that shows as nothing or as a
// blank though Unicode calls it neither a space nor a format character: text
// from a machine is shown without them.
func Blank(r rune) bool { return blankRunes[r] }
