// Command model emits the exact JSON consumed by the trade host.
package main

import (
	"fmt"
	"os"

	"github.com/domainry/domainry-runtime/examples/inventory/trade"
)

func main() {
	source, err := trade.Model()
	if err == nil {
		_, err = fmt.Fprintln(os.Stdout, source)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
