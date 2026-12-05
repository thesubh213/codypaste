// Command codypaste binds a local file to a live collaborative session.
package main

import (
	"os"

	"github.com/thesubh213/codypaste/cli/internal/cmd"
)

func main() {
	os.Exit(cmd.Execute())
}
