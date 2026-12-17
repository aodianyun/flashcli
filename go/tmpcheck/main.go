package main

import (
	"fmt"
	"os"
	"runtime/pprof"
	"time"

	"github.com/aodianyun/flashcli/go/internal/modelview"
)

func main() {
	// warm
	_, _ = modelview.ListModelsForDevice("44477c47918df373")
	f, err := os.Create("/tmp/models.pprof")
	if err != nil {
		panic(err)
	}
	_ = pprof.StartCPUProfile(f)
	t := time.Now()
	_, _ = modelview.ListModelsForDevice("44477c47918df373")
	fmt.Println("elapsed", time.Since(t))
	pprof.StopCPUProfile()
	_ = f.Close()
}
