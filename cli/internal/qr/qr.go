// Package qr renders a QR code for terminal output.
package qr

import (
	"io"

	qrterminal "github.com/mdp/qrterminal/v3"
)

// Print renders text as a terminal QR code using block art, so it stays
// readable when piped, in CI logs, and on terminals without ANSI background
// color support.
func Print(w io.Writer, text string) error {
	qrterminal.GenerateWithConfig(text, qrterminal.Config{
		Level:     qrterminal.L,
		Writer:    w,
		BlackChar: "██",
		WhiteChar: "  ",
		QuietZone: 1,
	})
	return nil
}
