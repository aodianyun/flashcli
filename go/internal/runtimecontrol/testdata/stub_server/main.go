// Command stub_server is a Windows-only test helper: it ignores CLI flags and
// sleeps until terminated.
package main

import (
	"fmt"
	"os"
	"time"
)

func main() {
	fmt.Println("stub flashserver started")
	for i := 1; i < len(os.Args); i++ {
		fmt.Println("arg", os.Args[i])
	}
	time.Sleep(10 * time.Minute)
}
