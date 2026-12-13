package main

import (
	"fmt"
	"io"
	"sort"
)

func report(out io.Writer, branches []branch, counts map[string]map[int]uint64, showUncovered bool) {
	byPackage := make(map[string][]branch)
	for _, item := range branches {
		byPackage[item.Package] = append(byPackage[item.Package], item)
	}
	packages := make([]string, 0, len(byPackage))
	for pkg := range byPackage {
		packages = append(packages, pkg)
	}
	sort.Strings(packages)

	var total, covered, unmeasured int
	packageCovered := make(map[string]int, len(packages))
	packageTotal := make(map[string]int, len(packages))
	for _, pkg := range packages {
		for _, item := range byPackage[pkg] {
			if item.Unsupported != "" {
				unmeasured++
				continue
			}
			packageTotal[pkg]++
			total++
			if counts[pkg][item.ID] > 0 {
				packageCovered[pkg]++
				covered++
			}
		}
	}

	fmt.Fprintln(out, "Go AST branch coverage (if, switch, type-switch, select)")
	if total == 0 {
		fmt.Fprintln(out, "  measured: 0 outcomes; no supported branch outcomes found")
	} else {
		fmt.Fprintf(out, "  overall: %d/%d outcomes (%.1f%%); unmeasured: %d\n", covered, total, percentage(covered, total), unmeasured)
	}
	for _, pkg := range packages {
		if packageTotal[pkg] == 0 {
			continue
		}
		fmt.Fprintf(out, "  %-32s %4d/%-4d (%.1f%%)\n", pkg, packageCovered[pkg], packageTotal[pkg], percentage(packageCovered[pkg], packageTotal[pkg]))
	}

	var uncovered []branch
	var skipped []branch
	for _, pkg := range packages {
		for _, item := range byPackage[pkg] {
			if item.Unsupported != "" {
				skipped = append(skipped, item)
			} else if counts[pkg][item.ID] == 0 {
				uncovered = append(uncovered, item)
			}
		}
	}
	if showUncovered && len(uncovered) != 0 {
		fmt.Fprintln(out, "  uncovered outcomes:")
		for _, item := range uncovered {
			fmt.Fprintf(out, "    %s:%d %s %s\n", item.File, item.Line, item.Construct, item.Outcome)
		}
	}
	if showUncovered && len(skipped) != 0 {
		fmt.Fprintln(out, "  unmeasured outcomes:")
		for _, item := range skipped {
			fmt.Fprintf(out, "    %s:%d %s %s (%s)\n", item.File, item.Line, item.Construct, item.Outcome, item.Unsupported)
		}
	}
	fmt.Fprintln(out, "  scope: loops and boolean short-circuit outcomes are excluded; custom TestMain packages and runs exiting before the generated flush are not fully measured")
	if unmeasured != 0 {
		fmt.Fprintln(out, "  packages with their own TestMain are listed as unmeasured")
	}
}

func percentage(part, total int) float64 {
	if total == 0 {
		return 0
	}
	return float64(part) * 100 / float64(total)
}
