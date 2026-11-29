package main

import (
	"fmt"
	"os"

	"github.com/xiaocang/tract/internal/cli"
)

func main() {
	code, err := cli.Run(os.Args[1:], os.Stdout)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
	}
	os.Exit(code)
}
