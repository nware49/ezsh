// Command ezsh turns natural-language requests into commands for the shell
// you are using, explains them, rates their risk, and runs them only after
// you confirm.
package main

import (
	"os"

	"github.com/nware49/ezsh/internal/cli"
)

func main() {
	os.Exit(cli.Main(os.Args[1:]))
}
