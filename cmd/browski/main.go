package main

import (
	"os"

	"github.com/AbhishekChauhan1112/browski/internal/cli"
)

func main() {
	os.Exit(cli.Dispatch(os.Args))
}
