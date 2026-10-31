package main

// Flywheel CLI: the offline half of the OCR correction flywheel. It folds the
// correction journal into a human-reviewable error dictionary, replays every
// verified capture to draw an accuracy curve, and can roll back aliases the
// online path learned automatically.
//
//	flywheel report [--root DIR]
//	flywheel replay [--root DIR]
//	flywheel undo   [--root DIR] [--source manual_correction] [--dry-run]

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"qqsg-jt-check/internal/webapp"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "report":
		cmdReport(os.Args[2:])
	case "replay":
		cmdReplay(os.Args[2:])
	case "undo":
		cmdUndo(os.Args[2:])
	case "-h", "--help", "help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "unknown subcommand %q\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `usage:
  flywheel report [--root DIR]                             # write data/ocr_errors.json and print a summary
  flywheel replay [--root DIR]                             # replay captures, write tests/ocr_reports/<date>.json
  flywheel undo   [--root DIR] [--source SRC] [--dry-run]  # roll back aliases learned from SRC
`)
}

// resolveRoot honours --root, falling back to the current working directory so
// the CLI can be run from the repository root without arguments.
func resolveRoot(dir string) string {
	if dir != "" {
		return dir
	}
	wd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(os.Stderr, "cannot determine working directory: %v\n", err)
		os.Exit(1)
	}
	return wd
}

func cmdReport(args []string) {
	fs := flag.NewFlagSet("report", flag.ExitOnError)
	root := fs.String("root", "", "repository root (default: current working directory)")
	_ = fs.Parse(args)
	dir := resolveRoot(*root)

	rep, err := webapp.GenerateErrorsReport(dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "generate errors report: %v\n", err)
		os.Exit(1)
	}
	path, err := webapp.WriteErrorsReport(dir, rep)
	if err != nil {
		fmt.Fprintf(os.Stderr, "write errors report: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("error dictionary written to %s\n", path)
	fmt.Printf("name errors:    %d\n", len(rep.NameErrors))
	fmt.Printf("welfare errors: %d\n", len(rep.WelfareErrors))
	fmt.Printf("pending review: %d\n", len(rep.Pending))
	for k, v := range rep.DigitConfusions {
		fmt.Printf("digit confusion %s: %d\n", k, v)
	}
}

func cmdReplay(args []string) {
	fs := flag.NewFlagSet("replay", flag.ExitOnError)
	root := fs.String("root", "", "repository root (default: current working directory)")
	_ = fs.Parse(args)
	dir := resolveRoot(*root)

	rep, err := webapp.ReplayBatches(dir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "replay: %v\n", err)
		os.Exit(1)
	}
	path, err := webapp.WriteReplayReport(dir, rep)
	if err != nil {
		fmt.Fprintf(os.Stderr, "write replay report: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("replay report written to %s\n", path)
	for _, b := range rep.Batches {
		fmt.Printf("batch %s: rows=%d truth=%d name_exact=%.3f name_norm=%.3f welfare_exact=%.3f row_recall=%.3f\n",
			b.BatchID, b.Rows, b.TruthRows, b.NameExactRate, b.NameNormRate, b.WelfareExactRate, b.RowRecall)
	}
	a := rep.Aggregate
	fmt.Printf("aggregate: rows=%d truth=%d name_exact=%.3f name_norm=%.3f welfare_exact=%.3f row_recall=%.3f\n",
		a.Rows, a.TruthRows, a.NameExactRate, a.NameNormRate, a.WelfareExactRate, a.RowRecall)
}

func cmdUndo(args []string) {
	fs := flag.NewFlagSet("undo", flag.ExitOnError)
	root := fs.String("root", "", "repository root (default: current working directory)")
	source := fs.String("source", "manual_correction", "alias source to roll back")
	dryRun := fs.Bool("dry-run", false, "count matching aliases without deleting")
	_ = fs.Parse(args)
	dir := resolveRoot(*root)

	s := webapp.NewStore(filepath.Join(dir, "data", "records.json"))
	if err := s.Load(); err != nil {
		fmt.Fprintf(os.Stderr, "load store: %v\n", err)
		os.Exit(1)
	}
	if *dryRun {
		n := 0
		for _, alias := range s.ListAliases("", false, 0) {
			if alias.Source == *source {
				n++
			}
		}
		fmt.Printf("dry-run: %d alias(es) with source %q would be removed\n", n, *source)
		return
	}
	n, err := s.DeleteAliasesBySource(*source)
	if err != nil {
		fmt.Fprintf(os.Stderr, "delete aliases: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("removed %d alias(es) with source %q\n", n, *source)
}
