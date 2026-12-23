// Host-owned driver. It prints Ordinal for each argument and holds no expected values.
package main

import (
	"fmt"
	"os"
	"strconv"

	humanize "github.com/dustin/go-humanize"
)

func main() {
	for _, arg := range os.Args[1:] {
		n, err := strconv.Atoi(arg)
		if err != nil {
			fmt.Println("bad input")
			os.Exit(2)
		}
		fmt.Println(humanize.Ordinal(n))
	}
}
