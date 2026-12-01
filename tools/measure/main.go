// Command measure reports the wall time of independent child processes.
package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
)

func main() {
	count := flag.Int("n", 40, "measured child processes")
	warmup := flag.Int("warmup", 5, "unmeasured child processes")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "Usage: measure [flags] command [args...]")
		fmt.Fprintln(os.Stderr, "{sample} in an argument expands to a unique 1-based index, including warmups.")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() == 0 || *count < 1 || *warmup < 0 {
		flag.Usage()
		os.Exit(2)
	}
	if err := measure(flag.Arg(0), flag.Args()[1:], *count, *warmup); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func measure(name string, template []string, count, warmup int) error {
	times := make([]time.Duration, 0, count)
	for sample := 1; sample <= count+warmup; sample++ {
		args := make([]string, len(template))
		for i, arg := range template {
			args[i] = strings.ReplaceAll(arg, "{sample}", strconv.Itoa(sample))
		}
		cmd := exec.Command(name, args...)
		cmd.Stderr = os.Stderr
		start := time.Now()
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("sample %d: %w", sample, err)
		}
		if sample > warmup {
			times = append(times, time.Since(start))
		}
	}
	slices.Sort(times)
	p50 := times[(count+1)/2-1]
	p95 := times[(95*count+99)/100-1]
	fmt.Printf("n=%d warmup=%d p50=%s p95=%s\n", count, warmup, p50, p95)
	return nil
}
