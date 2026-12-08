package cliprint

import "io"

// plainText wraps the destination of a table so that values printed in it
// cannot drive the terminal. Table cells hold strings the API returned (names,
// labels, error text), some of them written by other people, and a terminal
// acts on escape sequences wherever they appear: a value could recolour or
// overwrite other rows, or change the window title.
//
// The wrapper drops control characters and leaves everything else, including
// non-ASCII text, untouched. Tab and newline pass, since the table layout
// itself is made of them. JSON output does not go through here; it already
// escapes control characters.
func plainText(w io.Writer) io.Writer { return &plainTextWriter{w: w} }

// PlainText is plainText for commands that print a server-supplied string
// outside a table, such as a URL or an error message.
func PlainText(w io.Writer) io.Writer { return plainText(w) }

type plainTextWriter struct {
	w io.Writer
	// pendingC2 is set when the previous Write ended on a 0xC2 byte, the
	// first byte of a two-byte UTF-8 character that may be a C1 control.
	pendingC2 bool
}

func (p *plainTextWriter) Write(b []byte) (int, error) {
	out := make([]byte, 0, len(b)+1)
	for _, c := range b {
		if p.pendingC2 {
			p.pendingC2 = false
			// U+0080 to U+009F (0xC2 0x80..0x9F) are the C1 controls, which
			// some terminals treat like ESC sequences. Drop both bytes.
			if c >= 0x80 && c <= 0x9f {
				continue
			}
			out = append(out, 0xc2)
		}
		switch {
		case c == 0xc2:
			p.pendingC2 = true
		case c == '\n' || c == '\t':
			out = append(out, c)
		case c < 0x20 || c == 0x7f:
			// C0 control (ESC, CR, BEL, backspace, ...) or DEL: dropped.
		default:
			out = append(out, c)
		}
	}
	if _, err := p.w.Write(out); err != nil {
		return 0, err
	}
	return len(b), nil
}
